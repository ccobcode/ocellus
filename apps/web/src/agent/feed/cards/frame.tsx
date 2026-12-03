import type * as React from "react";
import { cn } from "@ocellus/design";

export const cardSummary = "min-w-0 truncate text-muted-foreground";

/** 断链工具 (tool) 卡片外框; bare 交由正文自管内边距. */
export function CardFrame({
    icon,
    name,
    danger = false,
    summary,
    meta,
    actions,
    bare = false,
    children,
}: {
    icon: React.ReactNode;
    name: string;
    danger?: boolean;
    summary?: React.ReactNode;
    meta?: React.ReactNode;
    actions?: React.ReactNode;
    bare?: boolean;
    children?: React.ReactNode;
}) {
    return (
        <div>
            <div className="flex h-7 items-center gap-2 text-sm">
                <span className="grid size-3.5 shrink-0 place-items-center">{icon}</span>
                <span className={cn("shrink-0 font-mono text-xs font-medium", danger && "text-danger")}>{name}</span>
                {summary}
                <span className="flex-1" />
                {meta}
                {actions}
            </div>
            {children ? (
                <div
                    className={cn(
                        "ml-[6.5px] min-w-0 border-l border-border [contain:inline-size]",
                        !bare && "py-1 pr-3 pl-3",
                    )}
                >
                    {children}
                </div>
            ) : null}
        </div>
    );
}
