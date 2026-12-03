import * as React from "react";

/** 工作空间内导航上下文 (插件经 SPI useWorkspaceNav 取用). */
export interface WorkspaceNav {
    openPane: (pane: string) => void;
    openSession: (sessionID: number) => void;
    closeTab: (plugin: string, view: string) => void;
}

export const WorkspaceNavContext = React.createContext<WorkspaceNav | null>(null);

export function useWorkspaceNav(): WorkspaceNav | null {
    return React.useContext(WorkspaceNavContext);
}
