import { cn } from "@ocellus/design";
import * as React from "react";
import { TokenLine } from "@/components/highlighted";
import { useHighlight } from "@/lib/use-highlight";

export type DiffLine = { kind: "ctx" | "add" | "del"; oldNo?: number; newNo?: number; text: string };

const MAX_LCS_LINES = 600;

function trimTrailingNewline(raw: string): string {
    return raw.replace(/\r\n?/g, "\n").replace(/\n$/, "");
}

/** Line-level LCS diff; falls back to full del+add above MAX_LCS_LINES. */
export function computeLineDiff(before: string, after: string): DiffLine[] {
    if (before === after) return [];
    const a = before ? trimTrailingNewline(before).split("\n") : [];
    const b = after ? trimTrailingNewline(after).split("\n") : [];
    if (a.length + b.length > MAX_LCS_LINES) {
        return [
            ...a.map((text, i) => ({ kind: "del" as const, oldNo: i + 1, text })),
            ...b.map((text, i) => ({ kind: "add" as const, newNo: i + 1, text })),
        ];
    }
    const m = a.length;
    const n = b.length;
    const dp: number[][] = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));
    for (let i = m - 1; i >= 0; i--) {
        for (let j = n - 1; j >= 0; j--) {
            dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
        }
    }
    const out: DiffLine[] = [];
    let i = 0;
    let j = 0;
    while (i < m && j < n) {
        if (a[i] === b[j]) {
            out.push({ kind: "ctx", oldNo: i + 1, newNo: j + 1, text: a[i] });
            i++;
            j++;
        } else if (dp[i + 1][j] >= dp[i][j + 1]) {
            out.push({ kind: "del", oldNo: i + 1, text: a[i] });
            i++;
        } else {
            out.push({ kind: "add", newNo: j + 1, text: b[j] });
            j++;
        }
    }
    while (i < m) {
        out.push({ kind: "del", oldNo: i + 1, text: a[i] });
        i++;
    }
    while (j < n) {
        out.push({ kind: "add", newNo: j + 1, text: b[j] });
        j++;
    }
    return out;
}

export function HighlightedCodeBlock({
    value,
    file,
    lang,
    numbered = true,
    className,
}: {
    value: string;
    file?: string;
    lang?: string;
    numbered?: boolean;
    className?: string;
}) {
    const text = React.useMemo(() => trimTrailingNewline(value), [value]);
    const lines = React.useMemo(() => text.split("\n"), [text]);
    const tokens = useHighlight(text, lang, file);
    const gutterWidth = `${String(lines.length).length}ch`;

    return (
        <pre
            data-highlighted={tokens ? "true" : "false"}
            className={cn(
                "overflow-x-auto bg-code-surface px-3.5 py-2.5 font-mono text-code leading-5 text-code-ink select-text selection:bg-brand/20",
                className,
            )}
        >
            <code className="grid w-max min-w-full">
                {lines.map((ln, idx) => {
                    const n = idx + 1;
                    const lineTokens = tokens?.[idx];
                    return (
                        <span
                            key={n}
                            className={cn(
                                "whitespace-pre",
                                numbered && "grid grid-cols-[auto_minmax(0,1fr)] gap-x-3.5",
                            )}
                        >
                            {numbered ? (
                                <span
                                    style={{ width: gutterWidth }}
                                    className="text-right text-code-dim tabular-nums select-none"
                                >
                                    {n}
                                </span>
                            ) : null}
                            <span>{lineTokens?.length ? <TokenLine tokens={lineTokens} /> : ln || " "}</span>
                        </span>
                    );
                })}
            </code>
        </pre>
    );
}

export function HighlightedDiffBlock({
    before,
    after,
    diffLines,
    file,
    className,
}: {
    before: string;
    after: string;
    diffLines: DiffLine[];
    file?: string;
    className?: string;
}) {
    const beforeText = React.useMemo(() => trimTrailingNewline(before), [before]);
    const afterText = React.useMemo(() => trimTrailingNewline(after), [after]);
    const oldTokens = useHighlight(beforeText, undefined, file);
    const newTokens = useHighlight(afterText, undefined, file);
    const ready = Boolean(oldTokens || newTokens);

    return (
        <pre
            data-highlighted={ready ? "true" : "false"}
            className={cn(
                "overflow-x-auto bg-code-surface px-0 py-1.5 font-mono text-code leading-5 text-code-ink select-text selection:bg-brand/20",
                className,
            )}
        >
            <code className="grid w-max min-w-full">
                {diffLines.map((line) => {
                    const lineTokens =
                        line.kind === "del"
                            ? line.oldNo
                                ? oldTokens?.[line.oldNo - 1]
                                : undefined
                            : line.newNo
                              ? newTokens?.[line.newNo - 1]
                              : undefined;
                    return (
                        <span
                            key={`${line.kind}-${line.oldNo ?? "n"}-${line.newNo ?? "n"}`}
                            className={cn(
                                "grid grid-cols-[2rem_2rem_1rem_minmax(0,1fr)] gap-x-1.5 px-3 whitespace-pre",
                                line.kind === "add" && "bg-emerald-500/12",
                                line.kind === "del" && "bg-red-500/12",
                            )}
                        >
                            <span className="text-right text-code-dim tabular-nums select-none">
                                {line.oldNo ?? ""}
                            </span>
                            <span className="text-right text-code-dim tabular-nums select-none">
                                {line.newNo ?? ""}
                            </span>
                            <span
                                className={cn(
                                    "select-none",
                                    line.kind === "add" && "text-emerald-600 dark:text-emerald-400",
                                    line.kind === "del" && "text-red-600 dark:text-red-400",
                                    line.kind === "ctx" && "text-code-dim",
                                )}
                            >
                                {line.kind === "add" ? "+" : line.kind === "del" ? "-" : " "}
                            </span>
                            <span>{lineTokens?.length ? <TokenLine tokens={lineTokens} /> : line.text || " "}</span>
                        </span>
                    );
                })}
            </code>
        </pre>
    );
}
