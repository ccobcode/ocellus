import { Check, ChevronDown, ChevronRight, Pause, Square, X } from "lucide-react";
import type * as React from "react";
import { useRef, useState } from "react";
import { useDesignT } from "../provider.js";
import { Badge, type StatusTone } from "../ui/badge.js";
import { Tooltip, TooltipContent, TooltipTrigger } from "../ui/tooltip.js";
import { cn } from "../utils.js";
import { LiveEye } from "./eye.js";

export const listItem =
    "flex min-w-0 max-w-full items-center gap-2.5 rounded-lg px-2.5 text-sm text-muted-foreground outline-none transition-colors hover:bg-fill hover:text-foreground active:bg-fill-strong focus-ring focus-visible:ring-inset";
export const listItemOn = "bg-fill-strong text-foreground hover:bg-fill-strong";
/** 左栏导航项只有三态: 平常淡墨字; 悬停浅底正墨 (按下同悬停); 当前页品牌色淡底与字, 悬停按下不变, 字重不变. */
export const navItem =
    "flex min-w-0 max-w-full items-center gap-2.5 rounded-lg px-2.5 text-sm outline-none transition-colors focus-ring focus-visible:ring-inset";
export const navItemIdle = "text-muted-foreground hover:bg-fill hover:text-foreground";
export const navItemOn = "bg-brand-subtle text-brand-text";
export const itemHover = "transition-colors hover:bg-fill active:bg-fill-strong";
/** 可点击主标题样式 (台账标题格, 详情入口). */
export const titleLink = "rounded-xs text-foreground underline-offset-3 hover:underline focus-ring";
/** 文内次级对象引用链接样式. */
export const textLink =
    "rounded-sm text-link underline-offset-3 transition-colors hover:text-foreground hover:underline focus-ring";
/** 页头搜索框的宽度 (台账 FilterBar 与插件页头共用): 宽 20rem, 不超过父宽, 窄屏占满一行. */
export const searchWidth = "w-80 max-w-full max-md:w-full";
export const navLabel = "px-2.5 pb-1 text-xs font-medium text-subtle-foreground";
export const listItemAction =
    "grid size-6 shrink-0 place-items-center rounded-md text-subtle-foreground transition-colors hover:text-foreground data-[state=open]:text-foreground focus-ring";
export const rowAction =
    "opacity-0 transition-opacity group-hover/row:opacity-100 group-has-[:focus-visible]/row:opacity-100 group-has-[[data-state=open]]/row:opacity-100";
export const rowMeta =
    "transition-opacity group-hover/row:opacity-0 group-has-[:focus-visible]/row:opacity-0 group-has-[[data-state=open]]/row:opacity-0";

export const tabFocus =
    "has-[[role=tab]:focus-visible]:ring-2 has-[[role=tab]:focus-visible]:ring-brand/40 has-[[role=tab]:focus-visible]:ring-inset";
export const tabCloseFocus = "outline-none focus-visible:opacity-100 focus-ring focus-visible:ring-inset";

export type Status = "run" | "pause" | "done" | "fail" | "stop" | "idle" | "todo";

export const statusLabel: Record<Status, string> = {
    run: "status.word.run",
    pause: "status.word.pause",
    done: "status.word.done",
    fail: "status.word.fail",
    stop: "status.word.stop",
    idle: "status.word.idle",
    todo: "status.word.todo",
};

const STATUS_TONE: Record<Status, StatusTone> = {
    run: "live",
    pause: "warning",
    done: "success",
    fail: "danger",
    stop: "neutral",
    idle: "neutral",
    todo: "neutral",
};

/** 将闭集词组隐形叠放于同一网格以锁定最大词宽, 对齐后续列. */
export function WidestOf({ of, children }: { of: readonly string[]; children: React.ReactNode }) {
    return (
        <span className="inline-grid justify-items-center">
            {[...new Set(of)].map((word) => (
                <span key={word} aria-hidden className="invisible col-start-1 row-start-1 select-none">
                    {word}
                </span>
            ))}
            <span className="col-start-1 row-start-1">{children}</span>
        </span>
    );
}

