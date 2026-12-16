import {
    Band,
    BandColumns,
    BandEmpty,
    cn,
    formatAgo,
    formatTimeTZ,
    ListEmpty,
    ListLine,
    ListLineFacts,
    ListLineRow,
    type RiskTick,
    RiskTicks,
    SeverityBadge,
    useNow,
} from "@ocellus/design";
import * as React from "react";
import { useT } from "@/i18n";
import { type Finding, useFindingSummary, useFindingsList } from "@/ocellus/lib/client";

/** 风险刻线最多展示的待处理条数; 汇总计数始终取全量. */
const TICKS = 200;
const LATEST = 5;

/** 待处理风险概览带; organizationID 为 0 时汇总全部组织, 传入 organizationName 时标注所属组织. */
export function RiskBand({
    organizationID = 0,
    organizationName,
    findingHref,
    latestHref,
    emptyAction,
}: {
    organizationID?: number;
    organizationName?: (id: number) => string;
    findingHref: (f: Finding) => string;
    latestHref: string;
    emptyAction?: React.ReactNode;
}) {
    const t = useT();
    const now = useNow();
    const summary = useFindingSummary({ organizationID });
    const openList = useFindingsList({ organizationID, status: "open" }, TICKS);
    const s = summary.data;
    const loading = !s && summary.loading;
    const sev = (k: string) => s?.open[k] ?? 0;
    const critical = sev("critical");
    const open = sev("critical") + sev("high") + sev("medium") + sev("low");
    const quiet = loading || open === 0;
    const items = openList.items;
    const ticks: RiskTick[] = items.map((f) => ({
        key: String(f.id),
        severity: f.severity,
        title: f.title,
        org: organizationName ? organizationName(f.organization_id) : "",
        href: findingHref(f),
    }));
    const latest = items.slice(0, LATEST);

    const seen = React.useRef<ReadonlySet<string> | null>(null);
    const [fresh, setFresh] = React.useState<ReadonlySet<string>>(() => new Set());
    React.useEffect(() => {
        if (openList.loading && items.length === 0) return;
        const keys = new Set(items.map((f) => String(f.id)));
        const prev = seen.current;
        if (prev) {
            const added = [...keys].filter((k) => !prev.has(k));
            if (added.length > 0) setFresh(new Set(added));
        }
        seen.current = keys;
    }, [openList.loading, items]);

    return (
        <BandColumns cols={2}>
            <Band title={t("overview.band.risks")}>
                <div className="flex min-w-0 flex-col gap-3.5">
                    <div className="flex flex-wrap items-end gap-x-3.5 gap-y-1">
                        <span
                            className={cn(
                                "relative text-[60px] leading-[0.9] font-medium tracking-[-0.03em] tabular-nums @xl:text-[72px]",
                                critical === 0 ? "text-muted-foreground" : "text-sev-critical",
                            )}
                        >
                            {loading ? (
                                <>
                                    <span className="invisible">0</span>
                                    <span
                                        aria-busy="true"
                                        className="skeleton absolute inset-x-0 bottom-[0.1em] h-2.5"
                                    />
                                </>
                            ) : (
                                critical
                            )}
                        </span>
                        {quiet ? null : (
                            <span className="flex min-w-0 flex-col gap-1 pb-1">
                                <span
                                    className={cn(
                                        "flex items-center gap-2 text-md font-semibold",
                                        critical === 0 && "text-muted-foreground",
                                    )}
                                >
                                    <i
                                        aria-hidden
                                        className={cn(
                                            "size-[9px] rounded-[2px]",
                                            critical > 0 ? "bg-sev-critical" : "bg-border-strong",
                                        )}
                                    />
                                    {t("overview.criticalLabel")}
                                </span>
                                <ListLineFacts
                                    wrap
                                    className="text-sm leading-5 tabular-nums"
                                    facts={[
                                        t("overview.risk.total", { count: open }),
                                        sev("high") > 0 && t("overview.risk.high", { count: sev("high") }),
                                        sev("medium") > 0 && t("overview.risk.medium", { count: sev("medium") }),
                                        sev("low") > 0 && t("overview.risk.low", { count: sev("low") }),
                                        organizationName &&
                                            (s?.open_organizations ?? 0) > 0 &&
                                            t("overview.risk.organizations", { count: s?.open_organizations ?? 0 }),
                                    ]}
                                />
                            </span>
                        )}
                    </div>
                    {quiet ? null : <RiskTicks items={ticks} counts={s?.open} fresh={fresh} height={64} />}
                </div>
            </Band>

            <Band title={t("overview.band.latestRisks")} href={latestHref}>
                {loading ? (
                    <BandEmpty loading />
                ) : (s?.total ?? 0) === 0 ? (
                    <ListEmpty size="line" kind="never" noun={t("findings.noun")} action={emptyAction} />
                ) : open === 0 ? (
                    <BandEmpty>{t("overview.latest.resolved")}</BandEmpty>
                ) : latest.length === 0 ? (
                    <BandEmpty loading />
                ) : (
                    <ListLine>
                        {latest.map((f) => (
                            <ListLineRow
                                key={f.id}
                                href={findingHref(f)}
                                triggerClassName="py-2"
                                lead={
                                    <SeverityBadge
                                        size="sm"
                                        even
                                        severity={f.severity}
                                        stamp={fresh.has(String(f.id))}
                                    />
                                }
                                title={<span className="block truncate font-normal">{f.title}</span>}
                                meta={
                                    <span className="flex min-w-0 items-center gap-2.5 text-subtle-foreground">
                                        {organizationName ? (
                                            <span className="max-w-40 truncate max-sm:hidden">
                                                {organizationName(f.organization_id)}
                                            </span>
                                        ) : null}
                                        <span title={formatTimeTZ(f.updated_at)}>
                                            {formatAgo(t, f.updated_at, now)}
                                        </span>
                                    </span>
                                }
                            />
                        ))}
                    </ListLine>
                )}
            </Band>
        </BandColumns>
    );
}
