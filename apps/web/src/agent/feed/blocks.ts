import type { MessagePart, PartOrigin } from "@/agent/lib/types";

/** 同一来源的连续上下文片段块 (首段携带 op 与 state). */
export interface ContextBlock {
    source: string;
    op?: PartOrigin["op"];
    state?: unknown;
    parts: MessagePart[];
}

/** 按来源合并连续片段, 跳过无来源片段与 ledger 记账片段. */
export function blocksOf(parts: MessagePart[]): ContextBlock[] {
    const out: ContextBlock[] = [];
    for (const p of parts) {
        const o = p.origin;
        if (!o || p.type === "ledger") continue;
        const last = out.at(-1);
        if (last && last.source === o.source && o.state === undefined) last.parts.push(p);
        else out.push({ source: o.source, op: o.op, state: o.state, parts: [p] });
    }
    return out;
}

export function stateField<V>(block: ContextBlock | undefined, key: string): V | undefined {
    const s = block?.state;
    return s && typeof s === "object" && key in s ? ((s as Record<string, unknown>)[key] as V) : undefined;
}
