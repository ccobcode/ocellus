import type { CodeHighlightToken } from "@ocellus/design";
import { Fragment } from "react";
import { useHighlight } from "@/lib/use-highlight";

export function TokenLine({ tokens }: { tokens: CodeHighlightToken[] }) {
    return (
        <>
            {tokens.map((t, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: token 序列固定, 位置即身份
                <span key={i} className={t.className}>
                    {t.content}
                </span>
            ))}
        </>
    );
}

export function HighlightedPre({ value, lang, className }: { value: string; lang?: string; className?: string }) {
    const tokens = useHighlight(value.replace(/\r\n?/g, "\n"), lang);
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
                    : value}
            </code>
        </pre>
    );
}
