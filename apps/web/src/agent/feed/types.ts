import type { ToolCall } from "@/agent/lib/messages";
import type { FileChange, ReplacedModel } from "@/agent/lib/types";
import type { TKey } from "@/i18n";
import type { ContextBlock } from "./blocks";

/** 时间线七类条目 (@docs/internals/console.md#时间线). */
export type Category = "user" | "developer" | "reply" | "step" | "tool" | "status" | "reminder";

/** 成组方式: step 归工具链, group 合并连续状态/提示 (夹在 step 间并入链), breaks 独立成行. */
export type Placement = "step" | "group" | "breaks";

export type ToolStatus = "run" | "done" | "fail" | "stop";

export interface ToolUse {
    use: ToolCall;
    result?: { text: string; isError: boolean; media: string[]; change?: FileChange };
    status: ToolStatus;
    ms?: number;
}

interface Base {
    key: string;
    seq: number;
}

export interface InputItem extends Base {
    category: "user" | "developer";
    input: string;
    text: string;
    files: { path: string; media: boolean }[];
    schedule?: string;
    peer?: { from: number };
    sender?: string;
}

export interface ReplyItem extends Base {
    category: "reply";
    text: string;
    live: boolean;
}

export interface ThinkingStep extends Base {
    category: "step";
    kind: "thinking";
    text: string;
    live: boolean;
    ms?: number;
}

export interface ToolStep extends Base, ToolUse {
    category: "step";
    kind: "tool";
}

export type StepItem = ThinkingStep | ToolStep;

export interface ToolItem extends Base, ToolUse {
    category: "tool";
}

export type StatusInfo =
    | { kind: "compaction"; summary: string }
    /** 回复模型变了: replaced 为接替 (故障或模型已不存在), 否则为改选. */
    | { kind: "model"; model: string; provider?: number; replaced?: ReplacedModel }
    | { kind: "error"; text: string }
    | { kind: "blocked"; textKey: TKey; textArgs?: Record<string, string> }
    | { kind: "retry"; text: string };

export interface StatusItem extends Base {
    category: "status";
    status: StatusInfo;
}

export interface ReminderItem extends Base {
    category: "reminder";
    blocks: ContextBlock[];
}

export type FeedItem = InputItem | ReplyItem | StepItem | ToolItem | StatusItem | ReminderItem;

export type ChainItem = StepItem | StatusItem | ReminderItem;

export interface Chain {
    category: "chain";
    key: string;
    seq: number;
    items: ChainItem[];
}

export interface Group {
    category: "group";
    key: string;
    seq: number;
    items: (StatusItem | ReminderItem)[];
}

export type Row = InputItem | ReplyItem | ToolItem | Chain | Group;
