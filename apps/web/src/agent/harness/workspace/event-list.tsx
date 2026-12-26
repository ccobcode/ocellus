import { cn, EMPTY_TEXT, formatClock, formatTime, type Status, StatusGlyph, stripAnsi } from "@ocellus/design";
import { ChevronRight } from "lucide-react";
import { type ReactNode, useContext, useEffect, useId, useMemo, useRef, useState } from "react";
import { firstLine, HoldContext, RowDot } from "@/agent/feed/row";
import { useLocale, useT } from "@/i18n";

/** 结构化事件代码块语言标识（见 @docs/runtime/plugin-protocol.md），按行解析 JSON 对象。 */
export const EVENTS_LANG = "events";

export type EventLine = { item: Record<string, unknown> } | { raw: string };

/** 逐行解析 JSON 对象；无任何合法对象行时返回 null 以回退普通代码块。 */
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

const DONE = new Set(["completed", "succeeded", "met", "valid", "approved", "confirmed"]);
const FAILED = new Set(["failed", "invalid", "rejected"]);
const DROPPED = new Set(["abandoned", "withdrawn", "cancelled", "canceled", "closed"]);
const statusOf = (status: string): Status =>
    DONE.has(status) ? "done" : FAILED.has(status) ? "fail" : DROPPED.has(status) ? "stop" : "idle";
const statusWord = (status: string) => {
    const word = status.replaceAll("_", " ");
    return word.charAt(0).toUpperCase() + word.slice(1);
};
/** 事件的要点，取第一个有值的键：收起时是标题下的一行摘要，展开后是不带键名的首段。 */
const LEADS = ["reason", "error", "summary", "claim", "content", "instructions"];
const REFS = /^(?:@\{[^}\s]+\}\s*)+$/;
const FACT_CHARS = 32;
const VISIBLE_ITEMS = 5;

type Entry = [key: string, value: unknown];
type Renderers = {
    text: (value: string) => ReactNode;
    markdown: (value: string) => ReactNode;
};

const isText = (value: unknown): value is string => typeof value === "string" && value.trim().length > 0;
const isRefs = (value: unknown) => typeof value === "string" && REFS.test(value);
const isEmpty = (value: unknown) => typeof value === "object" && value !== null && Object.keys(value).length === 0;
/** 一两个词说得完的值：数字，短语，空集合，引用与引用列表，全部排进同一行。 */
const isFact = (value: unknown) =>
    isEmpty(value) ||
    (Array.isArray(value)
        ? value.length > 0 && value.length <= VISIBLE_ITEMS && value.every(isRefs)
        : typeof value === "string"
          ? isRefs(value) || (value.length <= FACT_CHARS && !value.includes("\n"))
          : typeof value !== "object" || value === null);
const keyName = (key: string) => key.replaceAll("_", " ");

interface EventView {
    title: string;
    kind: string;
    status: string;
    from: string;
    at: string;
    lead: string;
    body: string;
    facts: Entry[];
    fields: Entry[];
}

/** 把任意键的事件对象归成固定几块；没有专门位置的键一个不丢，短的归 facts，其余归 fields。 */
function viewOf(item: Record<string, unknown>): EventView {
    const text = (key: string) => {
        const value = item[key];
        return typeof value === "string" || typeof value === "number" ? String(value) : "";
    };
    const from = text("from");
    const at = Number.isNaN(Date.parse(text("at"))) ? "" : text("at");
    const lead = LEADS.find((key) => isText(item[key])) ?? "";
    const body = isText(item.body_markdown) ? item.body_markdown : "";
    const placed = new Set(["event", "title", "status", "from", lead]);
    if (at) placed.add("at");
    if (body) placed.add("body_markdown");
    if (from && item.actor === from) placed.add("actor");
    const rest = Object.entries(item).filter(([key]) => !placed.has(key));
    return {
        title: text("title") || text("event"),
        kind: text("title") ? text("event") : "",
        status: text("status"),
        from,
        at,
        lead: lead ? text(lead) : "",
        body,
        facts: rest.filter(([, value]) => isFact(value)),
        fields: rest.filter(([, value]) => !isFact(value)),
    };
}

/** 收起时的一行摘要：要点或正文的首行，都没有时列出事件里的数目（seq 是游标，不算）。 */
const gistOf = ({ lead, body, facts }: EventView) =>
    firstLine(lead || body).replaceAll("`", "") ||
    facts
        .filter(([key, value]) => typeof value === "number" && key !== "seq")
        .map(([key, value]) => `${keyName(key)} ${value}`)
        .join(" · ");

