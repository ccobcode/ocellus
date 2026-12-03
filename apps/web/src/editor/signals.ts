import * as React from "react";
import { emitter } from "@/lib/emitter";
import { showRightView } from "@/window";

const revealed = emitter();
let reveal: { workspaceID: number; path: string; seq: number } | null = null;

/** 展开右侧文件栏并定位到目标目录. */
export function revealInFiles(workspaceID: number, path: string) {
    reveal = { workspaceID, path, seq: (reveal?.seq ?? 0) + 1 };
    showRightView("files");
    revealed.emit();
}

export function useReveal(workspaceID: number): { path: string; seq: number } | null {
    const current = React.useSyncExternalStore(revealed.subscribe, () => reveal);
    return current && current.workspaceID === workspaceID ? current : null;
}
