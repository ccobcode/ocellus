import { ChevronDown, ChevronUp, Search, X } from "lucide-react";
import * as React from "react";
import { searchSession } from "@/agent/lib/client";
import type { MessageMatch } from "@/agent/lib/types";
import { Tip } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { cn } from "@ocellus/design";
import { useWide } from "@/window";

const OPEN = "ocellus:feed-find";

export const openFeedFind = () => window.dispatchEvent(new Event(OPEN));

export function FeedFindButton() {
    const t = useT();
    return (
        <Tip label={t("feed.find.label")}>
            <Button
                variant="ghost"
                size="icon-xs"
                aria-label={t("feed.find.label")}
                onClick={openFeedFind}
                className="pointer-events-auto shrink-0 text-subtle-foreground hover:text-foreground"
            >
                <Search className="size-3.5" />
            </Button>
        </Tip>
    );
}

function rangesIn(root: HTMLElement, query: string): Range[] {
    const needle = query.toLowerCase();
    const out: Range[] = [];
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        const text = node.textContent?.toLowerCase() ?? "";
        for (let at = text.indexOf(needle); at >= 0; at = text.indexOf(needle, at + needle.length)) {
            const range = document.createRange();
            range.setStart(node, at);
            range.setEnd(node, at + needle.length);
            out.push(range);
        }
    }
    return out;
}

/** 经 CSS Custom Highlight API 标注命中范围, 保持 DOM 不变. */
function paint(all: Range[], current: Range[]) {
    if (typeof CSS === "undefined" || !("highlights" in CSS) || typeof Highlight === "undefined") return;
    if (all.length) CSS.highlights.set("feed-find", new Highlight(...all));
    else CSS.highlights.delete("feed-find");
    if (current.length) CSS.highlights.set("feed-find-current", new Highlight(...current));
    else CSS.highlights.delete("feed-find-current");
}

/** 会话时间线全历史检索框: 按 seq 跳转并高亮当前 DOM 命中项. */
export function FeedFind({
    sessionID,
    content,
    version,
    jump,
}: {
    sessionID: number;
    content: React.RefObject<HTMLDivElement | null>;
    version: unknown;
    jump: (seq: number) => void;
}) {
    const t = useT();
    const docked = useWide();
    const [open, setOpen] = React.useState(false);
    const [query, setQuery] = React.useState("");
    const [matches, setMatches] = React.useState<MessageMatch[] | null>(null);
    const [error, setError] = React.useState("");
    const [at, setAt] = React.useState(0);
    const input = React.useRef<HTMLInputElement>(null);
    const q = query.trim();

    const show = React.useCallback(() => {
        setOpen(true);
        requestAnimationFrame(() => input.current?.select());
    }, []);
    React.useEffect(() => {
        window.addEventListener(OPEN, show);
        return () => window.removeEventListener(OPEN, show);
    }, [show]);

    React.useEffect(() => {
        if (!open || !q) {
            setMatches(null);
            setError("");
            return;
        }
        const ctrl = new AbortController();
        const timer = window.setTimeout(() => {
            searchSession(sessionID, q, ctrl.signal)
                .then((items) => {
                    setMatches(items);
                    setError("");
                    setAt(0);
                    if (items.length) jump(items[0].seq);
                })
                .catch((err: unknown) => {
                    if (!ctrl.signal.aborted) setError(err instanceof Error ? err.message : String(err));
                });
        }, 250);
        return () => {
            window.clearTimeout(timer);
            ctrl.abort();
        };
    }, [open, q, sessionID, jump]);

    const current = matches?.[at]?.seq;
    // biome-ignore lint/correctness/useExhaustiveDependencies: version 是时间线的内容, 变了要重标 (在 DOM 里找命中处)
    React.useEffect(() => {
        const root = content.current;
        if (!open || !q || !root) {
            paint([], []);
            return;
        }
        const row = current === undefined ? null : root.querySelector<HTMLElement>(`[data-seq="${current}"]`);
        paint(rangesIn(root, q), row ? rangesIn(row, q) : []);
    }, [open, q, current, content, version]);
    React.useEffect(() => () => paint([], []), []);

    const go = (step: number) => {
        if (!matches?.length) return;
        const next = (at + step + matches.length) % matches.length;
        setAt(next);
        jump(matches[next].seq);
    };
    const close = () => {
        setOpen(false);
        setQuery("");
    };

    if (!open) return null;
    const total = matches?.length ?? 0;
    return (
        <div
            className={cn("pointer-events-none absolute inset-x-3 z-30 flex justify-end", docked ? "top-2" : "top-14")}
        >
            <search className="pointer-events-auto flex h-9 max-w-full items-center" aria-label={t("feed.find.label")}>
                <div className="flex h-8 w-80 max-w-full items-center gap-1 rounded-lg border border-border bg-background pr-1 pl-2.5">
                    <Search aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
                    <input
                        ref={input}
                        value={query}
                        onChange={(e) => setQuery(e.target.value)}
                        onKeyDown={(e) => {
                            if (matchesShortcut(e, "input.cancel")) {
                                e.preventDefault();
                                e.stopPropagation();
                                close();
                                return;
                            }
                            const step = matchesShortcut(e, "search.next")
                                ? 1
                                : matchesShortcut(e, "search.previous")
                                  ? -1
                                  : 0;
                            if (step) {
                                e.preventDefault();
                                go(step);
                            }
                        }}
                        placeholder={t("feed.find.placeholder")}
                        aria-label={t("feed.find.placeholder")}
                        autoComplete="off"
                        spellCheck={false}
                        className="h-full min-w-0 flex-1 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
                    />
                    <span
                        className={cn("shrink-0 text-2xs tabular-nums text-muted-foreground", error && "text-danger")}
                        title={error || undefined}
                    >
                        {error
                            ? t("feed.find.failed")
                            : !q || matches === null
                              ? null
                              : total
                                ? t("feed.find.count", { n: at + 1, total })
                                : t("feed.find.none")}
                    </span>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        muted
                        aria-label={t("feed.find.older")}
                        disabled={!total}
                        onClick={() => go(1)}
                    >
                        <ChevronUp />
                    </Button>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        muted
                        aria-label={t("feed.find.newer")}
                        disabled={!total}
                        onClick={() => go(-1)}
                    >
                        <ChevronDown />
                    </Button>
                    <Button variant="ghost" size="icon-xs" muted aria-label={t("feed.find.close")} onClick={close}>
                        <X />
                    </Button>
                </div>
            </search>
        </div>
    );
}
