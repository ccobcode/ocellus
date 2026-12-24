import { EMPTY_TEXT } from "../i18n.js";
import { ChevronRight, type LucideIcon } from "lucide-react";
import type * as React from "react";
import { DesignLink } from "../provider.js";
import { cn } from "../utils.js";

/** 页面分区容器：ruled（顶部分隔线），cards（卡片），plain（留白分隔）；尺寸见 styles/base.css 的 Bands 节。 */
export function Bands({
    variant = "ruled",
    className,
    children,
}: {
    variant?: "ruled" | "cards" | "plain";
    className?: string;
    children: React.ReactNode;
}) {
    return (
        <div data-bands={variant === "ruled" ? "" : variant} className={cn("min-w-0", className)}>
            {children}
        </div>
    );
}

/** 并排多栏容器：宽屏 cols 栏，窄屏折为 narrow 栏（样式见 styles/base.css）。 */
export function BandColumns({
    cols,
    narrow = 1,
    className,
    children,
}: {
    cols: 2 | 3 | 4 | 5;
    narrow?: 1 | 2;
    className?: string;
    children: React.ReactNode;
}) {
    const mid = cols === 2 ? narrow : cols === 3 ? 3 : 2;
    return (
        <div data-band-columns="" data-narrow={narrow} data-mid={mid} data-wide={cols} className={className}>
            {children}
        </div>
    );
}

/**
 * 一段：段头（标题、旁注与右侧操作）、标题下的说明 note 与段身。段身为空时只留段头与说明；
 * 页内唯一一段与页头同名时省略标题，说明顶替标题的位置。
 */
export function Band({
    title,
    icon,
    aside,
    note,
    href,
    actions,
    className,
    children,
    ...rest
}: {
    title?: string;
    icon?: React.ReactNode;
    aside?: React.ReactNode;
    note?: React.ReactNode;
    href?: string;
    actions?: React.ReactNode;
    className?: string;
    children?: React.ReactNode;
} & Omit<React.HTMLAttributes<HTMLElement>, "title">) {
    const about = note ? (
        <p data-band-note="" className={cn("min-w-0 text-xs text-muted-foreground", title && "-mt-2")}>
            {note}
        </p>
    ) : null;
    return (
        <section data-band="" className={cn("flex min-w-0 flex-col gap-3", className)} {...rest}>
            {title || actions ? (
                <header data-band-head="" className="flex min-h-7 items-center gap-3">
                    {icon}
                    {title ? (
                        <h2 className="flex min-w-0 items-baseline gap-2.5 text-sm font-medium text-foreground">
                            {href ? (
                                <DesignLink
                                    href={href}
                                    className="group/title focus-ring -mx-1 inline-flex items-center gap-0.5 rounded-sm px-1"
                                >
                                    {title}
                                    <ChevronRight
                                        aria-hidden
                                        className="size-3.5 text-subtle-foreground transition-transform group-hover/title:translate-x-0.5 group-hover/title:text-foreground"
                                    />
                                </DesignLink>
                            ) : (
                                title
                            )}
                            {aside}
                        </h2>
                    ) : (
                        about
                    )}
                    {actions && <div className="ml-auto flex shrink-0 items-center gap-1">{actions}</div>}
                </header>
            ) : null}
            {title || !actions ? about : null}
            {children ? (
                <div data-band-body="" className="flex min-w-0 flex-col gap-3">
                    {children}
                </div>
            ) : null}
        </section>
    );
}

export function BandAside({ children, className }: { children: React.ReactNode; className?: string }) {
    return <span className={cn("text-xs font-normal tabular-nums text-muted-foreground", className)}>{children}</span>;
}

/** 指标读数块；sub 放不下时折行而不截断（事实用 ListLineFacts wrap），empty 置淡墨并保留 sub 占位行高，loading 渲染等高骨架线。 */
export function Readout({
    label,
    icon: Icon,
    value,
    sub,
    glyph,
    live = false,
    empty = false,
    title,
    href,
    loading,
    className,
}: {
    label: string;
    icon?: LucideIcon;
    value?: React.ReactNode;
    sub?: React.ReactNode;
    glyph?: React.ReactNode;
    live?: boolean;
    empty?: boolean;
    title?: string;
    href?: string;
    loading?: boolean;
    className?: string;
}) {
    const body = (
        <>
            <span
                className={cn(
                    "flex items-center gap-1.5 text-xs text-muted-foreground",
                    href && "transition-colors group-hover:text-foreground",
                )}
            >
                {Icon ? <Icon aria-hidden className="size-3.5 shrink-0 text-brand" /> : null}
                {label}
            </span>
            {loading ? (
                <span className="relative text-3xl leading-8 font-medium" aria-busy="true">
                    <span className="invisible">0</span>
                    <span className="skeleton absolute bottom-1.5 left-0 h-2.5 w-16" />
                </span>
            ) : (
                <span
                    className={cn(
                        "flex items-center gap-2.5 text-3xl leading-8 font-medium tracking-tight tabular-nums",
                        live ? "text-live" : empty ? "text-muted-foreground" : "text-foreground",
                    )}
                >
                    {value ?? EMPTY_TEXT}
                    {glyph}
                </span>
            )}
            {sub !== undefined ? (
                loading ? (
                    <span className="relative text-xs">
                        <span className="invisible">0</span>
                        <span className="skeleton absolute top-1/2 left-0 h-1.5 w-24 -translate-y-1/2" />
                    </span>
                ) : empty || sub === null || sub === "" ? (
                    <span aria-hidden className="invisible text-xs">
                        0
                    </span>
                ) : (
                    <span className="min-w-0 text-xs tabular-nums break-words text-muted-foreground">{sub}</span>
                )
            ) : null}
        </>
    );
    const cls = cn("flex min-w-0 flex-col gap-1.5", className);
    return href ? (
        <DesignLink
            href={href}
            title={title}
            data-readout=""
            className={cn("group focus-ring transition-opacity active:opacity-70", cls)}
        >
            {body}
        </DesignLink>
    ) : (
        <div data-readout="" title={title} className={cls}>
            {body}
        </div>
    );
}
