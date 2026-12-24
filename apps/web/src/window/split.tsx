import * as React from "react";
import { cn } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { recall, remember } from "@/window/lib/local-memory";

const MIN_PANE = 320;
/** 副栏占的份额：会话一行文字够读即可，其余让给代码与目录。 */
const RATIO = 0.6;
const KEY = "side-ratio";

/** 会话与副栏左右分栏，拖动调宽并记住；full 或放不下两栏（不足 40rem）时副栏铺满。副栏收起后内容仍保持挂载。 */
export function Split({
    children,
    side,
    open,
    full,
}: {
    children: React.ReactNode;
    side: React.ReactNode;
    open: boolean;
    full: boolean;
}) {
    const t = useT();
    const box = React.useRef<HTMLDivElement>(null);
    const [ratio, setRatio] = React.useState(() => {
        const saved = recall(KEY);
        return typeof saved === "number" && saved > 0 && saved < 1 ? saved : RATIO;
    });
    React.useEffect(() => remember(KEY, ratio === RATIO ? undefined : ratio), [ratio]);

    const clamp = (r: number) => {
        const w = box.current?.clientWidth ?? 0;
        const min = w ? Math.min(0.5, MIN_PANE / w) : 0.2;
        return Math.min(1 - min, Math.max(min, r));
    };

    return (
        <div ref={box} className="@container/split flex min-h-0 min-w-0 flex-1">
            <div
                className={cn(
                    "@container relative flex min-w-0 flex-1 flex-col overflow-hidden",
                    open && "@max-[40rem]/split:hidden",
                    open && full && "hidden",
                )}
            >
                {children}
            </div>
            {open && !full ? (
                // biome-ignore lint/a11y/useSemanticElements: 分栏调整手柄使用可交互 div
                <div
                    role="separator"
                    aria-label={t("split.resize")}
                    aria-orientation="vertical"
                    aria-valuenow={Math.round(ratio * 100)}
                    tabIndex={0}
                    onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
                    onPointerMove={(e) => {
                        if (!e.currentTarget.hasPointerCapture(e.pointerId) || !box.current) return;
                        const r = box.current.getBoundingClientRect();
                        setRatio(clamp((r.right - e.clientX) / r.width));
                    }}
                    onDoubleClick={() => setRatio(RATIO)}
                    onKeyDown={(e) => {
                        if (matchesShortcut(e, "split.left")) setRatio((r) => clamp(r + 0.05));
                        if (matchesShortcut(e, "split.right")) setRatio((r) => clamp(r - 0.05));
                    }}
                    className="group relative z-20 -mx-1 w-2 shrink-0 cursor-col-resize outline-none @max-[40rem]/split:hidden"
                >
                    <div className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-border transition-colors group-hover:bg-brand/60 group-focus-visible:bg-brand group-active:bg-brand" />
                </div>
            ) : null}
            <div
                data-side-pane=""
                data-open={open || undefined}
                hidden={!open}
                style={{ "--side-width": `${ratio * 100}%` } as React.CSSProperties}
                className={cn(
                    "flex min-h-0 min-w-0 flex-col bg-background",
                    full
                        ? "flex-1"
                        : "@max-[40rem]/split:flex-1 @min-[40rem]/split:w-(--side-width) @min-[40rem]/split:max-w-[calc(100%-20rem)] @min-[40rem]/split:min-w-80 @min-[40rem]/split:shrink-0",
                    !open && "hidden",
                )}
            >
                {side}
            </div>
        </div>
    );
}
