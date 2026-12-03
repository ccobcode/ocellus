import type { SessionMessage } from "@/agent/lib/types";
import type { Category, Chain, FeedItem, Group, Placement, ReminderItem, Row, StatusItem, StepItem } from "./types";

export interface ChainDeps {
    placement: (category: Category) => Placement;
    spawns: (tool: string) => boolean;
}

/** 按轮号切分的时间线段; 续接上轮工具链的轮合并为同一段 (见 joins). */
export interface Round {
    key: string;
    /** 本段末轮轮号 (用于实时行与结尾行). */
    round: number;
    /** 本段首轮轮号 (多轮合并时小于 round, 用于起始时间). */
    since: number;
    items: FeedItem[];
    rows: Row[];
    /** 本段落库消息的起止 seq (无落库消息时为 -1). */
    firstSeq: number;
    lastSeq: number;
    at: ReadonlyMap<number, string>;
    steps: number;
    spawns: number;
}

/** 连续 step 收为工具链, 连续 status/reminder 收为组 (夹在 step 间时并入链), 其余切断; key 取首条以保持展开态. */
export function chainRows(items: FeedItem[], deps: ChainDeps): Row[] {
    const out: Row[] = [];
    let chain: Chain | null = null;
    let group: Group | null = null;
    for (const item of items) {
        const place = deps.placement(item.category);
        if (place === "step") {
            const step = item as StepItem;
            if (chain && group) {
                out.pop();
                chain.items.push(...group.items);
            }
            group = null;
            if (chain) chain.items.push(step);
            else {
                chain = { category: "chain", key: `chain:${step.key}`, seq: step.seq, items: [step] };
                out.push(chain);
            }
            continue;
        }
        if (place === "group") {
            const note = item as StatusItem | ReminderItem;
            if (group) {
                group.items.push(note);
                group.seq = note.seq;
            } else {
                group = { category: "group", key: `group:${note.key}`, seq: note.seq, items: [note] };
                out.push(group);
            }
            continue;
        }
        chain = null;
        group = null;
        out.push(item as Exclude<Row, Chain | Group>);
    }
    return out;
}

/** 前段以工具链结尾且后段首条非组行为工具链时合并为同一段. */
function joins(prev: Row[], next: Row[]): boolean {
    return prev.at(-1)?.category === "chain" && next.find((r) => r.category !== "group")?.category === "chain";
}

function roundOf(
    round: number,
    since: number,
    key: string,
    items: FeedItem[],
    deps: ChainDeps,
    createdAt: ReadonlyMap<number, string> = new Map(),
): Round {
    const at = new Map<number, string>();
    const r: Round = {
        key,
        round,
        since,
        items,
        rows: chainRows(items, deps),
        firstSeq: -1,
        lastSeq: -1,
        at,
        steps: 0,
        spawns: 0,
    };
    for (const e of items) {
        const time = createdAt.get(e.seq);
        if (time !== undefined) {
            at.set(e.seq, time);
            if (r.firstSeq < 0) r.firstSeq = e.seq;
            r.lastSeq = Math.max(r.lastSeq, e.seq);
        }
        if (e.category === "step" || e.category === "tool") r.steps++;
        if ((e.category === "tool" || (e.category === "step" && e.kind === "tool")) && deps.spawns(e.use.name))
            r.spawns++;
    }
    return r;
}

const joined = (prev: Round, next: Round, deps: ChainDeps): Round =>
    roundOf(next.round, prev.since, prev.key, [...prev.items, ...next.items], deps, new Map([...prev.at, ...next.at]));

/** 按消息轮号分段并将续接工具链的相邻轮合并; 非消息条目归属前一条消息所在段. */
export function roundsOf(items: FeedItem[], messages: SessionMessage[], deps: ChainDeps): Round[] {
    const roundBySeq = new Map(messages.map((m) => [m.seq, m.round]));
    const createdAt = new Map(messages.map((m) => [m.seq, m.created_at]));
    const segments: { round: number; items: FeedItem[] }[] = [];
    for (const e of items) {
        const cur = segments.at(-1);
        const round = roundBySeq.get(e.seq) ?? cur?.round ?? 0;
        if (cur && cur.round === round) cur.items.push(e);
        else segments.push({ round, items: [e] });
    }
    const spans: { round: number; since: number; key: string; items: FeedItem[] }[] = [];
    let prev: Row[] = [];
    for (const x of segments) {
        const rows = chainRows(x.items, deps);
        const span = spans.at(-1);
        if (span && joins(prev, rows)) {
            span.items.push(...x.items);
            span.round = x.round;
        } else
            spans.push({
                round: x.round,
                since: x.round,
                key: x.round > 0 ? `round:${x.round}` : `round:0:${x.items[0].key}`,
                items: [...x.items],
            });
        prev = rows;
    }
    return spans.map((x) => roundOf(x.round, x.since, x.key, x.items, deps, createdAt));
}

/** 将流式条目拼接至末段 (或新建当前轮段), 仅重算末尾一两段以保留其余段引用稳定. */
export function withLive(rounds: Round[], live: FeedItem[], liveRound: number | null, deps: ChainDeps): Round[] {
    if (live.length === 0) return rounds;
    const last = rounds.at(-1);
    const fresh = !last || (liveRound !== null && last.round !== liveRound);
    const rest = fresh ? rounds : rounds.slice(0, -1);
    const round = fresh
        ? roundOf(liveRound ?? 0, liveRound ?? 0, `round:${liveRound ?? "live"}`, live, deps)
        : roundOf(last.round, last.since, last.key, [...last.items, ...live], deps, last.at);
    const prev = rest.at(-1);
    if (prev && joins(prev.rows, round.rows)) return [...rest.slice(0, -1), joined(prev, round, deps)];
    return [...rest, round];
}
