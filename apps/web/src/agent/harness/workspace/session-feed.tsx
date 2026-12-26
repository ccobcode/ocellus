import { ArrowDown } from "lucide-react";
import * as React from "react";
import { FailedRequestDialog } from "@/agent/harness/failed-request-dialog";
import { rolePlugin } from "@/agent/harness/role-mark";
import { FeedOpenSession, FeedWorkspace } from "./attachments";
import { NoticeRow } from "./failure-banner";
import { FeedFind } from "./feed-find";
import { LiveTail } from "./live-strip";
import { TurnNavigation } from "./turn-navigation";
import { useFeedScroll } from "./use-feed-scroll";
import {
    type SessionFeedState,
    useCheckpoints,
    useFeedLive,
    useSessionFailedRequests,
    useTurns,
} from "@/agent/lib/client";
import { isHumanInput } from "@/agent/lib/messages";
import { endReasonText, isTeamSession, phaseText, runCount, runPhase } from "@/agent/lib/meta";
import { covers, type Gap, splitAtGaps } from "@/agent/lib/spans";
import type { AgentFailedRequest, AgentRound, AgentSession } from "@/agent/lib/types";
import { useEnsurePlugins, usePluginTools } from "@/agent/plugin-port";
import { StatusBadge, ThinkingFeather } from "@ocellus/design";
import { useShortcut } from "@/keyboard";
import { useLocale, useT } from "@/i18n";
import { formatClock, formatSpan } from "@ocellus/design";
import { cn } from "@ocellus/design";
import { CategoryView, placement } from "@/agent/feed/categories";
import { GroupView } from "@/agent/feed/categories/group";
import { ChainView } from "@/agent/feed/categories/step";
import { type ChainDeps, type Round, roundsOf, withLive } from "@/agent/feed/chain";
import { type ClassifyDeps, classify, liveItems } from "@/agent/feed/classify";
import { type FeedEnv, FeedEnvContext } from "@/agent/feed/context";
import { inputSpec, isHuman } from "@/agent/feed/registries/inputs";
import { sourceSpec } from "@/agent/feed/registries/sources";
import { isStandalone, type PluginToolTable, toolSpec } from "@/agent/feed/registries/tools";
import { HoldContext, LiveOutputs } from "@/agent/feed/row";
import type { Row } from "@/agent/feed/types";

const QUIET_MS = 30 * 60_000;

/** 跨天或距上一轮超过 QUIET_MS 时在轮次前展示时间分隔。 */
function needsTime(start: string, prevEnd?: string): boolean {
    if (!prevEnd) return true;
    const a = new Date(prevEnd);
    const b = new Date(start);
    return a.toDateString() !== b.toDateString() || b.getTime() - a.getTime() >= QUIET_MS;
}

/** 跳转目标哨兵：表示加载首条消息并滚至顶部（合法 seq 从 0 起）。 */
const START = -1;

