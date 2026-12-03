import * as React from "react";

/** 按帧平滑追赶流式文本长度; 初始内容直接展示, reduced-motion 时禁用平滑. */
export function useSmoothText(text: string): string {
    const [shown, setShown] = React.useState(text.length);
    const pos = React.useRef(text.length);
    const full = React.useRef(text);
    full.current = text;
    if (pos.current > text.length) pos.current = text.length;
    const behind = shown < text.length;

    React.useEffect(() => {
        if (!behind) return;
        if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
            pos.current = full.current.length;
            setShown(pos.current);
            return;
        }
        let raf = 0;
        let last = performance.now();
        let painted = last;
        const tick = (now: number) => {
            const len = full.current.length;
            const dt = Math.min(64, now - last);
            last = now;
            pos.current = Math.min(len, pos.current + (Math.max(40, (len - pos.current) / 0.25) * dt) / 1000);
            // 节流至 ~30fps, 避免每帧重复解析 Markdown
            if (pos.current >= len || now - painted >= 32) {
                painted = now;
                setShown(Math.floor(pos.current));
            }
            if (pos.current < len) raf = requestAnimationFrame(tick);
        };
        raf = requestAnimationFrame(tick);
        return () => cancelAnimationFrame(raf);
    }, [behind]);

    return text.slice(0, Math.min(shown, text.length));
}

/** 临时闭合或截断行末未配对的粗体与行内代码标记. */
function closeInline(line: string): string {
    let out = line;
    if ((out.match(/\*\*/g) ?? []).length % 2) out = out.endsWith("**") ? out.slice(0, -2) : `${out}**`;
    else if (/(^|[^*])\*$/.test(out)) out = out.slice(0, -1);
    if ((out.match(/`/g) ?? []).length % 2) out = out.endsWith("`") ? out.slice(0, -1) : `${out}\``;
    return out;
}

const TABLE_ROW = /^\s*\|/;
const FENCE = /^\s*(`{3,}|~{3,})(.*)$/;

/** 按 CommonMark 围栏规则判断文本末尾是否处于未闭合代码块内. */
function endsInCode(src: string): boolean {
    let open: string | null = null;
    for (const line of src.split("\n")) {
        const m = FENCE.exec(line);
        if (!m) continue;
        if (open === null) open = m[1];
        else if (m[1][0] === open[0] && m[1].length >= open.length && !m[2].trim()) open = null;
    }
    return open !== null;
}

/** 稳定流式 Markdown 输出: 代码块内原样返回, 否则隐藏未完整行/表头并补齐行内标记. */
export function settleMarkdown(src: string): string {
    if (endsInCode(src)) return src;
    const lines = src.split("\n");
    const last = lines[lines.length - 1];
    if (TABLE_ROW.test(last) || /^\s*(#{1,6}|[-*+]|\d+[.)]?|`{1,3}|~{1,3})?\s*$/.test(last)) lines.pop();
    else lines[lines.length - 1] = closeInline(last);
    const filled = lines.map((l) => l.trim() !== "");
    const k = filled.lastIndexOf(true);
    const prev = k > 0 ? filled.lastIndexOf(true, k - 1) : -1;
    if (k >= 0 && TABLE_ROW.test(lines[k]) && (prev < 0 || !TABLE_ROW.test(lines[prev]))) lines.length = k;
    return lines.join("\n");
}
