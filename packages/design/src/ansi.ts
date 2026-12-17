import Anser from "anser";
import type { CodeHighlightToken } from "./provider.js";

/** 上下文标签是 XML, 后端把其中的 ESC 写成了 U+FFFD. */
const restore = (text: string) => text.replace(/\ufffd(?=\[[\d;]*m)/g, "\u001b");

export const stripAnsi = (text: string): string => Anser.ansiToText(restore(text));

/** 终端输出按 ANSI 颜色切段, 16 色取主题的 --term-*, 底色上的字一律用底板色以保证可读. */
// ponytail: 256 色中 16 以后的色号与真彩色没有主题变量, 随正文色显示; 真有工具用到时再取 anser 的 rgb.
export const ansiTokens = (text: string): CodeHighlightToken[] =>
    Anser.ansiToJson(restore(text), { json: true, remove_empty: true, use_classes: true }).map(
        ({ content, fg, bg, decorations }) => {
            const term = (name: string) => `var(${name.replace("ansi", "--term")})`;
            const has = (name: (typeof decorations)[number]) => decorations.includes(name);
            if (!fg && !bg && !decorations.length) return { content };
            return {
                content,
                style: {
                    color: bg ? "var(--term-bg)" : fg ? term(fg) : undefined,
                    backgroundColor: bg ? term(bg) : undefined,
                    fontWeight: has("bold") ? 600 : undefined,
                    fontStyle: has("italic") ? "italic" : undefined,
                    textDecoration: has("underline") ? "underline" : has("strikethrough") ? "line-through" : undefined,
                },
            };
        },
    );

/** 逐行的着色片段; 没有颜色时为 null, 由调用方照常做语法高亮. */
export function ansiLines(text: string): CodeHighlightToken[][] | null {
    const tokens = ansiTokens(text);
    if (!tokens.some((token) => token.style)) return null;
    const lines: CodeHighlightToken[][] = [[]];
    for (const token of tokens)
        for (const [i, content] of token.content.split("\n").entries()) {
            if (i > 0) lines.push([]);
            if (content) lines[lines.length - 1].push({ ...token, content });
        }
    return lines;
}
