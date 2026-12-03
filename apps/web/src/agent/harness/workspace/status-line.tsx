import { Activity, AlarmClock, Bug, Check, ChevronDown, Copy, Network, Square, Terminal, X } from "lucide-react";
import * as React from "react";
import { listItem, type Status, StatusBadge, StatusGlyph, Tip } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { fetchModelRequest, useModelCalls, useSessionUsage } from "@/agent/lib/client";
import { Tally } from "@/agent/feed/row";
import { toolCounts } from "@/agent/lib/messages";
import {
    endReasonText,
    formatTokens,
    phaseText,
    roleLabel,
    type RunPhase,
    sessionLabel,
    sessionName,
    sessionStatus,
    shellOutputPath,
} from "@/agent/lib/meta";
import type { AgentSchedule, AgentSession, AgentShell, ModelCall, SessionStatus } from "@/agent/lib/types";
import { useDeveloper } from "@/window";
import { cn } from "@ocellus/design";
import { useOpenFile, useWorkspaceDirectory } from "@/editor";
import { useLocale, useT } from "@/i18n";
import { intlLocale } from "@/i18n/locale";

function shellStatus(s: AgentShell): Status {
    if (s.status === "running") return "run";
    if (s.end_reason === "natural" && s.exit_code === 0) return "done";
    if (s.end_reason === "natural" || s.end_reason === "lost" || s.end_reason === "output_limit") return "fail";
    return "stop";
}

const contextTone = (ratio: number) => (ratio >= 0.8 ? "text-danger" : ratio >= 0.6 ? "text-warning" : "text-brand");

function ContextRing({ ratio }: { ratio: number }) {
    const r = 6;
    const c = 2 * Math.PI * r;
    return (
        <svg viewBox="0 0 16 16" className="size-3.5 shrink-0 -rotate-90" aria-hidden>
            <circle cx="8" cy="8" r={r} fill="none" strokeWidth="2.5" className="stroke-input" />
            <circle
                cx="8"
                cy="8"
                r={r}
                fill="none"
                strokeWidth="2.5"
                strokeDasharray={c}
                strokeDashoffset={c * (1 - ratio)}
                className={cn("stroke-current", contextTone(ratio))}
            />
        </svg>
    );
}

function Section({ title, aside, children }: { title: string; aside?: string; children: React.ReactNode }) {
    return (
        <section className="border-t border-border-subtle px-3 py-2.5">
            <h3 className="mb-1.5 flex items-center justify-between text-xs font-medium text-subtle-foreground">
                <span>{title}</span>
                {aside ? <span className="tabular-nums">{aside}</span> : null}
            </h3>
            {children}
        </section>
    );
}

function ChildRow({ c, onOpen, onStop }: { c: AgentSession; onOpen: () => void; onStop: () => void }) {
    const t = useT();
    const st = sessionStatus(c);
    const title = sessionName(t, c);
    return (
        <div className="flex items-center">
            <button
                type="button"
                onClick={onOpen}
                className={cn(listItem, "h-8 min-w-0 flex-1 gap-2 px-2 text-left text-xs")}
            >
                <span className="min-w-0 flex-1 truncate">{title}</span>
                <span title={c.role} className="shrink-0 font-mono text-2xs text-subtle-foreground">
                    {roleLabel(c.role)}
                </span>
                <StatusBadge size="sm" status={st} label={sessionLabel(t, c)} />
            </button>
            {c.status !== "stopped" ? (
                <Tip label={t("status.stopChild")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("status.stopNamed", { name: title })}
                        className="ml-0.5 text-danger hover:bg-danger-subtle hover:text-danger"
                        onClick={onStop}
                    >
                        <Square className="size-3 fill-current" />
                    </Button>
                </Tip>
            ) : null}
        </div>
    );
}