export function FreshDot({ className, label }: { className?: string; label?: string }) {
    const t = useDesignT();
    return (
        <span
            role="img"
            aria-label={label ?? t("common.fresh")}
            className={cn("absolute size-1.5 rounded-full bg-brand animate-in fade-in-0", className)}
        />
    );
}

export function StatusGlyph({ status, open, className }: { status: Status; open?: boolean; className?: string }) {
    const fold =
        open === undefined ? null : (
            <ChevronRight className={cn("size-2.5 transition-transform", open && "rotate-90")} strokeWidth={3.5} />
        );
    if (status === "run") {
        if (fold) {
            return (
                <span
                    aria-hidden
                    className={cn("relative grid size-3.5 shrink-0 place-items-center text-live", className)}
                >
                    <LiveEye size={14} hollow className="absolute inset-0 size-full" />
                    {fold}
                </span>
            );
        }
        return <LiveEye size={14} className={cn("size-3.5", className)} />;
    }
    // 虚线圈与中性徽标的文字同色: 图形对底色须有 3:1 以上的对比, 不能只靠颜色深浅区分 (色弱同样看得见)
    if (status === "todo" || status === "idle") {
        return (
            <span
                aria-hidden
                className={cn(
                    "grid size-3.5 shrink-0 place-items-center rounded-full border-[1.5px] border-dashed border-muted-foreground text-muted-foreground",
                    className,
                )}
            >
                {fold}
            </span>
        );
    }
    const bg = {
        pause: "bg-warning-solid",
        done: "bg-success-solid",
        fail: "bg-danger-solid",
        stop: "bg-subtle-foreground",
    }[status];
    return (
        <span
            aria-hidden
            className={cn("flex size-3.5 shrink-0 items-center justify-center rounded-full text-white", bg, className)}
        >
            {fold ??
                (status === "done" ? (
                    <Check className="size-2.5" strokeWidth={4} />
                ) : status === "stop" ? (
                    <Square className="size-1.5 fill-current" strokeWidth={0} />
                ) : status === "pause" ? (
                    <Pause className="size-2 fill-current" strokeWidth={0} />
                ) : (
                    <X className="size-2.5" strokeWidth={4} />
                ))}
        </span>
    );
}

export function StatusBadge({
    status,
    label,
    size,
    title,
    className,
}: {
    status: Status;
    label?: React.ReactNode;
    size?: "default" | "sm";
    title?: string;
    className?: string;
}) {
    const t = useDesignT();
    return (
        <Badge
            variant={STATUS_TONE[status]}
            size={size}
            title={title}
            icon={
                <StatusGlyph
                    status={status}
                    className={cn(size === "sm" ? "size-2.5" : "size-3", status === "run" && "border-[1.5px]")}
                />
            }
            className={className}
        >
            {label ?? t(statusLabel[status])}
        </Badge>
    );
}

export const FOLD_LINES = 16;

