import * as React from "react";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@ocellus/design";
import { useT } from "@/i18n";
import { useShortcut } from "@/keyboard";
import type { MessageTurn } from "@/agent/lib/types";
import { cn } from "@ocellus/design";

const titleOf = (turn: MessageTurn, attachment: string) =>
    turn.text
        .split("\n")
        .find((line) => line.trim())
        ?.trim() || attachment;

/** 时间线左侧的轮次导航条与目录弹层, 支持可见轮次高亮及快捷键上下翻轮. */
export function TurnNavigation({
    turns,
    scroller,
    content,
    jump,
    toStart,
    toEnd,
    onLayout,
    pending,
}: {
    turns: MessageTurn[];
    scroller: React.RefObject<HTMLDivElement | null>;
    content: React.RefObject<HTMLDivElement | null>;
    jump: (seq: number) => void;
    toStart: () => void;
    toEnd: () => void;
    onLayout: (fn: () => void) => () => void;
    pending?: number;
}) {
    const t = useT();
    const [visible, setVisible] = React.useState<ReadonlySet<number>>(() => new Set());
    const rail = React.useRef<HTMLElement>(null);
    const list = React.useRef<HTMLDivElement>(null);

    // 复用 useFeedScroll 的 onLayout 回调计算当前视口可见的轮次
    React.useLayoutEffect(() => {
        const update = () => {
            const el = scroller.current,
                box = content.current;
            if (!el || !box) return;
            const style = getComputedStyle(el);
            const view = el.getBoundingClientRect();
            const top = view.top + (Number.parseFloat(style.scrollPaddingTop) || 0);
            const bottom = view.bottom - (Number.parseFloat(style.getPropertyValue("--feed-dock-height")) || 0);
            const rows = Array.from(box.querySelectorAll<HTMLElement>("[data-user-turn]"));
            const end = box.getBoundingClientRect().bottom;
            const next = new Set<number>();
            rows.forEach((row, i) => {
                const from = row.getBoundingClientRect().top;
                const to = i + 1 < rows.length ? rows[i + 1].getBoundingClientRect().top : end;
                if (from < bottom && to > top) next.add(Number(row.dataset.userTurn));
            });
            setVisible((prev) => (prev.size === next.size && [...next].every((seq) => prev.has(seq)) ? prev : next));
        };
        return onLayout(update);
    }, [scroller, content, onLayout]);

    const first = turns.find((turn) => visible.has(turn.seq))?.seq;

    // 记录平滑滚动中的目标轮次, 连续按键时基于它步进, scrollend 后清空
    const aim = React.useRef<number | null>(null);
    React.useEffect(() => {
        const el = scroller.current;
        if (!el) return;
        const settle = () => {
            aim.current = null;
        };
        el.addEventListener("scrollend", settle);
        return () => el.removeEventListener("scrollend", settle);
    }, [scroller]);

    /** 基于当前阅读线位置 (含上方空缺) 向上/向下跳转一轮, 越界时落至会话首尾. */
    const step = (dir: -1 | 1, target: EventTarget | null) => {
        const el = scroller.current;
        const box = content.current;
        if (!el || !box || scrollsItself(target, el, dir)) return false;
        const atTop = el.scrollTop <= 1;
        const atEnd = el.scrollHeight - el.scrollTop - el.clientHeight <= 8;
        const go = (seq: number) => {
            aim.current = seq;
            jump(seq);
        };
        const edge = () => {
            aim.current = null;
            if (dir > 0) toEnd();
            else if (!atTop) toStart();
        };
        if (dir > 0 && atEnd) return edge();
        const from = aim.current === null ? -1 : turns.findIndex((turn) => turn.seq === aim.current);
        if (from >= 0) {
            const next = turns[from + dir];
            return next ? go(next.seq) : edge();
        }
        const line = el.getBoundingClientRect().top + (Number.parseFloat(getComputedStyle(el).scrollPaddingTop) || 0);
        const tops = new Map(
            Array.from(box.querySelectorAll<HTMLElement>("[data-user-turn]"), (row) => [
                Number(row.dataset.userTurn),
                row.getBoundingClientRect().top - line,
            ]),
        );
        const first = Number(box.querySelector<HTMLElement>("[data-seq]")?.dataset.seq ?? 0);
        let here = first - 0.5;
        for (const [seq, top] of tops) if (top <= 4) here = Math.max(here, seq);
        for (const gap of box.querySelectorAll<HTMLElement>("[data-gap]"))
            if (gap.getBoundingClientRect().bottom <= line + 4)
                here = Math.max(here, Number(gap.dataset.gapBefore) - 0.5);
        if (dir > 0) {
            const next = turns.find((turn) => turn.seq > here && (tops.get(turn.seq) ?? 5) > 4);
            return next ? go(next.seq) : edge();
        }
        if ((tops.get(here) ?? 0) < -4) return go(here);
        const previous = turns.findLast((turn) => turn.seq < here);
        return previous ? go(previous.seq) : edge();
    };
    useShortcut("turn.previous", (e) => step(-1, e.target), { element: scroller });
    useShortcut("turn.next", (e) => step(1, e.target), { element: scroller });
    React.useEffect(() => {
        const parent = rail.current;
        const el = parent?.querySelector<HTMLElement>(`[data-turn-target="${first}"]`);
        if (!el || !parent) return;
        const delta = el.offsetTop - parent.scrollTop;
        if (delta < 0 || delta + el.offsetHeight > parent.clientHeight)
            parent.scrollTop = el.offsetTop - parent.clientHeight / 2;
    }, [first]);

    if (!turns.length) return null;
    const attachment = t("feed.turnAttachment");
    return (
        <div className="pointer-events-none absolute top-16 bottom-[calc(var(--feed-dock-height,0px)+1.5rem)] left-0 z-10 flex w-8 items-center">
            <HoverCard
                openDelay={150}
                closeDelay={120}
                onOpenChange={(open) => {
                    if (!open) return;
                    requestAnimationFrame(() =>
                        list.current
                            ?.querySelector<HTMLElement>(`[data-turn-entry="${first}"]`)
                            ?.scrollIntoView({ block: "nearest" }),
                    );
                }}
            >
                <HoverCardTrigger asChild>
                    <nav
                        ref={rail}
                        aria-label={t("feed.turns")}
                        className="pointer-events-auto relative max-h-[min(100%,20rem)] w-8 overflow-x-hidden overflow-y-auto overscroll-contain py-1 [scrollbar-width:none]"
                    >
                        {turns.map((turn, i) => {
                            const on = visible.has(turn.seq);
                            return (
                                <button
                                    key={turn.seq}
                                    type="button"
                                    data-turn-target={turn.seq}
                                    aria-label={t("feed.turn", { number: i + 1, title: titleOf(turn, attachment) })}
                                    aria-current={on ? "location" : undefined}
                                    aria-busy={pending === turn.seq || undefined}
                                    onClick={() => jump(turn.seq)}
                                    className="group flex h-3 w-8 items-center pl-3 outline-none focus-ring focus-visible:ring-inset"
                                >
                                    <span
                                        className={cn(
                                            "h-0.5 rounded-full transition-[width,background-color] motion-reduce:transition-none",
                                            on
                                                ? "w-3.5 bg-foreground"
                                                : "w-2 bg-muted-foreground/40 group-hover:bg-foreground group-focus-visible:bg-foreground",
                                            pending === turn.seq && "animate-pulse",
                                        )}
                                    />
                                </button>
                            );
                        })}
                    </nav>
                </HoverCardTrigger>
                <HoverCardContent side="right" align="center" sideOffset={4} className="max-h-[min(24rem,70dvh)]">
                    <div ref={list} className="flex flex-col">
                        {turns.map((turn, i) => {
                            const on = visible.has(turn.seq);
                            return (
                                <button
                                    key={turn.seq}
                                    type="button"
                                    tabIndex={-1}
                                    data-turn-entry={turn.seq}
                                    onClick={() => jump(turn.seq)}
                                    className={cn(
                                        "flex h-7 min-w-0 shrink-0 items-center gap-2 rounded-lg px-2 text-left text-xs outline-none transition-colors hover:bg-fill-strong hover:text-foreground",
                                        on ? "bg-fill text-foreground" : "text-muted-foreground",
                                    )}
                                >
                                    <span className="w-5 shrink-0 text-right text-2xs tabular-nums text-subtle-foreground">
                                        {i + 1}
                                    </span>
                                    <span className="min-w-0 flex-1 truncate">{titleOf(turn, attachment)}</span>
                                </button>
                            );
                        })}
                    </div>
                </HoverCardContent>
            </HoverCard>
        </div>
    );
}

/** 目标位于仍可向 dir 方向滚动的内嵌容器内时返回 true, 交由容器自身滚动. */
function scrollsItself(target: EventTarget | null, scroller: HTMLElement, dir: -1 | 1): boolean {
    for (let node = target instanceof Element ? target : null; node && node !== scroller; node = node.parentElement) {
        if (!/(auto|scroll)/.test(getComputedStyle(node).overflowY) || node.scrollHeight <= node.clientHeight) continue;
        if (dir < 0 ? node.scrollTop > 0 : node.scrollTop + node.clientHeight < node.scrollHeight - 1) return true;
    }
    return false;
}
