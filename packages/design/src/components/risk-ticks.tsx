import * as React from "react";
import { useDesign } from "../provider.js";
import { cn } from "../utils.js";
import { normalizeSeverity, type Severity, severityLabelKey } from "./status.js";

export interface RiskTick {
    key: string;
    severity: string;
    title: string;
    org: string;
    href?: string;
}

const ORDER: Severity[] = ["critical", "high", "medium", "low", "info"];
const STROKE: Record<Severity, string> = {
    critical: "stroke-sev-critical",
    high: "stroke-sev-high",
    medium: "stroke-sev-medium",
    low: "stroke-sev-low",
    info: "stroke-input",
};
const HEIGHT: Record<Severity, number> = {
    critical: 1,
    high: 0.8,
    medium: 0.6,
    low: 0.42,
    info: 0.3,
};

/** 2xs 字号标签估宽（汉字 12px，其余 7px）。 */
const labelWidth = (text: string) => [...text].reduce((w, ch) => w + (/[\u3000-\u9fff]/.test(ch) ? 12 : 7), 0);

/** 按严重度从左排列的风险刻线图；counts 可覆盖展示总数（默认按 items 计数）。 */
export function RiskTicks({
    items,
    counts: totals,
    fresh,
    height = 56,
    className,
}: {
    items: RiskTick[];
    counts?: Partial<Record<string, number>>;
    fresh?: ReadonlySet<string>;
    height?: number;
    className?: string;
}) {
    const { t, router } = useDesign();
    const ref = React.useRef<HTMLDivElement>(null);
    const [width, setWidth] = React.useState(0);
    const [hover, setHover] = React.useState<number | null>(null);

    React.useEffect(() => {
        const el = ref.current;
        if (!el) return;
        const ro = new ResizeObserver(() => setWidth(el.clientWidth));
        ro.observe(el);
        setWidth(el.clientWidth);
        return () => ro.disconnect();
    }, []);

    const sorted = React.useMemo(
        () =>
            items
                .map((item) => ({ ...item, norm: normalizeSeverity(item.severity) }))
                .toSorted((a, b) => ORDER.indexOf(a.norm) - ORDER.indexOf(b.norm)),
        [items],
    );
    const n = sorted.length;
    const counts = ORDER.map(
        (s) => [s, totals ? (totals[s] ?? 0) : sorted.filter((r) => r.norm === s).length] as const,
    ).filter(([, c]) => c > 0);
    // 刻线间距随条数铺开（3-16px），少量漏洞时不挤在左侧
    const pitch = n > 0 && width > 0 ? Math.max(3, Math.min(16, Math.floor(width / n))) : 0;
    const stroke = pitch >= 6 ? 2 : pitch >= 4 ? 1.5 : 1;
    const at = hover === null ? undefined : sorted[hover];
    const base = n > 0 ? height : 0;

    let lastEnd = Number.NEGATIVE_INFINITY;
    let start = 0;
    // 标签置于对应严重度刻线起点，重叠时按估宽向右避让
    const labels = counts.map(([s, c]) => {
        const w = labelWidth(`${t(severityLabelKey(s))} ${c}`);
        const x = Math.min(Math.max(start * pitch, lastEnd + 10), Math.max(0, width - w));
        start += sorted.filter((r) => r.norm === s).length;
        lastEnd = x + w;
        return { s, c, x };
    });

    const pick = (e: React.PointerEvent<SVGSVGElement>) => {
        if (pitch <= 0) return;
        const i = Math.floor((e.clientX - e.currentTarget.getBoundingClientRect().left) / pitch);
        setHover(i >= 0 && i < n ? i : null);
    };

    return (
        <div ref={ref} className={cn("relative min-w-0", className)} style={{ minHeight: n > 0 ? height + 23 : 1 }}>
            {width > 0 && (
                <>
                    <svg
                        width={width}
                        height={base + 1}
                        role={n > 0 ? "img" : undefined}
                        aria-hidden={n > 0 ? undefined : true}
                        aria-label={
                            n > 0
                                ? counts
                                      .map(([s, c]) => `${t(severityLabelKey(s))} ${c}`)
                                      .join(t("common.listSeparator"))
                                : undefined
                        }
                        className="block overflow-visible"
                        onPointerMove={pick}
                        onPointerLeave={() => setHover(null)}
                    >
                        {sorted.map((r, i) => {
                            const x = i * pitch + stroke / 2;
                            const tick = (
                                <line
                                    x1={x}
                                    x2={x}
                                    y1={height}
                                    y2={height * (1 - HEIGHT[r.norm])}
                                    strokeWidth={stroke}
                                    className={cn(
                                        STROKE[r.norm],
                                        "transition-opacity",
                                        hover !== null && hover !== i && "opacity-40",
                                        fresh?.has(r.key) && "animate-tick-drop motion-reduce:animate-none",
                                    )}
                                />
                            );
                            const href = r.href;
                            if (!href) return <g key={r.key}>{tick}</g>;
                            // 用透明 rect 扩大整列点击热区，聚焦同步触发悬停提示
                            return (
                                <a
                                    key={r.key}
                                    href={href}
                                    aria-label={`${t(severityLabelKey(r.norm))} / ${r.org} / ${r.title}`}
                                    className="cursor-pointer outline-none"
                                    onFocus={() => setHover(i)}
                                    onBlur={() => setHover(null)}
                                    onClick={(e) => {
                                        e.preventDefault();
                                        router.push(href);
                                    }}
                                >
                                    <rect x={i * pitch} y={0} width={pitch} height={height} fill="transparent" />
                                    {tick}
                                </a>
                            );
                        })}
                        <line x1={0} x2={n * pitch} y1={base + 0.5} y2={base + 0.5} className="stroke-border-strong" />
                        <line
                            x1={n * pitch}
                            x2={width}
                            y1={base + 0.5}
                            y2={base + 0.5}
                            strokeDasharray="1 3"
                            className="stroke-border-strong"
                        />
                    </svg>
                    {n > 0 && (
                        <div className="relative mt-1.5 h-4 text-2xs text-muted-foreground">
                            {labels.map(({ s, c, x }) => (
                                <span key={s} className="absolute top-0 whitespace-nowrap" style={{ left: x }}>
                                    {t(severityLabelKey(s))}{" "}
                                    <span className="font-medium tabular-nums text-foreground">{c}</span>
                                </span>
                            ))}
                        </div>
                    )}
                    {at && hover !== null && (
                        <div
                            className="pointer-events-none absolute bottom-[calc(100%+0.5rem)] z-10 w-max max-w-[min(22rem,100%)] rounded-md bg-inverse px-2 py-1 text-xs wrap-break-word text-inverse-foreground"
                            style={
                                hover * pitch < width / 2
                                    ? { left: Math.max(0, hover * pitch - 8) }
                                    : { right: Math.max(0, width - hover * pitch - 8) }
                            }
                        >
                            {`${t(severityLabelKey(at.norm))} / ${at.org} / ${at.title}`}
                        </div>
                    )}
                </>
            )}
        </div>
    );
}
