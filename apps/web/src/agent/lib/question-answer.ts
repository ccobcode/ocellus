export interface AnswerShape {
    options: { label: string }[];
    multiSelect?: boolean;
}

/** 序列化单题回答: 单选以自定义输入优先, 多选按选中项加自定义输入以 ", " 拼接. */
export function joinAnswer(q: AnswerShape, chosen: string[], own: string): string {
    const text = own.trim();
    return q.multiSelect ? [...chosen, text].filter(Boolean).join(", ") : text || chosen.join(", ");
}

/** 反解析回答字符串为已选项与自定义输入; 多选按标签长度降序前缀匹配. */
export function splitAnswer(q: AnswerShape, answer: string): { chosen: string[]; own: string } {
    const labels = q.options.map((o) => o.label);
    if (!q.multiSelect) return labels.includes(answer) ? { chosen: [answer], own: "" } : { chosen: [], own: answer };
    const picked = new Set<string>();
    const longest = labels.toSorted((a, b) => b.length - a.length);
    let rest = answer;
    for (;;) {
        const hit = longest.find((l) => !picked.has(l) && (rest === l || rest.startsWith(`${l}, `)));
        if (!hit) break;
        picked.add(hit);
        rest = rest.slice(hit.length + 2);
    }
    return { chosen: labels.filter((l) => picked.has(l)), own: rest };
}

export function answersOf(result: string | undefined): Record<string, string> | null {
    try {
        const answers: unknown = JSON.parse(result ?? "")?.answers;
        return answers && typeof answers === "object" ? (answers as Record<string, string>) : null;
    } catch {
        return null;
    }
}