function ShellRow({ s, onOpen, onStop }: { s: AgentShell; onOpen: () => void; onStop: () => void }) {
    const t = useT();
    const st = shellStatus(s);
    const title = s.description || s.command;
    const label = s.status === "running" ? t("status.shellRunning") : endReasonText(t, s.end_reason);
    return (
        <div className="flex items-center">
            <button
                type="button"
                disabled={s.output_purged}
                title={s.output_purged ? t("status.outputPurged") : s.command}
                onClick={onOpen}
                className={cn(listItem, "h-8 min-w-0 flex-1 gap-2 px-2 text-left text-xs disabled:opacity-60")}
            >
                <span className="min-w-0 flex-1 truncate font-mono">{title}</span>
                {s.exit_code !== null && s.exit_code !== 0 ? (
                    <span className="shrink-0 font-mono text-2xs text-danger">
                        {t("shell.exitCode", { code: s.exit_code })}
                    </span>
                ) : null}
                <StatusBadge size="sm" status={st} label={label} />
            </button>
            {s.status === "running" ? (
                <Tip label={t("status.stopShell")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("status.stopNamed", { name: title })}
                        className="ml-0.5 text-danger hover:bg-danger-subtle hover:text-danger"
                        onClick={onStop}
                    >
                        <Square className="size-3 fill-current" />
                    </Button>
                </Tip>
            ) : null}
        </div>
    );
}

function ScheduleRow({ s, onDelete }: { s: AgentSchedule; onDelete: () => void }) {
    const t = useT();
    const locale = useLocale();
    const when = s.cron ? (s.recurring ? s.cron : t("status.cronOnce", { cron: s.cron })) : t("status.once");
    const next = new Date(s.next_at).toLocaleString(intlLocale(locale), {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
    });
    return (
        <div className="flex items-center">
            <div
                title={s.prompt}
                className={cn(listItem, "h-8 min-w-0 flex-1 gap-2 px-2 text-xs hover:bg-transparent")}
            >
                <AlarmClock className="size-3.5 shrink-0 text-subtle-foreground" />
                <span className="min-w-0 flex-1 truncate">{s.prompt}</span>
                <span className="shrink-0 tabular-nums text-2xs text-subtle-foreground">{when}</span>
                <span className="shrink-0 text-2xs text-subtle-foreground">{t("status.next", { time: next })}</span>
            </div>
            <Tip label={t("status.deleteSchedule")}>
                <Button
                    variant="ghost"
                    size="icon-xs"
                    muted
                    aria-label={t("status.deleteScheduleNamed", { id: s.id })}
                    className="ml-0.5"
                    onClick={onDelete}
                >
                    <X />
                </Button>
            </Tip>
        </div>
    );
}

/** 单次模型调用行: 点击拉取重建请求体并格式化复制到剪贴板. */
function CallRow({ sessionId, call, n }: { sessionId: number; call: ModelCall; n: number }) {
    const t = useT();
    const [state, setState] = React.useState<"idle" | "busy" | "done" | "fail">("idle");
    const [error, setError] = React.useState("");
    const timer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    React.useEffect(() => () => clearTimeout(timer.current), []);
    const copy = async () => {
        setState("busy");
        try {
            const body = await fetchModelRequest(sessionId, call.seq);
            await navigator.clipboard.writeText(JSON.stringify(JSON.parse(body), null, 4));
            setState("done");
        } catch (e) {
            setError(e instanceof Error ? e.message : String(e));
            setState("fail");
        }
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setState("idle"), 1500);
    };
    const label =
        call.kind === "compaction" ? (
            t("status.calls.compaction")
        ) : call.tools?.length ? (
            <Tally items={toolCounts(call.tools)} />
        ) : call.failed ? null : (
            t("status.calls.reply")
        );
    return (
        <button
            type="button"
            onClick={copy}
            disabled={state === "busy"}
            aria-label={`#${n} ${t("status.calls.copy")}`}
            title={state === "fail" ? error : t("status.calls.copy")}
            className={cn(listItem, "group h-8 w-full gap-2 px-2 text-left text-xs")}
        >
            <span className="w-8 shrink-0 font-mono text-2xs tabular-nums text-subtle-foreground">#{n}</span>
            <span className="min-w-0 flex-1 truncate">{label}</span>
            {call.failed ? <StatusBadge size="sm" status="fail" label={t("status.calls.failed")} /> : null}
            {call.input_tokens > 0 ? (
                <span className="shrink-0 text-2xs tabular-nums text-subtle-foreground">
                    {formatTokens(call.input_tokens)}
                </span>
            ) : null}
            {state === "done" ? (
                <Check className="size-3 shrink-0 text-success" />
            ) : state === "fail" ? (
                <X className="size-3 shrink-0 text-danger" />
            ) : (
                <Copy className="size-3 shrink-0 text-subtle-foreground group-hover:text-foreground" />
            )}
        </button>
    );
}

