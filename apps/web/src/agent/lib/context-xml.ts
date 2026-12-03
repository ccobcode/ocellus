/** 使用 DOMParser 解码运行时上下文 XML (runtime/internal/agent/ctxml), 供来源渲染器提取正文. */

export function parseContext(text: string): Element | null {
    if (!text.trimStart().startsWith("<")) return null;
    const doc = new DOMParser().parseFromString(`<context>${text}</context>`, "application/xml");
    if (doc.getElementsByTagName("parsererror").length > 0) return null;
    return doc.documentElement;
}

export function find(root: Element | null, name: string): Element | null {
    return root?.getElementsByTagName(name)[0] ?? null;
}

export function textOf(el: Element | null): string {
    return el?.textContent ?? "";
}

/** 提取各顶层节点文本并以空行拼接; 非 XML 原样返回. */
export function contextText(text: string): string {
    const root = parseContext(text);
    if (!root) return text;
    return [...root.childNodes]
        .map((n) => (n.nodeType === Node.ELEMENT_NODE ? textOf(n as Element) : (n.textContent ?? "")).trim())
        .filter(Boolean)
        .join("\n\n");
}
