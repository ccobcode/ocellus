import * as React from "react";
import { apiJSON, ok } from "@/lib/api";
import type { AgentSkill } from "./types";

/** 作为消息发送的内置指令 (时间线渲染为标签; /bug 仅弹框). */
const SENT_BUILTINS = ["compact", "loop"];

let names: ReadonlySet<string> = new Set(SENT_BUILTINS);
let requested = false;
const listeners = new Set<() => void>();

function load() {
    if (requested) return;
    requested = true;
    apiJSON<AgentSkill[]>("/api/v1/agent/skills")
        .then((res) => {
            if (!ok(res)) {
                requested = false;
                return;
            }
            names = new Set([...SENT_BUILTINS, ...(res.data ?? []).filter((s) => !s.error).map((s) => s.name)]);
            for (const l of listeners) l();
        })
        .catch(() => {
            requested = false;
        });
}

function subscribe(onChange: () => void) {
    listeners.add(onChange);
    load();
    return () => {
        listeners.delete(onChange);
    };
}

/** 共享的已知指令名集合 (内置指令与有效 Skill), 供时间线识别 /name 标签. */
export function useCommandNames(): ReadonlySet<string> {
    return React.useSyncExternalStore(
        subscribe,
        () => names,
        () => names,
    );
}
