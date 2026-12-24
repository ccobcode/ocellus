import * as React from "react";
import { sessionHref } from "@/lib/console";
import { paneHref } from "@/lib/plugin-address";
import { useRouter } from "@/navigation";

/** 工作空间内导航上下文（插件经 SPI useWorkspaceNav 取用）。 */
export interface WorkspaceNav {
    openPane: (pane: string) => void;
    openSession: (sessionID: number) => void;
}

const WorkspaceNavContext = React.createContext<WorkspaceNav | null>(null);

export function WorkspaceNavProvider({ workspaceID, children }: { workspaceID: number; children: React.ReactNode }) {
    const router = useRouter();
    const nav = React.useMemo<WorkspaceNav>(
        () => ({
            openPane: (pane) => router.push(paneHref(workspaceID, pane)),
            openSession: (id) => router.push(sessionHref(id, workspaceID)),
        }),
        [workspaceID, router],
    );
    return <WorkspaceNavContext.Provider value={nav}>{children}</WorkspaceNavContext.Provider>;
}

export function useWorkspaceNav(): WorkspaceNav | null {
    return React.useContext(WorkspaceNavContext);
}
