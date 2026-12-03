import { type ClassValue, clsx } from "clsx";
import { extendTailwindMerge } from "tailwind-merge";

const twMerge = extendTailwindMerge({ extend: { classGroups: { "font-size": ["chat-text", { text: ["code"] }] } } });

export function cn(...inputs: ClassValue[]) {
    return twMerge(clsx(inputs));
}

export function selectedIn(el: Element | null): boolean {
    if (!el || typeof window === "undefined") return false;
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0) return false;
    const anchor = sel.anchorNode;
    const focus = sel.focusNode;
    return Boolean((anchor && el.contains(anchor)) || (focus && el.contains(focus)));
}

export const isHttpUrl = (text: string) => URL.canParse(text) && /^https?:$/.test(new URL(text).protocol);

export function attachScrollActivity(): () => void {
    if (typeof document === "undefined") return () => {};
    const timers = new WeakMap<Element, number>();
    const onScroll = (ev: Event) => {
        const target = ev.target instanceof Element ? ev.target : document.documentElement;
        target.setAttribute("data-scrolling", "");
        const prev = timers.get(target);
        if (prev) window.clearTimeout(prev);
        timers.set(
            target,
            window.setTimeout(() => {
                target.removeAttribute("data-scrolling");
                timers.delete(target);
            }, 900),
        );
    };
    window.addEventListener("scroll", onScroll, { capture: true, passive: true });
    return () => window.removeEventListener("scroll", onScroll, { capture: true });
}

/** 生成 n 个按位置索引的占位槽位 (骨架行, 刻度等), 提供稳定 key 与序号 at. */
export function slots(n: number): { key: string; at: number }[] {
    return Array.from({ length: Math.max(0, n) }, (_, at) => ({ key: `slot-${at}`, at }));
}
