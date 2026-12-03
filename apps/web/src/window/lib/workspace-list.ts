import { onFact } from "@/lib/changes";
import type { Organization } from "@/lib/types";
import { type FetchState, type Refetch, useFetch } from "@/lib/use-fetch";
import { OPTION_LIMIT, useOptionSearch } from "@/lib/use-options";
import { saveRow } from "@/lib/use-list";

export const WORKSPACES: Refetch = ["/api/v1/organizations"];

onFact("workspaces", () => WORKSPACES);

export function useWorkspaces(enabled = true): FetchState<Organization[]> {
    return useFetch<Organization[]>(enabled ? "/api/v1/organizations" : null);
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
    return useFetch<Organization[]>(`/api/v1/organizations?${sp}`, { keepPrevious: true }).data ?? [];
}

export const createWorkspace = (p: { name: string; description: string }) =>
    saveRow<Organization>("/api/v1/organizations", "POST", p, { refetch: WORKSPACES });

export const updateWorkspace = (id: number, p: { name: string; description: string }) =>
    saveRow<Organization>(`/api/v1/organizations/${id}`, "PUT", p, { refetch: WORKSPACES });
