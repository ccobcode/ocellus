import type { BlockedNote, LiveText } from "@/agent/lib/messages";
import type { MessagePart, SessionMessage } from "@/agent/lib/types";
import { blocksOf, type ContextBlock, stateField } from "./blocks.ts";
import type { FeedItem, InputItem, ToolStatus } from "./types";

/** 时间线唯一分类入口 (@docs/internals/console.md#时间线): 仅依据结构字段展开为七类条目. */

export interface ClassifyDeps {
    /** 归入 user 类的输入种类; 其余归入 developer 类. */
    user: (input: string) => boolean;
    /** 断链独立成卡的工具 (tool 类). */
    standalone: (tool: string) => boolean;
    /** 归入输入气泡元数据的来源 (skills/attachments/schedules/peers). */
    inputField: (source: string) => boolean;
}

/** 流式增量固定 seq, 排在末尾且跳过历史淡入. */
export const LIVE_SEQ = Number.MAX_SAFE_INTEGER;

function resultText(raw: string | undefined): string {
    const text = raw ?? "";
    const head = text.trimStart()[0];
    if (head === '"' || head === "{" || head === "[") {
        try {
            const parsed: unknown = JSON.parse(text);
            return typeof parsed === "string" ? parsed : JSON.stringify(parsed, null, 2);
        } catch {
            // 不是合法 JSON, 原样显示
        }
    }
    return text;
}

type Results = Map<string, { part: MessagePart; at: string; attached?: string }>;

function resultsOf(messages: SessionMessage[]): Results {
    const results: Results = new Map();
    for (const m of messages) {
        if (m.role !== "user") continue;
        for (const p of m.parts) {
            if (p.type === "tool_result" && p.tool_use_id) {
                const was = results.get(p.tool_use_id);
                results.set(p.tool_use_id, { part: p, at: m.created_at, attached: was?.attached });
            } else if (p.type === "text" && p.tool_use_id && p.text) {
                const was = results.get(p.tool_use_id);
                if (was) was.attached = p.text;
                else results.set(p.tool_use_id, { part: { type: "text" }, at: m.created_at, attached: p.text });
            }
        }
    }
    return results;
}

/** 按消息引用缓存展开结果; 含工具调用时按结果时间戳与 running 状态失效. */
const cache = new WeakMap<SessionMessage, { sig: string; deps: ClassifyDeps; items: FeedItem[] }>();

/** 将落库消息与非持久提示按 seq 展开为条目; running=true 时无结果的工具调用标为 run, 否则标为 stop. */
export function classify(
    messages: SessionMessage[],
    blocked: BlockedNote[],
    running: boolean,
    deps: ClassifyDeps,
): FeedItem[] {
    const results = resultsOf(messages);
    const out: FeedItem[] = [];
    const pushBlocked = (afterSeq: number) => {
        for (const b of blocked)
            if (b.afterSeq === afterSeq)
                out.push({
                    category: "status",
                    key: `b${b.id}`,
                    seq: afterSeq,
                    status: { kind: "blocked", textKey: b.textKey, textArgs: b.textArgs },
                });
    };
    pushBlocked(-1);
    let prev: { model: string; provider?: number } | undefined;
    messages.forEach((m, index) => {
        const meta = m.role === "assistant" ? m.meta : undefined;
        if (meta?.model) {
            const { model, provider, replaced } = meta;
            // 同一模型 id 可配在多个供应商下 (同别名接替常是这种), 两边都记了供应商时一并比较.
            const changed =
                prev && (prev.model !== model || (!!prev.provider && !!provider && prev.provider !== provider));
            if (replaced || (changed && m.kind !== "error"))
                out.push({
                    category: "status",
                    key: `${m.seq}:model`,
                    seq: m.seq,
                    status: { kind: "model", model, provider, replaced },
                });
            if (m.kind !== "error") prev = { model, provider };
        }
        out.push(...messageItems(m, messages[index - 1], results, running, deps));
        pushBlocked(m.seq);
    });
    return out;
}

function messageItems(
    m: SessionMessage,
    prev: SessionMessage | undefined,
    results: Results,
    running: boolean,
    deps: ClassifyDeps,
): FeedItem[] {
    const calls = m.role === "assistant" ? m.parts.filter((p) => p.type === "tool_call" && p.tool_use_id) : [];
    const sig = calls.length
        ? `${running}|${calls.map((p) => `${p.tool_use_id}:${results.get(p.tool_use_id ?? "")?.at ?? ""}`).join(",")}`
        : "";
    const hit = cache.get(m);
    if (hit && hit.sig === sig && hit.deps === deps) return hit.items;
    const items = expand(m, prev, results, running, deps);
    cache.set(m, { sig, deps, items });
    return items;
}

const joinText = (parts: MessagePart[]) =>
    parts
        .filter((p) => p.type === "text" && !p.origin && !p.tool_use_id && p.text?.trim())
        .map((p) => p.text)
        .join("\n\n");

function expand(
    m: SessionMessage,
    prev: SessionMessage | undefined,
    results: Results,
    running: boolean,
    deps: ClassifyDeps,
): FeedItem[] {
    const key = `${m.seq}:0`;
    if (m.kind === "error") {
        const text = joinText(m.parts);
        return text ? [{ category: "status", key, seq: m.seq, status: { kind: "error", text } }] : [];
    }
    if (m.kind === "retry")
        return [{ category: "status", key, seq: m.seq, status: { kind: "retry", text: joinText(m.parts) } }];
    if (m.role === "system" || m.role === "developer" || (m.role === "user" && m.meta?.input))
        return inputItems(m, deps);
    if (m.role === "user") return reminders(m);
    return replyItems(m, prev, results, running, deps);
}

