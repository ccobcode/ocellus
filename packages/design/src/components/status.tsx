import { Box, CircleCheck, CircleSlash, FolderOpen, type LucideIcon, Puzzle, User } from "lucide-react";
import { useDesignT } from "../provider.js";
import { Badge, type BadgeProps } from "../ui/badge.js";
import { cn } from "../utils.js";
import { WidestOf } from "./bits.js";

export type Severity = "critical" | "high" | "medium" | "low" | "info";

export function normalizeSeverity(raw?: string | null): Severity {
    const v = (raw ?? "").toLowerCase();
    if (v === "critical" || v === "high" || v === "medium" || v === "low") return v;
    return "info";
}

export function EnabledBadge({
    on,
    labels,
    size,
    title,
    className,
}: {
    on: boolean;
    labels?: [string, string];
    size?: "default" | "sm";
    title?: string;
    className?: string;
}) {
    const t = useDesignT();
    const [onLabel, offLabel] = labels ?? [t("status.enabled"), t("status.disabled")];
    return (
        <Badge
            variant={on ? "success" : "neutral"}
            size={size}
            icon={on ? CircleCheck : CircleSlash}
            title={title}
            className={className}
        >
            {on ? onLabel : offLabel}
        </Badge>
    );
}

export function CategoryTag({ size = "sm", className, children, ...props }: Omit<BadgeProps, "variant">) {
    return (
        <Badge variant="outline" size={size} className={className} {...props}>
            {children}
        </Badge>
    );
}

export type Source = "builtin" | "plugin" | "external" | "user";

const SOURCE: Record<Source, { icon: LucideIcon; label: string }> = {
    builtin: { icon: Box, label: "source.builtin" },
    plugin: { icon: Puzzle, label: "source.plugin" },
    external: { icon: FolderOpen, label: "source.external" },
    user: { icon: User, label: "source.user" },
};

export function SourceTag({
    source,
    name,
    size = "sm",
    className,
}: {
    source: Source;
    name?: string;
    size?: "default" | "sm";
    className?: string;
}) {
    const t = useDesignT();
    const { icon } = SOURCE[source];
    const label = t(SOURCE[source].label);
    return (
        <Badge
            variant="outline"
            size={size}
            icon={icon}
            title={name ? `${label}${t("common.labelSeparator")}${name}` : label}
            className={cn("max-w-32", className)}
        >
            <span className="truncate">{name || label}</span>
        </Badge>
    );
}

/** 极高是实底的印，其余是一个色块加文字，越轻字色越淡。 */
const SEVERITY_STYLE: Record<Severity, { mark?: string; text: string; label: string }> = {
    critical: {
        text: "bg-sev-seal text-white",
        label: "severity.critical",
    },
    high: {
        mark: "bg-sev-high",
        text: "text-foreground",
        label: "severity.high",
    },
    medium: {
        mark: "bg-sev-medium",
        text: "text-foreground",
        label: "severity.medium",
    },
    low: {
        mark: "bg-sev-low",
        text: "text-muted-foreground",
        label: "severity.low",
    },
    info: {
        mark: "bg-border-strong",
        text: "text-muted-foreground",
        label: "severity.info",
    },
};

export const severityLabelKey = (severity?: string | null) => SEVERITY_STYLE[normalizeSeverity(severity)].label;

const sealText = (label: string) => {
    const chars = Array.from(label);
    return chars.length === 2 && /\p{Script=Han}/u.test(label) ? (
        <>
            {chars[0]}
            <br />
            {chars[1]}
        </>
    ) : (
        <span className="text-[9px] tracking-[0.04em] uppercase">{label}</span>
    );
};

const SEAL_INK: Record<Severity, string> = {
    critical: "text-sev-seal",
    high: "text-sev-high",
    medium: "text-sev-medium",
    low: "text-sev-low",
    info: "text-muted-foreground",
};

const SEAL_FONT = '"Songti SC", "STSong", "Noto Serif CJK SC", "Source Han Serif SC", "Noto Serif SC", serif';

/** SVG 噪点遮罩，模拟印泥颗粒质感。 */
const SEAL_GRAIN = `url("data:image/svg+xml,${encodeURIComponent(
    "<svg xmlns='http://www.w3.org/2000/svg' width='64' height='64'><filter id='g'><feTurbulence type='fractalNoise' baseFrequency='0.7' numOctaves='2' seed='11' stitchTiles='stitch'/><feColorMatrix values='0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 -9 6.9'/></filter><rect width='64' height='64' filter='url(#g)'/></svg>",
)}")`;

function Seal({
    raw,
    label,
    title,
    stamp,
    className,
}: {
    raw: string;
    label: string;
    title: string;
    stamp: boolean;
    className?: string;
}) {
    const severity = raw in SEAL_INK ? (raw as Severity) : "info";
    const filled = severity === "critical";
    return (
        <span
            title={title}
            data-seal=""
            className={cn(
                "relative inline-grid size-11 shrink-0 -rotate-[7deg] place-items-center rounded-[4px] border-2 border-current opacity-95",
                SEAL_INK[severity],
                filled && "bg-current",
                stamp && "animate-seal-stamp motion-reduce:animate-none",
                className,
            )}
            style={{ maskImage: SEAL_GRAIN, WebkitMaskImage: SEAL_GRAIN, maskSize: "64px", WebkitMaskSize: "64px" }}
        >
            <span
                aria-hidden
                className={cn(
                    "absolute inset-[2.5px] rounded-[2px] border",
                    filled ? "border-background/70" : "border-current",
                )}
            />
            <span
                className={cn(
                    "relative text-center text-[15px] leading-[1.02] font-black",
                    filled && "text-background",
                )}
                style={{ fontFamily: SEAL_FONT }}
            >
                {sealText(label)}
            </span>
        </span>
    );
}

/** 严重度标签：小号是色块加文字（极高为实底）；even 按最宽级别锁定宽度对齐列，size="lg" 渲染双线大印，stamp 播放盖章动画。 */
export function SeverityBadge({
    severity,
    size,
    stamp = false,
    even = false,
    className,
}: {
    severity?: string | null;
    size?: "default" | "sm" | "lg";
    stamp?: boolean;
    even?: boolean;
    className?: string;
}) {
    const t = useDesignT();
    const raw = (severity ?? "").toLowerCase();
    const known = raw in SEVERITY_STYLE;
    const style = SEVERITY_STYLE[known ? (raw as Severity) : "info"];
    const label = known ? t(style.label) : severity || t("severity.info");
    if (size === "lg") {
        return (
            <Seal
                raw={raw}
                label={label}
                title={t("severity.title", { level: label })}
                stamp={stamp}
                className={className}
            />
        );
    }
    return (
        <span
            title={t("severity.title", { level: label })}
            className={cn(
                "inline-flex w-fit shrink-0 items-center gap-1.5 rounded-[5px] font-medium whitespace-nowrap",
                size === "sm" ? "h-4 text-2xs" : "h-5 text-xs",
                // 色块与间距合计 13px，实底的印左右内边距合计相同，两种写法一样宽
                !style.mark && "px-[6.5px]",
                style.text,
                stamp && "animate-seal-stamp motion-reduce:animate-none",
                className,
            )}
        >
            {style.mark ? <i aria-hidden className={cn("size-[7px] shrink-0 rounded-[2px]", style.mark)} /> : null}
            {even ? (
                <WidestOf
                    align={style.mark ? "start" : "center"}
                    of={Object.values(SEVERITY_STYLE).map((s) => t(s.label))}
                >
                    {label}
                </WidestOf>
            ) : (
                label
            )}
        </span>
    );
}
