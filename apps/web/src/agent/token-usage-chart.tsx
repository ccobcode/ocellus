import * as React from "react";
import { EyeGauge } from "@ocellus/design";
import { useT } from "@/i18n";
import { formatTokens } from "@/agent/lib/meta";
import type { AgentUsageReport, AgentUsageSummary } from "@/agent/lib/types";
import { cn, formatPercent } from "@ocellus/design";

/** 柱状图自下而上的堆叠序列与固定图表色序 (--chart-1..4). */
export const SERIES = [
    { key: "cache_read_tokens", label: "chart.series.cacheRead", color: "bg-chart-1" },
    { key: "input_tokens", label: "chart.series.input", color: "bg-chart-2" },
    { key: "cache_write_tokens", label: "chart.series.cacheWrite", color: "bg-chart-3" },
    { key: "output_tokens", label: "chart.series.output", color: "bg-chart-4" },
] as const;

type SeriesKey = (typeof SERIES)[number]["key"];

export const USAGE_RANGES = [
    { value: "24h", label: "chart.range.24h", days: 1, hourly: true },
    { value: "7d", label: "chart.range.7d", days: 7, hourly: false },
    { value: "30d", label: "chart.range.30d", days: 30, hourly: false },
] as const;

export type UsageRange = (typeof USAGE_RANGES)[number]["value"];

export interface Bucket {
    t: number;
    requests: number;
    input_tokens: number;
    cache_write_tokens: number;
    cache_read_tokens: number;
    output_tokens: number;
    reasoning_tokens: number;
}

export const promptTokens = (t?: AgentUsageSummary) => t?.input_tokens ?? 0;
export const allTokens = (t?: AgentUsageSummary) => promptTokens(t) + (t?.output_tokens ?? 0);
export const allBucketTokens = (b: Bucket) =>
    b.input_tokens + b.cache_write_tokens + b.cache_read_tokens + b.output_tokens;

const pad = (n: number) => String(n).padStart(2, "0");
const dayKey = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const hourKey = (d: Date) => `${dayKey(d)} ${pad(d.getHours())}:00`;

function bucket(t: Date, key: string, rows: Map<string, AgentUsageSummary & { bucket: string }>): Bucket {
    const row = rows.get(key);
    const cacheWrite = row?.cache_creation_input_tokens ?? 0;
    const cacheRead = row?.cached_input_tokens ?? 0;
    return {
        t: t.getTime(),
        requests: row?.requests ?? 0,
        input_tokens: Math.max(0, (row?.input_tokens ?? 0) - cacheWrite - cacheRead),
        cache_write_tokens: cacheWrite,
        cache_read_tokens: cacheRead,
        output_tokens: row?.output_tokens ?? 0,
        reasoning_tokens: row?.reasoning_output_tokens ?? 0,
    };
}

/** 补齐时间桶: 服务端只返回有用量的桶, 图表需要连续的轴. */
export function fillSeries(report: AgentUsageReport, hourly: boolean): Bucket[] {
    const to = new Date(report.to);
    const first = report.by_bucket?.[0]?.bucket;
    const from = report.from ? new Date(report.from) : first ? new Date(first) : to;
    const rows = new Map((report.by_bucket ?? []).map((d) => [d.bucket, d]));
    const out: Bucket[] = [];
    const cursor = new Date(from);
    if (hourly) {
        cursor.setMinutes(0, 0, 0);
        while (cursor <= to) {
            out.push(bucket(cursor, hourKey(cursor), rows));
            cursor.setHours(cursor.getHours() + 1);
        }
    } else {
        cursor.setHours(0, 0, 0, 0);
        while (cursor <= to) {
            out.push(bucket(cursor, dayKey(cursor), rows));
            cursor.setDate(cursor.getDate() + 1);
        }
    }
    return out;
}

