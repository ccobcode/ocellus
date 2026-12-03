import * as React from "react";

const BOTTOM_PX = 8;
const TOP_PX = 240;
type Anchor = { el: Element; top: number };

/** 管理时间线底部跟随, 阅读锚点保持与历史翻页, 并以单组观察者按帧广播 onLayout. */
export function useFeedScroll({
    hasMore,
    loadingOlder,
    loadOlder,
    stickKey,
    tailKey,
}: {
    hasMore: boolean;
    loadingOlder: boolean;
    loadOlder: () => Promise<void>;
    stickKey: number;
    tailKey: string;
}) {
    const scroller = React.useRef<HTMLDivElement>(null);
    const content = React.useRef<HTMLDivElement>(null);
    const dock = React.useRef<HTMLDivElement>(null);
    const following = React.useRef(true);
    const anchor = React.useRef<Anchor | null>(null);
    const jumping = React.useRef<Element | null>(null);
    const metrics = React.useRef({ top: 0, height: 0, viewport: 0 });
    const fetching = React.useRef(false);
    const userScroll = React.useRef(false);
    const [away, setAway] = React.useState(false);
    const [fresh, setFresh] = React.useState(false);
    const latest = React.useRef({ hasMore, loadingOlder, loadOlder });
    latest.current = { hasMore, loadingOlder, loadOlder };
    const listeners = React.useRef(new Set<() => void>());
    const frame = React.useRef(0);
    const notify = React.useCallback(() => {
        if (frame.current || listeners.current.size === 0) return;
        frame.current = requestAnimationFrame(() => {
            frame.current = 0;
            for (const fn of listeners.current) fn();
        });
    }, []);
    const onLayout = React.useCallback((fn: () => void) => {
        listeners.current.add(fn);
        fn();
        return () => {
            listeners.current.delete(fn);
        };
    }, []);

    const atBottom = React.useCallback(() => {
        const el = scroller.current;
        return !el || el.scrollHeight - el.scrollTop - el.clientHeight <= BOTTOM_PX;
    }, []);
    const remember = React.useCallback(() => {
        const el = scroller.current;
        if (el) metrics.current = { top: el.scrollTop, height: el.scrollHeight, viewport: el.clientHeight };
    }, []);
    // 捕获阅读线所在消息作锚点; 落在空缺行时改锚定相邻消息, 防止补齐内容顶出视口
    const capture = React.useCallback(() => {
        const el = scroller.current;
        if (!el) return;
        const top = el.getBoundingClientRect().top;
        const line = top + (Number.parseFloat(getComputedStyle(el).scrollPaddingTop) || 0);
        const rows = Array.from(content.current?.querySelectorAll("[data-seq],[data-gap]") ?? []);
        const at = rows.findIndex((r) => r.getBoundingClientRect().bottom > line);
        const row =
            at >= 0 && rows[at].hasAttribute("data-gap")
                ? (rows.slice(0, at).findLast((r) => r.hasAttribute("data-seq")) ??
                  rows.slice(at).find((r) => r.hasAttribute("data-seq")))
                : rows[at];
        anchor.current = row ? { el: row, top: row.getBoundingClientRect().top - top } : null;
    }, []);
    const fetchOlder = React.useCallback(() => {
        const el = scroller.current;
        const cur = latest.current;
        if (!el?.clientHeight || !cur.hasMore || cur.loadingOlder || fetching.current || el.scrollTop >= TOP_PX) return;
        fetching.current = true;
        void cur.loadOlder().finally(() => {
            fetching.current = false;
        });
    }, []);
    const reconcile = React.useCallback(() => {
        const el = scroller.current;
        if (!el?.clientHeight) return;
        const height = dock.current?.offsetHeight ?? 0;
        el.style.paddingBottom = `${height + 24}px`;
        el.style.scrollPaddingBottom = `${height + 24}px`;
        el.parentElement?.style.setProperty("--feed-dock-height", `${height}px`);
        if (!jumping.current) {
            if (following.current) el.scrollTop = el.scrollHeight;
            else if (anchor.current?.el.isConnected) {
                const a = anchor.current;
                el.scrollTop += a.el.getBoundingClientRect().top - el.getBoundingClientRect().top - a.top;
            }
        }
        remember();
        setAway(!following.current);
        notify();
    }, [remember, notify]);

    const onScroll = React.useCallback(() => {
        const el = scroller.current;
        if (!el?.clientHeight || jumping.current) return;
        const before = metrics.current;
        if (
            Math.abs(el.scrollTop - before.top) > 0.5 &&
            (userScroll.current || (el.scrollHeight === before.height && el.clientHeight === before.viewport))
        ) {
            following.current = atBottom();
            if (following.current) {
                anchor.current = null;
                setFresh(false);
            } else capture();
        }
        remember();
        setAway(!following.current);
        fetchOlder();
        notify();
    }, [atBottom, capture, fetchOlder, remember, notify]);

    // 明确的阅读操作终止自动移动; 浏览器因内容收缩而夹回 scrollTop 不算用户滚动.
    const detach = React.useCallback(() => {
        const el = scroller.current;
        if (!el) return;
        jumping.current = null;
        el.scrollTo({ top: el.scrollTop, behavior: "instant" });
        following.current = false;
        userScroll.current = true;
        capture();
        remember();
    }, [capture, remember]);
    const hold = React.useCallback(
        (row: Element) => {
            detach();
            const el = scroller.current;
            if (el) anchor.current = { el: row, top: row.getBoundingClientRect().top - el.getBoundingClientRect().top };
        },
        [detach],
    );
    const toBottom = React.useCallback(() => {
        jumping.current = null;
        userScroll.current = false;
        anchor.current = null;
        following.current = true;
        setFresh(false);
        reconcile();
    }, [reconcile]);
    const pin = React.useCallback(
        (row: Element, smooth = false) => {
            const el = scroller.current;
            if (!el?.clientHeight) return;
            detach();
            userScroll.current = false;
            const pad = Number.parseFloat(getComputedStyle(el).scrollPaddingTop) || 0;
            const target = Math.max(
                0,
                Math.min(
                    el.scrollHeight - el.clientHeight,
                    el.scrollTop + row.getBoundingClientRect().top - el.getBoundingClientRect().top - pad,
                ),
            );
            anchor.current = { el: row, top: pad };
            const animate =
                smooth &&
                !window.matchMedia("(prefers-reduced-motion: reduce)").matches &&
                Math.abs(target - el.scrollTop) > 1;
            jumping.current = animate ? row : null;
            el.scrollTo({ top: target, behavior: animate ? "smooth" : "instant" });
            if (!animate) {
                anchor.current = { el: row, top: row.getBoundingClientRect().top - el.getBoundingClientRect().top };
                remember();
            }
            setAway(true);
        },
        [detach, remember],
    );

    /** 停止跟随并滚至顶部, 同时锚定首条消息防止版面变动偏移. */
    const toTop = React.useCallback(() => {
        const el = scroller.current;
        if (!el?.clientHeight) return;
        detach();
        userScroll.current = false;
        const first = content.current?.querySelector("[data-seq]");
        const top = el.getBoundingClientRect().top - el.scrollTop;
        anchor.current = first ? { el: first, top: first.getBoundingClientRect().top - top } : null;
        const animate = el.scrollTop > 1 && !window.matchMedia("(prefers-reduced-motion: reduce)").matches;
        el.scrollTo({ top: 0, behavior: animate ? "smooth" : "instant" });
        if (!animate) remember();
        setAway(true);
    }, [detach, remember]);

    React.useLayoutEffect(reconcile);
    React.useLayoutEffect(() => {
        const el = scroller.current,
            box = content.current,
            input = dock.current;
        if (!el || !box) return;
        const resize = new ResizeObserver(() => {
            reconcile();
            fetchOlder();
        });
        resize.observe(el);
        resize.observe(box);
        if (input) resize.observe(input);
        const mutation = new MutationObserver(reconcile);
        mutation.observe(box, { childList: true, characterData: true, subtree: true });
        const end = () => {
            if (jumping.current) {
                const row = jumping.current;
                jumping.current = null;
                pin(row);
            }
            userScroll.current = false;
        };
        // 嵌套输出框自己能滚动时, 不改变外层消息流的跟随状态.
        const intent = (target: EventTarget | null, delta: number) => {
            let node = target instanceof Element ? target : null;
            while (node && node !== el) {
                const style = getComputedStyle(node);
                if (
                    /(auto|scroll)/.test(style.overflowY) &&
                    node.scrollHeight > node.clientHeight &&
                    (delta < 0 ? node.scrollTop > 0 : node.scrollTop + node.clientHeight < node.scrollHeight)
                )
                    return;
                node = node.parentElement;
            }
            if (delta < 0 || jumping.current) detach();
            else if (atBottom()) toBottom();
            else userScroll.current = true;
        };
        const wheel = (e: WheelEvent) => {
            if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) intent(e.target, e.deltaY);
        };
        let touchY = 0;
        const touchStart = (e: TouchEvent) => {
            touchY = e.touches[0]?.clientY ?? 0;
        };
        const touchMove = (e: TouchEvent) => {
            const y = e.touches[0]?.clientY ?? touchY;
            intent(e.target, touchY - y);
            touchY = y;
        };
        const key = (e: KeyboardEvent) => {
            if ((e.target as Element).closest("input,textarea,[contenteditable=true]")) return;
            if (["ArrowUp", "PageUp", "Home"].includes(e.key) || (e.key === " " && e.shiftKey)) intent(e.target, -1);
            if (["ArrowDown", "PageDown", "End", " "].includes(e.key)) intent(e.target, 1);
        };
        const pointer = (e: PointerEvent) => {
            if (e.clientX >= el.getBoundingClientRect().left + el.clientWidth) detach();
        };
        el.addEventListener("scrollend", end);
        el.addEventListener("wheel", wheel, { passive: true });
        el.addEventListener("touchstart", touchStart, { passive: true });
        el.addEventListener("touchmove", touchMove, { passive: true });
        el.addEventListener("keydown", key);
        el.addEventListener("pointerdown", pointer);
        return () => {
            resize.disconnect();
            mutation.disconnect();
            el.removeEventListener("scrollend", end);
            el.removeEventListener("wheel", wheel);
            el.removeEventListener("touchstart", touchStart);
            el.removeEventListener("touchmove", touchMove);
            el.removeEventListener("keydown", key);
            el.removeEventListener("pointerdown", pointer);
            jumping.current = null;
            cancelAnimationFrame(frame.current);
            frame.current = 0;
        };
    }, [atBottom, detach, fetchOlder, pin, reconcile, toBottom]);

    const lastStickKey = React.useRef(stickKey);
    React.useLayoutEffect(() => {
        if (stickKey !== lastStickKey.current) toBottom();
        lastStickKey.current = stickKey;
    }, [stickKey, toBottom]);
    const previousTail = React.useRef(tailKey);
    React.useLayoutEffect(() => {
        if (tailKey !== previousTail.current && !following.current) setFresh(true);
        previousTail.current = tailKey;
    }, [tailKey]);
    return { scroller, content, dock, onScroll, onLayout, hold, away, fresh, toBottom, toTop, pin, pause: detach };
}
