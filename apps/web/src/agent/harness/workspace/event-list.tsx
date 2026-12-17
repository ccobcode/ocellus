import {
    cn,
    Collapsible,
    CollapsibleContent,
    CollapsibleTrigger,
    type Status,
    StatusBadge,
    stripAnsi,
} from "@ocellus/design";
import { ChevronRight } from "lucide-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useT } from "@/i18n";

/** 结构化事件代码块语言标识 (见 @docs/runtime/plugin-protocol.md), 按行解析 JSON 对象. */
export const EVENTS_LANG = "events";

export type EventLine = { item: Record<string, unknown> } | { raw: string };

/** 逐行解析 JSON 对象; 无任何合法对象行时返回 null 以回退普通代码块. */
export function parseEvents(source: string): EventLine[] | null {
    const lines = source
        .split("\n")
        .filter((line) => line.trim())
        .map((line): EventLine => {
            try {
                const value: unknown = JSON.parse(line);
                if (value && typeof value === "object" && !Array.isArray(value))
                    return { item: value as Record<string, unknown> };
            } catch {
                // 不是 JSON: 照原文显示
            }
            return { raw: line };
        });
    return lines.some((line) => "item" in line) ? lines : null;
}

const DONE = new Set(["completed", "succeeded", "met", "valid", "approved"]);
const FAILED = new Set(["failed", "invalid", "rejected"]);
const DROPPED = new Set(["abandoned", "withdrawn", "cancelled", "canceled", "closed"]);
const statusOf = (status: string): Status =>
    DONE.has(status) ? "done" : FAILED.has(status) ? "fail" : DROPPED.has(status) ? "stop" : "idle";
const statusWord = (status: string) => {
    const word = status.replaceAll("_", " ");
    return word.charAt(0).toUpperCase() + word.slice(1);
};
const HEAD = new Set(["event", "title", "status", "from"]);
const ROW = "border-t border-border py-3 first:border-t-0 first:pt-0 last:pb-0";
const VISIBLE_ITEMS = 5;

type Renderers = {
    text: (value: string) => ReactNode;
    markdown: (value: string) => ReactNode;
};

export function EventList({ lines, ...render }: { lines: EventLine[] } & Renderers) {
    return (
        <div className="not-md my-3 flex min-w-0 flex-col select-text first:mt-0 last:mb-0 [&_.inline-flex]:max-w-full">
            {lines.map((line, i) =>
                "raw" in line ? (
                    <pre
                        // biome-ignore lint/suspicious/noArrayIndexKey: 代码块里的行, 次序即身份
                        key={i}
                        className={cn(ROW, "font-mono text-xs break-all whitespace-pre-wrap text-muted-foreground")}
                    >
                        {stripAnsi(line.raw)}
                    </pre>
                ) : (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 代码块里的行, 次序即身份
                    <EventRow key={i} item={line.item} {...render} />
                ),
            )}
        </div>
    );
}

function EventRow({ item, ...render }: { item: Record<string, unknown> } & Renderers) {
    const field = (key: string) => {
        const value = item[key];
        return typeof value === "string" || typeof value === "number" ? String(value) : "";
    };
    const [status, kind, title, from] = ["status", "event", "title", "from"].map(field);
    const body = item.body_markdown;
    const hasBody = typeof body === "string" && body.trim().length > 0;
    const rest = Object.entries(item).filter(([key]) => !HEAD.has(key) && !(hasBody && key === "body_markdown"));
    return (
        <div className={cn(ROW, "flex min-w-0 flex-col gap-2.5")}>
            <header className="min-w-0 space-y-1">
                {title ? (
                    <div className="min-w-0 text-sm leading-6 font-medium wrap-anywhere text-foreground">
                        <ContentPreview value={title} {...render} />
                    </div>
                ) : null}
                <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-2xs leading-5">
                    {status ? <StatusBadge size="sm" status={statusOf(status)} label={statusWord(status)} /> : null}
                    {kind ? (
                        <span className="min-w-0 font-mono wrap-anywhere text-subtle-foreground">{kind}</span>
                    ) : null}
                    {from ? (
                        <span className="ml-auto min-w-0 max-w-full text-xs text-muted-foreground">
                            {render.text(from)}
                        </span>
                    ) : null}
                </div>
            </header>
            {rest.length ? <Fields entries={rest} {...render} /> : null}
            {hasBody ? (
                <div className={cn(rest.length > 0 && "mt-1 border-t border-border-subtle pt-2")}>
                    <ContentPreview value={body} mode="body" {...render} />
                </div>
            ) : null}
        </div>
    );
}

