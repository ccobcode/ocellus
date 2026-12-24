import * as React from "react";
import {
    AllSessionsScreen,
    type SessionsPlace,
    WorkspaceSessionsScreen,
} from "@/agent/harness/workspace/sessions-screen";
import { WorkspaceSite, WorkspaceTerminals } from "@/editor";
import { sessionsFrameOf } from "@/lib/console";
import { usePathname, useSearchParams } from "@/navigation";
import "@/ocellus/app/workspace-browser-sessions";

/** 会话页宿主：去过的会话页（全局一个，每个组织一个）离开后仍挂载，回来时草稿，终端与侧栏都在原处。 */
export function SessionsHost() {
    const pathname = usePathname();
    const query = useSearchParams().toString();
    const frame = sessionsFrameOf(pathname);
    const current = frame ? frame.workspaceID : null;
    const [visited, setVisited] = React.useState<ReadonlyMap<number, SessionsPlace>>(new Map());
    const here = current === null ? undefined : visited.get(current);
    // 隐藏的会话页停在离开那一刻的地址，不跟随别处的导航
    if (current !== null && (here?.pathname !== pathname || here.query !== query))
        setVisited(new Map([...visited, [current, { pathname, query }]]));
    return (
        <WorkspaceTerminals>
            {[...visited].map(([workspaceID, place]) => (
                <React.Activity key={workspaceID} mode={workspaceID === current ? "visible" : "hidden"}>
                    <WorkspaceSite.Provider value={workspaceID ? `workspace:${workspaceID}` : "sessions"}>
                        {workspaceID ? (
                            <WorkspaceSessionsScreen workspaceID={workspaceID} place={place} />
                        ) : (
                            <AllSessionsScreen place={place} />
                        )}
                    </WorkspaceSite.Provider>
                </React.Activity>
            ))}
        </WorkspaceTerminals>
    );
}
