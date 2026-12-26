import * as React from "react";
import { ListEmpty, cn } from "@ocellus/design";
import { Who } from "./bits";
import { lensOf, listEvents } from "./chain-model";
import { Shape, nodeStatus, toneText } from "./node-mark";
import { intlLocale, t } from "./i18n";

const BATCH = 100;

const pad = (n) => String(n).padStart(2, "0");
const date = (at) => new Date(at * 1000);
const clock = (at) => `${pad(date(at).getHours())}:${pad(date(at).getMinutes())}`;
const clockS = (at) => `${clock(at)}:${pad(date(at).getSeconds())}`;
const monthName = (at) => new Intl.DateTimeFormat(intlLocale(), { month: "short" }).format(date(at));
const day = (at) =>
    t("date.day", { month: date(at).getMonth() + 1, monthName: monthName(at), day: date(at).getDate() });
export const stamp = (at, now) => (day(at) === day(now) ? clock(at) : `${day(at)} ${clock(at)}`);
export const stampS = (at, now) => (day(at) === day(now) ? clockS(at) : `${day(at)} ${clockS(at)}`);

/** 时间倒序事件流列表（支持视角筛选，跨天分段与触底增量加载）。 */
export function ListView({ workspaceID = 0, m, lens, onResetLens, focus, onSelect, toNewest = 0 }) {
    const scroller = React.useRef(null);
    const sentinel = React.useRef(null);
    const resetKey = `${workspaceID}|${lens}`;
    const [windowState, setWindowState] = React.useState({ key: resetKey, limit: BATCH });
    const limit = windowState.key === resetKey ? windowState.limit : BATCH;

    React.useEffect(() => {
        const el = scroller.current;
        if (!toNewest || !el) return;
        const reduce = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
        el.scrollTo({ top: 0, behavior: reduce ? "auto" : "smooth" });
    }, [toNewest]);

    const events = React.useMemo(() => {
        const test = lensOf(lens).test;
        const pass = (n) => !test || test(m, n);
        return listEvents(m).filter((e) => pass(m.nodes.get(e.id)));
    }, [m, lens]);

    const shown = events.slice(0, limit);
    const hasMore = shown.length < events.length;

    // biome-ignore lint/correctness/useExhaustiveDependencies: 每多画一批（shown.length 变了）都重新观察底部的哨兵
    React.useEffect(() => {
        const root = scroller.current;
        const target = sentinel.current;
        if (!hasMore || !root || !target || typeof IntersectionObserver === "undefined") return undefined;
        const observer = new IntersectionObserver(
            (entries) => {
                if (!entries.some((entry) => entry.isIntersecting)) return;
                setWindowState((prev) => ({
                    key: resetKey,
                    limit: Math.min(events.length, (prev.key === resetKey ? prev.limit : BATCH) + BATCH),
                }));
            },
            { root, rootMargin: "320px" },
        );
        observer.observe(target);
        return () => observer.disconnect();
    }, [hasMore, shown.length, events.length, resetKey]);

    // 跨天时按天分组，超过 24 小时省略秒数。
    const oldest = events.length ? events[events.length - 1].at : m.now;
    const split = day(oldest) !== day(m.now);
    const long = m.now - oldest > 86400;
    let lastDay = "";
    const body = shown.map((e, i) => {
        const n = m.nodes.get(e.id);
        const src = e.from ? m.nodes.get(e.from) : null;
        const header = split && day(e.at) !== lastDay ? day(e.at) : null;
        lastDay = day(e.at);
        return (
            // biome-ignore lint/suspicious/noArrayIndexKey: 同一节点同一时刻的同一动作可能记了几条，位置区分它们
            <React.Fragment key={`${e.id}-${e.verb}-${e.at}-${i}`}>
                {header ? (
                    <div className={cn("pb-1 text-xs font-medium text-foreground", i > 0 ? "pt-4" : "pt-1")}>
                        {header}
                    </div>
                ) : null}
                <button
                    type="button"
                    onClick={() => onSelect(n.id)}
                    className={cn(
                        "-mx-2 grid w-[calc(100%+16px)] grid-cols-[64px_16px_minmax(0,1fr)] items-start gap-2.5 rounded-md px-2 py-[7px] text-left text-xs text-muted-foreground transition-colors hover:bg-fill active:bg-fill-strong",
                        focus === n.id && "bg-fill-strong hover:bg-fill-strong",
                    )}
                >
                    <span className="tabular-nums">{long ? clock(e.at) : clockS(e.at)}</span>
                    <Shape node={n} className="mt-0.5" />
                    <span className="min-w-0">
                        <b className="font-medium text-foreground">
                            <Who m={m} by={e.by} id={e.byId} />
                        </b>{" "}
                        <span className={e.state ? toneText({ kind: "dispatch", state: e.state }) : ""}>
                            {e.verb}
                            {e.state
                                ? `${t("common.labelSeparator")}${nodeStatus({ kind: "dispatch", state: e.state })}`
                                : ""}
                        </span>{" "}
                        {src ? (
                            <span className="text-foreground">{src.title || src.content.description} → </span>
                        ) : null}
                        <span className="text-foreground">{n.title || n.content.description}</span>
                    </span>
                </button>
            </React.Fragment>
        );
    });

    return (
        <div
            ref={scroller}
            data-timeline-list=""
            className="flex min-h-0 min-w-0 flex-1 flex-col overflow-x-hidden overflow-y-auto px-5 pb-8 pt-0.5 scroll-y @max-2xl:px-3"
        >
            {shown.length ? (
                <div>
                    {body}
                    {hasMore ? <div ref={sentinel} aria-hidden className="h-4" /> : null}
                </div>
            ) : (
                <ListEmpty kind="filtered" onClear={lens !== "all" ? onResetLens : undefined} />
            )}
        </div>
    );
}
