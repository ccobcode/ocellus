import * as React from "react";
import { createPortal } from "react-dom";
import { TerminalPanel } from "./terminal-panel";

interface TerminalSite {
    key: string;
    workspaceID: number;
    target: HTMLDivElement;
    open: boolean;
    onClose: () => void;
}
export const WorkspaceSite = React.createContext("");
const Terminals = React.createContext<((site: TerminalSite) => void) | null>(null);

/** 终端实例挂载于顶层并经 portal 投射进工作空间, 避免 Activity 隐藏时断开 shell. */
export function WorkspaceTerminals({ children }: { children: React.ReactNode }) {
    const [sites, setSites] = React.useState<TerminalSite[]>([]);
    const register = React.useCallback((site: TerminalSite) => {
        setSites((before) => {
            const current = before.find((item) => item.key === site.key);
            if (current?.target === site.target && current.open === site.open) return before;
            return [...before.filter((item) => item.key !== site.key), site];
        });
    }, []);
    return (
        <Terminals.Provider value={register}>
            {children}
            {sites.map((site) =>
                createPortal(
                    <TerminalPanel workspaceID={site.workspaceID} open={site.open} onClose={site.onClose} />,
                    site.target,
                    site.key,
                ),
            )}
        </Terminals.Provider>
    );
}

export function WorkspaceTerminal({
    workspaceID,
    open,
    onClose,
}: {
    workspaceID: number;
    open: boolean;
    onClose: () => void;
}) {
    const register = React.useContext(Terminals);
    const key = React.useContext(WorkspaceSite);
    const target = React.useRef<HTMLDivElement>(null);
    const close = React.useRef(onClose);
    close.current = onClose;
    const onCloseStable = React.useCallback(() => close.current(), []);
    React.useLayoutEffect(() => {
        if (target.current) register?.({ key, workspaceID, target: target.current, open, onClose: onCloseStable });
    }, [register, key, workspaceID, open, onCloseStable]);
    return <div ref={target} className="contents" />;
}
