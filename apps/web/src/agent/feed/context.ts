import * as React from "react";
import type { AgentSession } from "@/agent/lib/types";
import type { PluginToolTable } from "./registries/tools";

export interface FeedEnv {
    sessionID: number;
    role: string;
    isChild: boolean;
    /** 子会话首条父会话输入 seq, 渲染为父任务标签. */
    firstParent?: number;
    sessions: Map<number, AgentSession>;
    childByCall: Map<string, AgentSession>;
    failedBySeq: Map<number, number>;
    commitBySeq: Map<number, string>;
    lastInputSeq?: number;
    running: boolean;
    screen?: string;
    pluginTools?: PluginToolTable;
    onOpenFailed: (id: number) => void;
    onOpenSession: (id: number) => void;
}

export const FeedEnvContext = React.createContext<FeedEnv>({
    sessionID: 0,
    role: "",
    isChild: false,
    sessions: new Map(),
    childByCall: new Map(),
    failedBySeq: new Map(),
    commitBySeq: new Map(),
    running: false,
    onOpenFailed: () => {},
    onOpenSession: () => {},
});

export const useFeedEnv = () => React.useContext(FeedEnvContext);
