import { ChevronRight } from "lucide-react";
import * as React from "react";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@ocellus/design";
import { cn, stripAnsi } from "@ocellus/design";

/** 展开或收起前将触发元素设为阅读锚点以稳定滚动位置. */
export const HoldContext = React.createContext<(el: Element) => void>(() => {});

export const InChain = React.createContext(false);

export const LiveOutputs = React.createContext<Record<string, string>>({});

export function firstLine(text: string): string {
    const line =
        stripAnsi(text)
            .split("\n")
            .find((l) => l.trim()) ?? "";
    return line.replace(/^[\s#>*+-]+/, "").replaceAll("**", "");
}

export function Parts({ parts, className }: { parts: string[]; className?: string }) {
    return (
        <>
            {parts.filter(Boolean).map((part, i) => (
                <span key={part} className={cn(i > 0 && "ml-3", className)}>
                    {part}
                </span>
            ))}
        </>
    );
}

export function Tally({ items, after = false }: { items: { name: string; count: number }[]; after?: boolean }) {
    return (
        <>
            {items.map((item, i) => (
                <span key={item.name} className={cn((after || i > 0) && "ml-3")}>
                    {item.name}
                    {item.count > 1 ? <span className="ml-1 text-subtle-foreground">×{item.count}</span> : null}
                </span>
            ))}
        </>
    );
}

/** 保持空格子基线, 防止基线对齐网格抖动. */
const NBSP = "\u00a0";

export function RowDot() {
    return <span aria-hidden className="size-1.5 rounded-full bg-border-strong" />;
}

/** 可折叠时间线行 (工具步骤, 状态行与提示共用); 链内以竖线串联相邻折叠行, openSummary 控制展开后摘要去留. */
export function FeedRow({
    glyph,
    name,
    mono = false,
    summary = "",
    meta = "",
    danger = false,
    title,
    openSummary = "hide",
    children,
}: {
    glyph: React.ReactNode;
    name: React.ReactNode;
    mono?: boolean;
    summary?: string;
    meta?: React.ReactNode;
    danger?: boolean;
    title?: string;
    openSummary?: "hide" | "keep" | "below";
    children: React.ReactNode;
}) {
    const hold = React.useContext(HoldContext);
    const linked = React.useContext(InChain);
    const [open, setOpen] = React.useState(false);
    return (
        <Collapsible
            open={open}
            onOpenChange={setOpen}
            className={cn(
                linked &&
                    // 字形中线位于 21.5px; 相邻折叠行间绘制连接竖线
                    "relative before:absolute before:top-0 before:left-[21.5px] before:hidden before:h-[5px] before:w-px before:bg-border after:absolute after:top-[25px] after:bottom-0 after:left-[21.5px] after:hidden after:w-px after:bg-border not-last:data-[state=closed]:after:block [[data-state=closed]+&]:before:block",
            )}
        >
            <CollapsibleTrigger
                title={title}
                onClick={(ev) => hold(ev.currentTarget)}
                className="group/step grid min-h-[30px] w-full grid-cols-[20px_fit-content(30%)_minmax(0,1fr)_fit-content(30%)] items-baseline gap-x-2.5 px-3 py-[5px] text-left text-sm outline-none transition-colors hover:bg-sidebar focus-ring focus-visible:ring-inset"
            >
                <span className="grid size-5 place-items-center self-center rounded-full bg-background transition-colors group-hover/step:bg-sidebar">
                    {glyph}
                </span>
                <span
                    className={cn(
                        "min-w-0 truncate leading-5",
                        mono ? "font-mono text-xs font-medium" : "text-muted-foreground",
                        danger && "text-danger",
                    )}
                >
                    {name}
                </span>
                <span
                    className={cn(
                        "min-w-0 truncate leading-5",
                        danger ? "text-danger" : "text-muted-foreground",
                        open && openSummary !== "keep" && "invisible",
                    )}
                >
                    {summary || NBSP}
                </span>
                <span
                    className={cn(
                        "min-w-0 truncate text-2xs leading-5 tabular-nums",
                        danger ? "text-danger" : "text-subtle-foreground",
                    )}
                >
                    {meta || NBSP}
                </span>
            </CollapsibleTrigger>
            <CollapsibleContent className="pr-3 pb-2.5 pl-[42px] [contain:inline-size] @max-sm:pl-3">
                {openSummary === "below" && summary ? (
                    <p
                        className={cn(
                            "mb-1 text-sm leading-5 break-all whitespace-pre-wrap select-text",
                            danger ? "text-danger" : "text-muted-foreground",
                        )}
                    >
                        {summary}
                    </p>
                ) : null}
                {children}
            </CollapsibleContent>
        </Collapsible>
    );
}

/** 默认折叠的行组 (工具链与状态提示组), 展开后向下提供 InChain 上下文. */
export function RowGroup({
    summary,
    trailing,
    children,
}: {
    summary: React.ReactNode;
    trailing?: React.ReactNode;
    children: React.ReactNode;
}) {
    const hold = React.useContext(HoldContext);
    const [open, setOpen] = React.useState(false);
    return (
        <Collapsible open={open} onOpenChange={setOpen}>
            <CollapsibleTrigger
                onClick={(ev) => hold(ev.currentTarget)}
                className="group flex h-8 w-full items-center gap-2 rounded-md pr-3 text-left text-sm text-muted-foreground outline-none transition-colors hover:text-foreground focus-ring"
            >
                <ChevronRight className="size-3.5 shrink-0 text-subtle-foreground transition-transform group-data-[state=open]:rotate-90" />
                <span className="min-w-0 flex-1 truncate font-mono text-xs">{summary}</span>
                {trailing}
            </CollapsibleTrigger>
            <CollapsibleContent>
                <div className="py-1">
                    <InChain.Provider value={true}>{children}</InChain.Provider>
                </div>
            </CollapsibleContent>
        </Collapsible>
    );
}
