import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { DesignLink } from "../provider.js";
import { cn } from "../utils.js";

export interface SectionTab {
    key: string;
    href: string;
    label: React.ReactNode;
    icon?: LucideIcon;
}

/**
 * 一行标签，每项各有地址。inline 为顶栏之内与名字同排，当前项是墨色；否则是顶栏下自成一行，当前项的图标、文字与下划线同为品牌色，
 * 下划线滑到新的当前项。放不下时横向滚动（滚轮也能滚），还有内容的一侧渐隐，当前项总在可见范围内；放得下时 center 令整行居中。
 */
export function SectionTabs({
    label,
    tabs,
    current,
    inline,
    center,
}: {
    label: string;
    tabs: SectionTab[];
    current: string;
    inline?: boolean;
    center?: boolean;
}) {
    const nav = React.useRef<HTMLElement>(null);
    const shown = React.useRef(false);
    const [line, setLine] = React.useState({ left: 0, width: 0 });

    // biome-ignore lint/correctness/useExhaustiveDependencies: 当前项与各项从文档里读
    React.useLayoutEffect(() => {
        const el = nav.current;
        if (!el) return;
        const on = el.querySelector<HTMLElement>('[aria-current="page"]');
        const links = el.querySelectorAll("a");
        const last = links[links.length - 1];
        const edges = () => {
            el.toggleAttribute("data-more-start", el.scrollLeft > (links[0]?.offsetLeft ?? 0));
            el.toggleAttribute(
                "data-more-end",
                !!last && last.offsetLeft + last.offsetWidth > el.scrollLeft + el.clientWidth + 1,
            );
        };
        const measure = () => {
            const next = { left: on?.offsetLeft ?? 0, width: on?.offsetWidth ?? 0 };
            setLine((was) => (was.left === next.left && was.width === next.width ? was : next));
            edges();
        };
        const wheel = (e: WheelEvent) => {
            if (el.scrollWidth <= el.clientWidth || Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return;
            e.preventDefault();
            el.scrollLeft += e.deltaY;
        };
        // 字体、语言与徽标都会改变标签的宽度，故逐项观察
        const seen = new ResizeObserver(measure);
        for (const box of [el, ...el.children]) seen.observe(box);
        el.addEventListener("scroll", edges, { passive: true });
        el.addEventListener("wheel", wheel, { passive: false });
        measure();
        return () => {
            seen.disconnect();
            el.removeEventListener("scroll", edges);
            el.removeEventListener("wheel", wheel);
        };
    }, [current, tabs.length]);

    // biome-ignore lint/correctness/useExhaustiveDependencies: 换页时把当前项滚入可见范围
    React.useEffect(() => {
        const el = nav.current;
        const on = el?.querySelector<HTMLElement>('[aria-current="page"]');
        if (!el || !on) return;
        const still = !shown.current || window.matchMedia("(prefers-reduced-motion: reduce)").matches;
        shown.current = true;
        el.scrollTo({
            left: on.offsetLeft - (el.clientWidth - on.offsetWidth) / 2,
            behavior: still ? "instant" : "smooth",
        });
    }, [current]);

    return (
        <nav
            ref={nav}
            aria-label={label}
            {...{ [inline ? "data-page-tabs" : "data-frame-tabs"]: "" }}
            className={cn(
                "relative flex min-w-0 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden",
                "data-more-start:mask-l-from-[calc(100%-2rem)] data-more-end:mask-r-from-[calc(100%-2rem)]",
                inline ? "h-full gap-5" : "h-10 gap-4.5 px-5",
                center && "justify-center-safe",
            )}
        >
            {tabs.map(({ key, href, label, icon: Icon }) => {
                const on = key === current;
                return (
                    <DesignLink
                        key={key}
                        href={href}
                        aria-current={on ? "page" : undefined}
                        className={cn(
                            "flex shrink-0 items-center gap-1.5 text-sm transition-colors focus-ring focus-visible:ring-inset",
                            inline
                                ? on
                                    ? "font-medium text-foreground"
                                    : "text-muted-foreground hover:text-foreground"
                                : on
                                  ? "text-brand-text"
                                  : "text-foreground hover:text-brand-text",
                        )}
                    >
                        {Icon ? <Icon aria-hidden className="size-4 shrink-0" /> : null}
                        {label}
                    </DesignLink>
                );
            })}
            {line.width ? (
                <span
                    aria-hidden
                    data-tab-line=""
                    style={line}
                    className={cn(
                        "pointer-events-none absolute bottom-0 h-0.5 transition-[left,width] duration-200",
                        inline ? "bg-foreground" : "bg-brand",
                    )}
                />
            ) : null}
        </nav>
    );
}
