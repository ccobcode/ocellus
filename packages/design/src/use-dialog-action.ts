import * as React from "react";
import { useDesign, useKeptState } from "./provider.js";

export interface ListState<T> {
    items: T[];
    total: number;
    loading: boolean;
    error: string | null;
    page: number;
    pageSize: number;
    setPage: (p: number) => void;
    setPageSize: (ps: number) => void;
    reload: () => void;
    /** 排序键（前缀 "-" 为倒序，空串为默认顺序）；不可排序列表省略。 */
    sort?: string;
    setSort?: (sort: string) => void;
}

export type Paged<T> = Pick<
    ListState<T>,
    "items" | "total" | "page" | "pageSize" | "setPage" | "setPageSize" | "sort" | "setSort"
>;

/** 本地排序取值函数；null/undefined/NaN 恒排末尾。 */
export type SortValue<T> = (item: T) => number | string | null | undefined;

/** 全量本地列表的分页与可选列排序；变更排序或 resetKey 时回到第 1 页，后退回来时停在离开的那一页。 */
export function useLocalList<T>(
    all: T[],
    resetKey: string,
    opts?: { pageSize?: number; sorts?: Record<string, SortValue<T>> },
): Paged<T> {
    const { kept } = useDesign();
    const [pageSize, setPageSize] = useKeptState("local.size", opts?.pageSize ?? 20);
    const [sort, setSort] = useKeptState("local.sort", "");
    const key = `${resetKey}|${sort}`;
    const [pageState, setPageState] = React.useState(() => ({
        key,
        page: (kept.read(`local.page|${key}`) as number | undefined) ?? 1,
    }));
    const pages = Math.max(1, Math.ceil(all.length / pageSize));
    const page = Math.min(pageState.key === key ? pageState.page : 1, pages);
    const setPage = React.useCallback(
        (p: number) => {
            kept.write(`local.page|${key}`, p);
            setPageState({ key, page: p });
        },
        [kept, key],
    );
    const by = opts?.sorts?.[sort.replace(/^-/, "")];
    const rows = by ? sortBy(all, by, sort.startsWith("-")) : all;
    return {
        items: rows.slice((page - 1) * pageSize, page * pageSize),
        total: all.length,
        page,
        pageSize,
        setPage,
        setPageSize,
        ...(opts?.sorts ? { sort, setSort } : {}),
    };
}

function sortBy<T>(all: T[], by: SortValue<T>, desc: boolean): T[] {
    const missing = (v: ReturnType<SortValue<T>>) => v == null || (typeof v === "number" && Number.isNaN(v));
    return all.toSorted((a, b) => {
        const x = by(a);
        const y = by(b);
        if (missing(x) || missing(y)) return Number(missing(x)) - Number(missing(y));
        const d =
            (x as number | string) < (y as number | string)
                ? -1
                : (x as number | string) > (y as number | string)
                  ? 1
                  : 0;
        return desc ? -d : d;
    });
}

/** 弹框动作返回值：字符串展示错误并保持打开，false 保持打开，undefined 关闭弹框。 */
export type DialogResult = string | false | undefined;

export function useDialogAction(
    open: boolean,
    action: () => Promise<DialogResult>,
    close: () => void,
    resetKey?: unknown,
) {
    const [busy, setBusy] = React.useState(false);
    const [error, setError] = React.useState<string | null>(null);

    // 渲染期比对 open/resetKey 同步清除上次错误
    const [seen, setSeen] = React.useState({ open, resetKey });
    if (seen.open !== open || seen.resetKey !== resetKey) {
        setSeen({ open, resetKey });
        if (open) setError(null);
    }

    const run = async () => {
        if (busy) return;
        setBusy(true);
        setError(null);
        let result: DialogResult;
        try {
            result = await action();
        } catch (err) {
            result = err instanceof Error ? err.message : String(err);
        } finally {
            setBusy(false);
        }
        if (result === false) return;
        if (result) setError(result);
        else close();
    };

    return { busy, error, run };
}
