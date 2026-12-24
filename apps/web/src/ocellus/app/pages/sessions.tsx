import * as React from "react";
import {
    AllSessionsScreen,
    type SessionsPlace,
    WorkspaceSessionsScreen,
} from "@/agent/harness/workspace/sessions-screen";
import { WorkspaceSite, WorkspaceTerminals } from "@/editor";
import { sessionsFrameOf } from "@/lib/console";
import { usePathname, useRouter, useSearchParams } from "@/navigation";
import "@/ocellus/app/workspace-browser-sessions";

/** 会话页宿主：去过的会话页（全局一个，每个组织一个）离开后仍挂载，回来时草稿、终端与副栏都在原处。 */
export function SessionsHost() {
    const router = useRouter();
    const pathname = usePathname();
    const query = useSearchParams().toString();
    const frame = sessionsFrameOf(pathname);
    const current = frame ? frame.workspaceID : null;
    const [visited, setVisited] = React.useState<ReadonlyMap<number, SessionsPlace>>(new Map());
    const here = current === null ? undefined : visited.get(current);
    const shown = React.useRef<number | null>(null);
    // 从别的页面回来而地址没有指明会话时，回到离开时的那一个与它的副栏；已在会话页上再点则照地址走
    const resume =
        here && !frame?.sessionID && !query && shown.current !== current && (here.pathname !== pathname || here.query)
            ? `${here.pathname}${here.query && `?${here.query}`}`
            : null;
    React.useEffect(() => {
        if (resume) router.replace(resume);
        else shown.current = current;
    });
    // 隐藏的会话页停在离开那一刻的地址，不跟随别处的导航
    if (current !== null && !resume && (here?.pathname !== pathname || here.query !== query))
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
