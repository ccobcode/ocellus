// Graph 的读模型 (列表, 视角与节点详情用): 把 graph 接口的节点与连接读成一张关系表, 每个节点归属的目标, 视角与事件流.
// 纯函数, 不依赖 React / three, 在 node 里直接单测. 3D 视图的主图在 graph-model.js.
import { nodeContent } from "../../src/content.js";
import { FINDING_REFUTED } from "../../src/model.js";
import { MAIN_NODE_KINDS } from "./graph-model.js";
import { REL_LABEL } from "./kind-meta.js";
import { labels, t } from "./i18n.js";

/** 无归属目标时的车道占位键. */
export const NONE = "~none";

export const relName = (rel) => REL_LABEL[rel.kind] ?? rel.kind;
/** 事件流展示的关系种类 (produces 与节点创建重合, 省略). */
const CONNECTIONS = new Set(["verifies", "concludes", "refutes", "supersedes"]);

export const seconds = (value) => Number(value) || 0;

function parseSpec(meta) {
    try {
        return JSON.parse(meta?.spec || "{}");
    } catch {
        return {};
    }
}

function readNode(raw, displayState) {
    const meta = raw.meta ?? {};
    const node = {
        id: raw.id,
        kind: raw.kind,
        title: raw.title ?? "",
        content: nodeContent(raw),
        detail: raw.detail ?? "",
        state: displayState(raw) ?? raw.state ?? "",
        at: seconds(raw.created_at ?? meta.createdAt),
        by: raw.created_by?.kind ?? meta.createdByKind ?? "",
        byId: String(raw.created_by?.id ?? meta.createdByID ?? ""),
        meta,
        short: raw.short_id ?? "",
    };
    switch (raw.kind) {
        case "task": {
            const spec = parseSpec(meta);
            node.goal = spec.goalID ?? null;
            node.role = meta.role ?? spec.role ?? "";
            node.dispatches = (meta.dispatches ?? []).map((d) => {
                const rawState = d.hostStatus ?? d.state ?? d.status ?? "";
                return {
                    id: d.id ?? d.nodeID,
                    kind: "dispatch",
                    task: raw.id,
                    role: d.role ?? node.role,
                    session: d.sessionID ?? d.residentSessionID ?? null,
                    state: displayState({ kind: "dispatch", state: rawState }) ?? rawState,
                    at: seconds(d.createdAt ?? d.at),
                    started: seconds(d.startedAt ?? d.started),
                    ended: seconds(d.endedAt ?? d.ended),
                    error: d.error ?? "",
                };
            });
            break;
        }
        case "finding":
            node.summary = meta.summary ?? "";
            node.category = meta.category ?? "";
            node.importance = meta.importance ?? null;
            break;
        case "resource":
            node.purpose = meta.purpose ?? "";
            break;
        case "log":
            node.lk = meta.kind ?? "";
            break;
        case "goal_review":
            node.goal = meta.goalID ?? null;
            node.state = meta.recommendation ?? node.state;
            break;
        default:
    }
    return node;
}

/** 将 graph 接口数据装配为读模型 (含节点索引, 关系表与目标车道归属). */
export function readGraph(data, { displayState = (raw) => raw.state, now = Date.now() / 1000 } = {}) {
    const nodes = new Map();
    for (const raw of data?.nodes ?? []) nodes.set(raw.id, readNode(raw, displayState));
    const rels = [];
    const add = (kind, src, dst, extra = {}) => {
        if (!nodes.has(src) || !nodes.has(dst)) return;
        rels.push({
            id: extra.id ?? `${kind}:${src}>${dst}:${rels.length}`,
            kind,
            src,
            dst,
            at: 0,
            by: "",
            byId: "",
            reason: "",
            ...extra,
        });
    };
    for (const edge of data?.edges ?? []) {
        const extra = {
            id: edge.edge_id,
            at: seconds(edge.at ?? edge.created_at),
            by: edge.connected_by?.kind ?? "",
            byId: String(edge.connected_by?.id ?? ""),
            reason: edge.reason ?? "",
        };
        if (edge.rel === "concludes")
            add("concludes", edge.source_node_id, edge.target_node_id, {
                ...extra,
                verdict: edge.verdict ?? edge.meta?.verdict ?? null,
            });
        else if (edge.rel === "verifies")
            add("verifies", edge.source_node_id, edge.target_node_id, { ...extra, outcome: edge.outcome ?? null });
        else if (edge.rel === "targets")
            add("targets", edge.source_node_id, edge.target_node_id, { ...extra, tests: true });
        else add(edge.rel, edge.source_node_id, edge.target_node_id, extra);
    }
    for (const r of rels) {
        const a = nodes.get(r.src),
            b = nodes.get(r.dst);
        if (r.kind === "has_host") b.goal = a.id;
        if ((r.kind === "has_asset" || r.kind === "resolves" || r.kind === "asset_ref") && !b.goal) b.goal = a.goal;
        if (r.kind === "reviews") a.goal = b.id;
    }
    for (const n of nodes.values())
        if (n.kind === "goal_review" && !n.goal)
            n.goal = rels.find((r) => r.src === n.id && r.kind === "reviews")?.dst ?? null;
    const m = modelOf(nodes, rels);
    m.now = now;
    return m;
}