export function Legend({ totals }: { totals?: Record<SeriesKey, number> }) {
    const t = useT();
    return (
        <span className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground">
            {SERIES.map((s) => (
                <span key={s.key} className="flex items-center gap-1.5">
                    <span className={cn("size-2.5 rounded-xs", s.color)} />
                    {t(s.label)}
                    {totals && (
                        <span
                            className={cn(
                                "tabular-nums",
                                totals[s.key] > 0 ? "text-foreground" : "text-muted-foreground",
                            )}
                        >
                            {formatTokens(totals[s.key])}
                        </span>
                    )}
                </span>
            ))}
        </span>
    );
}

export function niceMax(v: number) {
    if (v <= 0) return 1;
    const p = 10 ** Math.floor(Math.log10(v));
    return ([1, 2, 5, 10].find((m) => m * p >= v) ?? 10) * p;
}

/** 按时间桶绘制堆叠 token 柱状图, 展示峰值标注与悬停明细. */
export function TokenChart({ series, hourly }: { series: Bucket[]; hourly: boolean }) {
    const t = useT();
    const [hover, setHover] = React.useState<number | null>(null);
    const max = niceMax(Math.max(...series.map(allBucketTokens), 1));
    const peak = series.reduce((best, b, i) => (allBucketTokens(b) > allBucketTokens(series[best]) ? i : best), 0);
    const peakTotal = series.length > 0 ? allBucketTokens(series[peak]) : 0;
    const every = hourly ? 6 : series.length > 10 ? 5 : 1;
    const short = (b: Bucket) => {
        const d = new Date(b.t);
        return hourly ? `${pad(d.getHours())}:00` : `${d.getMonth() + 1}/${d.getDate()}`;
    };
    const full = (b: Bucket) => {
        const d = new Date(b.t);
        const date = `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`;
        return hourly ? `${date} ${pad(d.getHours())}:00` : date;
    };
    const h = hover === null ? null : series[hover];

    return (
        // biome-ignore lint/a11y/noStaticElementInteractions: 悬停只用于展示这一时间桶的明细
        <div className="relative" onMouseLeave={() => setHover(null)}>
            <div className="flex">
                <div className="relative mr-2 w-10 shrink-0 text-right text-2xs text-subtle-foreground tabular-nums">
                    {[1, 0.5, 0].map((f) => (
                        <span
                            key={f}
                            className="absolute right-0 -translate-y-1/2"
                            style={{ top: `${(1 - f) * 100}%` }}
                        >
                            {formatTokens(max * f)}
                        </span>
                    ))}
                </div>
                <div className="relative h-52 flex-1">
                    {[0, 0.5, 1].map((f) => (
                        <span
                            key={f}
                            aria-hidden
                            className="absolute inset-x-0 h-px bg-fill-strong"
                            style={{ top: `${f * 100}%` }}
                        />
                    ))}
                    <div role="img" aria-label="tokens" className="absolute inset-0 flex items-end gap-[2px]">
                        {series.map((b, i) => {
                            const parts = SERIES.filter((s) => b[s.key] > 0).toReversed();
                            return (
                                <React.Fragment key={b.t}>
                                    {/* biome-ignore lint/a11y/noStaticElementInteractions: 悬停只用于展示这一时间桶的明细 */}
                                    <div
                                        onMouseEnter={() => setHover(i)}
                                        className={cn(
                                            "flex h-full min-w-0 flex-1 justify-center rounded-t-xs",
                                            hover === i && "bg-fill",
                                        )}
                                    >
                                        <div className="flex h-full w-full max-w-6 flex-col justify-end gap-[2px]">
                                            {parts.map((s, j) => (
                                                <span
                                                    key={s.key}
                                                    className={cn(s.color, j === 0 && "rounded-t-xs")}
                                                    style={{ height: `${(b[s.key] / max) * 100}%` }}
                                                />
                                            ))}
                                        </div>
                                    </div>
                                </React.Fragment>
                            );
                        })}
                    </div>
                    {peakTotal > 0 && series.length > 3 && (
                        <span
                            aria-hidden
                            className="pointer-events-none absolute whitespace-nowrap text-2xs font-medium tabular-nums text-foreground"
                            style={{
                                // 按位置比例左移自身宽度: 居中时对准柱心, 贴边时与绘图区对齐而不越界
                                left: `${((peak + 0.5) / series.length) * 100}%`,
                                translate: `${-((peak + 0.5) / series.length) * 100}% 0`,
                                bottom: `min(calc(${(peakTotal / max) * 100}% + 4px), calc(100% - 14px))`,
                            }}
                        >
                            {t("chart.peak", { value: formatTokens(peakTotal) })}
                        </span>
                    )}
                    {h && hover !== null && (
                        <div
                            className="pointer-events-none absolute top-1 z-10 w-48 rounded-lg bg-popover px-3 py-2 text-xs ring-1 ring-border"
                            style={
                                hover < series.length / 2
                                    ? { left: `calc(${((hover + 1) / series.length) * 100}% + 6px)` }
                                    : { right: `calc(${((series.length - hover) / series.length) * 100}% + 6px)` }
                            }
                        >
                            <div className="mb-1 font-medium">{full(h)}</div>
                            {SERIES.toReversed().map((s) => (
                                <div key={s.key} className="flex items-center gap-1.5">
                                    <span className={cn("size-2 rounded-xs", s.color)} />
                                    <span className="text-muted-foreground">{t(s.label)}</span>
                                    <span className="ml-auto tabular-nums">{formatTokens(h[s.key])}</span>
                                </div>
                            ))}
                            <div className="mt-1 flex border-t border-border-subtle pt-1 text-muted-foreground">
                                {t("chart.requests")}
                                <span className="ml-auto text-foreground tabular-nums">{h.requests}</span>
                            </div>
                        </div>
                    )}
                </div>
            </div>
            <div className="mt-1.5 ml-12 flex min-h-lh gap-[2px] tabular-nums text-2xs text-subtle-foreground">
                {series.map((b, i) => {
                    const last = i === series.length - 1;
                    // 隐藏距末位标签过近的常规刻度以防重叠
                    const tick = i % every === 0 && series.length - 1 - i >= every / 2;
                    return (
                        <span
                            key={b.t}
                            className={cn(
                                "min-w-0 flex-1 overflow-visible whitespace-nowrap",
                                last && "font-medium text-foreground",
                            )}
                        >
                            {last ? t(hourly ? "chart.now" : "chart.today") : tick ? short(b) : ""}
                        </span>
                    );
                })}
            </div>
        </div>
    );
}