/** 提取输入正文: Skill 调用还原为 "/name args", 其余取无来源文本段. */
export function inputText(m: SessionMessage): string {
    const skill = blocksOf(m.parts).find((b) => b.source === "skills");
    const name = stateField<string>(skill, "name");
    const args = stateField<string>(skill, "args") ?? "";
    if (name) return `/${name}${args ? ` ${args}` : ""}`;
    if (m.role !== "user") return joinText(m.parts);
    return m.parts.findLast((p) => p.type === "text" && !p.origin)?.text ?? "";
}

function inputItems(m: SessionMessage, deps: ClassifyDeps): FeedItem[] {
    const blocks = blocksOf(m.parts);
    const by = (source: string) => blocks.find((b) => b.source === source);
    const text = inputText(m);
    const media = new Set(m.parts.flatMap((p) => (p.type === "media" ? (p.media ?? []).map((x) => x.path) : [])));
    const files = (stateField<{ path: string; media: boolean }[]>(by("attachments"), "files") ?? []).map((f) => ({
        path: f.path,
        media: f.media || media.has(f.path),
    }));
    const input = m.role === "user" ? (m.meta?.input ?? "user") : m.role;
    const attached = blocks.filter((b) => !deps.inputField(b.source));
    const item: InputItem = {
        category: m.role === "user" && deps.user(input) ? "user" : "developer",
        key: `${m.seq}:0`,
        seq: m.seq,
        input,
        text,
        files,
        schedule: stateField<string>(by("schedules"), "schedule"),
        peer: by("peers") ? { from: stateField<number>(by("peers"), "from") ?? 0 } : undefined,
        sender: m.meta?.sender,
    };
    return attached.length
        ? [{ category: "reminder", key: `${m.seq}:ctx`, seq: m.seq, blocks: attached }, item]
        : [item];
}

function reminders(m: SessionMessage): FeedItem[] {
    const out: FeedItem[] = [];
    const blocks: ContextBlock[] = [];
    let run: MessagePart[] = [];
    const flush = () => {
        blocks.push(...blocksOf(run));
        run = [];
    };
    m.parts.forEach((p, i) => {
        if (p.type === "text" && p.origin) {
            run.push(p);
            return;
        }
        flush();
        if (p.type === "compaction")
            out.push({
                category: "status",
                key: `${m.seq}:${i}`,
                seq: m.seq,
                status: { kind: "compaction", summary: p.summary ?? "" },
            });
        else if (p.type === "text" && !p.tool_use_id && p.text?.trim()) blocks.push({ source: "", parts: [p] });
    });
    flush();
    if (blocks.length) out.push({ category: "reminder", key: `${m.seq}:ctx`, seq: m.seq, blocks });
    return out;
}

function replyItems(
    m: SessionMessage,
    prev: SessionMessage | undefined,
    results: Results,
    running: boolean,
    deps: ClassifyDeps,
): FeedItem[] {
    const out: FeedItem[] = [];
    const ms = prev ? Date.parse(m.created_at) - Date.parse(prev.created_at) : undefined;
    let thoughts = 0;
    let texts = 0;
    for (const p of m.parts) {
        if (p.type === "text" && p.text?.trim()) {
            out.push({ category: "reply", key: `${m.seq}:x${texts++}`, seq: m.seq, text: p.text, live: false });
        } else if (p.type === "thinking" && p.text) {
            out.push({
                category: "step",
                kind: "thinking",
                key: `${m.seq}:t${thoughts++}`,
                seq: m.seq,
                text: p.text,
                live: false,
                ms,
            });
        } else if (p.type === "tool_call" && p.tool_use_id) {
            const r = results.get(p.tool_use_id);
            const result =
                r && r.part.type === "tool_result"
                    ? {
                          text: r.attached ?? resultText(r.part.output),
                          isError: Boolean(r.part.is_error),
                          media: (r.part.media ?? []).map((x) => x.path),
                          change: r.part.display,
                      }
                    : undefined;
            const status: ToolStatus = result ? (result.isError ? "fail" : "done") : running ? "run" : "stop";
            const name = p.name ?? "";
            const use = { use: { id: p.tool_use_id, name, input: p.input ?? {} }, result, status };
            const at = r ? Date.parse(r.at) - Date.parse(m.created_at) : undefined;
            out.push(
                deps.standalone(name)
                    ? { category: "tool", key: p.tool_use_id, seq: m.seq, ...use, ms: at }
                    : { category: "step", kind: "tool", key: p.tool_use_id, seq: m.seq, ...use, ms: at },
            );
        }
    }
    return out;
}

/** 构造末尾流式思考与正文条目, key 预对齐下一条落库消息 seq 以复用组件实例. */
export function liveItems(messages: SessionMessage[], live: LiveText): FeedItem[] {
    const out: FeedItem[] = [];
    const next = (messages[messages.length - 1]?.seq ?? -1) + 1;
    // 忽略纯空白增量, 避免提前结束思考态或渲染空气泡
    const hasText = Boolean(live.text.trim());
    if (live.thinking)
        out.push({
            category: "step",
            kind: "thinking",
            key: `${next}:t0`,
            seq: LIVE_SEQ,
            text: live.thinking,
            live: !hasText,
        });
    if (hasText) out.push({ category: "reply", key: `${next}:x0`, seq: LIVE_SEQ, text: live.text, live: true });
    return out;
}
