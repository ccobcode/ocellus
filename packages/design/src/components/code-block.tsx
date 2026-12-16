import { FileCode2 } from "lucide-react";
import * as React from "react";
import { codeLanguage } from "../code-language.js";
import { type CodeHighlightToken, useDesign } from "../provider.js";
import { cn } from "../utils.js";
import { FOLD_LINES, Fold } from "./bits.js";
import { CopyButton } from "./copy-button.js";

const MAX_RENDER_LINES = 2000;
const FOLDED_LINES = FOLD_LINES + 4;

function DefaultTokens({ tokens }: { tokens: CodeHighlightToken[] }) {
    let offset = 0;
    const placed = tokens.map((tok) => {
        const at = offset;
        offset += tok.content.length;
        return { tok, at };
    });
    return (
        <>
            {placed.map(({ tok, at }) => (
                <span
                    key={at}
                    className={tok.className}
                    style={{
                        color: tok.color,
                        fontStyle: tok.fontStyle && tok.fontStyle & 1 ? "italic" : undefined,
                        fontWeight: tok.fontStyle && tok.fontStyle & 2 ? 600 : undefined,
                    }}
                >
                    {tok.content}
                </span>
            ))}
        </>
    );
}

export function CodeBlock({
    value,
    lang,
    title,
    label,
    bare = false,
    className,
}: {
    value?: string;
    lang?: string;
    title?: string;
    label?: React.ReactNode;
    bare?: boolean;
    className?: string;
}) {
    const { t, useCodeHighlight, renderCodeIcon } = useDesign();
    const [open, setOpen] = React.useState(false);
    const text = React.useMemo(() => (value ?? "").replace(/\r\n?/g, "\n"), [value]);
    const lines = React.useMemo(() => text.split("\n"), [text]);
    const language = React.useMemo(() => codeLanguage(lang, text), [lang, text]);
    const tokens = useCodeHighlight(text, language);
    const folded = lines.length > FOLD_LINES && !open;
    const shown = lines.slice(0, folded ? (bare ? FOLD_LINES : FOLDED_LINES) : MAX_RENDER_LINES);
    const truncated = open && lines.length > MAX_RENDER_LINES;
    const numbered = !bare && lines.length > 1;
    const width = `${String(shown.length).length}ch`;

    const rows = shown
        .map((text, at) => ({ text, n: at + 1 }))
        .map(({ text: ln, n }) => (
            <span key={n} className={cn("whitespace-pre", numbered && "grid grid-cols-[auto_minmax(0,1fr)] gap-x-3")}>
                {numbered && (
                    <span style={{ width }} className="text-right text-code-dim tabular-nums select-none">
                        {n}
                    </span>
                )}
                <span>{tokens?.[n - 1]?.length ? <DefaultTokens tokens={tokens[n - 1]} /> : ln || " "}</span>
            </span>
        ));

    if (bare) {
        return (
            <div
                className={cn(
                    "not-md group/code relative my-2.5 overflow-hidden rounded-md select-none first:mt-0 last:mb-0",
                    className,
                )}
            >
                <pre className="overflow-x-auto bg-code-surface px-3 py-2 font-mono text-code text-code-ink select-text selection:bg-brand/20">
                    <code className="grid">
                        {rows}
                        {folded ? (
                            <button
                                type="button"
                                onClick={() => setOpen(true)}
                                className="w-fit text-code-dim select-none hover:text-code-ink"
                            >
                                {t("code.expandRest", { count: lines.length - FOLD_LINES })}
                            </button>
                        ) : null}
                    </code>
                </pre>
                {truncated && <TruncatedNote />}
                <div className="absolute top-1 right-1 opacity-0 transition-opacity group-hover/code:opacity-100 focus-within:opacity-100">
                    <CopyButton value={text} label={t("code.copy")} />
                </div>
            </div>
        );
    }

    return (
        <div className={cn("not-md my-2.5 select-none first:mt-0 last:mb-0", className)}>
            <div className="flex h-7 items-center gap-2">
                {renderCodeIcon ? (
                    renderCodeIcon(language, "size-3.5")
                ) : (
                    <FileCode2 aria-hidden className="size-3.5 shrink-0 text-subtle-foreground" />
                )}
                <span className="shrink-0 font-mono text-xs font-medium">{language || "text"}</span>
                {title ? (
                    <span className="min-w-0 truncate font-mono text-xs text-muted-foreground">{title}</span>
                ) : null}
                <span className="flex-1" />
                <span className="shrink-0 text-2xs text-subtle-foreground tabular-nums">
                    {label ?? (lines.length === 1 ? "1 line" : `${lines.length} lines`)}
                </span>
                <CopyButton value={text} label={t("code.copy")} />
            </div>
            <div className="ml-[6.5px] border-l border-border">
                <Fold
                    lines={lines.length}
                    open={open}
                    onOpenChange={setOpen}
                    fade="from-(--code-fade)"
                    className="bg-(--code-block) text-code-ink"
                >
                    <pre className="w-max min-w-full px-3 py-1 font-mono text-code select-text selection:bg-brand/20">
                        <code className="grid">{rows}</code>
                    </pre>
                </Fold>
                {truncated && <TruncatedNote />}
            </div>
        </div>
    );
}

function TruncatedNote() {
    const { t } = useDesign();
    return (
        <div className="px-3 py-1 text-xs text-subtle-foreground">
            {t("code.truncated", { lines: MAX_RENDER_LINES.toLocaleString("en-US") })}
        </div>
    );
}
