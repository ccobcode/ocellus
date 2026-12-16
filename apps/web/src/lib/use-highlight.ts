import { type CodeHighlightToken, codeLanguage } from "@ocellus/design";
import * as React from "react";
import { highlighter } from "./highlight";

type Highlight = Awaited<ReturnType<typeof highlighter>>;

/** 异步加载语言包并输出逐行高亮 token; 未写语言或写成纯文本时按内容认语言 (见 codeLanguage), 就绪前返回 null. */
export function useHighlight(code: string, language?: string, file?: string): CodeHighlightToken[][] | null {
    const lang = React.useMemo(() => (file ? language : codeLanguage(language, code)), [code, language, file]);
    const key = file ? `file:${file}` : lang;
    const [loaded, setLoaded] = React.useState<{ key: string; run: Highlight } | null>(null);
    React.useEffect(() => {
        if (!key || key === "text") return;
        let alive = true;
        highlighter({ lang, file }).then((run) => alive && setLoaded({ key, run }));
        return () => {
            alive = false;
        };
    }, [key, lang, file]);
    return React.useMemo(() => (loaded?.key === key ? (loaded?.run?.(code) ?? null) : null), [loaded, code, key]);
}
