import type * as React from "react";
import { DesignLink } from "../provider.js";
import { cn } from "../utils.js";
import { BandEmpty } from "./empty-state.js";

export interface DistributionItem {
    key: string;
    count: number;
}

export function BarList({
    items,
    total,
    hrefFor,
    label,
    emptyText,
    mono,
}: {
    items: DistributionItem[];
    total?: number;
    hrefFor?: (key: string) => string;
    label?: (key: string) => React.ReactNode;
    emptyText: string;
    mono?: boolean;
}) {
    if (items.length === 0) {
        return <BandEmpty>{emptyText}</BandEmpty>;
    }
    const max = Math.max(...items.map((i) => i.count), 1);
    const denom = total ?? items.reduce((sum, i) => sum + i.count, 0);

    return (
        <ul className="-mx-2 flex flex-col">
            {items.map((item) => {
                const pct = (item.count / max) * 100;
                const share = denom > 0 ? ((item.count / denom) * 100).toFixed(1) : "0.0";
                const row = (
                    <>
                        <span className="flex h-5 min-w-0 items-center gap-2 text-sm">
                            <span
                                className={cn("min-w-0 flex-1 truncate", mono && "font-mono")}
                                title={label ? item.key : undefined}
                            >
                                {label ? label(item.key) : item.key}
                            </span>
                            <span className="hidden text-xs tabular-nums text-subtle-foreground group-hover:inline group-focus-visible:inline">
                                {share}%
                            </span>
                            <span className="shrink-0 tabular-nums text-foreground" title={`${item.count} (${share}%)`}>
                                {item.count}
                            </span>
                        </span>
                        <span aria-hidden className="block h-1.5 overflow-hidden rounded-full bg-fill-strong">
                            <span
                                className="block h-full min-w-1.5 rounded-full bg-chart-2"
                                style={{ width: `${pct}%` }}
                            />
                        </span>
                    </>
                );
                const cls = "group flex min-w-0 flex-col gap-1 rounded-md px-2 py-1";
                return (
                    <li key={item.key}>
                        {hrefFor ? (
                            <DesignLink
                                href={hrefFor(item.key)}
                                className={cn(cls, "focus-ring transition-colors hover:bg-fill")}
                            >
                                {row}
                            </DesignLink>
                        ) : (
                            <div className={cls}>{row}</div>
                        )}
                    </li>
                );
            })}
        </ul>
    );
}
