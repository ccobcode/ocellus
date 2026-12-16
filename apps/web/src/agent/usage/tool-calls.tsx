import { sessionHref } from "@/lib/console";
import {
    ArrowDown,
    ArrowUp,
    ChevronRight,
    CircleDashed,
    CircleHelp,
    CircleX,
    Sparkles,
    Unlink,
    Wrench,
} from "lucide-react";
import { Link } from "@/navigation";
import * as React from "react";
import { BandColumns, Bands, Readout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { type Status, StatusBadge, textLink, WidestOf } from "@ocellus/design";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { FilterRow, type PillOption } from "@ocellus/design";
import { ListLine, ListLineRow } from "@ocellus/design";
import { RelTime } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { CategoryTag } from "@ocellus/design";
import { Skeleton } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import type { MessageKey } from "@/i18n";
import { formatTokens, roleLabel } from "@/agent/lib/meta";
import type { AgentCallStats, AgentToolCallReport, AgentToolUsage, CallOutcome } from "@/agent/lib/types";
import { formatCompact, formatDuration, formatPercent } from "@ocellus/design";
import { cn } from "@ocellus/design";
import { useWorkspaceNames } from "@/window";

export type CallView = "tools" | "skills";

type Show = "all" | "unused" | "failing" | "missing";
type SortKey = "calls" | "offered" | "failed" | "p95" | "last";

type Outcome = { key: keyof AgentCallStats; outcome: CallOutcome; label: MessageKey; bar: string; status: Status };
const OUTCOMES: Outcome[] = [
    { key: "ok", outcome: "ok", label: "settings.calls.ok", bar: "bg-success-solid", status: "done" },
    { key: "errors", outcome: "error", label: "settings.calls.errors", bar: "bg-danger-solid", status: "fail" },
    { key: "denied", outcome: "denied", label: "settings.calls.denied", bar: "bg-warning-solid", status: "pause" },
    {
        key: "timeouts",
        outcome: "timeout",
        label: "settings.calls.timeouts",
        bar: "bg-warning-solid/55",
        status: "pause",
    },
    {
        key: "interrupted",
        outcome: "interrupted",
        label: "settings.calls.interrupted",
        bar: "bg-subtle-foreground/45",
        status: "stop",
    },
    {
        key: "unknown",
        outcome: "unknown",
        label: "settings.calls.unknown",
        bar: "bg-danger-solid/55",
        status: "fail",
    },
];
const FAILURES = OUTCOMES.filter((o) => o.outcome !== "ok");
const outcomeOf = (o: CallOutcome) => OUTCOMES.find((x) => x.outcome === o) ?? OUTCOMES[1];

const failed = (u: AgentCallStats) => u.calls - u.ok;
const unused = (u: AgentToolUsage) => u.registered && u.offered > 0 && u.calls === 0;

/** 来源筛选的 MCP 哨兵值 (大写以区别于小写插件 id). */
const MCP_SOURCE = "MCP";

const sourceOf = (r: AgentToolUsage) => (r.mcp ? MCP_SOURCE : r.plugin);

const callRows = (report: AgentToolCallReport | undefined, view: CallView): AgentToolUsage[] =>
    (view === "skills" ? report?.skills : report?.tools) ?? [];

/** 来源下拉的选项, 由页面筛选行与其余下拉筛选同处展示: 内置 (或外部) 固定在前, 其后是出现过的插件与 MCP. */
export function callSourceOptions(report: AgentToolCallReport | undefined, view: CallView, t: T): PillOption<string>[] {
    const sources = [...new Set(callRows(report, view).map(sourceOf).filter(Boolean))].sort();
    return [
        { key: "-", label: view === "skills" ? t("settings.calls.external") : t("settings.calls.builtin") },
        ...sources.map((p) => ({ key: p, label: p })),
    ];
}

const SORTS: Record<SortKey, (u: AgentToolUsage) => number> = {
    calls: (u) => u.calls,
    offered: (u) => u.offered,
    failed: (u) => (u.calls ? failed(u) / u.calls : -1),
    p95: (u) => u.p95_ms,
    last: (u) => (u.last_at ? Date.parse(u.last_at) : 0),
};

/** source 为页面筛选行选定的来源 ("*" 为全部, "-" 为内置或外部, 其余同 callSourceOptions); 空结果里的清除键经 onClearSource 一并清掉它. */
export function ToolCallsView({
    view,
    report,
    loading,
    source,
    onClearSource,
}: {
    view: CallView;
    report?: AgentToolCallReport;
    loading: boolean;
    source: string;
    onClearSource: () => void;
}) {
    const t = useT();
    const skills = view === "skills";
    const rows = callRows(report, view);
    const [show, setShow] = React.useState<Show>("all");
    const [sort, setSort] = React.useState<{ key: SortKey; asc: boolean }>({ key: "calls", asc: false });
    const [open, setOpen] = React.useState<Set<string>>(() => new Set());
    const names = useWorkspaceNames();

    const counts = {
        all: rows.length,
        unused: rows.filter(unused).length,
        failing: rows.filter((r) => failed(r) > 0).length,
        missing: rows.filter((r) => !r.registered).length,
    };
    const shown = React.useMemo(() => {
        const keep = rows.filter(
            (r) =>
                (source === "*" || sourceOf(r) === (source === "-" ? "" : source)) &&
                (show === "all" ||
                    (show === "unused" && unused(r)) ||
                    (show === "failing" && failed(r) > 0) ||
                    (show === "missing" && !r.registered)),
        );
        const by = SORTS[sort.key];
        return keep.sort((a, b) => (sort.asc ? by(a) - by(b) : by(b) - by(a)) || a.name.localeCompare(b.name));
    }, [rows, show, source, sort]);

    const calls = rows.reduce((n, r) => n + r.calls, 0);
    const fails = rows.reduce((n, r) => n + failed(r), 0);
    const used = rows.filter((r) => r.calls > 0).length;
    const noun = skills ? "Skill" : t("settings.calls.tool");

    const toggle = (name: string) =>
        setOpen((s) => {
            const next = new Set(s);
            if (!next.delete(name)) next.add(name);
            return next;
        });
    const sortBy = (key: SortKey) => setSort((s) => (s.key === key ? { key, asc: !s.asc } : { key, asc: false }));

    return (
        <>
            <Bands variant="cards">
                <BandColumns cols={4} narrow={2}>
                    {skills ? (
                        <Readout
                            icon={Sparkles}
                            label={t("settings.calls.loads")}
                            value={formatCompact(calls)}
                            sub={t("settings.calls.skillsUsed", { used, total: rows.length })}
                            loading={loading && !report}
                        />
                    ) : (
                        <>
                            <Readout
                                icon={Wrench}
                                label={t("settings.calls.calls")}
                                value={formatCompact(calls)}
                                sub={t("settings.calls.toolsUsed", { used, total: rows.length })}
                                loading={loading && !report}
                            />
                            <Readout
                                icon={CircleHelp}
                                label={t("settings.calls.missingCalls")}
                                value={formatCompact(
                                    rows.filter((r) => !r.registered).reduce((n, r) => n + r.calls, 0),
                                )}
                                sub={
                                    counts.missing
                                        ? t("settings.calls.missingNames", { count: counts.missing })
                                        : undefined
                                }
                                loading={loading && !report}
                            />
                        </>
                    )}
                    <Readout
                        icon={CircleX}
                        label={t("settings.calls.failures")}
                        value={formatCompact(fails)}
                        sub={
                            calls ? (
                                <span className={fails ? "text-danger" : undefined}>
                                    {t("settings.calls.failRate", { rate: formatPercent(fails / calls) })}
                                </span>
                            ) : undefined
                        }
                        loading={loading && !report}
                    />
                    <Readout
                        icon={CircleDashed}
                        label={t(skills ? "settings.calls.unusedSkills" : "settings.calls.unusedTools")}
                        value={formatCompact(counts.unused)}
                        sub={
                            <span className={counts.unused ? "text-warning" : undefined}>
                                {t("settings.calls.total", { count: rows.length })}
                            </span>
                        }
                        loading={loading && !report}
                    />
                </BandColumns>
            </Bands>

            <FilterRow
                start={
                    <Segmented
                        value={show}
                        onChange={setShow}
                        ariaLabel={t("settings.calls.filter")}
                        options={[
                            { value: "all", label: t("settings.calls.all"), count: counts.all },
                            { value: "unused", label: t("settings.calls.unused"), count: counts.unused },
                            { value: "failing", label: t("settings.calls.failing"), count: counts.failing },
                            { value: "missing", label: t("settings.calls.unknown"), count: counts.missing },
                        ]}
                    />
                }
            />

            <section>
                <div className="flex h-8 items-center gap-3 border-b border-border text-xs text-muted-foreground">
                    <span className="flex-1 pl-5">{noun}</span>
                    <SortHead
                        label={t("settings.calls.offered")}
                        title={t("settings.calls.offeredTitle")}
                        k="offered"
                        sort={sort}
                        onSort={sortBy}
                        className={COL.offered}
                    />
                    <SortHead
                        label={t("settings.calls.calls")}
                        k="calls"
                        sort={sort}
                        onSort={sortBy}
                        className={COL.calls}
                    />
                    <SortHead
                        label={t("settings.calls.result")}
                        title={t("settings.calls.resultTitle")}
                        k="failed"
                        sort={sort}
                        onSort={sortBy}
                        className={COL.failed}
                    />
                    <SortHead
                        label={t("settings.calls.avgP95")}
                        title={t("settings.calls.avgP95Title")}
                        k="p95"
                        sort={sort}
                        onSort={sortBy}
                        className={COL.p95}
                    />
                    <SortHead
                        label={t("settings.calls.last")}
                        k="last"
                        sort={sort}
                        onSort={sortBy}
                        className={COL.last}
                    />
                    <span
                        className={cn(COL.tokens, "text-right")}
                        title={skills ? t("settings.calls.skillTokens") : t("settings.calls.toolTokens")}
                    >
                        tokens
                    </span>
                </div>
                {loading && !report ? (
                    <div className="flex flex-col gap-2 py-4">
                        <Skeleton className="h-6" />
                        <Skeleton className="h-6" />
                        <Skeleton className="h-6" />
                    </div>
                ) : shown.length ? (
                    <ListLine>
                        {shown.map((r) => (
                            <UsageRow
                                key={rowKey(r)}
                                row={r}
                                where={
                                    r.scope === "project"
                                        ? (names.get(r.workspace_id ?? 0) ??
                                          t("settings.calls.workspaceN", { id: r.workspace_id ?? 0 }))
                                        : undefined
                                }
                                open={open.has(rowKey(r))}
                                onToggle={() => toggle(rowKey(r))}
                            />
                        ))}
                    </ListLine>
                ) : rows.length ? (
                    <ListEmpty
                        kind="filtered"
                        size="sm"
                        onClear={() => {
                            setShow("all");
                            onClearSource();
                        }}
                    />
                ) : (
                    <EmptyState
                        size="sm"
                        icon={Wrench}
                        title={t(skills ? "settings.calls.noCallsSkills" : "settings.calls.noCallsTools")}
                    />
                )}
            </section>
        </>
    );
}

/** 表头与明细行共用的列宽与响应隐藏类. */
const COL = {
    offered: "w-14 @max-xl:hidden",
    calls: "w-14",
    failed: "w-32",
    p95: "w-28 @max-3xl:hidden",
    last: "w-20 @max-xl:hidden",
    tokens: "w-14 @max-3xl:hidden",
} as const;

function SortHead({
    label,
    title,
    k,
    sort,
    onSort,
    className,
}: {
    label: string;
    title?: string;
    k: SortKey;
    sort: { key: SortKey; asc: boolean };
    onSort: (k: SortKey) => void;
    className?: string;
}) {
    const active = sort.key === k;
    const Arrow = sort.asc ? ArrowUp : ArrowDown;
    return (
        <button
            type="button"
            title={title}
            onClick={() => onSort(k)}
            className={cn(
                "inline-flex cursor-pointer items-center justify-end gap-0.5 rounded-sm text-right outline-none hover:text-foreground focus-ring",
                active && "text-foreground",
                className,
            )}
        >
            {label}
            {active ? <Arrow className="size-3" /> : null}
        </button>
    );
}

function OutcomeBar({ row }: { row: AgentCallStats }) {
    return (
        <div className="flex h-1.5 flex-1 gap-px overflow-hidden rounded-full bg-foreground/[0.07]">
            {OUTCOMES.map((o) => {
                const n = row[o.key] as number;
                return n ? <i key={o.outcome} style={{ flexGrow: n }} className={cn("min-w-[3px]", o.bar)} /> : null;
            })}
        </div>
    );
}

/** 项目级 Skill 按工作空间区分行键, 允许跨工作空间同名. */
const rowKey = (r: AgentToolUsage) => (r.scope === "project" ? `${r.name}@${r.workspace_id}` : r.name);

function UsageRow({
    row,
    where,
    open,
    onToggle,
}: {
    row: AgentToolUsage;
    where?: string;
    open: boolean;
    onToggle: () => void;
}) {
    const t = useT();
    const f = failed(row);
    const title = OUTCOMES.map((o) => `${t(o.label)} ${row[o.key]}`).join("\n");
    const timing = row.p95_ms
        ? `${formatDuration(t, row.avg_ms, "milliseconds")} / ${formatDuration(t, row.p95_ms, "milliseconds")}`
        : EMPTY_TEXT;
    return (
        <ListLineRow
            open={open}
            onOpenChange={onToggle}
            chevron={false}
            triggerClassName="py-2"
            contentClassName="pt-0.5 pb-3"
            body={
                <>
                    <span className="flex min-w-0 flex-1 items-center gap-1.5">
                        <ChevronRight
                            aria-hidden
                            className={cn(
                                "size-3.5 shrink-0 text-subtle-foreground transition-transform duration-150",
                                open && "rotate-90",
                            )}
                        />
                        <span
                            className={cn("truncate font-mono text-xs select-text", !row.registered && "text-danger")}
                            title={row.name}
                        >
                            {row.name}
                        </span>
                        {where ? (
                            <span
                                className="shrink-0 truncate text-2xs text-subtle-foreground"
                                title={t("settings.calls.project", { name: where })}
                            >
                                {where}
                            </span>
                        ) : null}
                        <Tag row={row} />
                    </span>
                    <span className={cn(COL.offered, "text-right text-xs text-muted-foreground tabular-nums")}>
                        {row.offered || EMPTY_TEXT}
                    </span>
                    <span className={cn(COL.calls, "text-right text-xs tabular-nums", unused(row) && "text-warning")}>
                        {row.calls}
                    </span>
                    <span className={cn(COL.failed, "flex items-center gap-2")} title={row.calls ? title : undefined}>
                        <OutcomeBar row={row} />
                        <span
                            className={cn(
                                "w-9 text-right text-2xs tabular-nums",
                                f ? "text-danger" : "text-subtle-foreground",
                            )}
                        >
                            {row.calls ? formatPercent(f / row.calls) : EMPTY_TEXT}
                        </span>
                    </span>
                    <span
                        className={cn(
                            COL.p95,
                            "min-w-0 truncate text-right text-2xs text-muted-foreground tabular-nums",
                        )}
                        title={timing}
                    >
                        {timing}
                    </span>
                    <span className={cn(COL.last, "text-right")}>
                        {row.last_at ? (
                            <RelTime value={row.last_at} />
                        ) : (
                            <span className="text-xs text-subtle-foreground">{EMPTY_TEXT}</span>
                        )}
                    </span>
                    <span className={cn(COL.tokens, "text-right text-2xs text-subtle-foreground tabular-nums")}>
                        {row.prompt_tokens ? `~${formatTokens(row.prompt_tokens)}` : EMPTY_TEXT}
                    </span>
                </>
            }
        >
            <div className="flex flex-col gap-1.5 pl-5 text-xs text-muted-foreground select-text">
                <p>
                    <span className="text-subtle-foreground">{t("settings.calls.referencedBy")} </span>
                    {row.roles.length
                        ? row.roles.map(roleLabel).join(", ")
                        : row.registered
                          ? t("settings.calls.none")
                          : EMPTY_TEXT}
                </p>
                {row.calls ? (
                    <>
                        <p className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                            <span className="mr-1.5 text-subtle-foreground">{t("settings.calls.result")}</span>
                            {OUTCOMES.filter((o) => (row[o.key] as number) > 0).map((o) => (
                                <StatusBadge
                                    key={o.outcome}
                                    size="sm"
                                    status={o.status}
                                    label={
                                        <>
                                            {t(o.label)} <span className="tabular-nums">{row[o.key] as number}</span>
                                        </>
                                    }
                                />
                            ))}
                        </p>
                        <p>
                            <span className="text-subtle-foreground">{t("settings.calls.sessions")} </span>
                            <span className="tabular-nums">{row.sessions}</span>
                        </p>
                    </>
                ) : null}
                {row.failures.length ? (
                    <div className="mt-0.5 flex flex-col gap-1">
                        <span className="text-subtle-foreground">{t("settings.calls.recentFailures")}</span>
                        {row.failures.map((x, i) => {
                            const o = outcomeOf(x.outcome);
                            return (
                                <div
                                    // biome-ignore lint/suspicious/noArrayIndexKey: 失败记录没有id, 位置就是先后
                                    key={i}
                                    className="flex min-w-0 items-center gap-2"
                                >
                                    <StatusBadge
                                        size="sm"
                                        status={o.status}
                                        label={<WidestOf of={FAILURES.map((f) => t(f.label))}>{t(o.label)}</WidestOf>}
                                    />
                                    <span className="min-w-0 flex-1 truncate font-mono text-2xs" title={x.error}>
                                        {x.error || EMPTY_TEXT}
                                    </span>
                                    <RelTime value={x.at} className="shrink-0" />
                                    <Link
                                        href={sessionHref(x.session_id, x.workspace_id)}
                                        className={cn("shrink-0", textLink)}
                                    >
                                        {t("settings.calls.session", { id: x.session_id })}
                                    </Link>
                                </div>
                            );
                        })}
                    </div>
                ) : null}
            </div>
        </ListLineRow>
    );
}

function Tag({ row }: { row: AgentToolUsage }) {
    const t = useT();
    if (!row.registered)
        return <StatusBadge size="sm" status="fail" label={t("settings.calls.unknown")} className="ml-auto" />;
    if (unused(row))
        return <StatusBadge size="sm" status="todo" label={t("settings.calls.unused")} className="ml-auto" />;
    if (row.roles.length === 0)
        return (
            <CategoryTag icon={Unlink} className="ml-auto">
                {t("settings.calls.unreferenced")}
            </CategoryTag>
        );
    return null;
}