/** 会话消息时间线：按轮组织分类条目，工具链与分段加载空缺，并管理滚动跟随与跳转。 */
export function SessionFeed({
    feed,
    session,
    running,
    sessions,
    onOpenSession,
    liveRow,
    footer,
    dock,
    sentVersion,
    screen,
}: {
    feed: SessionFeedState;
    sentVersion: number;
    session: AgentSession;
    running: boolean;
    /** 工作空间顶层与会话树映射，供派生态与跨会话消息解析发送方。 */
    sessions: Map<number, AgentSession>;
    onOpenSession: (id: number) => void;
    liveRow?: React.ReactNode;
    /** 随时间线滚动的底部区域（如待回复提问）。 */
    footer?: React.ReactNode;
    /** 固定在底部的浮层（如输入框），不参与时间线排版。 */
    dock?: React.ReactNode;
    screen?: string;
}) {
    const t = useT();
    const {
        messages,
        spans,
        gaps,
        rounds: records,
        blocked,
        loading,
        error,
        hasMore,
        loadingOlder,
        loadOlder,
        reveal,
        showGap,
    } = feed;
    const { live, outputs } = useFeedLive(feed);
    // 用 parent_tool_use_id 关联子会话与派生工具调用
    const childByCall = React.useMemo(() => {
        const m = new Map<string, AgentSession>();
        for (const c of sessions.values()) {
            if (c.parent_session_id === session.id && c.parent_tool_use_id) m.set(c.parent_tool_use_id, c);
        }
        return m;
    }, [sessions, session.id]);
    const plugin = rolePlugin(session.role);
    useEnsurePlugins(plugin ? [plugin] : undefined);
    const pluginToolsOf = usePluginTools(plugin);
    const pluginTools = React.useMemo<PluginToolTable | undefined>(
        () => (pluginToolsOf ? { plugin, tools: pluginToolsOf } : undefined),
        [plugin, pluginToolsOf],
    );
    const deps = React.useMemo<ClassifyDeps>(
        () => ({
            user: (input) => inputSpec(input).category === "user",
            standalone: (name) => isStandalone(toolSpec(name, pluginTools)),
            inputField: (source) => Boolean(sourceSpec(source).inputField),
        }),
        [pluginTools],
    );
    const chainDeps = React.useMemo<ChainDeps>(
        () => ({ placement, spawns: (name) => Boolean(toolSpec(name, pluginTools).spawns) }),
        [pluginTools],
    );
    // 落库条目按空缺分段成轮，流式增量仅合并进末段最后一轮
    const baseItems = React.useMemo(
        () => classify(messages, blocked, running, deps),
        [messages, blocked, running, deps],
    );
    const baseParts = React.useMemo(
        () => splitAtGaps(baseItems, gaps).map((items) => roundsOf(items, messages, chainDeps)),
        [baseItems, gaps, messages, chainDeps],
    );
    const live_ = React.useMemo(() => liveItems(messages, live), [messages, live]);
    const liveRound = running && (session.phase === "running" || session.phase === "suspended") ? session.round : null;
    const rounds = React.useMemo(
        () => withLive(baseParts.at(-1) ?? [], live_, liveRound, chainDeps),
        [baseParts, live_, liveRound, chainDeps],
    );
    const liveAlone = running && !rounds.some((r) => r.round === liveRound);
    // 空缺拆分同一轮时为后段 key 追加首条 seq 以避免重复
    const timeline = React.useMemo(() => {
        const out: ({ gap: Gap } | { key: string; round: Round; prevEnd?: string; live: boolean })[] = [];
        const keys = new Set<string>();
        const parts = [...baseParts.slice(0, -1), rounds];
        parts.forEach((part, i) => {
            if (i > 0) out.push({ gap: gaps[i - 1] });
            part.forEach((r, n) => {
                const key = keys.has(r.key) ? `${r.key}@${r.firstSeq}` : r.key;
                keys.add(key);
                const prev = part[n - 1];
                out.push({
                    key,
                    round: r,
                    prevEnd: prev?.at.get(prev.lastSeq),
                    live: i === parts.length - 1 && r.round === liveRound,
                });
            });
        });
        return out;
    }, [baseParts, rounds, gaps, liveRound]);
    // 记录初始末尾 seq，仅对后续新增消息应用淡入动画
    const baseline = React.useRef<number | null>(null);
    if (baseline.current === null && messages.length > 0) baseline.current = messages[messages.length - 1].seq;
    const sent = messages.findLast(isHumanInput);
    const {
        scroller,
        content,
        dock: dockRef,
        onScroll,
        onLayout,
        hold,
        away,
        fresh,
        toBottom,
        toTop,
        pin,
        pause,
    } = useFeedScroll({
        hasMore,
        loadingOlder,
        loadOlder,
        stickKey: sentVersion,
        tailKey: `${messages.at(-1)?.seq ?? -1}:${live.text.length}:${live.thinking.length}`,
    });
    useShortcut(
        "feed.focusInput",
        () => {
            const input = dockRef.current?.querySelector<HTMLElement>('[data-keyboard-scope="composer"]');
            if (!input) return false;
            input.focus();
        },
        { element: scroller },
    );
    const turnIndex = useTurns(session.id);
    const turns = React.useMemo(() => {
        const index = new Map((turnIndex.data ?? []).map((turn) => [turn.seq, turn]));
        for (const item of baseItems) {
            if (item.category === "user" && isHuman(item.input))
                index.set(item.seq, { seq: item.seq, text: item.text });
        }
        return [...index.values()].sort((a, b) => a.seq - b.seq);
    }, [turnIndex.data, baseItems]);
    // 目标 seq 未覆盖时按需加载对应分页，就绪后定位滚动
    const [target, setTarget] = React.useState<{ seq: number } | null>(null);
    const asking = React.useRef<number | null>(null);
    const jump = React.useCallback(
        (seq: number) => {
            pause();
            setTarget({ seq });
        },
        [pause],
    );
    const toStart = React.useCallback(() => jump(START), [jump]);
    React.useLayoutEffect(() => {
        if (!target) return;
        const seq = Math.max(target.seq, 0);
        if (!covers(spans, seq)) {
            if (asking.current === seq) return;
            asking.current = seq;
            void reveal(seq).then((found) => {
                asking.current = null;
                if (!found) setTarget((cur) => (cur === target ? null : cur));
            });
            return;
        }
        if (target.seq === START) toTop();
        else {
            const row = content.current?.querySelector<HTMLElement>(`[data-seq="${seq}"]`);
            if (row) pin(row, true);
        }
        setTarget(null);
    }, [target, spans, reveal, content, pin, toTop]);
    // 将当前视口内可见的空缺上报给会话流以优先补齐
    React.useLayoutEffect(
        () =>
            onLayout(() => {
                const el = scroller.current;
                if (!el) return;
                const view = el.getBoundingClientRect();
                const seen = Array.from(el.querySelectorAll<HTMLElement>("[data-gap]")).find((g) => {
                    const r = g.getBoundingClientRect();
                    return r.bottom > view.top && r.top < view.bottom;
                });
                showGap(seen ? Number(seen.dataset.gap) : null);
            }),
        [onLayout, scroller, showGap],
    );
    // 仅在已加载到 seq 0 时识别子会话的首条父会话任务输入
    const firstParent = messages[0]?.seq === 0 ? messages.find((m) => m.meta?.input === "parent")?.seq : undefined;
    const phase = runPhase(session);
    // 仅时间线存在错误或接替时拉取失败请求映射（被接替的失败请求记在接替后的那条消息上）
    const anyFailure = baseItems.some(
        (e) =>
            e.category === "status" && (e.status.kind === "error" || (e.status.kind === "model" && e.status.replaced)),
    );
    const failed = useSessionFailedRequests(anyFailure ? session.id : 0);
    const failedBySeq = React.useMemo(() => {
        const map = new Map<number, AgentFailedRequest[]>();
        for (const f of failed.data?.items ?? []) map.set(f.seq, [...(map.get(f.seq) ?? []), f]);
        return map;
    }, [failed.data]);
    const lastInputSeq = sent?.seq;
    // 仅普通用户顶层会话允许就地改写最后一条输入（后台团队会话禁用）
    const rewritableSeq = isTeamSession(session) ? undefined : lastInputSeq;
    const checkpoints = useCheckpoints(
        session.parent_session_id == null && lastInputSeq !== undefined ? session.id : 0,
    );
    const commitBySeq = React.useMemo(
        () => new Map((checkpoints.data ?? []).map((c) => [c.seq, c.commit])),
        [checkpoints.data],
    );
    const [openFailed, setOpenFailed] = React.useState<number | null>(null);
    // 保持回调引用稳定，避免破坏 RoundView memo
    const openRef = React.useRef(onOpenSession);
    openRef.current = onOpenSession;
    const openSession = React.useCallback((id: number) => openRef.current(id), []);
    const isChild = session.parent_session_id != null;
    const since = baseline.current;
    const env = React.useMemo<FeedEnv>(
        () => ({
            isChild,
            firstParent,
            sessions,
            childByCall,
            failedBySeq,
            commitBySeq,
            sessionID: session.id,
            role: session.role,
            lastInputSeq: rewritableSeq,
            running,
            screen,
            pluginTools,
            onOpenFailed: setOpenFailed,
            onOpenSession: openSession,
        }),
        [
            isChild,
            firstParent,
            sessions,
            childByCall,
            failedBySeq,
            commitBySeq,
            session.id,
            session.role,
            rewritableSeq,
            running,
            screen,
            pluginTools,
            openSession,
        ],
    );

    return (
        <FeedWorkspace.Provider value={session.workspace_id}>
            <FeedOpenSession.Provider value={onOpenSession}>
                <FeedEnvContext.Provider value={env}>
                    {error ? (
                        <div className="shrink-0 px-8 pt-6">
                            <div className="mx-auto max-w-[960px] whitespace-pre-wrap">
                                <NoticeRow tone="danger">{t("feed.disconnected", { error })}</NoticeRow>
                            </div>
                        </div>
                    ) : null}
                    <div
                        ref={scroller}
                        data-feed-scroll
                        data-area="feed"
                        // biome-ignore lint/a11y/noNoninteractiveTabindex: 消息滚动区支持键盘翻页
                        tabIndex={0}
                        onScroll={onScroll}
                        className="scroll-y-center min-h-0 flex-1 scroll-pt-6 px-6 pt-6 [overflow-anchor:none] @max-sm:pr-3 @max-sm:pl-6"
                    >
                        <HoldContext.Provider value={hold}>
                            <LiveOutputs.Provider value={outputs}>
                                <div ref={content} className="mx-auto flex min-h-full max-w-[960px] flex-col gap-8">
                                    {hasMore ? (
                                        <div className="h-5 text-center text-xs text-subtle-foreground">
                                            {loadingOlder ? t("feed.loadingOlder") : null}
                                        </div>
                                    ) : null}
                                    {loading && messages.length === 0 ? (
                                        <div className="flex flex-1 animate-in items-center justify-center duration-300 delay-500 fade-in-0 fill-mode-both">
                                            <span className="text-sm text-subtle-foreground">{t("feed.loading")}</span>
                                        </div>
                                    ) : baseItems.length === 0 && live_.length === 0 ? (
                                        <div className="flex flex-1 animate-in flex-col items-center justify-center gap-2 text-center duration-150 fade-in-0">
                                            <ThinkingFeather
                                                animated={running}
                                                className="size-10 text-subtle-foreground"
                                            />
                                            <p className="text-sm text-muted-foreground">
                                                {running
                                                    ? `${phaseText(t, phase ?? "running", "run")}…`
                                                    : t("feed.empty")}
                                            </p>
                                        </div>
                                    ) : (
                                        <div className="flex animate-in flex-col gap-8 duration-150 fade-in-0">
                                            {timeline.map((e, n) =>
                                                "gap" in e ? (
                                                    <div
                                                        key={`gap:${e.gap.after}`}
                                                        data-gap={e.gap.after}
                                                        data-gap-before={e.gap.before}
                                                        className="flex h-16 items-center justify-center text-xs text-subtle-foreground"
                                                    >
                                                        {t("feed.loadingGap")}
                                                    </div>
                                                ) : (
                                                    <RoundView
                                                        key={e.key}
                                                        round={e.round}
                                                        record={
                                                            e.round.round > 0 ? records.get(e.round.round) : undefined
                                                        }
                                                        started={
                                                            e.round.since > 0
                                                                ? records.get(e.round.since)?.started_at
                                                                : undefined
                                                        }
                                                        prevEnd={e.prevEnd}
                                                        liveRow={e.live ? liveRow : undefined}
                                                        working={n === timeline.length - 1 && session.status === "idle"}
                                                        baseline={since}
                                                    />
                                                ),
                                            )}
                                            {liveAlone ? liveRow : null}
                                        </div>
                                    )}
                                    {footer ? <div className="animate-in fade-in-0 duration-200">{footer}</div> : null}
                                </div>
                            </LiveOutputs.Provider>
                        </HoldContext.Provider>
                    </div>
                    <TurnNavigation
                        turns={turns}
                        scroller={scroller}
                        content={content}
                        jump={jump}
                        toStart={toStart}
                        toEnd={toBottom}
                        onLayout={onLayout}
                        pending={target?.seq}
                    />
                    <FeedFind sessionID={session.id} content={content} version={messages} jump={jump} />
                    <div
                        ref={dockRef}
                        data-feed-dock
                        // 左右比消息滚动区多 8px，抵消 scroll-y-center 两侧的滚动条槽，输入框与正文同缘
                        className="pointer-events-none absolute inset-x-0 bottom-0 px-8 pt-2 pb-4 @max-sm:px-3"
                    >
                        {/* 输入框下方的留白 (pb-4) 用实色盖住, 正文不从输入框下面透出来 */}
                        <div
                            aria-hidden
                            className="pointer-events-none absolute inset-x-0 bottom-0 h-24 bg-linear-to-t from-background from-25% to-transparent"
                        />
                        <div className="pointer-events-auto relative mx-auto max-w-[960px]">
                            {away ? (
                                <button
                                    type="button"
                                    onClick={toBottom}
                                    className="absolute bottom-full left-1/2 mb-2.5 flex h-8 -translate-x-1/2 items-center gap-1.5 rounded-full border border-border-strong bg-background px-3 text-xs whitespace-nowrap text-foreground outline-none transition-colors hover:bg-sidebar focus-ring animate-in fade-in-0 duration-150"
                                >
                                    <ArrowDown className="size-3.5" />
                                    {fresh ? t("feed.newBelow") : t("feed.toBottom")}
                                </button>
                            ) : null}
                            {dock}
                        </div>
                    </div>
                    <FailedRequestDialog id={openFailed} inSession onClose={() => setOpenFailed(null)} />
                </FeedEnvContext.Provider>
            </FeedOpenSession.Provider>
        </FeedWorkspace.Provider>
    );
}

