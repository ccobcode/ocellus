import { useQuery } from "@tanstack/react-query";
import * as React from "react";
import { apiJSON, ok } from "@/lib/api";
import { pluginHref } from "@/lib/plugin-address";
import { fetchQuery } from "@/lib/use-fetch";
import { useEnsurePlugins } from "@/agent/plugin-port";
import { isPluginKind, MENTION, mentionToken, type PluginMentionKind } from "./mentions";
import { type RefEntry, rememberRefs, useRefEntries } from "./refs";

/** 插件 @ 引用种类与检索；种类列表走 /api/v1/agent/mention-kinds，按键读条目复用 refs.ts。 */

const AGENT = "/api/v1/agent";

export interface PluginMentionKindInfo {
    plugin: string;
    kind: PluginMentionKind;
    label: string;
    view?: string;
    /** 整词匹配正则（如短编号），声明后在正文中自动识别为引用标签。 */
    pattern?: string;
}

/** meta 仅按键读取时返回，透传给插件前端渲染标签。 */
export interface PluginMentionEntry extends RefEntry {
    key: string;
}

const KINDS_STALE_MS = 60_000;
const NO_KINDS: PluginMentionKindInfo[] = [];
export const MENTION_KINDS = `${AGENT}/mention-kinds`;
const kindsQuery = { ...fetchQuery(MENTION_KINDS), staleTime: KINDS_STALE_MS };

/** 引用条目自己的页面地址；种类没有声明视图时没有页面。 */
export function mentionHref(
    kinds: readonly PluginMentionKindInfo[],
    workspaceID: number,
    kind: string,
    key: string,
): string | null {
    const known = kinds.find((k) => k.kind === kind);
    return known?.view && workspaceID > 0 ? pluginHref(workspaceID, known.plugin, known.view, key) : null;
}

export function usePluginMentionKinds(): PluginMentionKindInfo[] {
    const value = (useQuery(kindsQuery).data?.data as PluginMentionKindInfo[] | null | undefined) ?? NO_KINDS;
    // 确保声明引用种类的插件已加载前端 bundle 以渲染标签
    useEnsurePlugins(value.map((k) => k.plugin));
    return value;
}

function pluginRefs(text: string): { kind: PluginMentionKind; key: string; token: string }[] {
    const out = new Map<string, { kind: PluginMentionKind; key: string; token: string }>();
    for (const m of text.matchAll(MENTION)) {
        const kind = m[2];
        if (!kind || !isPluginKind(kind)) continue;
        const token = mentionToken({ kind, key: m[3] });
        out.set(token, { kind, key: m[3], token });
    }
    return [...out.values()];
}

export interface PluginChip {
    kind: PluginMentionKind;
    key: string;
    entry: RefEntry | null;
}

export function usePluginMentionChips(workspaceID: number, text: string): ReadonlyMap<string, PluginChip> {
    const refs = React.useMemo(() => pluginRefs(text), [text]);
    const entries = useRefEntries(workspaceID, refs);
    return React.useMemo(
        () => new Map(refs.map((r, i) => [r.token, { kind: r.kind, key: r.key, entry: entries[i] ?? null }])),
        [refs, entries],
    );
}

/** 检索插件引用条目并将结果写入引用缓存。 */
export async function searchPluginMentions(
    workspaceID: number,
    kind: PluginMentionKind,
    query: string,
    limit: number,
    signal?: AbortSignal,
): Promise<PluginMentionEntry[]> {
    const params = new URLSearchParams({ kind, limit: String(limit), ...(query ? { q: query } : {}) });
    const res = await apiJSON<PluginMentionEntry[]>(`${AGENT}/workspaces/${workspaceID}/mentions?${params}`, {
        signal,
    });
    if (!ok(res)) throw new Error(res.message || `HTTP ${res.code}`);
    const items = res.data ?? [];
    rememberRefs(workspaceID, kind, items);
    return items;
}
