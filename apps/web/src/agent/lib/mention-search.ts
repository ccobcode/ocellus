import * as React from "react";
import { searchWorkspaceFiles } from "@/editor";
import { errText } from "@/lib/use-fetch";
import { fileName, type MentionRef, type MentionScope, type PluginMentionKind } from "./mentions";
import { type PluginMentionKindInfo, searchPluginMentions } from "./plugin-mentions";

export interface MentionItem {
    ref: MentionRef;
    label: string;
    hint?: string;
}

export interface MentionGroup {
    scope: MentionScope;
    items: MentionItem[];
    error?: string;
}

/** 单类搜索与混合搜索的每类条数上限. */
const SCOPED_LIMIT = 8;
const MIXED_LIMIT = 3;
const DEBOUNCE_MS = 200;

async function searchFiles(
    workspaceID: number,
    query: string,
    limit: number,
    signal: AbortSignal,
): Promise<MentionItem[]> {
    const files = await searchWorkspaceFiles(workspaceID, query, limit, signal);
    return files.map((f) => {
        const dir = f.path.slice(0, Math.max(0, f.path.length - fileName(f.path).length - 1));
        return { ref: { kind: "file", path: f.path }, label: fileName(f.path), hint: dir || undefined };
    });
}

export interface PluginSearch {
    workspaceID: number;
    kinds: readonly PluginMentionKindInfo[];
}

/** 防抖检索文件与插件引用 (输入变化时中止在途请求); 混合模式下空查询不触发远端请求. */
export function useMentionSearch(
    open: boolean,
    scope: MentionScope | null,
    query: string,
    plugins: PluginSearch,
): { groups: MentionGroup[]; loading: boolean } {
    const q = query.trim();
    const { workspaceID } = plugins;
    const remote: MentionScope[] = [
        ...(workspaceID > 0 && (scope ? scope === "file" : q !== "") ? (["file"] as const) : []),
        ...plugins.kinds.map((k) => k.kind).filter((k) => (scope ? k === scope : q !== "")),
    ];
    const want = open ? remote.join(",") : "";
    const [found, setFound] = React.useState<{ want: string; q: string; groups: MentionGroup[] } | null>(null);

    React.useEffect(() => {
        if (!want) return;
        const limit = scope ? SCOPED_LIMIT : MIXED_LIMIT;
        const abort = new AbortController();
        const timer = window.setTimeout(() => {
            Promise.all(
                want.split(",").map(async (s): Promise<MentionGroup> => {
                    if (s === "file") {
                        try {
                            return { scope: "file", items: await searchFiles(workspaceID, q, limit, abort.signal) };
                        } catch (err) {
                            return { scope: "file", items: [], error: errText(err) };
                        }
                    }
                    const kind = s as PluginMentionKind;
                    try {
                        const items = await searchPluginMentions(workspaceID, kind, q, limit, abort.signal);
                        return {
                            scope: kind,
                            items: items.map((it) => ({
                                ref: { kind, key: it.key },
                                label: it.label,
                                hint: it.hint,
                            })),
                        };
                    } catch (err) {
                        return { scope: kind, items: [], error: errText(err) };
                    }
                }),
            ).then((groups) => {
                if (!abort.signal.aborted) setFound({ want, q, groups });
            });
        }, DEBOUNCE_MS);
        return () => {
            window.clearTimeout(timer);
            abort.abort();
        };
    }, [want, q, scope, workspaceID]);

    const current = found && found.want === want && found.q === q ? found.groups : null;
    return { groups: current ?? [], loading: want !== "" && current === null };
}
