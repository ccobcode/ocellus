import * as React from "react";
import { onFact } from "@/lib/changes";
import type { Organization, Page } from "@/lib/types";
import { type FetchState, type Refetch, useFetch } from "@/lib/use-fetch";
import { OPTION_LIMIT, useOptionSearch } from "@/lib/use-options";
import { saveRow } from "@/lib/use-list";
import { useUser } from "@/window/lib/user";

export const WORKSPACES: Refetch = ["/api/v1/organizations"];

onFact("workspaces", () => WORKSPACES);

/** 组织全集 (侧栏, 名称表, 跨组织页面的组织名与组织台账): 取接口一页的上限 (200 个). */
export function useWorkspaces(enabled = true): FetchState<Organization[]> {
    const res = useFetch<Page<Organization>>(enabled ? "/api/v1/organizations?limit=200" : null);
    return { ...res, data: res.data ? res.data.items : null, total: res.data?.total ?? 0 };
}

/** 工作空间编号到名称: 组织列表加上不在列表里的平台规则编写工作空间. */
export function useWorkspaceNames(): ReadonlyMap<number, string> {
    const list = useWorkspaces().data;
    const user = useUser();
    return React.useMemo(() => {
        const names = new Map((list ?? []).map((w) => [w.id, w.name]));
        if (user?.platform_workspace_id && user.platform_workspace_name)
            names.set(user.platform_workspace_id, user.platform_workspace_name);
        return names;
    }, [list, user]);
}

export function useWorkspaceDetail(id: number): FetchState<Organization> {
    return useFetch<Organization>(id > 0 ? `/api/v1/organizations/${id}` : null);
}

const workspaceOption = (o: Organization) => ({ key: String(o.id), label: o.name });

export function useWorkspaceOptions(value: string) {
    const search = useOptionSearch<Organization>("/api/v1/organizations", workspaceOption);
    const picked = useWorkspaceDetail(Number(value) || 0);
    return { ...search, valueLabel: picked.data?.name };
}

export function useWorkspaceSearch(query: string): Organization[] {
    const sp = new URLSearchParams({ limit: String(OPTION_LIMIT) });
    if (query) sp.set("q", query);
    return useFetch<Page<Organization>>(`/api/v1/organizations?${sp}`, { keepPrevious: true }).data?.items ?? [];
}

export const createWorkspace = (p: { name: string; description: string }) =>
    saveRow<Organization>("/api/v1/organizations", "POST", p, { refetch: WORKSPACES });

export const updateWorkspace = (id: number, p: { name: string; description: string }) =>
    saveRow<Organization>(`/api/v1/organizations/${id}`, "PUT", p, { refetch: WORKSPACES });
