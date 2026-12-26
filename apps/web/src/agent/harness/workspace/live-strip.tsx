import { ChevronsUp, MoveDownRight, X } from "lucide-react";
import * as React from "react";
import { Tip } from "@ocellus/design";
import { ThinkingFeather } from "@ocellus/design";
import { useT } from "@/i18n";
import { cancelInput, cutInInput, type SessionFeedState, useFeedLive } from "@/agent/lib/client";
import { useFeedEnv } from "@/agent/feed/context";
import { queuedInput } from "@/agent/feed/registries/inputs";
import { useSessionNameOf } from "@/agent/lib/names";
import { toolSpec, toolSummary } from "@/agent/feed/registries/tools";
import { LiveOutputs } from "@/agent/feed/row";
import type { FeedItem, ToolUse } from "@/agent/feed/types";
import { pendingToolCall, roundOutputTokens } from "@/agent/lib/messages";
import { formatTokens, phaseText, runPhase } from "@/agent/lib/meta";
import type { AgentInput, AgentSession } from "@/agent/lib/types";
import { formatSpan } from "@ocellus/design";
import { useNow } from "@ocellus/design";
import { cn, stripAnsi } from "@ocellus/design";

/** 运行中实时状态行：展示当前阶段，本轮用时，已输出 token 估算与前台工具耗时。 */
export function LiveStrip({
    feed,
    session,
    onToBackground,
}: {
    feed: SessionFeedState;
    session: AgentSession;
    /** 前台 Bash 运行中时传入，用于转入后台。 */
    onToBackground?: () => void;
}) {
    const t = useT();
    const { messages, rounds } = feed;
    const { live, progress, retry } = useFeedLive(feed);
    const now = useNow(1000);
    const call = pendingToolCall(messages);
    const phase = runPhase(session);
    const round = session.phase === "running" || session.phase === "suspended" ? session.round : 0;
    const since = round ? rounds.get(round)?.started_at : undefined;
    // 工具耗时从包含该调用的最后一条落库消息起算
    const stepSince = messages[messages.length - 1]?.created_at;
    const summary = call ? toolSummary(t, call) : "";
    const label =
        phase === "queued" || phase === "waiting"
            ? phaseText(t, phase, "run")
            : call
              ? t("run.tool", { tool: call.name })
              : progress.tool
                ? t("run.preparing", { tool: progress.tool })
                : live.text
                  ? t("run.responding")
                  : live.thinking
                    ? t("run.thinking")
                    : retry
                      ? t("run.retrying", { attempt: retry.attempt, max: retry.max })
                      : t("run.waitingModel");
    const tokens = Math.round(roundOutputTokens(messages, round) + progress.tokens);
    const stats = [
        since ? formatSpan(now - Date.parse(since)) : "",
        tokens > 0 ? t("run.tokens", { tokens: formatTokens(tokens) }) : "",
    ].filter(Boolean);

    // 羽毛尺寸与位置与 RoundFoot 对齐，本轮结束原地替换不跳动
    return (
        <div className="flex h-6 min-w-0 items-center gap-2 text-xs">
            <ThinkingFeather animated className="size-4 shrink-0 text-live" />
            {/* 仅阶段变化触发播报, 跳过每秒更新的计时 */}
            <span
                role="status"
                title={retry && !call ? retry.error : undefined}
                className="min-w-0 truncate text-sm text-shimmer shimmer-live"
            >
                {label}
            </span>
            {call && summary ? <span className="min-w-0 truncate text-sm text-muted-foreground">{summary}</span> : null}
            {stats.length ? (
                <span className="flex min-w-0 max-w-[40%] shrink-0 items-center gap-2 tabular-nums text-subtle-foreground">
                    {stats.map((stat) => (
                        <span key={stat} className="truncate">
                            {stat}
                        </span>
                    ))}
                </span>
            ) : null}
            <span className="flex-1" />
            {call && stepSince ? (
                <span
                    className="min-w-0 max-w-[20%] shrink-0 truncate text-2xs tabular-nums text-subtle-foreground"
                    title={t("live.toolTime")}
                >
                    {formatSpan(now - Date.parse(stepSince))}
                </span>
            ) : null}
            {onToBackground ? (
                <Tip label={t("live.background.hint")}>
                    <button
                        type="button"
                        aria-label={t("live.background")}
                        onClick={onToBackground}
                        className="flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-2xs text-muted-foreground outline-none transition-colors hover:bg-fill hover:text-foreground focus-ring"
                    >
                        <MoveDownRight className="size-3" />
                        {t("live.background")}
                    </button>
                </Tip>
            ) : null}
        </div>
    );
}

