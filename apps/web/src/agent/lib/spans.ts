/** 升序不重叠已加载 seq 闭区间集合, 用于分页拼接与空缺补齐. */
export interface Span {
    lo: number;
    hi: number;
}

/** 区间空缺 (开区间, 不含 after 与 before). */
export interface Gap {
    after: number;
    before: number;
}

export function cover(spans: readonly Span[], lo: number, hi: number): Span[] {
    if (hi < lo) return [...spans];
    const out: Span[] = [];
    let cur: Span = { lo, hi };
    let placed = false;
    for (const s of spans) {
        if (placed || s.hi + 1 < cur.lo) out.push(s);
        else if (cur.hi + 1 < s.lo) {
            out.push(cur, s);
            placed = true;
        } else cur = { lo: Math.min(s.lo, cur.lo), hi: Math.max(s.hi, cur.hi) };
    }
    if (!placed) out.push(cur);
    return out;
}

export function gapsOf(spans: readonly Span[]): Gap[] {
    const out: Gap[] = [];
    for (let i = 1; i < spans.length; i++) out.push({ after: spans[i - 1].hi, before: spans[i].lo });
    return out;
}

export function covers(spans: readonly Span[], seq: number): boolean {
    return spans.some((s) => s.lo <= seq && seq <= s.hi);
}

export function splitAtGaps<T extends { seq: number }>(items: readonly T[], gaps: readonly Gap[]): T[][] {
    const parts: T[][] = gaps.map(() => []);
    parts.push([]);
    let part = 0;
    for (const item of items) {
        while (part < gaps.length && item.seq >= gaps[part].before) part++;
        parts[part].push(item);
    }
    return parts;
}

export function keepTail<T extends { seq: number }>(
    messages: readonly T[],
    spans: readonly Span[],
    keep: number,
): { messages: T[]; spans: Span[] } {
    const last = spans.at(-1);
    if (!last) return { messages: [], spans: [] };
    const tail = messages.filter((m) => m.seq >= last.lo);
    const kept = tail.slice(-keep);
    const lo = kept.length < tail.length ? kept[0].seq : last.lo;
    return { messages: kept, spans: [{ lo, hi: last.hi }] };
}
