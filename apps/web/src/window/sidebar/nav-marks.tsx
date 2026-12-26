import { CountBadge, formatNumber, LiveEye } from "@ocellus/design";
import type { NavEntry } from "@/window/sidebar/sidebar-items";

/** 页面名后的标记：运行中亮眼睛，记录数写数字，待处理与故障是胶囊；说明都在悬停与读屏文本里。 */
export function NavMarks({ badge, count, live }: Pick<NavEntry, "badge" | "count" | "live">) {
    return (
        <>
            {live ? (
                <span data-nav-live="" title={live} className="inline-flex shrink-0">
                    <LiveEye size={14} />
                    <span className="sr-only">{live}</span>
                </span>
            ) : null}
            {count?.value ? (
                <span
                    data-nav-count=""
                    title={count.hint}
                    className="text-xs font-normal tabular-nums text-muted-foreground"
                >
                    <span aria-hidden>{formatNumber(count.value)}</span>
                    <span className="sr-only">{count.hint}</span>
                </span>
            ) : null}
            {badge?.tone === "live" ? (
                <span
                    title={badge.hint}
                    data-nav-badge="live"
                    className="inline-flex shrink-0 items-center gap-1 text-xs font-normal tabular-nums text-muted-foreground"
                >
                    <LiveEye size={14} />
                    <span aria-hidden>{badge.value}</span>
                    <span className="sr-only">{badge.hint}</span>
                </span>
            ) : badge ? (
                <CountBadge size="sm" variant={badge.tone} title={badge.hint} data-nav-badge={badge.tone}>
                    <span aria-hidden>{badge.value}</span>
                    <span className="sr-only">{badge.hint}</span>
                </CountBadge>
            ) : null}
        </>
    );
}