const humanTurn = (row: Row) => row.category === "user" && isHuman(row.input);

const RoundView = React.memo(function RoundView({
    round: r,
    record,
    started,
    prevEnd,
    liveRow,
    working,
    baseline,
}: {
    round: Round;
    record?: AgentRound;
    started?: string;
    prevEnd?: string;
    liveRow?: React.ReactNode;
    /** 末轮且会话仍有后台子任务或 shell 在运行。 */
    working: boolean;
    baseline: number | null;
}) {
    const locale = useLocale();
    const start = started ?? r.at.get(r.firstSeq);
    const isNew = (seq: number) => seq > (baseline ?? 0);
    const time = (seq: number) => {
        const at = r.at.get(seq);
        return at ? formatClock(locale, at) : undefined;
    };
    return (
        <section className="flex flex-col gap-3.5">
            {start && needsTime(start, prevEnd) ? (
                <div className="text-center text-2xs tabular-nums text-subtle-foreground">
                    {formatClock(locale, start)}
                </div>
            ) : null}
            {r.rows.map((row) => (
                <React.Fragment key={row.key}>
                    {/* content-visibility 跳过屏外排版; overflow-clip-margin 对齐左右 px-6 内边距以免裁掉行外焦点环 */}
                    <div
                        data-seq={row.seq}
                        data-category={row.category}
                        data-user-turn={humanTurn(row) ? row.seq : undefined}
                        className={cn(
                            "[content-visibility:auto] [contain-intrinsic-size:auto_120px] [overflow-clip-margin:24px]",
                            isNew(row.seq) && "animate-in fade-in-0 duration-200",
                        )}
                    >
                        {row.category === "chain" ? (
                            <ChainView chain={row} />
                        ) : row.category === "group" ? (
                            <GroupView group={row} />
                        ) : (
                            <CategoryView item={row} time={time(row.seq)} />
                        )}
                    </div>
                </React.Fragment>
            ))}
            {liveRow ? (
                <div className="flex flex-col gap-1.5">
                    {liveRow}
                    <LiveTail items={r.items} />
                </div>
            ) : record?.ended_at ? (
                <RoundFoot record={record} start={start} steps={r.steps} spawns={r.spawns} working={working} />
            ) : null}
        </section>
    );
});

