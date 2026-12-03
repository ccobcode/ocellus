import { type FetchState, useFetch } from "@/lib/use-fetch";
import type { AgentSkill } from "./types";

export function useWorkspaceSkills(workspaceID: number): FetchState<AgentSkill[]> {
    return useFetch<AgentSkill[]>(workspaceID > 0 ? `/api/v1/agent/skills?workspace_id=${workspaceID}` : null);
}
