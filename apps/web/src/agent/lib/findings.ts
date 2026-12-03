import * as React from "react";
import { type FetchState, useFetchMany } from "@/lib/use-fetch";
import { pluginPath } from "./client";

/** 插件发现条目; code 为短编号兼引用键. */
export interface Finding {
    id: number;
    code: string;
    title: string;
    category: string;
    importance: number | null;
    created_at: string;
    updated_at: string;
}

export interface WorkspaceFinding extends Finding {
    workspace_id: number;
}

/** 聚合多个工作空间最近发现 (每空间至多 10 条, 按时间倒序), 全部完成前 data 为 null. */
export function useFindings(
    plugin: string | undefined,
    workspaceIDs: number[],
): Pick<FetchState<WorkspaceFinding[]>, "data" | "error" | "reload"> {
    const paths = plugin ? workspaceIDs.map((id) => pluginPath(plugin, id, "findings?limit=10")) : [];
    const many = useFetchMany<{ items: Finding[] }>(paths);
    const ids = paths.length ? workspaceIDs.join(",") : "";
    const data = React.useMemo(() => {
        if (!ids || many.loading) return null;
        const owners = ids.split(",").map(Number);
        return many.data
            .flatMap((page, i) => (page?.items ?? []).map((f) => ({ ...f, workspace_id: owners[i] })))
            .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
    }, [ids, many.data, many.loading]);
    return { data, error: many.error, reload: many.reload };
}