/** 已结束轮次的汇总行：展示耗时，步数，子会话数与非自然结束状态。 */
function RoundFoot({
    record,
    start,
    steps,
    spawns,
    working,
}: {
    record: AgentRound;
    start?: string;
    steps: number;
    spawns: number;
    working: boolean;
}) {
    const t = useT();
    const ms = record.ended_at ? Date.parse(record.ended_at) - Date.parse(start ?? record.started_at) : 0;
    const stats = [
        ms >= 1000 ? t("run.worked", { time: formatSpan(ms) }) : "",
        steps ? runCount(t, "run.steps", steps) : "",
        spawns ? runCount(t, "run.subSessions", spawns) : "",
    ].filter(Boolean);
    const reason = record.end_reason ?? "";
    const failed = reason === "api_error";
    const incomplete = reason === "max_turns" || reason === "timeout";
    if (!stats.length && !reason && !working) return null;
    return (
        <div
            title={reason ? t("run.ended", { reason: endReasonText(t, reason, "run"), code: reason }) : undefined}
            className={cn(
                "flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs text-subtle-foreground",
                failed && "text-danger",
                incomplete && "text-warning",
            )}
        >
            <ThinkingFeather className="size-4 shrink-0" />
            {incomplete ? <span>{t("run.incomplete")}</span> : null}
            {!reason || reason === "natural" || incomplete ? null : (
                <StatusBadge size="sm" status={failed ? "fail" : "stop"} label={endReasonText(t, reason, "run")} />
            )}
            {stats.map((stat) => (
                <span key={stat} className="min-w-0 max-w-full truncate tabular-nums">
                    {stat}
                </span>
            ))}
            {working ? <StatusBadge size="sm" status="run" label={t("run.background")} /> : null}
        </div>
    );
}
