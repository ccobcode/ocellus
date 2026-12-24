import { type ListState, useDesign, useKeptState } from "@ocellus/design";
import * as React from "react";
import { type TKey, tNow } from "@/i18n";
import { apiSend, created, ok } from "@/lib/api";
import {
    errText,
    type FetchOptions,
    type Loader,
    loadPage,
    type Refetch,
    refetchWhere,
    useAsync,
} from "@/lib/use-fetch";

/** 服务端分页列表 hook：自动拼接 limit/offset/sort，筛选或排序变更时归零到第 1 页，后退回来时停在离开的那一页。 */
export function useList<T>(
    path: string | null,
    opts?: { pageSize?: number; refetchInterval?: FetchOptions<T[]>["refetchInterval"] },
): ListState<T> {
    const { kept } = useDesign();
    const base = `list|${path?.split("?")[0]}`;
    const [pageSize, setPageSize] = useKeptState(`${base}|size`, opts?.pageSize ?? 20);
    const [sort, setSort] = useKeptState(`${base}|sort`, "");
    const key = `${path}|${sort}`;
    const [pageState, setPageState] = React.useState(() => ({
        key,
        page: (kept.read(`list.page|${key}`) as number | undefined) ?? 1,
    }));
    const page = pageState.key === key ? pageState.page : 1;
    const setPage = React.useCallback(
        (p: number) => {
            kept.write(`list.page|${key}`, p);
            setPageState({ key, page: p });
        },
        [kept, key],
    );
    const sep = path?.includes("?") ? "&" : "?";
    const sortParam = sort ? `sort=${encodeURIComponent(sort)}&` : "";
    const res = useAsync<T[]>(
        path === null ? null : `${path}${sep}${sortParam}limit=${pageSize}&offset=${(page - 1) * pageSize}`,
        loadPage as Loader<T[]>,
        { keepPrevious: true, share: "list", refetchInterval: opts?.refetchInterval },
    );
    // 末页记录删空导致页码越界时自动退回最后一页。
    const pages = Math.max(1, Math.ceil(res.total / pageSize));
    React.useEffect(() => {
        if (!res.loading && !res.error && page > pages) setPage(pages);
    }, [res.loading, res.error, page, pages, setPage]);

    return {
        items: res.data ?? [],
        total: res.total,
        loading: res.loading,
        error: res.error,
        page,
        pageSize,
        setPage,
        setPageSize,
        reload: res.reload,
        sort,
        setSort,
    };
}

/** 写操作统一结果；created 表示服务端新建记录（HTTP 201）。 */
export type Outcome<T = void> =
    { ok: true; data: T; created?: boolean } | { ok: false; code: number; message: string; key?: string };

export interface WriteOptions {
    /** 成功后失效的 URL 前缀列表。 */
    refetch?: Refetch;
    /** 页面卸载期间保持请求发出。 */
    keepalive?: boolean;
    /** 失败文案模板 key（接收 {message}）；command 默认直出原错误。 */
    failure?: TKey;
}

async function write<T>(
    path: string,
    method: string,
    body: unknown,
    opts: WriteOptions | undefined,
    failure: TKey | undefined,
): Promise<Outcome<T | null>> {
    const fail = (code: number, message: string, key?: string): Outcome<T | null> => ({
        ok: false,
        code,
        message: failure ? tNow(failure, { message }) : message,
        ...(key ? { key } : {}),
    });
    try {
        const res = await apiSend<T>(path, method, body, opts?.keepalive);
        if (!ok(res)) return fail(res.code, res.message || `HTTP ${res.code}`, res.key);
        if (opts?.refetch) refetchWhere(opts.refetch);
        return { ok: true, data: res.data ?? null, created: created(res) };
    } catch (err) {
        return fail(0, errText(err));
    }
}

export async function deleteRow(path: string, opts?: WriteOptions): Promise<Outcome> {
    const res = await write(path, "DELETE", undefined, opts, opts?.failure ?? "list.deleteFailed");
    return res.ok ? { ok: true, data: undefined } : res;
}

export function saveRow<T>(
    path: string,
    method: "POST" | "PUT" | "PATCH",
    body: unknown,
    opts?: WriteOptions,
): Promise<Outcome<T | null>> {
    return write<T>(path, method, body, opts, opts?.failure ?? "list.saveFailed");
}

export function command<T>(
    path: string,
    method: "POST" | "PUT" | "PATCH" | "DELETE",
    body?: unknown,
    opts?: WriteOptions,
): Promise<Outcome<T | null>> {
    return write<T>(path, method, body, opts, opts?.failure);
}
