// 文件查找替换栏 (包装 @codemirror/search) 与 Markdown 预览共用查找栏.
import { matchesShortcut, type ShortcutId } from "@/keyboard";
import {
    closeSearchPanel,
    findNext,
    findPrevious,
    getSearchQuery,
    replaceAll,
    replaceNext,
    SearchQuery,
    setSearchQuery,
} from "@codemirror/search";
import type { EditorView, Panel, ViewUpdate } from "@codemirror/view";
import {
    ArrowDown,
    ArrowUp,
    CaseSensitive,
    ChevronRight,
    Regex,
    Replace,
    ReplaceAll,
    Search,
    WholeWord,
    X,
} from "lucide-react";
import * as React from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { tNow } from "@/i18n";
import { cn } from "@ocellus/design";

const MAX_COUNT = 9999;

type Query = { search: string; caseSensitive: boolean; wholeWord: boolean; regexp: boolean };
type Count = { n: number; current: number };

function countMatches(view: EditorView, q: SearchQuery): Count {
    const sel = view.state.selection.main;
    let n = 0;
    let current = 0;
    const it = q.getCursor(view.state);
    for (let r = it.next(); !r.done && n < MAX_COUNT; r = it.next()) {
        n++;
        if (r.value.from === sel.from && r.value.to === sel.to) current = n;
    }
    return { n, current };
}

function IconButton({
    label,
    on,
    disabled,
    onClick,
    className,
    children,
}: {
    label: string;
    on?: boolean;
    disabled?: boolean;
    onClick: () => void;
    className?: string;
    children: React.ReactNode;
}) {
    return (
        <button
            type="button"
            title={label}
            aria-label={label}
            aria-pressed={on}
            disabled={disabled}
            // 避免抢走查找框焦点.
            onMouseDown={(e) => e.preventDefault()}
            onClick={onClick}
            className={cn(
                "flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-fill hover:text-foreground focus-ring disabled:pointer-events-none disabled:opacity-35 [&_svg]:size-4",
                on && "bg-fill-strong text-foreground hover:bg-fill-strong",
                className,
            )}
        >
            {children}
        </button>
    );
}

const field =
    "flex h-7 max-w-md min-w-0 flex-1 items-center gap-0.5 rounded-lg border border-border bg-background pr-0.5 focus-within:border-input";
const input =
    "h-full min-w-0 flex-1 bg-transparent pl-2.5 font-mono text-xs text-foreground outline-none placeholder:font-sans placeholder:text-muted-foreground";
const toggle = "size-6 [&_svg]:size-3.5";