const TAIL_LINES = 6;

/** 返回本轮末尾的工具调用，其后已出现正文或输入则返回 null。 */
function lastCall(items: FeedItem[]): ToolUse | null {
    for (let i = items.length - 1; i >= 0; i--) {
        const e = items[i];
        if (e.category === "tool" || (e.category === "step" && e.kind === "tool")) return e;
        if (e.category !== "step" && e.category !== "status" && e.category !== "reminder") return null;
    }
    return null;
}

/** 展示本轮最后一次工具调用的尾部实时或结果输出，保留末尾 TAIL_LINES 行。 */
export function LiveTail({ items }: { items: FeedItem[] }) {
    const { pluginTools } = useFeedEnv();
    const outputs = React.useContext(LiveOutputs);
    const call = lastCall(items);
    if (!call) return null;
    const live = outputs[call.use.id] ?? "";
    const output = toolSpec(call.use.name, pluginTools).output;
    const raw = call.status === "run" ? live : output ? output(call) : live ? (call.result?.text ?? live) : "";
    const text = stripAnsi(raw).trimEnd();
    if (!text) return null;
    return (
        <div className="ml-2 flex max-h-24 flex-col justify-end overflow-hidden border-l border-border pl-4">
            <pre className="font-mono text-2xs leading-4 break-all whitespace-pre-wrap text-muted-foreground select-text">
                {text.split("\n").slice(-TAIL_LINES).join("\n")}
            </pre>
        </div>
    );
}

const ROW_KEY =
    "flex size-4 items-center justify-center rounded-full text-subtle-foreground hover:text-foreground focus-ring";

/** 输入框上方的待发输入队列：插队项排在下一轮排队项之前，支持改插队与取消。 */
export function QueueList({ queued, sessionId }: { queued: AgentInput[]; sessionId: number }) {
    const t = useT();
    const sessionNameOf = useSessionNameOf(queued.flatMap((q) => q.from_session_id ?? []));
    if (queued.length === 0) return null;
    const rows = queued.toSorted((a, b) => Number(Boolean(a.next_round)) - Number(Boolean(b.next_round)));
    return (
        <ul aria-label={t("queue.label")} className="max-h-25 overflow-y-auto border-b border-border-subtle py-1">
            {rows.map((q) => {
                const { source, text } = queuedInput(t, q, sessionNameOf);
                const said = q.kind === "user" || q.kind === "external";
                const status = said ? (q.next_round ? t("run.phase.queued") : t("run.cutIn")) : null;
                const hint = said ? (q.next_round ? t("queue.afterRound") : t("queue.afterStep")) : null;
                return (
                    <li
                        key={q.id}
                        title={[[status, source].filter(Boolean).join(" · "), hint, text].filter(Boolean).join("\n")}
                        className="group flex h-7 min-w-0 items-center gap-2 px-4 text-xs animate-in fade-in-0 duration-150"
                    >
                        {status ? (
                            <span
                                className={cn(
                                    "shrink-0 font-mono text-2xs",
                                    q.next_round ? "text-subtle-foreground" : "font-medium text-foreground",
                                )}
                            >
                                {status}
                            </span>
                        ) : null}
                        {source ? <span className="shrink-0 font-medium text-foreground">{source}</span> : null}
                        {text ? <span className="min-w-0 truncate text-muted-foreground">{text}</span> : null}
                        <span className="ml-auto flex shrink-0 items-center gap-1 opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100">
                            {said && q.next_round ? (
                                <button
                                    type="button"
                                    aria-label={t("queue.cutIn")}
                                    title={t("queue.cutIn.hint")}
                                    onClick={() => void cutInInput(sessionId, q.id)}
                                    className={ROW_KEY}
                                >
                                    <ChevronsUp className="size-3" />
                                </button>
                            ) : null}
                            <button
                                type="button"
                                aria-label={t("queue.cancel")}
                                title={t("queue.cancel")}
                                onClick={() => void cancelInput(sessionId, q.id)}
                                className={ROW_KEY}
                            >
                                <X className="size-3" />
                            </button>
                        </span>
                    </li>
                );
            })}
        </ul>
    );
}
