import type { TKey } from "@/i18n";
import type { SessionMessage } from "./types";

/** 将容器内 /workspace 路径还原为工作空间相对路径. */
export function workspacePath(path: string): string {
    if (path === "/workspace") return "";
    return path.startsWith("/workspace/") ? path.slice("/workspace/".length) : path;
}

function pendingCalls(messages: SessionMessage[]): ToolCall[] {
    const finished = new Set<string>();
    for (const m of messages) {
        for (const p of m.parts) if (p.type === "tool_result" && p.tool_use_id) finished.add(p.tool_use_id);
    }
    const last = messages.findLast((m) => m.role === "assistant");
    return (last?.parts ?? [])
        .filter((p) => p.type === "tool_call" && p.tool_use_id && !finished.has(p.tool_use_id))
        .map((p) => ({ id: p.tool_use_id ?? "", name: p.name ?? "", input: p.input ?? {} }));
}

export function hasForegroundBash(messages: SessionMessage[]): boolean {
    return pendingCalls(messages).some((c) => c.name === "Bash" && c.input.run_in_background !== true);
}

export function pendingToolCall(messages: SessionMessage[]): ToolCall | undefined {
    return pendingCalls(messages).at(-1);
}

export interface ToolCall {
    id: string;
    name: string;
    input: Record<string, unknown>;
}

export const str = (v: unknown) => (typeof v === "string" ? v : "");

const isPrimitive = (v: unknown) => v === null || typeof v !== "object";

/** 生成工具入参单行摘要 (字符串优先, 原始值 key=value, 嵌套对象折叠为 {…}). */
export function inputSummary(input: Record<string, unknown>): string {
    const words: string[] = [];
    const pairs: string[] = [];
    for (const [k, v] of Object.entries(input)) {
        if (v === null || v === undefined || v === "" || (Array.isArray(v) && v.length === 0)) continue;
        if (typeof v === "string") words.push(workspacePath(v.replace(/\s+/g, " ").trim()));
        else if (typeof v === "number" || typeof v === "boolean") pairs.push(`${k}=${v}`);
        else if (Array.isArray(v) && v.every(isPrimitive)) pairs.push(`${k}=${v.join(", ")}`);
        else pairs.push(`${k}={…}`);
    }
    return [...words, ...pairs].join(" · ");
}

/** 仅含原始值及原始值数组时返回 true; 含嵌套对象时展开卡片需附完整入参. */
export const inputFitsSummary = (input: Record<string, unknown>) =>
    Object.values(input).every((v) => isPrimitive(v) || (Array.isArray(v) && v.every(isPrimitive)));

export function toolCounts(names: string[]): { name: string; count: number }[] {
    const counts = new Map<string, number>();
    for (const name of names) counts.set(name, (counts.get(name) ?? 0) + 1);
    return [...counts].map(([name, count]) => ({ name, count }));
}

/** 不落库的执行提示记录, 锚定在到达时最新消息 seq 之后. */
export interface BlockedNote {
    id: number;
    afterSeq: number;
    textKey: TKey;
    textArgs?: Record<string, string>;
}

export interface LiveText {
    text: string;
    thinking: string;
}

/** 当前流式回复进度 (落库后清空); 独立于 LiveText 以隔离工具入参增量. */
export interface StreamProgress {
    tool: string;
    tokens: number;
}

/** 流式阶段按字符粗估输出 token (ASCII ~0.25/字, 非 ASCII ~0.7/字). */
export function estimateTokens(text: string): number {
    let ascii = 0;
    let other = 0;
    for (const ch of text) {
        if (ch.charCodeAt(0) < 128) ascii++;
        else other++;
    }
    return ascii / 4 + other * 0.7;
}

export function roundOutputTokens(messages: SessionMessage[], round: number): number {
    if (round <= 0) return 0;
    let n = 0;
    for (const m of messages) {
        if (m.round === round && m.role === "assistant") n += m.meta?.usage?.output ?? 0;
    }
    return n;
}

/** 按 seq 插入或覆盖消息 (用于重放去重与重启后补齐工具结果). */
export function insertBySeq(list: SessionMessage[], m: SessionMessage): SessionMessage[] {
    const last = list[list.length - 1];
    if (!last || m.seq > last.seq) return [...list, m];
    if (list.some((x) => x.seq === m.seq)) return list.map((x) => (x.seq === m.seq ? m : x));
    return [...list, m].sort((a, b) => a.seq - b.seq);
}

export function mergeBySeq(a: SessionMessage[], b: SessionMessage[]): SessionMessage[] {
    const bySeq = new Map<number, SessionMessage>();
    for (const m of a) bySeq.set(m.seq, m);
    for (const m of b) bySeq.set(m.seq, m);
    return [...bySeq.values()].sort((x, y) => x.seq - y.seq);
}

export function isHumanInput(m: SessionMessage | undefined): boolean {
    return m?.role === "user" && m.meta?.input === "user";
}