function FindBar({
    query,
    valid,
    count,
    onChange,
    onNext,
    onPrevious,
    onClose,
    replace,
}: {
    query: Query;
    valid: boolean;
    count: Count | null;
    onChange: (patch: Partial<Query>) => void;
    onNext: () => void;
    onPrevious: () => void;
    onClose: () => void;
    replace?: { text: string; onChange: (text: string) => void; next: () => void; all: () => void };
}) {
    const [replacing, setReplacing] = React.useState(!!replace?.text);
    const [text, setText] = React.useState(query.search);
    const [replaceText, setReplaceText] = React.useState(replace?.text ?? "");
    React.useEffect(() => setText(query.search), [query.search]);
    React.useEffect(() => setReplaceText(replace?.text ?? ""), [replace?.text]);
    const main = React.useRef<HTMLInputElement>(null);
    React.useEffect(() => {
        main.current?.focus();
        main.current?.select();
    }, []);

    const none = !count?.n;
    const status = !query.search
        ? ""
        : !valid
          ? tNow("editor.find.invalid")
          : none
            ? tNow("editor.find.none")
            : `${count?.current || "?"}/${count?.n}${(count?.n ?? 0) >= MAX_COUNT ? "+" : ""}`;
    const onKey = (e: React.KeyboardEvent, commands: [ShortcutId, () => void][]) => {
        if (matchesShortcut(e, "input.cancel")) {
            e.preventDefault();
            e.stopPropagation();
            return onClose();
        }
        const run = commands.find(([id]) => matchesShortcut(e, id))?.[1];
        if (!run) return;
        e.preventDefault();
        run();
    };

    return (
        <div className="flex shrink-0 items-start gap-1 border-b border-border-subtle bg-background py-1.5 pr-2 pl-3">
            <div className="flex h-7 shrink-0 items-center">
                {replace ? (
                    <IconButton
                        label={replacing ? tNow("editor.find.hideReplace") : tNow("editor.find.showReplace")}
                        onClick={() => setReplacing(!replacing)}
                        className={toggle}
                    >
                        <ChevronRight className={cn("transition-transform duration-200", replacing && "rotate-90")} />
                    </IconButton>
                ) : (
                    <span className="flex size-6 items-center justify-center text-subtle-foreground">
                        <Search className="size-3.5" />
                    </span>
                )}
            </div>
            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                <div className="flex items-center gap-1">
                    <div className={field}>
                        <input
                            ref={main}
                            main-field="true"
                            aria-label={tNow("editor.find.placeholder")}
                            placeholder={tNow("editor.find.placeholder")}
                            value={text}
                            spellCheck={false}
                            onChange={(e) => {
                                setText(e.target.value);
                                onChange({ search: e.target.value });
                            }}
                            onKeyDown={(e) =>
                                onKey(e, [
                                    ["search.previous", onPrevious],
                                    ["search.next", onNext],
                                ])
                            }
                            className={input}
                        />
                        <IconButton
                            label={tNow("editor.find.case")}
                            on={query.caseSensitive}
                            onClick={() => onChange({ caseSensitive: !query.caseSensitive })}
                            className={toggle}
                        >
                            <CaseSensitive />
                        </IconButton>
                        <IconButton
                            label={tNow("editor.find.word")}
                            on={query.wholeWord}
                            onClick={() => onChange({ wholeWord: !query.wholeWord })}
                            className={toggle}
                        >
                            <WholeWord />
                        </IconButton>
                        <IconButton
                            label={tNow("editor.find.regexp")}
                            on={query.regexp}
                            onClick={() => onChange({ regexp: !query.regexp })}
                            className={toggle}
                        >
                            <Regex />
                        </IconButton>
                    </div>
                    <span
                        aria-live="polite"
                        className={cn(
                            "w-16 shrink-0 text-center text-xs whitespace-nowrap text-muted-foreground tabular-nums",
                            query.search && (!valid || none) && "text-danger",
                        )}
                    >
                        {status}
                    </span>
                    <IconButton label={tNow("editor.find.prev")} disabled={none} onClick={onPrevious}>
                        <ArrowUp />
                    </IconButton>
                    <IconButton label={tNow("editor.find.next")} disabled={none} onClick={onNext}>
                        <ArrowDown />
                    </IconButton>
                    <IconButton label={tNow("editor.find.close")} onClick={onClose} className="ml-auto">
                        <X />
                    </IconButton>
                </div>
                {replace && replacing && (
                    <div className="flex items-center gap-1">
                        <div className={field}>
                            <input
                                aria-label={tNow("editor.find.replacePlaceholder")}
                                placeholder={tNow("editor.find.replacePlaceholder")}
                                value={replaceText}
                                spellCheck={false}
                                onChange={(e) => {
                                    setReplaceText(e.target.value);
                                    replace.onChange(e.target.value);
                                }}
                                onKeyDown={(e) =>
                                    onKey(e, [
                                        ["search.replaceAll", replace.all],
                                        ["search.next", replace.next],
                                    ])
                                }
                                className={input}
                            />
                        </div>
                        <span className="w-16 shrink-0" />
                        <IconButton label={tNow("editor.find.replaceOne")} disabled={none} onClick={replace.next}>
                            <Replace />
                        </IconButton>
                        <IconButton label={tNow("editor.find.replaceAll")} disabled={none} onClick={replace.all}>
                            <ReplaceAll />
                        </IconButton>
                        <span className="ml-auto size-7 shrink-0" />
                    </div>
                )}
            </div>
        </div>
    );
}

function SearchBox({ view }: { view: EditorView }) {
    const q = getSearchQuery(view.state);
    const set = (patch: Partial<Pick<SearchQuery, "search" | "caseSensitive" | "wholeWord" | "regexp" | "replace">>) =>
        view.dispatch({
            effects: setSearchQuery.of(
                new SearchQuery({
                    search: q.search,
                    caseSensitive: q.caseSensitive,
                    wholeWord: q.wholeWord,
                    regexp: q.regexp,
                    replace: q.replace,
                    ...patch,
                }),
            ),
        });
    return (
        <FindBar
            query={q}
            valid={q.valid}
            count={q.valid ? countMatches(view, q) : null}
            onChange={set}
            onNext={() => findNext(view)}
            onPrevious={() => findPrevious(view)}
            onClose={() => closeSearchPanel(view)}
            replace={{
                text: q.replace,
                onChange: (replace) => set({ replace }),
                next: () => replaceNext(view),
                all: () => replaceAll(view),
            }}
        />
    );
}

