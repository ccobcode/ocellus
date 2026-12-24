import type { SearchOption } from "@ocellus/design";
import * as React from "react";
import { useDebounced } from "@/lib/use-debounced";
import { useFetch } from "@/lib/use-fetch";

export const OPTION_LIMIT = 20;

type Rows<T> = T[] | { items: T[]; total?: number };
const rowsOf = <T>(data: Rows<T> | null | undefined): T[] => (Array.isArray(data) ? data : (data?.items ?? []));

/** 防抖（200ms）按输入检索下拉选项，兼容数组与分页对象响应。 */
export function useOptionSearch<T>(base: string | null, toOption: (row: T) => SearchOption) {
    const [query, setQuery] = React.useState("");
    const settled = useDebounced(query.trim(), 200);
    const sp = new URLSearchParams({ limit: String(OPTION_LIMIT) });
    if (settled) sp.set("q", settled);
    const res = useFetch<Rows<T>>(base === null ? null : `${base}${base.includes("?") ? "&" : "?"}${sp}`, {
        keepPrevious: true,
    });
    // 输入变化时沿用上一批选项；base 变化（如切换组织）时丢弃旧范围的选项。
    const loadedBase = React.useRef(base);
    if (!res.loading) loadedBase.current = base;
    return {
        options: loadedBase.current === base ? rowsOf(res.data).map(toOption) : [],
        total: res.data && !Array.isArray(res.data) ? res.data.total : undefined,
        loading: res.loading || query.trim() !== settled,
        error: res.error,
        onQueryChange: setQuery,
    };
}

/** 按详情或 ids 查询解析选中项展示标签。 */
export function useOptionLabel<T>(url: string | null, label: (row: T) => string): string | undefined {
    const res = useFetch<T | Rows<T>>(url);
    const data = res.data;
    const row = Array.isArray(data)
        ? data[0]
        : data && typeof data === "object" && "items" in data && Array.isArray(data.items)
          ? (data.items[0] as T | undefined)
          : (data as T | null);
    return row ? label(row) : undefined;
}
