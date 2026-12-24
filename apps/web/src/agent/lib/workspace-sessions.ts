import * as React from "react";
import { useLiveSessions } from "./client";
import { compareSessionActivity, listedTeamTopLevel, listedUserTopLevel } from "./meta";

/** 工作空间内未归档的顶层会话：用户会话按最近输入排序，团队会话单列；workspaceID 为 0 时不请求。 */
export function useWorkspaceSessions(workspaceID: number) {
    const user = useLiveSessions(
        workspaceID,
        workspaceID > 0
            ? {
                  workspace_id: workspaceID,
                  top_level: true,
                  origin: "user",
                  all: true,
                  archived: false,
                  order: "user_input",
              }
            : null,
        listedUserTopLevel,
    );
    const team = useLiveSessions(
        workspaceID,
        workspaceID > 0
            ? {
                  workspace_id: workspaceID,
                  top_level: true,
                  origin: "team",
                  all: true,
                  archived: false,
              }
            : null,
        listedTeamTopLevel,
    );
    const items = user.data?.items;
    const sessions = React.useMemo(
        () => items?.filter(listedUserTopLevel).toSorted(compareSessionActivity) ?? null,
        [items],
    );
    return {
        sessions,
        teamSessions: team.data?.items ?? [],
        error: user.error,
        reload: () => {
            user.reload();
            team.reload();
        },
    };
}
