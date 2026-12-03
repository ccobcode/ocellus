import { sessionHref, workspaceHref } from "../../lib/console.ts";

export type OpenKind = "workspace" | "session";

export function openHref(kind: OpenKind, workspaceID: number, id: number): string {
    return kind === "workspace" ? workspaceHref(id) : sessionHref(id, workspaceID);
}

/** 标题子串过滤 (当前工作空间优先, 其余保序) 并截断至 limit 条. */
export function pick<T extends { title: string; workspaceID?: number }>(
    items: readonly T[],
    query: string,
    current: number,
    limit: number,
): T[] {
    const q = query.trim().toLowerCase();
    const rank = (t: T) => (current > 0 && t.workspaceID === current ? 0 : 1);
    return items
        .filter((t) => !q || t.title.toLowerCase().includes(q))
        .sort((a, b) => rank(a) - rank(b))
        .slice(0, limit);
}

/** 生成跨工作空间检索顺序 (当前优先, 其余按 listed 补齐至 max). */
export function searchOrder(current: number, listed: readonly number[], max: number): number[] {
    const known = new Set(listed);
    return [...new Set([current, ...listed])].filter((id) => known.has(id)).slice(0, max);
}