/** 会话顶栏状态胶囊与详情浮层: 展示运行态, 上下文占比, 活跃子会话, 后台 shell 与定时任务. */
export function StatusLine({
    session,
    status,
    phase,
    kids,
    shells,
    schedules = [],
    onOpenChild,
    onStopChild,
    onStopShell,
    onDeleteSchedule,
    onInspect,
    onReportBug,
}: {
    session: AgentSession;
    /** 来自实时流的最新状态. */
    status: SessionStatus;
    phase: RunPhase | null;
    kids: AgentSession[];
    shells: AgentShell[];
    schedules?: AgentSchedule[];
    onOpenChild: (id: number) => void;
    onStopChild: (id: number) => void;
    onStopShell: (id: number) => void;
    onDeleteSchedule?: (id: number) => void;
    onInspect: () => void;
    onReportBug: () => void;
}) {
    const t = useT();
    const developer = useDeveloper();
    const [open, setOpen] = React.useState(false);
    React.useLayoutEffect(() => () => setOpen(false), []);
    const openFile = useOpenFile();
    const workspaceDir = useWorkspaceDirectory(session.workspace_id).data?.ocellus;
    const usageRes = useSessionUsage(session.id);
    const usage = usageRes.data;
    const calls = useModelCalls(developer && open ? session.id : 0).data ?? [];

    const used = usage?.context_tokens ?? 0;
    const size = usage?.context_window ?? 0;
    const ratio = size > 0 ? Math.min(1, Math.max(0, used / size)) : 0;
    const percent = Math.round(ratio * 100);

    const state = { ...session, status };
    const st = sessionStatus(state);
    const label = phase ? phaseText(t, phase) : sessionLabel(t, state);
    const liveKids = kids.filter((c) => c.status !== "stopped");
    const liveShells = shells.filter((s) => s.status === "running");

    return (
        <div className="flex shrink-0 items-center gap-0.5">
            <Popover
                open={open}
                onOpenChange={(o) => {
                    setOpen(o);
                    if (o) usageRes.reload();
                }}
            >
                <PopoverTrigger asChild>
                    <button
                        type="button"
                        data-status-capsule=""
                        aria-label={t("status.aria", { status: label, percent })}
                        className="flex h-7 items-center gap-2 rounded-full px-2 text-xs text-muted-foreground outline-none transition-colors hover:bg-fill hover:text-foreground focus-ring data-[state=open]:bg-fill"
                    >
                        <StatusGlyph status={st} />
                        <span className="max-w-28 truncate font-medium text-foreground @max-md:hidden">{label}</span>
                        <span className="flex items-center gap-1 tabular-nums">
                            <ContextRing ratio={ratio} />
                            {percent}%
                        </span>
                        {liveKids.length > 0 ? (
                            <span className="flex items-center gap-1 tabular-nums text-live">
                                <Network className="size-3.5" />
                                {liveKids.length}
                            </span>
                        ) : null}
                        {liveShells.length > 0 ? (
                            <span className="flex items-center gap-1 tabular-nums text-live">
                                <Terminal className="size-3.5" />
                                {liveShells.length}
                            </span>
                        ) : null}
                        {schedules.length > 0 ? (
                            <span className="flex items-center gap-1 tabular-nums text-info">
                                <AlarmClock className="size-3.5" />
                                {schedules.length}
                            </span>
                        ) : null}
                        <ChevronDown className="size-3 text-subtle-foreground" />
                    </button>
                </PopoverTrigger>
                <PopoverContent
                    align="end"
                    sideOffset={10}
                    onOpenAutoFocus={(e) => e.preventDefault()}
                    className="max-h-[70vh] w-96 overflow-y-auto p-0"
                >
                    <div className="flex items-center gap-2 px-3 py-2.5">
                        <StatusBadge status={st} label={label} />
                        <span
                            title={session.role}
                            className="min-w-0 truncate font-mono text-xs text-subtle-foreground"
                        >
                            {roleLabel(session.role)}
                        </span>
                        {developer ? (
                            <span className="ml-auto">
                                <Tip label={t("status.inspector.hint")}>
                                    <Button
                                        variant="ghost"
                                        size="icon-xs"
                                        aria-label={t("status.inspector")}
                                        className="text-muted-foreground hover:text-foreground"
                                        onClick={() => {
                                            setOpen(false);
                                            onInspect();
                                        }}
                                    >
                                        <Activity className="size-3.5" />
                                    </Button>
                                </Tip>
                            </span>
                        ) : null}
                    </div>
                    <Section title={t("status.context")} aside={`${formatTokens(used)} / ${formatTokens(size)}`}>
                        <div className="h-1 overflow-hidden rounded-full bg-muted">
                            <div
                                className={cn("h-full rounded-full bg-current", contextTone(ratio))}
                                style={{ width: `${percent}%` }}
                            />
                        </div>
                        <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 text-xs">
                            <dt className="text-muted-foreground">{t("meta.model")}</dt>
                            <dd className="truncate text-right font-mono select-text">
                                {usage?.model || t("status.defaultModel")}
                            </dd>
                            <dt className="text-muted-foreground">{t("status.inputOutput")}</dt>
                            <dd className="text-right tabular-nums">
                                {formatTokens(usage?.input_tokens ?? 0)} / {formatTokens(usage?.output_tokens ?? 0)}
                            </dd>
                            <dt className="text-muted-foreground">{t("status.requests")}</dt>
                            <dd className="text-right tabular-nums">
                                {t("meta.calls", { count: usage?.requests ?? 0 })}
                            </dd>
                        </dl>
                    </Section>
                    {liveKids.length > 0 ? (
                        <Section title={t("status.children")} aside={`${liveKids.length}`}>
                            <div className="-mx-1 flex flex-col gap-0.5">
                                {liveKids.map((c) => (
                                    <ChildRow
                                        key={c.id}
                                        c={c}
                                        onOpen={() => {
                                            setOpen(false);
                                            onOpenChild(c.id);
                                        }}
                                        onStop={() => onStopChild(c.id)}
                                    />
                                ))}
                            </div>
                        </Section>
                    ) : null}
                    {liveShells.length > 0 ? (
                        <Section title={t("run.shells")} aside={`${liveShells.length}`}>
                            <div className="-mx-1 flex flex-col gap-0.5">
                                {liveShells.map((s) => (
                                    <ShellRow
                                        key={s.id}
                                        s={s}
                                        onOpen={() => {
                                            setOpen(false);
                                            if (workspaceDir) openFile?.(shellOutputPath(workspaceDir, s.id));
                                        }}
                                        onStop={() => onStopShell(s.id)}
                                    />
                                ))}
                            </div>
                        </Section>
                    ) : null}
                    {schedules.length > 0 ? (
                        <Section title={t("status.schedules")} aside={`${schedules.length}`}>
                            <div className="-mx-1 flex flex-col gap-0.5">
                                {schedules.map((s) => (
                                    <ScheduleRow key={s.id} s={s} onDelete={() => onDeleteSchedule?.(s.id)} />
                                ))}
                            </div>
                        </Section>
                    ) : null}
                    {calls.length > 0 ? (
                        <Section title={t("status.calls")} aside={`${calls.length}`}>
                            <div className="-mx-1 flex max-h-56 flex-col gap-0.5 overflow-y-auto">
                                {calls.map((c, i) => (
                                    <CallRow key={c.seq} sessionId={session.id} call={c} n={calls.length - i} />
                                ))}
                            </div>
                        </Section>
                    ) : null}
                </PopoverContent>
            </Popover>
            <Tip label={t("status.feedback.hint")}>
                <Button
                    variant="ghost"
                    size="icon-xs"
                    muted
                    aria-label={t("status.feedback")}
                    className="rounded-full"
                    onClick={onReportBug}
                >
                    <Bug className="size-3.5" />
                </Button>
            </Tip>
        </div>
    );
}
