import * as React from "react";
import { cn } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";

const MIN_PANE = 320;
const MOVE_MS = 500;

export function Split({ children, editor }: { children: React.ReactNode; editor?: React.ReactNode }) {
    const t = useT();
    const box = React.useRef<HTMLDivElement>(null);
    const pane = React.useRef<HTMLDivElement>(null);
    const [ratio, setRatio] = React.useState(0.5);
    const [dragging, setDragging] = React.useState(false);
    const open = Boolean(editor);
    const last = React.useRef<React.ReactNode>(null);
    if (editor) last.current = editor;
    const [frozen, setFrozen] = React.useState(0);
    const was = React.useRef(open);

    const clamp = (r: number) => {
        const w = box.current?.clientWidth ?? 0;
        const min = w ? Math.min(0.5, MIN_PANE / w) : 0.2;
        return Math.min(1 - min, Math.max(min, r));
    };

    // biome-ignore lint/correctness/useExhaustiveDependencies: 比例与 clamp 取开合那一刻的值
    React.useLayoutEffect(() => {
        if (was.current === open) return;
        was.current = open;
        // 收起动画期间主动失焦, 防止按键继续输入隐藏副栏.
        const focused = document.activeElement;
        if (!open && focused instanceof HTMLElement && pane.current?.contains(focused)) focused.blur();
        const w = box.current?.clientWidth ?? 0;
        setFrozen(open ? Math.max(MIN_PANE, Math.round(clamp(ratio) * w)) : (pane.current?.offsetWidth ?? 0) || 1);
        const timer = setTimeout(() => setFrozen(0), MOVE_MS);
        return () => clearTimeout(timer);
    }, [open]);

    const moving = frozen > 0;
    // 收起首帧沿用末次内容以配合过渡动画, 避免先卸载再重挂.
    const content = editor ?? (moving || was.current ? last.current : null);

    return (
        <div ref={box} className="flex min-h-0 min-w-0 flex-1">
            <div className="@container relative flex min-w-0 flex-1 flex-col overflow-hidden">{children}</div>

            {content ? (
                // biome-ignore lint/a11y/useSemanticElements: 分栏调整手柄使用可交互 div
                <div
                    role="separator"
                    aria-label={t("split.resize")}
                    aria-orientation="vertical"
                    aria-valuenow={Math.round(ratio * 100)}
                    tabIndex={0}
                    onPointerDown={(e) => {
                        e.currentTarget.setPointerCapture(e.pointerId);
                        setDragging(true);
                    }}
                    onLostPointerCapture={() => setDragging(false)}
                    onPointerMove={(e) => {
                        if (!e.currentTarget.hasPointerCapture(e.pointerId) || !box.current) return;
                        const r = box.current.getBoundingClientRect();
                        setRatio(clamp((r.right - e.clientX) / r.width));
                    }}
                    onDoubleClick={() => setRatio(0.5)}
                    onKeyDown={(e) => {
                        if (matchesShortcut(e, "split.left")) setRatio((r) => clamp(r + 0.05));
                        if (matchesShortcut(e, "split.right")) setRatio((r) => clamp(r - 0.05));
                    }}
                    className="group relative -mx-1 w-2 cursor-col-resize shrink-0 z-20 outline-none"
                >
                    <div className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-border/80 transition-colors group-hover:bg-brand/60 group-active:bg-brand" />
                </div>
            ) : null}
            <div
                ref={pane}
                style={{ width: open ? `${ratio * 100}%` : 0 }}
                className={cn(
                    "relative flex min-h-0 shrink-0 flex-col overflow-hidden bg-background",
                    content && "border-l border-border-subtle",
                    open && !moving && "min-w-[min(320px,50%)]",
                    !dragging && "transition-[width] duration-500 ease-spring-soft",
                )}
            >
                {content ? (
                    <div className="flex min-h-0 flex-1 flex-col" style={moving ? { width: frozen } : undefined}>
                        {content}
                    </div>
                ) : null}
            </div>
        </div>
    );
}
