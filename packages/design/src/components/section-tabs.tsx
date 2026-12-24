import * as React from "react";
import { formatNumber } from "../i18n.js";
import { DesignLink } from "../provider.js";
import { CountBadge } from "../ui/badge.js";
import { cn } from "../utils.js";
import { pageTitle } from "./bits.js";
import { LiveEye } from "./eye.js";

export interface SectionTab {
    key: string;
    href: string;
    label: React.ReactNode;
    badge?: { value: number | string; tone: "live" | "warning" | "danger"; hint: string };
    /** 其下记录的数量，为 0 时不显示；hint 说明数的是什么。 */
    count?: { value: number; hint: string };
    /** 正在运行：标签后亮起眼睛，值为其说明。 */
    live?: string;
}

/**
 * 一行链接，每项各有地址；放不下时横向滚动，当前项总在可见范围内。
 * 缺省为同组页面，由 PageHeader 当作标题；bar 为顶栏下的标签行。
 */
export function SectionTabs({
    label,
    tabs,
    current,
    bar = false,
}: {
    label: string;
    tabs: SectionTab[];
    current: string;
    bar?: boolean;
}) {
    const nav = React.useRef<HTMLElement>(null);
    // 插件标签与数字晚到，会把当前项推出可见范围
    const shape = tabs.map((tab) => [tab.key, tab.count?.value, tab.live, tab.badge?.value].join()).join(";");
    // biome-ignore lint/correctness/useExhaustiveDependencies: 换页或标签变宽时把当前项滚入可见范围
    React.useEffect(() => {
        const el = nav.current?.querySelector<HTMLElement>('[aria-current="page"]');
        if (el && nav.current) nav.current.scrollLeft = el.offsetLeft - (nav.current.clientWidth - el.offsetWidth) / 2;
    }, [current, shape]);
    return (
        <nav
            ref={nav}
            aria-label={label}
            {...{ [bar ? "data-frame-tabs" : "data-section-tabs"]: "" }}
            className={cn(
                "relative flex min-w-0 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden",
                bar ? "h-10 gap-5 px-5" : "h-8 gap-4",
            )}
        >
            {tabs.map((tab) => {
                const on = tab.key === current;
                return (
                    <DesignLink
                        key={tab.key}
                        href={tab.href}
                        aria-current={on ? "page" : undefined}
                        className={cn(
                            "flex shrink-0 items-center gap-1.5 transition-colors focus-ring focus-visible:ring-inset",
                            bar ? "border-b-2 border-transparent text-sm" : cn("rounded-sm", pageTitle),
                            on ? "text-foreground" : "text-muted-foreground hover:text-foreground",
                            on && bar && "border-brand font-medium",
                        )}
                    >
                        {tab.label}
                        {tab.count?.value ? (
                            <span
                                data-tab-count=""
                                title={tab.count.hint}
                                className="text-xs font-normal tabular-nums text-subtle-foreground"
                            >
                                <span aria-hidden>{formatNumber(tab.count.value)}</span>
                                <span className="sr-only">{tab.count.hint}</span>
                            </span>
                        ) : null}
                        {tab.live ? (
                            <span data-tab-live="" title={tab.live} className="inline-flex">
                                <LiveEye size={14} />
                                <span className="sr-only">{tab.live}</span>
                            </span>
                        ) : null}
                        {tab.badge ? (
                            <CountBadge size="sm" variant={tab.badge.tone} title={tab.badge.hint}>
                                <span aria-hidden>{tab.badge.value}</span>
                                <span className="sr-only">{tab.badge.hint}</span>
                            </CountBadge>
                        ) : null}
                    </DesignLink>
                );
            })}
        </nav>
    );
}
