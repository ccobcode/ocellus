import { useDesignT } from "../provider.js";
import { cn } from "../utils.js";
import { type Severity, severityLabelKey } from "./status.js";

const LEVELS: [Severity, string][] = [
    ["critical", "bg-sev-critical"],
    ["high", "bg-sev-high"],
    ["medium", "bg-sev-medium"],
    ["low", "bg-sev-low"],
];

type Counts = Partial<Record<string, number>>;

/** 按等级分段的风险条：段宽按条数，一条都没有时只留空底。 */
export function SeverityBar({ counts, className }: { counts: Counts; className?: string }) {
    return (
        <div
            aria-hidden
            data-severity-bar=""
            className={cn("flex h-1.5 gap-0.5 overflow-hidden rounded-full bg-fill", className)}
        >
            {LEVELS.map(([level, fill]) =>
                counts[level] ? (
                    <i key={level} style={{ flexGrow: counts[level] }} className={cn("min-w-[3px]", fill)} />
                ) : null,
            )}
        </div>
    );
}

/** 风险条的图例：只写有的那几级，色块加条数，等级名在悬停提示与读屏里。 */
export function SeverityLegend({ counts, className }: { counts: Counts; className?: string }) {
    const t = useDesignT();
    return (
        <div data-severity-legend="" className={cn("flex items-center gap-2 text-xs", className)}>
            {LEVELS.map(([level, fill]) => {
                const count = counts[level];
                if (!count) return null;
                const label = t(severityLabelKey(level));
                return (
                    <span
                        key={level}
                        title={`${label} ${count}`}
                        className="inline-flex items-center gap-1 tabular-nums"
                    >
                        <i aria-hidden className={cn("size-[7px] rounded-[2px]", fill)} />
                        <span className="sr-only">{label}</span>
                        {count}
                    </span>
                );
            })}
        </div>
    );
}
