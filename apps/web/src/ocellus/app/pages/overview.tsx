import {
    Band,
    BandAside,
    BandColumns,
    BandEmpty,
    Bands,
    BarList,
    ClosedEye,
    cn,
    EmptyAction,
    formatNumber,
    HeaderAction,
    InlineError,
    ListEmpty,
    ListLineFacts,
    LiveEye,
    PageHeader,
    page,
    Readout,
} from "@ocellus/design";
import { Boxes, Building2, Coins, Plus, SquareTerminal } from "lucide-react";
import * as React from "react";
import { useWorkspaceNameOf } from "@/agent";
import { useSessions, useUsage } from "@/agent/lib/client";
import { formatTokens } from "@/agent/lib/meta";
import { TokenUsageBody } from "@/agent/token-usage-chart";
import { useLocale, useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import type { Organization } from "@/lib/types";
import { recordHref } from "@/ocellus/app/places";
import { dslQuote } from "@/ocellus/components/asset-kit";
import { RiskBand } from "@/ocellus/components/risk-band";
import { type OverviewData, useFindingSummary } from "@/ocellus/lib/client";

const TOKEN_WINDOWS = [
    { days: "1", label: "overview.window.24h" },
    { days: "7", label: "overview.window.7d" },
    { days: "30", label: "overview.window.30d" },
] as const;

export function OverviewPage({
    overview,
    organizations,
    loading,
    error,
    onReload,
    onOpenCreate,
}: {
    overview: OverviewData | null;
    organizations: Organization[];
    loading: boolean;
    error: string | null;
    onReload: () => void;
    onOpenCreate: () => void;
}) {
    const t = useT();
    const names = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);
    const organizationName = (id: number) => names.get(id) ?? `#${id}`;

    const [windowDays, setWindowDays] = React.useState<"1" | "7" | "30">("1");
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const usage = useUsage({ days: windowDays, tz, ...(windowDays === "1" ? { bucket: "hour" as const } : {}) });
    const running = useSessions({
        top_level: true,
        status: ["running"],
        limit: 500,
    });

    const affected = useFindingSummary({}).data?.open_organizations ?? 0;
    const organizationCount = overview?.counts.organizations ?? organizations.length;

    const stats = overview?.asset_stats;
    const statLoading = loading && !overview;
    const assetTotal = stats ? stats.hosts + stats.endpoints + stats.sites : 0;
    const assetSub = (
        <ListLineFacts
            wrap
            facts={[
                stats?.hosts ? t("stat.assets.hosts", { count: stats.hosts }) : null,
                stats?.endpoints ? t("stat.assets.endpoints", { count: stats.endpoints }) : null,
                stats?.sites ? t("stat.assets.sites", { count: stats.sites }) : null,
            ]}
        />
    );
    const facets = stats ? [stats.top_ports, stats.top_protocols, stats.top_technologies, stats.top_countries] : [];

    const total = usage.data?.total;
    const tokens = total ? total.input_tokens + total.output_tokens : 0;
    const tokenReadoutLabel =
        windowDays === "7"
            ? t("overview.readout.tokens7d")
            : windowDays === "30"
              ? t("overview.readout.tokens30d")
              : t("overview.readout.tokens");
    // 区间切换器一直在（有组织时）：选中区间没有用量也能直接换到别的区间，不因数据有无出现又消失
    const showWindowSwitch = organizationCount > 0 && !statLoading;
    const runningItems = running.data?.items ?? [];
    const runningCount = running.data?.total ?? 0;
    // 读数卡都能点进去：一个运行中的会话直接打开它，同在一个组织打开该组织的会话，不在组织里的进全局会话外框，分散在多处的进组织页
    const runningSpaces = [...new Set(runningItems.map((s) => s.workspace_id))];
    // 规则编写会话所在的平台工作空间不在组织目录里
    const spaceName = useWorkspaceNameOf(runningSpaces, organizations);
    const runningHref =
        runningItems.length === 1
            ? sessionHref(runningItems[0].id)
            : runningSpaces.length === 1
              ? sessionHref(0, organizations.some((o) => o.id === runningSpaces[0]) ? runningSpaces[0] : 0)
              : runningSpaces.length > 1
                ? "/organizations"
                : undefined;

    return (
        <div className={cn(page, "gap-8")}>
            <PageHeader
                title={t("overview.title")}
                description={t("overview.subtitle")}
                actions={
                    <HeaderAction icon={Plus} primary onClick={onOpenCreate}>
                        {t("organizations.create")}
                    </HeaderAction>
                }
            />

            {error ? <InlineError message={error} onRetry={onReload} /> : null}

            <Bands variant="cards">
                <BandColumns cols={4} narrow={2}>
                    <Readout
                        icon={Building2}
                        label={t("stat.organizations")}
                        value={organizationCount}
                        empty={organizationCount === 0}
                        sub={affected > 0 ? t("overview.readout.atRisk", { count: affected }) : ""}
                        href="/organizations"
                        loading={statLoading}
                    />
                    <Readout
                        icon={Boxes}
                        label={t("stat.assets")}
                        value={formatNumber(assetTotal)}
                        empty={assetTotal === 0}
                        sub={assetSub}
                        href="/assets"
                        loading={statLoading}
                    />
                    <Readout
                        icon={SquareTerminal}
                        label={t("overview.readout.running")}
                        value={runningCount}
                        empty={runningCount === 0}
                        glyph={runningCount > 0 ? <LiveEye size={22} /> : <ClosedEye className="size-5" />}
                        sub={<RunningWhere names={runningSpaces.map(spaceName)} />}
                        href={runningHref}
                        loading={running.loading && !running.data}
                    />
                    <Readout
                        icon={Coins}
                        label={tokenReadoutLabel}
                        value={formatTokens(tokens)}
                        empty={tokens === 0}
                        sub={
                            <ListLineFacts
                                wrap
                                facts={[
                                    total?.input_tokens
                                        ? t("overview.readout.tokensIn", { count: formatTokens(total.input_tokens) })
                                        : null,
                                    total?.output_tokens
                                        ? t("overview.readout.tokensOut", { count: formatTokens(total.output_tokens) })
                                        : null,
                                    total?.requests
                                        ? t("overview.readout.requests", { count: formatNumber(total.requests) })
                                        : null,
                                ]}
                            />
                        }
                        href="/usage"
                        loading={usage.loading && !usage.data}
                    />
                </BandColumns>

                <RiskBand
                    organizationName={organizationName}
                    findingHref={(f) => recordHref("finding", f.id, f.organization_id)}
                    latestHref="/findings"
                    emptyAction={
                        organizationCount === 0 ? (
                            <EmptyAction onClick={onOpenCreate}>{t("organizations.create")}</EmptyAction>
                        ) : undefined
                    }
                />

                <Band
                    title={t("overview.band.tokens")}
                    href="/usage"
                    aside={tokens > 0 ? <Total value={formatTokens(tokens)} /> : null}
                    actions={
                        showWindowSwitch
                            ? TOKEN_WINDOWS.map((w) => {
                                  const active = windowDays === w.days;
                                  return (
                                      <button
                                          key={w.days}
                                          type="button"
                                          aria-pressed={active}
                                          onClick={() => setWindowDays(w.days)}
                                          className={cn(
                                              "focus-ring cursor-pointer rounded-xs px-1 text-xs leading-none tabular-nums transition-colors last:-mr-1",
                                              active
                                                  ? "font-medium text-foreground underline decoration-foreground/60 underline-offset-4"
                                                  : "text-muted-foreground hover:text-foreground",
                                          )}
                                      >
                                          {t(w.label)}
                                      </button>
                                  );
                              })
                            : null
                    }
                >
                    {usage.error && !usage.data ? (
                        <ListEmpty size="line" kind="error" message={usage.error} onRetry={usage.reload} />
                    ) : !usage.data ? (
                        <BandEmpty loading />
                    ) : usage.data.total.requests === 0 ? (
                        <BandEmpty>{t("usage.none")}</BandEmpty>
                    ) : (
                        <TokenUsageBody report={usage.data} hourly={windowDays === "1"} />
                    )}
                </Band>

                <Band
                    title={t("overview.band.assetDist")}
                    href="/assets"
                    aside={assetTotal > 0 ? <BandAside className="max-sm:hidden">{assetSub}</BandAside> : null}
                >
                    {statLoading ? (
                        <BandEmpty loading />
                    ) : facets.every((d) => d.items.length === 0) ? (
                        <ListEmpty
                            size="line"
                            kind="never"
                            noun={t("assets.noun")}
                            action={<EmptyAction href="/hosts">{t("hosts.add")}</EmptyAction>}
                        />
                    ) : (
                        <BandColumns cols={4}>
                            <Facet title={t("overview.facet.ports")} scope={t("overview.facet.byEndpoint")}>
                                <BarList
                                    items={stats?.top_ports.items ?? []}
                                    total={stats?.top_ports.total ?? 0}
                                    mono
                                    emptyText={t("list.never", {
                                        noun: t("overview.facet.noun"),
                                    })}
                                    hrefFor={(k) => `/assets?q=${encodeURIComponent(`host.port=${k}`)}`}
                                />
                            </Facet>
                            <Facet title={t("overview.facet.protocols")} scope={t("overview.facet.byEndpoint")}>
                                <BarList
                                    items={stats?.top_protocols.items ?? []}
                                    total={stats?.top_protocols.total ?? 0}
                                    mono
                                    emptyText={t("list.never", {
                                        noun: t("overview.facet.noun"),
                                    })}
                                    hrefFor={(k) =>
                                        `/assets?q=${encodeURIComponent(`service.protocol==${dslQuote(k)}`)}`
                                    }
                                />
                            </Facet>
                            <Facet title={t("overview.facet.tech")} scope={t("overview.facet.byEndpointSite")}>
                                <BarList
                                    items={stats?.top_technologies.items ?? []}
                                    total={stats?.top_technologies.total ?? 0}
                                    emptyText={t("list.never", {
                                        noun: t("overview.facet.noun"),
                                    })}
                                    hrefFor={(k) => `/assets?q=${encodeURIComponent(`service.app==${dslQuote(k)}`)}`}
                                />
                            </Facet>
                            <Facet title={t("overview.facet.countries")} scope={t("overview.facet.byEndpoint")}>
                                <BarList
                                    items={stats?.top_countries.items ?? []}
                                    total={stats?.top_countries.total ?? 0}
                                    label={(k) => <Region code={k} />}
                                    emptyText={t("list.never", {
                                        noun: t("overview.facet.noun"),
                                    })}
                                    hrefFor={(k) => `/assets?q=${encodeURIComponent(`host.country==${dslQuote(k)}`)}`}
                                />
                            </Facet>
                        </BandColumns>
                    )}
                </Band>
            </Bands>
        </div>
    );
}

