import * as React from "react";
import { useOpenInWorkspace, type WorkspaceTab } from "@/window";

let newTabs = 0;
/** 生成新标签页描述 (以时间戳防重开窗口后与持久化标签 ID 冲突). */
export const newTab = (): WorkspaceTab => ({ kind: "new", id: Date.now() + newTabs++ });

export function useOpenFile(): ((path: string) => void) | undefined {
    const open = useOpenInWorkspace();
    return React.useMemo(() => (open ? (path: string) => open({ kind: "file", path }) : undefined), [open]);
}