export function searchPanel(view: EditorView): Panel {
    const dom = document.createElement("div");
    const root = createRoot(dom);
    const render = () => root.render(<SearchBox view={view} />);
    return {
        dom,
        top: true,
        mount: () => {
            flushSync(render);
            const el = dom.querySelector<HTMLInputElement>("[main-field]");
            el?.focus();
            el?.select();
        },
        update: (u: ViewUpdate) => {
            if (
                u.docChanged ||
                u.selectionSet ||
                u.transactions.some((t) => t.effects.some((e) => e.is(setSearchQuery)))
            )
                render();
        },
        // 延后卸载 React 根以避免在 CodeMirror 更新周期内重入.
        destroy: () => void setTimeout(() => root.unmount()),
    };
}

function toRegExp(q: Query) {
    const source = q.regexp ? q.search : q.search.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    try {
        return q.wholeWord
            ? new RegExp(`(?<![\\p{L}\\p{N}_])(?:${source})(?![\\p{L}\\p{N}_])`, q.caseSensitive ? "gu" : "giu")
            : new RegExp(source, q.caseSensitive ? "g" : "gi");
    } catch {
        return null;
    }
}

/** 页面里所有匹配的位置. ponytail: 逐个文本节点匹配, 跨了加粗, 链接这类标签的文字找不到; 要找时把文本节点拼起来再映射回去. */
function findRanges(root: HTMLElement, re: RegExp) {
    const ranges: Range[] = [];
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node && ranges.length < MAX_COUNT; node = walker.nextNode())
        for (const m of (node.nodeValue ?? "").matchAll(re)) {
            if (!m[0]) continue;
            const r = new Range();
            r.setStart(node, m.index);
            r.setEnd(node, m.index + m[0].length);
            ranges.push(r);
        }
    return ranges;
}

// 使用 CSS Custom Highlight API 标出匹配, 避免修改预览 DOM 触发 MutationObserver.
const ALL = "feed-find";
const CURRENT = "feed-find-current";
const paint = (name: string, ranges: Range[]) => {
    if (typeof CSS === "undefined" || !("highlights" in CSS)) return;
    if (ranges.length) CSS.highlights.set(name, new Highlight(...ranges));
    else CSS.highlights.delete(name);
};

export function PreviewFind({ root, onClose }: { root: React.RefObject<HTMLElement | null>; onClose: () => void }) {
    const [query, setQuery] = React.useState<Query>({
        search: "",
        caseSensitive: false,
        wholeWord: false,
        regexp: false,
    });
    const [ranges, setRanges] = React.useState<Range[]>([]);
    const [current, setCurrent] = React.useState(0);
    const re = query.search ? toRegExp(query) : null;
    const source = re && `${re.source}/${re.flags}`;

    const [version, setVersion] = React.useState(0);
    React.useEffect(() => {
        const el = root.current;
        if (!el) return;
        const mo = new MutationObserver(() => setVersion((v) => v + 1));
        mo.observe(el, { subtree: true, childList: true, characterData: true });
        return () => mo.disconnect();
    }, [root]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: source 是 re 的写法, version 是预览的内容
    React.useEffect(() => {
        const found = re && root.current ? findRanges(root.current, re) : [];
        setRanges(found);
        setCurrent((c) => Math.min(c, Math.max(found.length - 1, 0)));
    }, [source, version]);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 换了查询回到第一处
    React.useEffect(() => setCurrent(0), [source]);

    React.useEffect(() => {
        paint(ALL, ranges);
        const r = ranges[current];
        paint(CURRENT, r ? [r] : []);
        const el = root.current;
        if (!r || !el) return;
        const box = r.getBoundingClientRect();
        const view = el.getBoundingClientRect();
        if (box.top < view.top || box.bottom > view.bottom)
            el.scrollTop += box.top - view.top - (view.height - box.height) / 2;
    }, [ranges, current, root]);
    React.useEffect(
        () => () => {
            paint(ALL, []);
            paint(CURRENT, []);
        },
        [],
    );

    const step = (d: number) => ranges.length && setCurrent((c) => (c + d + ranges.length) % ranges.length);
    return (
        <FindBar
            query={query}
            valid={!query.search || !!re}
            count={re ? { n: ranges.length, current: ranges.length ? current + 1 : 0 } : null}
            onChange={(patch) => setQuery((q) => ({ ...q, ...patch }))}
            onNext={() => step(1)}
            onPrevious={() => step(-1)}
            onClose={onClose}
        />
    );
}
