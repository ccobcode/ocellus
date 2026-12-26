import * as React from "react";
import { DesignLink } from "../provider.js";
import { cn } from "../utils.js";

export interface SectionTab {
    key: string;
    href: string;
    label: React.ReactNode;
}

/** 一行标签，每项各有地址；放不下时横向滚动，当前项总在可见范围内。inline 为顶栏之内与名字同排，否则是顶栏下自成一行。 */
export function SectionTabs({
    label,
    tabs,
    current,
    inline,
}: {
    label: string;
    tabs: SectionTab[];
    current: string;
    inline?: boolean;
}) {
    const nav = React.useRef<HTMLElement>(null);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 换页时把当前项滚入可见范围
    React.useEffect(() => {
        const el = nav.current?.querySelector<HTMLElement>('[aria-current="page"]');
        if (el && nav.current) nav.current.scrollLeft = el.offsetLeft - (nav.current.clientWidth - el.offsetWidth) / 2;
    }, [current]);
    return (
        <nav
            ref={nav}
            aria-label={label}
            {...{ [inline ? "data-page-tabs" : "data-frame-tabs"]: "" }}
            className={cn(
                "relative flex min-w-0 gap-5 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden",
                inline ? "h-full" : "h-10 px-5",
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
                            "flex shrink-0 items-center border-y-2 border-transparent text-sm transition-colors focus-ring focus-visible:ring-inset",
                            on
                                ? "border-b-foreground font-medium text-foreground"
                                : "text-muted-foreground hover:text-foreground",
                        )}
                    >
                        {tab.label}
                    </DesignLink>
                );
            })}
        </nav>
    );
}
