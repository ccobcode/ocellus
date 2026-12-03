import { highlightCode, tagHighlighter, tags as t } from "@lezer/highlight";
import type { CodeHighlightToken } from "@ocellus/design";
import { languageNamed, languageOfFile } from "./languages.ts";

/** 按需加载 CodeMirror 语言包并输出语法 token (供 React 渲染, 避免 innerHTML). */

/** 超长内容跳过同步语法分析以防阻塞主线程. */
export const MAX_HIGHLIGHT_CHARS = 128 * 1024;

export function detectJSON(code: string): "json" | undefined {
    if (code.length > MAX_HIGHLIGHT_CHARS) return;
    const first = code.trimStart()[0];
    if (first !== "{" && first !== "[") return;
    try {
        JSON.parse(code);
        return "json";
    } catch {
        return undefined;
    }
}

/** 语法标签到 --syn-* 主题类的六分类映射 (多层标签取最内层). */
const kinds = tagHighlighter([
    { tag: [t.keyword, t.self, t.atom, t.bool, t.null, t.typeName, t.namespace], class: "text-syn-keyword" },
    { tag: [t.string, t.special(t.string), t.regexp, t.attributeValue, t.inserted], class: "text-syn-string" },
    { tag: [t.number, t.escape, t.deleted], class: "text-syn-number" },
    { tag: t.comment, class: "text-syn-comment" },
    {
        tag: [
            t.propertyName,
            t.tagName,
            t.className,
            t.macroName,
            t.heading,
            t.function(t.variableName),
            t.function(t.propertyName),
        ],
        class: "text-syn-property",
    },
    { tag: [t.attributeName, t.variableName, t.labelName], class: "text-syn-attribute" },
]);

export interface HighlightTarget {
    lang?: string;
    file?: string;
}

export async function highlighter({
    lang,
    file,
}: HighlightTarget): Promise<((code: string) => CodeHighlightToken[][] | null) | null> {
    const description = file ? languageOfFile(file) : lang ? languageNamed(lang) : null;
    if (!description) return null;
    try {
        const { parser } = (await description.load()).language;
        return (code) => {
            if (code.length > MAX_HIGHLIGHT_CHARS) return null;
            const lines: CodeHighlightToken[][] = [[]];
            highlightCode(
                code,
                parser.parse(code),
                kinds,
                (content, classes) => {
                    const className = classes.slice(classes.lastIndexOf(" ") + 1);
                    lines[lines.length - 1].push(className ? { content, className } : { content });
                },
                () => lines.push([]),
            );
            return lines;
        };
    } catch {
        return null;
    }
}
