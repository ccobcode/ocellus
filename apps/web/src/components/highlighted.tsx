import { ansiLines, type CodeHighlightToken, stripAnsi } from "@ocellus/design";
import { Fragment, useMemo } from "react";
import { useHighlight } from "@/lib/use-highlight";

export function TokenLine({ tokens }: { tokens: CodeHighlightToken[] }) {
    return (
        <>
            {tokens.map((t, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: token 序列固定, 位置即身份
                <span key={i} className={t.className} style={t.style}>
                    {t.content}
                </span>
            ))}
        </>
    );
}

export function HighlightedPre({ value, lang, className }: { value: string; lang?: string; className?: string }) {
    const source = useMemo(() => value.replace(/\r\n?/g, "\n"), [value]);
    const text = useMemo(() => stripAnsi(source), [source]);
    const colored = useMemo(() => ansiLines(source), [source]);
    const highlighted = useHighlight(text, lang);
    const tokens = colored ?? highlighted;
    return (
        <pre className={className}>
            <code>
                {tokens
                    ? tokens.map((line, index) => (
                          // biome-ignore lint/suspicious/noArrayIndexKey: 行号即身份
                          <Fragment key={index}>
                              {index > 0 && "\n"}
                              <TokenLine tokens={line} />
                          </Fragment>
                      ))
                    : text}
            </code>
        </pre>
    );
}
