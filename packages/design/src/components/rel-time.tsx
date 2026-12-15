import { EMPTY_TEXT } from "../i18n.js";
import { formatRelative, formatTimeTZ } from "../i18n.js";
import { useDesignT } from "../provider.js";
import { useNow } from "../use-now.js";
import { cn } from "../utils.js";
import { Tip } from "./bits.js";

export function RelTime({ value, className }: { value?: string | null; className?: string }) {
    const t = useDesignT();
    const label = formatRelative(t, value, useNow());
    if (label === EMPTY_TEXT)
        return <span className={cn("text-xs text-muted-foreground", className)}>{EMPTY_TEXT}</span>;
    return (
        <Tip label={<span className="tabular-nums">{formatTimeTZ(value)}</span>}>
            {/* 读屏直接朗读紧随其后的绝对时间, 避免为每个时间增加 Tab 停靠点 */}
            <time
                dateTime={value ?? undefined}
                className={cn(
                    "cursor-default rounded-sm text-xs tabular-nums text-muted-foreground underline decoration-dotted underline-offset-[3px]",
                    className,
                )}
            >
                {label}
                <span className="sr-only"> ({formatTimeTZ(value)})</span>
            </time>
        </Tip>
    );
}
