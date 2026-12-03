import { useEffect, useRef } from "react";
import { cn } from "../utils.js";

export function OverflowText({ title, className }: { title: string; className?: string }) {
    const textRef = useRef<HTMLSpanElement>(null);

    useEffect(() => {
        const text = textRef.current;
        const row = text?.closest("[data-overflow-row], [data-session-row], .window-tab, [cmdk-item]");
        if (!title || !text || !row) return;

        const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
        let hovered = window.matchMedia("(hover: hover)").matches && row.matches(":hover");
        let timer: number | undefined;
        let animation: Animation | undefined;
        const active = () => hovered || !!row.querySelector(":focus-visible");

        const reset = () => {
            window.clearTimeout(timer);
            timer = undefined;
            animation?.cancel();
            animation = undefined;
            text.style.overflow = "";
        };

        const update = () => {
            if (!active() || motion.matches) {
                reset();
                return;
            }
            if (timer !== undefined || animation) return;

            timer = window.setTimeout(() => {
                timer = undefined;
                const distance = text.scrollWidth - text.clientWidth;
                if (distance <= 0 || !active() || motion.matches) return;
                const shift = getComputedStyle(text).direction === "rtl" ? distance : -distance;
                text.style.overflow = "visible";
                animation = text.animate([{ transform: "translateX(0)" }, { transform: `translateX(${shift}px)` }], {
                    duration: Math.max(700, distance / 0.045),
                    fill: "forwards",
                });
            }, 400);
        };
        const enter = (event: Event) => {
            if ((event as PointerEvent).pointerType === "touch") return;
            hovered = true;
            update();
        };
        const leave = () => {
            hovered = false;
            update();
        };
        const blur = (event: Event) => {
            if (!row.contains((event as FocusEvent).relatedTarget as Node | null) && !hovered) reset();
        };

        row.addEventListener("pointerenter", enter);
        row.addEventListener("pointerleave", leave);
        row.addEventListener("focusin", update);
        row.addEventListener("focusout", blur);
        motion.addEventListener("change", update);
        update();
        return () => {
            row.removeEventListener("pointerenter", enter);
            row.removeEventListener("pointerleave", leave);
            row.removeEventListener("focusin", update);
            row.removeEventListener("focusout", blur);
            motion.removeEventListener("change", update);
            reset();
        };
    }, [title]);

    return (
        <span title={title} className={cn("min-w-0 max-w-full flex-1 overflow-hidden text-left", className)}>
            <span ref={textRef} className="block truncate">
                {title}
            </span>
        </span>
    );
}