export function Fold({
    lines,
    open,
    onOpenChange,
    tail,
    fade = "from-sidebar",
    className,
    children,
}: {
    lines: number;
    open?: boolean;
    tail?: boolean;
    fade?: string;
    onOpenChange?: (open: boolean) => void;
    className?: string;
    children: React.ReactNode;
}) {
    const t = useDesignT();
    const [own, setOwn] = useState(false);
    const box = useRef<HTMLDivElement>(null);
    const foldable = lines > FOLD_LINES;
    const expanded = open ?? own;
    const folded = foldable && !expanded;
    const set = (o: boolean) => (onOpenChange ? onOpenChange(o) : setOwn(o));

    const collapse = () => {
        set(false);
        requestAnimationFrame(() => {
            const el = box.current;
            if (el && el.getBoundingClientRect().top < 0) {
                el.scrollIntoView({ block: "start", behavior: "smooth" });
            }
        });
    };

    return (
        <div ref={box} className="relative">
            <div
                className={cn(
                    foldable && "transition-[height] duration-200 ease-out",
                    folded ? "h-80 overflow-clip" : "overflow-x-auto",
                    folded && tail && "flex flex-col justify-end",
                    className,
                )}
            >
                {children}
            </div>
            {folded && (
                <div
                    aria-hidden
                    className={cn(
                        "pointer-events-none absolute inset-x-0 h-16 to-transparent",
                        fade,
                        tail ? "top-0 bg-linear-to-b" : "bottom-7 bg-linear-to-t",
                    )}
                />
            )}
            {foldable && (
                <div className="flex justify-center pb-1">
                    <button
                        type="button"
                        aria-expanded={!folded}
                        aria-label={folded ? t("fold.expand", { count: lines }) : t("fold.collapse")}
                        title={folded ? t("fold.expand", { count: lines }) : t("fold.collapse")}
                        onClick={() => (folded ? set(true) : collapse())}
                        className="flex h-6 w-12 items-center justify-center rounded-full text-subtle-foreground transition-colors outline-none hover:text-foreground focus-ring"
                    >
                        <ChevronDown
                            className={cn("size-4 transition-transform duration-300", !folded && "rotate-180")}
                        />
                    </button>
                </div>
            )}
        </div>
    );
}

export const page =
    "@container flex h-full min-h-0 flex-col gap-4 [&>*:not(header)]:mx-5 [&>:first-child:not(header)]:mt-5";
export const pageScroll = `${page} pb-5 scroll-y [&>*]:shrink-0`;
/** 台账主体的滚动区: 左右各让出 8px 再抵回, 列表行与表格向两侧外扩 8px 的悬停底色不被滚动区裁掉. */
export const ledgerScroll = "-mx-2 min-h-0 flex-1 scroll-y px-2";
export const card = "rounded-xl bg-muted";
export const initialTile = "flex size-8 shrink-0 items-center justify-center rounded-md bg-fill text-sm font-semibold";
export const chromeSurface = "bg-muted";
export const composerSurface = "min-w-0 max-w-full rounded-xl border border-input bg-background";
export const pane = "flex min-h-0 flex-col overflow-hidden";
export const paneList = `${pane} w-[320px] shrink-0 border-border @3xl:border-r @max-3xl:max-h-64 @max-3xl:w-auto @max-3xl:border-b`;
export const paneHead =
    "flex h-9 shrink-0 items-center justify-between gap-2 border-b border-border px-3 text-xs text-muted-foreground";

export function Tip({
    label,
    side,
    children,
}: {
    label: React.ReactNode;
    side?: "top" | "right" | "bottom" | "left";
    children: React.ReactNode;
}) {
    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <span className="inline-flex">{children}</span>
            </TooltipTrigger>
            <TooltipContent side={side}>{label}</TooltipContent>
        </Tooltip>
    );
}

export const chipButton =
    "flex h-7 max-w-full min-w-0 items-center gap-1.5 rounded-full px-2.5 text-xs text-muted-foreground ring-1 ring-border outline-none hover:text-foreground hover:ring-border-strong focus-ring";
export const chipOn = "bg-brand-subtle text-brand-text ring-brand-line hover:text-brand-text hover:ring-brand-line";

export const choiceCard = (on: boolean) =>
    cn(
        "ring-1 ring-inset transition-colors focus-ring",
        on ? "bg-brand-subtle ring-brand-line" : "ring-border hover:bg-fill-subtle active:bg-fill",
    );

export function Kbd({ children }: { children: React.ReactNode }) {
    return (
        <kbd className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded-sm px-1 font-sans text-2xs leading-none ring-1 ring-border">
            {children}
        </kbd>
    );
}

export const mainSurface = "overflow-hidden bg-background";