/** 会话在哪些组织运行：只占一行，写出第一个与其余的个数，悬停看全部，组织再多也不撑高读数卡。 */
function RunningWhere({ names }: { names: string[] }) {
    const t = useT();
    if (names.length === 0) return null;
    return (
        <span data-running-where="" title={names.join(" · ")} className="flex min-w-0 gap-1.5 leading-4">
            <span className="truncate">{names[0]}</span>
            {names.length > 1 ? (
                <span className="shrink-0">{t("overview.readout.runningMore", { count: names.length - 1 })}</span>
            ) : null}
        </span>
    );
}

function Total({ value }: { value: React.ReactNode }) {
    return (
        <span className="text-2xl leading-none font-medium tracking-tight tabular-nums text-foreground">{value}</span>
    );
}

function Facet({ title, scope, children }: { title: string; scope: string; children: React.ReactNode }) {
    return (
        <section className="flex min-w-0 flex-col gap-2">
            <h3 className="flex items-baseline gap-1.5 text-xs text-muted-foreground">
                <span className="text-sm font-semibold text-foreground">{title}</span>
                {scope}
            </h3>
            {children}
        </section>
    );
}

function Region({ code }: { code: string }) {
    const locale = useLocale();
    let name = code;
    try {
        name = new Intl.DisplayNames([locale], { type: "region" }).of(code) ?? code;
    } catch {
        // 无法识别的区域代码回退原样展示
    }
    return (
        <>
            {name}
            {name !== code ? <span className="ml-1.5 font-mono text-xs text-subtle-foreground">{code}</span> : null}
        </>
    );
}