export function modelOf(nodes, rels) {
    const m = {
        nodes,
        rels,
        out: new Map(),
        inn: new Map(),
        dispatchesOf: new Map(),
        sessionDispatch: new Map(),
        planners: new Set(),
        lane: new Map(),
        goalNo: new Map(),
    };
    const push = (map, key, value) => {
        const list = map.get(key);
        if (list) list.push(value);
        else map.set(key, [value]);
    };
    for (const n of nodes.values()) {
        if (n.kind === "task") {
            const list = [...(n.dispatches ?? [])].sort((a, b) => a.at - b.at);
            if (list.length) m.dispatchesOf.set(n.id, list);
            for (const d of list) if (d.session != null) m.sessionDispatch.set(String(d.session), d);
        }
        if ((n.kind === "task" || n.kind === "hypothesis") && n.by === "session") m.planners.add(n.byId);
    }
    for (const r of rels) {
        push(m.out, r.src, r);
        push(m.inn, r.dst, r);
    }
    [...nodes.values()]
        .filter((n) => n.kind === "goal")
        .sort((a, b) => a.at - b.at)
        .forEach((g, i) => {
            m.goalNo.set(g.id, i + 1);
        });
    m.lastDispatch = (id) => {
        const list = m.dispatchesOf.get(id);
        return list ? list[list.length - 1] : null;
    };
    m.basisLogs = (id) =>
        (m.out.get(id) ?? [])
            .filter((r) => r.kind === "basis" && nodes.get(r.dst)?.kind === "log")
            .map((r) => nodes.get(r.dst));
    m.citedBy = (id) => (m.inn.get(id) ?? []).filter((r) => r.kind === "basis" && !r.tests).length;
    m.concl = (id) => (m.inn.get(id) ?? []).filter((r) => r.kind === "concludes");
    m.conclOf = (id) => (m.out.get(id) ?? []).filter((r) => r.kind === "concludes");
    assignLanes(m);
    return m;
}

/** 按目标关系与多数投票推导各节点所属车道 (目标 -> 关联节点 -> 日志/审查/摘要). */
function assignLanes(m) {
    const { nodes } = m;
    const goalOr = (id) => (id && nodes.has(id) && nodes.get(id).kind === "goal" ? id : NONE);
    const vote = (list) => {
        const votes = new Map();
        for (const lane of list) if (lane && lane !== NONE) votes.set(lane, (votes.get(lane) ?? 0) + 1);
        const best = [...votes].sort((a, b) => b[1] - a[1])[0];
        return best ? best[0] : NONE;
    };
    for (const n of nodes.values()) {
        if (n.kind === "goal") m.lane.set(n.id, n.id);
        else if (n.kind === "task" || n.kind === "host" || n.kind === "asset") m.lane.set(n.id, goalOr(n.goal));
    }
    for (const n of nodes.values()) {
        if (n.kind !== "knowledge") continue;
        let lane = vote((m.inn.get(n.id) ?? []).filter((r) => r.kind === "produces").map((r) => m.lane.get(r.src)));
        if (lane === NONE) {
            const dispatch = n.by === "session" ? m.sessionDispatch.get(n.byId) : null;
            if (dispatch?.task) lane = m.lane.get(dispatch.task) ?? NONE;
        }
        if (lane === NONE)
            lane = vote((m.out.get(n.id) ?? []).filter((r) => r.kind === "concludes").map((r) => m.lane.get(r.dst)));
        m.lane.set(n.id, lane);
    }
    for (const n of nodes.values()) {
        if (n.kind === "hypothesis") {
            const lanes = (m.inn.get(n.id) ?? [])
                .filter((r) => r.kind === "verifies" || r.kind === "targets")
                .map((r) => m.lane.get(r.src));
            m.lane.set(n.id, vote(lanes));
        } else if (n.kind === "finding") {
            const lanes = [
                ...(m.inn.get(n.id) ?? []).filter((r) => r.kind === "produces").map((r) => m.lane.get(r.src)),
                ...(m.out.get(n.id) ?? []).filter((r) => r.kind === "basis").map((r) => m.lane.get(r.dst)),
            ];
            m.lane.set(n.id, vote(lanes));
        } else if (n.kind === "resource") {
            const lanes = [
                ...(m.inn.get(n.id) ?? []).filter((r) => r.kind === "produces").map((r) => m.lane.get(r.src)),
                ...(m.out.get(n.id) ?? []).filter((r) => r.kind === "basis").map((r) => m.lane.get(r.dst)),
            ];
            m.lane.set(n.id, vote(lanes));
        }
    }
    for (const n of nodes.values()) {
        if (n.kind === "goal_review") m.lane.set(n.id, goalOr(n.goal));
        else if (n.kind === "digest") m.lane.set(n.id, goalOr(n.meta?.goal_id));
        else if (n.kind === "log") {
            let lane = vote((m.inn.get(n.id) ?? []).filter((r) => r.kind === "basis").map((r) => m.lane.get(r.src)));
            if (lane === NONE)
                lane = vote((m.inn.get(n.id) ?? []).filter((r) => r.kind === "produces").map((r) => m.lane.get(r.src)));
            m.lane.set(n.id, lane);
        }
    }
}

