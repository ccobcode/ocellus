import type * as React from "react";
import { DesignLink } from "../provider.js";
import { CountBadge } from "../ui/badge.js";
import { cn } from "../utils.js";

export interface SectionTab {
    key: string;
    href: string;
    label: React.ReactNode;
    badge?: { value: number | string; tone: "live" | "warning" | "danger"; hint: string };
}

/** 页头多页切换导航 (各标签保留独立路由), 传给 PageHeader/LedgerLayout 的 sections. */
export function SectionTabs({ label, tabs, current }: { label: string; tabs: SectionTab[]; current: string }) {
    return (
        <nav
            aria-label={label}
            data-section-tabs=""
            className="flex min-w-0 items-center gap-4 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
        >
            {tabs.map((tab) => {
                const on = tab.key === current;
                return (
                    <DesignLink
                        key={tab.key}
                        href={tab.href}
                        aria-current={on ? "page" : undefined}
                        className={cn(
                            "flex shrink-0 items-center gap-1.5 text-md font-medium transition-colors focus-ring rounded-sm",
                            on ? "text-foreground" : "text-muted-foreground hover:text-foreground",
                        )}
                    >
                        {tab.label}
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
