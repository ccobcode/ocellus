import { type FetchState, useFetch } from "@/lib/use-fetch";

/** 运行时概况 (GET /agent/overview); running 含子会话与后台 shell, experts 为全局 Role 数. */
export interface Overview {
    workspace: {
        total: number;
        running: number;
        running_ids: number[];
        experts: number;
    };
    session: { failed: number };
}

export const useOverview = (): FetchState<Overview> => useFetch<Overview>("/api/v1/agent/overview");