/** 事件清单：一件事一行，点开看细节；细节只有一级，与标题左缘对齐。只有一件事时直接展开。 */
export function EventList({ lines, ...render }: { lines: EventLine[] } & Renderers) {
    return (
        <div
            data-event-list=""
            className="not-md @container/events my-2 flex min-w-0 flex-col gap-0.5 select-text first:mt-0 last:mb-0"
        >
            {lines.map((line, i) =>
                "raw" in line ? (
                    <pre
                        // biome-ignore lint/suspicious/noArrayIndexKey: 代码块里的行，次序即身份
                        key={i}
                        className="py-1.5 pl-6 font-mono text-xs break-all whitespace-pre-wrap text-muted-foreground"
                    >
                        {stripAnsi(line.raw)}
                    </pre>
                ) : (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 代码块里的行，次序即身份
                    <EventRow key={i} item={line.item} alone={lines.length === 1} {...render} />
                ),
            )}
        </div>
    );
}

function EventRow({ item, alone, ...render }: { item: Record<string, unknown>; alone: boolean } & Renderers) {
    const locale = useLocale();
    const hold = useContext(HoldContext);
    const id = useId();
    const [open, setOpen] = useState(alone);
    const view = useMemo(() => viewOf(item), [item]);
    const gist = useMemo(() => gistOf(view), [view]);
    const word = view.status ? statusWord(view.status) : "";
    const status = statusOf(view.status);
    const label = [word, view.kind].filter(Boolean).join(" · ");
    // 第二行收起时是摘要，展开后换成状态与种类；两态都占一行，标题行不随开合变高
    const note = open ? label || gist : gist || label;
    return (
        <div data-event="" className="min-w-0">
            {/* 展开键铺满整行垫在底下，行内的引用标签仍可单独点击 */}
            <div className="group/event relative -mx-2 flex min-w-0 items-start gap-2.5 rounded-md px-2 py-1.5 transition-colors hover:bg-fill">
                <button
                    type="button"
                    aria-expanded={open}
                    aria-controls={id}
                    aria-label={[word, view.title || gist].filter(Boolean).join(" · ") || undefined}
                    onClick={(ev) => {
                        hold(ev.currentTarget);
                        setOpen(!open);
                    }}
                    className="absolute inset-0 rounded-md focus-ring"
                />
                <span title={word || undefined} className="relative grid h-5 w-3.5 shrink-0 place-items-center">
                    {status === "idle" ? <RowDot /> : <StatusGlyph status={status} />}
                </span>
                <div className="pointer-events-none relative min-w-0 flex-1 [&_a]:pointer-events-auto [&_button]:pointer-events-auto">
                    <div className={"text-sm leading-5 font-medium wrap-anywhere"}>{render.text(view.title)}</div>
                    {note ? (
                        <div data-event-note="" className="truncate text-xs leading-5 text-muted-foreground">
                            {render.text(note)}
                        </div>
                    ) : null}
                </div>
                <div className="pointer-events-none relative flex h-5 shrink-0 items-center gap-2 text-xs text-subtle-foreground [&_a]:pointer-events-auto [&_button]:pointer-events-auto">
                    {view.from ? <span>{render.text(view.from)}</span> : null}
                    {view.at ? (
                        <time
                            dateTime={view.at}
                            title={formatTime(view.at)}
                            className="tabular-nums @max-[28rem]/events:hidden"
                        >
                            {formatClock(locale, view.at)}
                        </time>
                    ) : null}
                    <ChevronRight
                        aria-hidden
                        className={cn(
                            "size-3.5 transition-transform group-hover/event:text-foreground",
                            open && "rotate-90",
                        )}
                    />
                </div>
            </div>
            <div id={id} hidden={!open} className="min-w-0 pt-0.5 pb-3 pl-6">
                {open ? <EventDetails view={view} {...render} /> : null}
            </div>
        </div>
    );
}

