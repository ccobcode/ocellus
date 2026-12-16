/**
 * 被截断的文字 (单行省略号或行数截断) 悬停时补上全文的原生提示, 截断处各自不必再写 title.
 * 作者写的提示保留: 已含全文的不动, 不含的把全文放在前面; 自己补的提示在不再截断时撤掉.
 */

/** 要显示的提示; null 表示不必改. existing 为元素自身或最近祖先上作者写的提示. */
export function fullTextTitle(text: string, existing: string | null): string | null {
    if (!text || existing?.includes(text)) return null;
    return existing ? `${text}\n${existing}` : text;
}

/** 从悬停处向上找省略号或行数截断的元素, 至多看这么多层. */
const MAX_DEPTH = 4;

function clipped(el: HTMLElement): "truncated" | "fits" | null {
    const style = getComputedStyle(el);
    if (style.textOverflow === "ellipsis") return el.scrollWidth > el.clientWidth ? "truncated" : "fits";
    const clamp = style.webkitLineClamp;
    if (clamp && clamp !== "none") return el.scrollHeight > el.clientHeight ? "truncated" : "fits";
    return null;
}

/** 在文档上监听悬停; 返回撤销函数. */
export function watchTruncatedTitles(doc: Document): () => void {
    const ours = new WeakMap<Element, { title: string; base: string | null }>();

    const over = (event: PointerEvent) => {
        if (event.pointerType === "touch") return;
        let el = event.target instanceof HTMLElement ? event.target : null;
        for (let depth = 0; el && depth < MAX_DEPTH; depth++, el = el.parentElement) {
            const state = clipped(el);
            if (!state) continue;
            const current = el.getAttribute("title");
            const mine = ours.get(el);
            const own = mine && current === mine.title ? mine.base : current;
            const next =
                state === "truncated"
                    ? fullTextTitle(
                          el.innerText.trim(),
                          own ?? el.parentElement?.closest("[title]")?.getAttribute("title") ?? null,
                      )
                    : null;
            if (next !== null) {
                el.setAttribute("title", next);
                ours.set(el, { title: next, base: own });
            } else if (mine && current === mine.title) {
                if (own === null) el.removeAttribute("title");
                else el.setAttribute("title", own);
                ours.delete(el);
            }
            return;
        }
    };

    doc.addEventListener("pointerover", over, { passive: true });
    return () => doc.removeEventListener("pointerover", over);
}