/** 3D 各团排序: 进行中目标优先 (含活跃节点置顶), 其次达成与其他目标, 无归属殿后; 同档按最近活动倒序. */
export function laneOrder(m, ids) {
    const lanes = new Map();
    for (const id of ids) {
        const lane = m.lane.get(id) ?? NONE;
        const n = m.nodes.get(id);
        const entry = lanes.get(lane) ?? lanes.set(lane, { hot: false, last: 0 }).get(lane);
        if (n && id !== lane && MAIN_NODE_KINDS.has(n.kind) && isNow(m, n)) entry.hot = true;
        entry.last = Math.max(entry.last, n?.at ?? 0, m.lastDispatch(id)?.ended ?? 0);
    }
    const rank = (lane, hot) => {
        const goal = m.nodes.get(lane);
        if (goal?.kind !== "goal") return 5;
        if (goal.state === "open") return hot ? 0 : 1;
        return goal.state === "met" ? 2 : 3;
    };
    return [...lanes]
        .map(([lane, entry]) => ({ lane, rank: rank(lane, entry.hot), last: entry.last }))
        .sort((a, b) => a.rank - b.rank || b.last - a.last)
        .map((entry) => entry.lane);
}

export function whoShort(m, by, byId) {
    if (by === "user") return t("who.you");
    if (by === "automator") return "Motive";
    if (by !== "session") return by || "";
    if (m.planners.has(String(byId))) return "planner";
    return m.sessionDispatch.get(String(byId))?.role || t("who.session");
}
export const whoLong = (m, by, byId) =>
    by === "session" ? t("who.withSession", { who: whoShort(m, by, byId), id: byId }) : whoShort(m, by, byId);

export function noteOf(m, n) {
    if (n.kind === "knowledge") {
        const conclusions = m.conclOf(n.id);
        if (!conclusions.length) return "";
        const shown = conclusions
            .slice(0, 3)
            .map((r) => t("chain.goalClosingBasis", { no: m.goalNo.get(r.dst) ?? "" }));
        if (conclusions.length > 3) shown.push(t("chain.inAll", { count: conclusions.length }));
        return shown.join(t("common.clauseSeparator"));
    }
    if (n.kind === "finding") {
        const basis = (m.out.get(n.id) ?? []).filter((r) => r.kind === "basis").length;
        return basis ? t("chain.basisCount", { count: basis }) : "";
    }
    return "";
}

export const goalsUsing = (m, id) => new Set(m.conclOf(id).map((r) => m.lane.get(r.dst))).size;

export function duration(s) {
    const v = Math.max(0, Math.round(s));
    if (v < 60) return t("duration.seconds", { s: v });
    if (v < 3600) return t("duration.minutes", { m: Math.floor(v / 60), s: v % 60 });
    return t("duration.hours", { h: Math.floor(v / 3600), m: Math.floor((v % 3600) / 60) });
}

