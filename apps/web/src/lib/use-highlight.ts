import type { CodeHighlightToken } from "@ocellus/design";
import * as React from "react";
import { detectJSON, highlighter } from "./highlight";

type Highlight = Awaited<ReturnType<typeof highlighter>>;

/** 异步加载语言包并输出逐行高亮 token; 未指定语言时自动识别 JSON, 就绪前返回 null. */
export function useHighlight(code: string, language?: string, file?: string): CodeHighlightToken[][] | null {
    const lang = React.useMemo(() => language ?? (file ? undefined : detectJSON(code)), [code, language, file]);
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
