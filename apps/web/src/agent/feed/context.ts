import * as React from "react";
import type { AgentFailedRequest, AgentSession } from "@/agent/lib/types";
import type { PluginToolTable } from "./registries/tools";

export interface FeedEnv {
    sessionID: number;
    role: string;
    isChild: boolean;
    /** 子会话首条父会话输入 seq, 渲染为父任务标签. */
    firstParent?: number;
    sessions: Map<number, AgentSession>;
    childByCall: Map<string, AgentSession>;
    /** 按消息 seq 的失败请求: 该轮的错误, 以及被接替的失败请求 (记在接替后的那条消息上). */
    failedBySeq: Map<number, AgentFailedRequest[]>;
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