function Fields({ entries, ...render }: { entries: [string, unknown][] } & Renderers) {
    return (
        <dl className="@container/fields min-w-0 space-y-2 text-xs leading-5">
            {entries.map(([key, value]) => {
                const grouped = value !== null && typeof value === "object" && Object.keys(value).length > 0;
                return (
                    <div
                        key={key}
                        className={
                            grouped
                                ? "min-w-0 space-y-1.5"
                                : "grid min-w-0 grid-cols-1 gap-x-4 gap-y-0.5 @min-[24rem]/fields:grid-cols-[8rem_minmax(0,1fr)]"
                        }
                    >
                        <dt className="min-w-0 truncate font-mono text-2xs text-subtle-foreground">
                            {key}
                            {Array.isArray(value) && value.length > 0 ? (
                                <span className="ml-2 tabular-nums">{value.length}</span>
                            ) : null}
                        </dt>
                        <dd className="min-w-0 wrap-anywhere text-foreground">
                            <Value value={value} {...render} />
                        </dd>
                    </div>
                );
            })}
        </dl>
    );
}

const CLAMP = {
    text: "line-clamp-3",
    field: "max-h-[4.6em] overflow-hidden",
    body: "max-h-48 overflow-hidden",
} as const;

/** 按实际排版高度折叠预览, 保留完整内容供展开和引用跳转. */
function ContentPreview({ value, mode = "text", ...render }: { value: string; mode?: keyof typeof CLAMP } & Renderers) {
    const t = useT();
    const id = useId();
    const box = useRef<HTMLDivElement>(null);
    const inner = useRef<HTMLDivElement>(null);
    const [expanded, setExpanded] = useState(false);
    const [clipped, setClipped] = useState(false);
    useEffect(() => {
        const outer = box.current,
            content = inner.current;
        if (!value) {
            setClipped(false);
            return;
        }
        if (!outer || !content || expanded) return;
        const measure = () => setClipped(content.scrollHeight > outer.clientHeight + 1);
        const observer = new ResizeObserver(measure);
        observer.observe(outer);
        observer.observe(content);
        measure();
        return () => observer.disconnect();
    }, [value, expanded]);
    return (
        <div className="min-w-0">
            <div id={id} ref={box} className={cn("min-w-0", !expanded && CLAMP[mode])}>
                <div ref={inner} className={cn("min-w-0", mode === "text" && "whitespace-pre-wrap")}>
                    {mode === "text" ? render.text(value) : render.markdown(value)}
                </div>
            </div>
            {clipped || expanded ? (
                <button
                    type="button"
                    aria-expanded={expanded}
                    aria-controls={id}
                    onClick={() => setExpanded(!expanded)}
                    className="mt-1 inline-flex max-w-full items-center gap-1 rounded-xs text-2xs leading-5 font-normal text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                    <ChevronRight
                        className={cn("size-3 shrink-0 transition-transform", expanded && "rotate-90")}
                        aria-hidden
                    />
                    {t(expanded ? "fold.collapse" : "fold.show")}
                </button>
            ) : null}
        </div>
    );
}

function Value({ value, ...render }: { value: unknown } & Renderers) {
    if (Array.isArray(value)) return <ArrayValue items={value} {...render} />;
    if (value && typeof value === "object") {
        const entries = Object.entries(value);
        return entries.length ? <Fields entries={entries} {...render} /> : <span className="font-mono">{"{}"}</span>;
    }
    if (typeof value === "string") return <ContentPreview value={value} mode="field" {...render} />;
    return <span className="font-mono">{String(value)}</span>;
}

function ArrayItems({ items, ...render }: { items: unknown[] } & Renderers) {
    return (
        <ul className="flex min-w-0 flex-col gap-2.5">
            {items.map((entry, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 数组的项, 次序即身份
                <li key={i} className="min-w-0 border-l border-border-subtle pl-3">
                    <Value value={entry} {...render} />
                </li>
            ))}
        </ul>
    );
}

function ArrayValue({ items, ...render }: { items: unknown[] } & Renderers) {
    const t = useT();
    if (!items.length) return <span className="font-mono">{"[]"}</span>;
    if (items.length <= VISIBLE_ITEMS) return <ArrayItems items={items} {...render} />;
    return (
        <Collapsible className="space-y-1">
            <ArrayItems items={items.slice(0, VISIBLE_ITEMS)} {...render} />
            <CollapsibleTrigger className="group flex items-center gap-1 rounded-xs text-2xs text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring">
                <ChevronRight className="size-3 transition-transform group-data-[state=open]:rotate-90" aria-hidden />
                <span className="group-data-[state=open]:hidden">
                    {t("session.more", { count: items.length - VISIBLE_ITEMS })}
                </span>
                <span className="hidden group-data-[state=open]:inline">{t("fold.collapse")}</span>
            </CollapsibleTrigger>
            <CollapsibleContent>
                <ArrayItems items={items.slice(VISIBLE_ITEMS)} {...render} />
            </CollapsibleContent>
        </Collapsible>
    );
}
