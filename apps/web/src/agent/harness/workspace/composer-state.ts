import * as React from "react";
import type { SessionChoice } from "@/agent/lib/client";
import type { AgentSession } from "@/agent/lib/types";
import type { ComposerFile } from "./attachments";

interface ComposerState {
    text: string;
    caret: number;
    files: ComposerFile[];
    choice: SessionChoice;
    developer: boolean;
    busy: boolean;
    error: string | null;
}

const EMPTY: ComposerState = { text: "", caret: 0, files: [], choice: {}, developer: false, busy: false, error: null };
const states = new Map<string, ComposerState>();
const listeners = new Map<string, Set<() => void>>();

export const composerKey = (workspaceID: number, sessionID: number, role: string) =>
    sessionID ? `session:${sessionID}` : `draft:${workspaceID}:${role}`;

export function updateComposer(key: string, update: (state: ComposerState) => ComposerState | null) {
    const before = states.get(key) ?? EMPTY;
    const next = update(before);
    if (next === before) return;
    if (
        next &&
        (next.text || next.files.length || next.developer || next.busy || next.error || Object.keys(next.choice).length)
    ) {
        states.set(key, next);
    } else {
        states.delete(key);
    }
    for (const listener of listeners.get(key) ?? []) listener();
}

/** 预填指定会话输入框正文与附件 (供分叉会话续改). */
export function prefillComposer(
    s: Pick<AgentSession, "workspace_id" | "id" | "role">,
    text: string,
    attachments: string[],
) {
    updateComposer(composerKey(s.workspace_id, s.id, s.role), (current) => ({
        ...current,
        text,
        caret: text.length,
        files: attachments.map((path) => ({ key: path, name: path.split("/").pop() || path, path })),
    }));
}

export function useComposerState(session: AgentSession) {
    const { workspace_id, id, role } = session;
    const key = composerKey(workspace_id, id, role);
    const subscribe = React.useCallback(
        (listener: () => void) => {
            let set = listeners.get(key);
            if (!set) {
                set = new Set();
                listeners.set(key, set);
            }
            set.add(listener);
            return () => {
                set.delete(listener);
                if (set.size === 0) listeners.delete(key);
            };
        },
        [key],
    );
    const snapshot = React.useCallback(() => states.get(key) ?? EMPTY, [key]);
    const state = React.useSyncExternalStore(subscribe, snapshot, () => EMPTY);
    const update = (patch: Partial<ComposerState> | ((state: ComposerState) => Partial<ComposerState>)) =>
        updateComposer(key, (current) => ({
            ...current,
            ...(typeof patch === "function" ? patch(current) : patch),
        }));
    return { key, state, update };
}
