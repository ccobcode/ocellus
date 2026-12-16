import { useSearchParams } from "@/navigation";
import * as React from "react";
import { Activity, DatabaseBackup, DatabaseZap, LogIn, LogOut } from "lucide-react";
import { Band, BandAside, BandColumns, Bands, Readout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { BandEmpty, InlineError } from "@ocellus/design";
import { FilterSearchSelect, FilterSelect } from "@ocellus/design";
import { LedgerLayout } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { allTokens, promptTokens, TokenUsageBody, USAGE_RANGES, type UsageRange } from "@/agent/token-usage-chart";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n";
import { useRoleOptions, useToolCalls, useUsage } from "@/agent/lib/client";
import { useAutomatorOptions } from "@/agent/lib/team";
import { formatTokens, roleLabel } from "@/agent/lib/meta";
import type { AgentUsageSummary } from "@/agent/lib/types";
import { formatCompact, formatPercent } from "@ocellus/design";
import { cn } from "@ocellus/design";
import { type CallView, callSourceOptions, ToolCallsView } from "./tool-calls";
import { WorkspaceFilter } from "@/window";

const ALL = "0";

type View = "model" | CallView;
const VIEWS: { value: View; label: MessageKey }[] = [
    { value: "model", label: "usage.models" },
    { value: "tools", label: "usage.tools" },
    { value: "skills", label: "usage.skills" },
];

/** 模型, 工具与 Skills 用量统计视图; 传入 workspaceID 时作为工作空间内分区并隐藏工作空间筛选. */
export function UsageView({ workspaceID, leading }: { workspaceID?: number; leading?: React.ReactNode }) {
    const t = useT();
    const search = useSearchParams();
    const initialWorkspace = workspaceID ? String(workspaceID) : search.get("workspace_id") || ALL;
    const initialView = VIEWS.find((v) => v.value === search.get("view"))?.value ?? "model";
    const [view, setView] = React.useState<View>(initialView);
    const [range, setRange] = React.useState<UsageRange>("24h");
    const [workspace, setWorkspace] = React.useState(initialWorkspace);
    const [role, setRole] = React.useState(search.get("role") || ALL);
    const [automator, setAutomator] = React.useState(ALL);
    const [source, setSource] = React.useState("*");
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;

    const spec = USAGE_RANGES.find((r) => r.value === range) ?? USAGE_RANGES[0];
    const scope = {
        days: String(spec.days),
        ...(workspace !== ALL ? { workspace_id: workspace } : {}),
        ...(role !== ALL ? { role } : {}),
    };
    const usage = useUsage(view === "model" ? { ...scope, tz, ...(spec.hourly ? { bucket: "hour" } : {}) } : null);
    const calls = useToolCalls(view === "model" ? null : { ...scope, ...(automator !== ALL ? { automator } : {}) });
    const reload = view === "model" ? usage.reload : calls.reload;
    const roleOptions = useRoleOptions((r) => ({ key: r.name, label: roleLabel(r.name) }));
    const automatorOptions = useAutomatorOptions(automator === ALL ? "" : automator);
    const report = usage.data;
    const totals = report?.total;
    const prompt = promptTokens(totals);

    const loading = view === "model" ? usage.loading : calls.loading;
    return (
        <LedgerLayout
            scroll
            leading={leading}
            title={t("usage.title")}
            description={t("usage.subtitle")}
            refresh={{ loading, reload }}
            tabs={
                <>
                    <Segmented
                        value={view}
                        options={VIEWS.map((v) => ({ value: v.value, label: t(v.label) }))}
                        onChange={(next) => {
                            setView(next);
                            setSource("*");
                        }}
                        ariaLabel={t("usage.view")}
                    />
                    <Segmented
                        value={range}
                        options={USAGE_RANGES.map((r) => ({ value: r.value, label: t(r.label) }))}
                        onChange={setRange}
                        ariaLabel={t("usage.range")}
                    />
                </>
            }
            organizationFilter={
                workspaceID ? null : (
                    <WorkspaceFilter
                        label={t("usage.workspace")}
                        value={workspace === ALL ? "" : workspace}
                        onChange={(v) => setWorkspace(v || ALL)}
                    />
                )
            }
            filters={
                <>
                    <FilterSearchSelect
                        label={t("settings.roles")}
                        value={role === ALL ? "" : role}
                        valueLabel={role === ALL ? undefined : roleLabel(role)}
                        onChange={(v) => setRole(v || ALL)}
                        {...roleOptions}
                    />
                    {view !== "model" ? (
                        <>
                            <FilterSearchSelect
                                label={t("settings.automators")}
                                value={automator === ALL ? "" : automator}
                                onChange={(v) => setAutomator(v || ALL)}
                                {...automatorOptions}
                            />
                            <FilterSelect
                                label={t("settings.calls.source")}
                                value={source === "*" ? "" : source}
                                onChange={(v) => setSource(v || "*")}
                                options={callSourceOptions(calls.data ?? undefined, view, t)}
                            />
                        </>
                    ) : null}
                </>
            }
        >
            <div className="@container flex min-w-0 flex-col gap-5">
                {view !== "model" ? (
                    <>
                        {calls.error ? <InlineError message={calls.error} onRetry={calls.reload} /> : null}
                        <ToolCallsView
                            key={view}
                            view={view}
                            report={calls.data ?? undefined}
                            loading={calls.loading}
                            source={source}
                            onClearSource={() => setSource("*")}
                        />
                    </>
                ) : null}

                {view === "model" ? (
                    <>
                        {usage.error ? <InlineError message={usage.error} onRetry={usage.reload} /> : null}

                        <Bands variant="cards">
                            <BandColumns cols={5} narrow={2}>
                                <Readout
                                    icon={Activity}
                                    label={t("usage.requests")}
                                    value={formatCompact(totals?.requests ?? 0)}
                                    loading={usage.loading && !report}
                                />
                                <Readout
                                    icon={LogIn}
                                    label={t("usage.input")}
                                    value={formatTokens(totals?.input_tokens ?? 0)}
                                    loading={usage.loading && !report}
                                />
                                <Readout
                                    icon={DatabaseZap}
                                    label={t("usage.cacheRead")}
                                    value={formatTokens(totals?.cached_input_tokens ?? 0)}
                                    sub={t("usage.hitRate", {
                                        rate: prompt
                                            ? formatPercent((totals?.cached_input_tokens ?? 0) / prompt, 1)
                                            : EMPTY_TEXT,
                                    })}
                                    loading={usage.loading && !report}
                                />
                                <Readout
                                    icon={DatabaseBackup}
                                    label={t("usage.cacheWrite")}
                                    value={formatTokens(totals?.cache_creation_input_tokens ?? 0)}
                                    loading={usage.loading && !report}
                                />
                                <Readout
                                    icon={LogOut}
                                    label={t("usage.output")}
                                    value={formatTokens(totals?.output_tokens ?? 0)}
                                    sub={
                                        totals?.reasoning_output_tokens
                                            ? t("usage.reasoning", {
                                                  tokens: formatTokens(totals.reasoning_output_tokens),
                                              })
                                            : undefined
                                    }
                                    loading={usage.loading && !report}
                                />
                            </BandColumns>

                            <Band
                                title={t("usage.tokenUsage")}
                                aside={<BandAside>{t("usage.last", { range: t(spec.label) })}</BandAside>}
                            >
                                {report && report.total.requests > 0 ? (
                                    <TokenUsageBody report={report} hourly={Boolean(spec.hourly)} />
                                ) : (
                                    <BandEmpty loading={usage.loading && !report}>{t("usage.none")}</BandEmpty>
                                )}
                            </Band>
                        </Bands>

                        <GroupTable
                            title={t("usage.byModel")}
                            rows={report?.by_model ?? []}
                            total={allTokens(totals)}
                            loading={usage.loading && !report}
                            name={(m) => (
                                <span className="truncate font-mono text-xs">{m.model || t("usage.unlabeled")}</span>
                            )}
                        />
                        <GroupTable
                            title={t("usage.byRole")}
                            rows={report?.by_role ?? []}
                            total={allTokens(totals)}
                            loading={usage.loading && !report}
                            name={(r) => (
                                <span className="truncate" title={r.role}>
                                    {roleLabel(r.role)}
                                </span>
                            )}
                        />
                    </>
                ) : null}
            </div>
        </LedgerLayout>
    );
}

function GroupTable<T extends AgentUsageSummary>({
    title,
    rows,
    total,
    loading,
    name,
}: {
    title: string;
    rows: T[];
    total: number;
    loading: boolean;
    name: (row: T) => React.ReactNode;
}) {
    const t = useT();
    const cols: { label: string; value: (r: T) => number; hide: string }[] = [
        { label: t("usage.requests"), value: (r) => r.requests, hide: "@max-lg:hidden" },
        { label: t("usage.input"), value: (r) => r.input_tokens, hide: "@max-lg:hidden" },
        { label: t("usage.cacheRead"), value: (r) => r.cached_input_tokens, hide: "@max-3xl:hidden" },
        { label: t("usage.cacheWrite"), value: (r) => r.cache_creation_input_tokens, hide: "@max-3xl:hidden" },
        { label: t("usage.output"), value: (r) => r.output_tokens, hide: "@max-lg:hidden" },
    ];
    return (
        <section className="flex min-w-0 flex-col gap-1 border-t border-border pt-6">
            <div
                className={cn(
                    "flex min-h-8 items-center gap-3 text-xs text-muted-foreground",
                    rows.length && "border-b border-border",
                )}
            >
                <h2 className="min-w-0 flex-1 text-sm font-medium text-foreground">{title}</h2>
                {rows.length ? (
                    <>
                        {cols.map((c) => (
                            <span key={c.label} className={cn("min-w-20 text-right", c.hide)}>
                                {c.label}
                            </span>
                        ))}
                        <span className="w-12 text-right">{t("usage.share")}</span>
                    </>
                ) : null}
            </div>
            {rows.length ? (
                <ul>
                    {rows.map((r, i) => (
                        <li
                            // biome-ignore lint/suspicious/noArrayIndexKey: 行是每次渲染重新生成的展示数据, 没有稳定 id
                            key={i}
                            className="flex items-center gap-3 border-t border-border-subtle py-2 text-sm select-text first:border-t-0"
                        >
                            <span className="flex min-w-0 flex-1">{name(r)}</span>
                            {cols.map((c) => (
                                <span key={c.label} className={cn("min-w-20 text-right text-xs tabular-nums", c.hide)}>
                                    {formatTokens(c.value(r))}
                                </span>
                            ))}
                            <span className="w-12 text-right text-xs text-subtle-foreground tabular-nums">
                                {total ? formatPercent(allTokens(r) / total) : EMPTY_TEXT}
                            </span>
                        </li>
                    ))}
                </ul>
            ) : (
                <BandEmpty loading={loading}>{t("usage.none")}</BandEmpty>
            )}
        </section>
    );
}