// ---------- 视角: 现在 / 已排除 / 定论 (3D 与列表视图共用) ----------
const RUNNING = new Set(["running", "ready", "paused", "unsynced"]);
export function isNow(m, n) {
    switch (n.kind) {
        case "goal":
            return n.state === "open";
        case "hypothesis":
            return n.state === "undetermined";
        case "task":
            return n.state === "in_progress" || RUNNING.has(m.lastDispatch(n.id)?.state);
        default:
            return false;
    }
}
export function isTried(m, n) {
    switch (n.kind) {
        case "goal":
            return n.state === "abandoned";
        case "knowledge":
            return n.state === "invalid" || n.state === "superseded";
        case "hypothesis":
            return n.state === "invalid";
        case "finding":
            return n.state === FINDING_REFUTED;
        case "task":
            return (m.dispatchesOf.get(n.id) ?? []).some((d) => d.state === "failed");
        default:
            return false;
    }
}
export function isKnown(m, n) {
    switch (n.kind) {
        case "goal":
            return n.state === "met";
        case "hypothesis":
            return n.state === "valid";
        case "finding":
            return n.state !== FINDING_REFUTED;
        case "knowledge":
            return (
                n.state === "valid" &&
                (m.citedBy(n.id) >= 2 || m.conclOf(n.id).some((r) => m.nodes.get(r.dst)?.state === "met"))
            );
        default:
            return false;
    }
}
const lens = (id, test) => ({
    id,
    test,
    get label() {
        return t(`lens.${id}`);
    },
    get hint() {
        return test ? t(`lens.${id}.hint`) : undefined;
    },
});
const cat = (lensID, id, test) => ({
    id,
    test,
    get label() {
        return t(`cat.${lensID}.${id}`);
    },
});
export const LENSES = [lens("all"), lens("now", isNow), lens("tried", isTried), lens("known", isKnown)];
export const lensOf = (id) => LENSES.find((lens) => lens.id === id) ?? LENSES[0];
export const CATS = {
    now: [
        cat("now", "running", (m, n) => n.kind === "task" && m.lastDispatch(n.id)?.state === "running"),
        cat("now", "ready", (m, n) => n.kind === "task" && ["ready", "unsynced"].includes(m.lastDispatch(n.id)?.state)),
        cat("now", "hyp-undetermined", (_m, n) => n.kind === "hypothesis" && n.state === "undetermined"),
        cat("now", "failed", (m, n) => n.kind === "task" && m.lastDispatch(n.id)?.state === "failed"),
        cat("now", "goals", (_m, n) => n.kind === "goal" && n.state === "open"),
    ],
    tried: [
        cat("tried", "invalid", (_m, n) => n.kind === "knowledge" && n.state === "invalid"),
        cat("tried", "hyp-invalid", (_m, n) => n.kind === "hypothesis" && n.state === "invalid"),
        cat("tried", "failed", (m, n) => n.kind === "task" && isTried(m, n)),
        cat("tried", "abandoned", (_m, n) => n.kind === "goal" && n.state === "abandoned"),
    ],
    known: [
        cat("known", "met", (_m, n) => n.kind === "goal" && n.state === "met"),
        cat("known", "hyp-valid", (_m, n) => n.kind === "hypothesis" && n.state === "valid"),
        cat("known", "findings", (_m, n) => n.kind === "finding" && n.state !== FINDING_REFUTED),
        cat("known", "relied", (m, n) => n.kind === "knowledge" && isKnown(m, n)),
    ],
};
/** 视角仅统计主图默认展示的节点种类 (MAIN_NODE_KINDS). */
export function lensCards(m, lensID) {
    const lens = lensOf(lensID);
    if (!lens.test) return null;
    return new Set(
        [...m.nodes.values()].filter((n) => MAIN_NODE_KINDS.has(n.kind) && lens.test(m, n)).map((n) => n.id),
    );
}
export const catCards = (m, cat) =>
    [...m.nodes.values()].filter((n) => MAIN_NODE_KINDS.has(n.kind) && cat.test(m, n)).sort((a, b) => b.at - a.at);

// ---------- 列表 ----------
const VERB = labels("verb", ["goal", "hypothesis", "task", "knowledge", "finding", "resource", "goal_review"]);
/** 按时间倒序组装事件流 (同秒下连接事件排在节点创建前). */
export function listEvents(m) {
    const events = [];
    for (const n of m.nodes.values()) {
        if (VERB[n.kind]) events.push({ at: n.at, by: n.by, byId: n.byId, verb: VERB[n.kind], id: n.id });
        if (n.kind === "log") events.push({ at: n.at, by: n.by, byId: n.byId, verb: t("verb.log"), id: n.id });
        if (n.kind === "task")
            for (const d of m.dispatchesOf.get(n.id) ?? []) {
                if (d.started)
                    events.push({
                        at: d.started,
                        by: "session",
                        byId: String(d.session ?? ""),
                        verb: t("verb.dispatchStart"),
                        id: n.id,
                    });
                if (d.ended)
                    events.push({
                        at: d.ended,
                        by: "session",
                        byId: String(d.session ?? ""),
                        verb: t("verb.dispatchEnd"),
                        id: n.id,
                        state: d.state,
                    });
            }
    }
    for (const r of m.rels)
        if (CONNECTIONS.has(r.kind))
            events.push({
                at: r.at,
                by: r.by,
                byId: r.byId,
                verb: t("verb.connected", { rel: relName(r) }),
                id: r.dst,
                from: r.src,
            });
    return events.filter((e) => m.nodes.has(e.id)).sort((a, b) => b.at - a.at || (b.from ? 1 : 0) - (a.from ? 1 : 0));
}