function EventDetails({ view, text, markdown }: { view: EventView } & Renderers) {
    const { lead, body, facts, fields } = view;
    return (
        <div className="flex min-w-0 flex-col gap-2.5 text-xs leading-5">
            {facts.length ? (
                <div data-event-facts="" className="flex min-w-0 flex-wrap items-baseline gap-x-4 gap-y-0.5">
                    {facts.map(([key, value]) => (
                        <span key={key} className="min-w-0 wrap-anywhere">
                            <span className="mr-1.5 text-subtle-foreground">{keyName(key)}</span>
                            <Inline value={value} text={text} />
                        </span>
                    ))}
                </div>
            ) : null}
            {lead ? <ContentPreview value={lead} markdown={markdown} /> : null}
            {body ? <ContentPreview value={body} mode="body" markdown={markdown} /> : null}
            {fields.length ? (
                <dl className="grid min-w-0 grid-cols-1 gap-x-4 gap-y-0.5 @min-[28rem]/events:grid-cols-[fit-content(8rem)_minmax(0,1fr)] @min-[28rem]/events:gap-y-2">
                    {fields.map(([key, value]) => (
                        <div key={key} className="contents">
                            <dt className="text-subtle-foreground wrap-anywhere">{keyName(key)}</dt>
                            <dd className="min-w-0 wrap-anywhere @max-[28rem]/events:mb-2">
                                {typeof value === "string" ? (
                                    <ContentPreview value={value} markdown={markdown} />
                                ) : (
                                    <Items items={Array.isArray(value) ? value : [value]} text={text} />
                                )}
                            </dd>
                        </div>
                    ))}
                </dl>
            ) : null}
        </div>
    );
}

const CLAMP = {
    field: "max-h-32 overflow-hidden",
    body: "max-h-72 overflow-hidden",
} as const;

/** 按实际排版高度折叠预览，保留完整内容供展开和引用跳转。 */
function ContentPreview({
    value,
    mode = "field",
    markdown,
}: { value: string; mode?: keyof typeof CLAMP } & Pick<Renderers, "markdown">) {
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
                <div ref={inner} className="min-w-0">
                    {markdown(value)}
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

/** 列表每项一行，不再缩进；超出的条数点开补齐。 */
function Items({ items, text }: { items: unknown[] } & Pick<Renderers, "text">) {
    const t = useT();
    const [all, setAll] = useState(false);
    const more = items.length - VISIBLE_ITEMS;
    return (
        <>
            <ul className="flex min-w-0 flex-col gap-1">
                {(all ? items : items.slice(0, VISIBLE_ITEMS)).map((item, i) => (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 数组的项，次序即身份
                    <li key={i} className="min-w-0">
                        <Inline value={item} text={text} />
                    </li>
                ))}
            </ul>
            {more > 0 ? (
                <button
                    type="button"
                    aria-expanded={all}
                    onClick={() => setAll(!all)}
                    className="mt-0.5 rounded-xs text-muted-foreground hover:text-foreground focus-ring"
                >
                    {all ? t("fold.collapse") : t("session.more", { count: more })}
                </button>
            ) : null}
        </>
    );
}

/** 任意值排成一段连续文字：对象里的引用与要点直接写出，其余带键名跟在后面，嵌套再深也不另起一级。 */
function Inline({ value, text }: { value: unknown } & Pick<Renderers, "text">): ReactNode {
    if (typeof value === "string") return text(value);
    if (isEmpty(value)) return EMPTY_TEXT;
    if (value === null || typeof value !== "object") return <span className="tabular-nums">{String(value)}</span>;
    if (Array.isArray(value))
        return value.map((item, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 数组的项，次序即身份
            <span key={i}>
                {i > 0 ? (isRefs(item) ? " " : "; ") : null}
                <Inline value={item} text={text} />
            </span>
        ));
    const entries = Object.entries(value);
    const lead = LEADS.find((key) => isText((value as Record<string, unknown>)[key]));
    const plain = entries.filter(([key, v]) => key === lead || isRefs(v));
    const named = entries.filter(([key, v]) => key !== lead && !isRefs(v));
    return (
        <>
            {plain.map(([key, v], i) => (
                <span key={key} title={keyName(key)}>
                    {i > 0 ? " " : null}
                    <Inline value={v} text={text} />
                </span>
            ))}
            {named.map(([key, v], i) => (
                <span key={key} className="text-muted-foreground">
                    {i > 0 || plain.length > 0 ? " · " : null}
                    <span className="text-subtle-foreground">{keyName(key)}</span> <Inline value={v} text={text} />
                </span>
            ))}
        </>
    );
}