export function TokenUsageBody({ report, hourly }: { report: AgentUsageReport; hourly: boolean }) {
    const series = React.useMemo(() => fillSeries(report, hourly), [report, hourly]);
    const totals = React.useMemo(
        () =>
            Object.fromEntries(SERIES.map((s) => [s.key, series.reduce((sum, b) => sum + b[s.key], 0)])) as Record<
                SeriesKey,
                number
            >,
        [series],
    );
    return (
        <>
            <div className="mb-3 flex min-h-10 flex-wrap items-center justify-between gap-x-4 gap-y-2">
                <Legend totals={totals} />
                <CacheHit total={report.total} />
            </div>
            <TokenChart series={series} hourly={hourly} />
        </>
    );
}

function CacheHit({ total }: { total: AgentUsageSummary }) {
    const t = useT();
    const input = total.input_tokens ?? 0;
    if (input <= 0) return null;
    const hit = (total.cached_input_tokens ?? 0) / input;
    const pct = formatPercent(hit);
    return (
        <span className="flex shrink-0 items-center gap-2.5">
            <EyeGauge value={hit} size={40} label={t("chart.cacheHitPct", { pct })} className="text-brand" />
            <span className="flex flex-col">
                <span className="text-md font-medium tabular-nums text-foreground">{pct}</span>
                <span className="text-xs text-muted-foreground">{t("chart.cacheHit")}</span>
            </span>
        </span>
    );
}
