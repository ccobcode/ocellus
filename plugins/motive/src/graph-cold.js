// 冷热: 由黑板现状算出, 每个写事务提交前重算 (见 Store._transaction), 重算的结果只由现状决定. 冷的记录不进模型的默认读取 (检索与
// 关联链), 原件不删, 按编号照读. 终结 (达成或放弃) 的目标名下的冷记录合成一份目标摘要, 关联链默认把它们折叠成这份摘要.
import { FINDING_REFUTED, now, sameJSON } from "./model.js";

const COLD_ACTOR = { kind: "automator", id: "motive:cold" };

const TERMINAL = new Set(["met", "abandoned"]);
const PROCESS = new Set(["task", "goal_review"]);
const SUMMARY_ORDER = ["task", "goal_review", "hypothesis", "knowledge", "log"];

/**
 * 重算各节点冷热 (graph_nodes.cold) 与终结目标的单层摘要 (digest):
 * 终结目标下过程记录, 失效知识库/误报漏洞, 仅被终结目标调查的假设及无热引用的日志转冷; 单原件至多归入一份摘要.
 */
export async function refreshCold(store) {
    const nodes = await store._all(
        "SELECT node_id,node_type,status,cold,version FROM graph_nodes WHERE workspace_id=$ws AND node_type!='digest'",
    );
    const goals = await store._all(
        "SELECT node_id,summary title,status FROM graph_nodes WHERE workspace_id=$ws AND node_type='goal'",
    );
    const ended = new Map(goals.filter((goal) => TERMINAL.has(goal.status)).map((goal) => [goal.node_id, goal]));
    const owner = new Map();
    for (const row of await store._all("SELECT node_id,spec->>'goalID' goal_id FROM tasks WHERE workspace_id=$ws"))
        owner.set(row.node_id, row.goal_id);
    for (const row of await store._all("SELECT node_id,goal_id FROM goal_reviews WHERE workspace_id=$ws"))
        owner.set(row.node_id, row.goal_id);
    const many = (map, key, value) => (map.get(key) ?? map.set(key, []).get(key)).push(value);
    const targeting = new Map(),
        referrers = new Map(),
        producer = new Map();
    for (const edge of await store._all(
        "SELECT source_node_id,kind,target_node_id FROM relations WHERE workspace_id=$ws AND kind IN ('targets','basis','produces') ORDER BY created_at,rowid",
    )) {
        if (edge.kind === "targets") many(targeting, edge.target_node_id, edge.source_node_id);
        else if (edge.kind === "basis") many(referrers, edge.target_node_id, edge.source_node_id);
        else if (!producer.has(edge.target_node_id)) producer.set(edge.target_node_id, edge.source_node_id);
    }
    const endedOwner = (id) => ended.has(owner.get(id));
    const cold = new Set();
    for (const node of nodes) {
        const id = node.node_id;
        const type = node.node_type;
        if (
            (PROCESS.has(type) && endedOwner(id)) ||
            (type === "knowledge" && node.status !== "valid") ||
            (type === "finding" && node.status === FINDING_REFUTED) ||
            (type === "hypothesis" && targeting.get(id)?.every(endedOwner))
        )
            cold.add(id);
    }
    for (const node of nodes) {
        if (node.node_type !== "log") continue;
        const refs = referrers.get(node.node_id);
        if (refs ? refs.every((ref) => cold.has(ref)) : cold.has(producer.get(node.node_id))) cold.add(node.node_id);
    }
    // 归属冷记录至对应终结目标 (过程按所属目标, 假设按末次调查任务, 产物按产出任务, 日志向上两跳追引用).
    const goalOf = (id, type, depth = 0) => {
        if (owner.has(id)) return owner.get(id);
        if (type === "hypothesis") return owner.get(targeting.get(id)?.at(-1));
        const source = producer.get(id);
        if (source && owner.has(source)) return owner.get(source);
        if (type === "log" && depth < 2)
            for (const ref of referrers.get(id) ?? []) {
                const goal = goalOf(ref, typeOf.get(ref), depth + 1);
                if (goal) return goal;
            }
        return null;
    };
    const typeOf = new Map(nodes.map((node) => [node.node_id, node.node_type]));
    const versions = new Map(nodes.map((node) => [node.node_id, node.version]));
    const members = new Map();
    for (const id of cold) {
        const goalID = goalOf(id, typeOf.get(id));
        if (ended.has(goalID)) many(members, goalID, id);
    }
    for (const node of nodes)
        if (Boolean(node.cold) !== cold.has(node.node_id))
            await store.patch("graph_nodes", { node_id: node.node_id }, { cold: cold.has(node.node_id) });
    const digests = new Map(
        (
            await store._all(
                "SELECT node_id,status,version,payload FROM graph_nodes WHERE workspace_id=$ws AND node_type='digest'",
            )
        ).map((row) => [row.node_id, row]),
    );
    const current = new Set();
    for (const [goalID, ids] of members) {
        if (ids.length < 2) continue;
        const id = `digest:${goalID}`;
        current.add(id);
        const snapshot = Object.fromEntries(ids.map((member) => [member, versions.get(member)]));
        const existing = digests.get(id);
        if (existing?.status === "current" && sameJSON(existing.payload?.members, snapshot)) continue;
        const counts = SUMMARY_ORDER.map((type) => [type, ids.filter((member) => typeOf.get(member) === type).length])
            .filter(([, count]) => count)
            .map(([type, count]) => `${type} ${count}`);
        const summary = `Process records for closed goal "${ended.get(goalID).title}": ${counts.join(", ")}`.slice(
            0,
            1200,
        );
        const payload = {
            goal_id: goalID,
            members: snapshot,
            method: "goal-ended",
            single_layer: true,
        };
        if (existing)
            await store.patch(
                "graph_nodes",
                { node_id: id },
                { summary, status: "current", payload, version: existing.version + 1, updated_at: now() },
            );
        else
            await store.create(
                "digest",
                {},
                {
                    id,
                    by: COLD_ACTOR,
                    node: {
                        summary,
                        status: "current",
                        detail_ref: { type: "digest", id },
                        updated_at: now(),
                        payload,
                    },
                },
            );
        await store.unrelate({ source_node_id: id, kind: "covers" });
        for (const member of ids)
            await store.relate({
                sourceNodeID: id,
                kind: "covers",
                targetNodeID: member,
                createdBy: COLD_ACTOR,
            });
    }
    for (const [id, row] of digests)
        if (!current.has(id) && row.status === "current") {
            await store.patch("graph_nodes", { node_id: id }, { status: "stale", version: row.version + 1 });
            await store.unrelate({ source_node_id: id, kind: "covers" });
        }
}

/** 生成折叠视图: fold 为真时以版本匹配的现行摘要替换覆盖原件并保留跨组原端点; focus 或 expand_digest_ids 命中时保持展开. */
export function coldView(rows, edges, { fold = false, expand_digest_ids = [], focus = [] } = {}) {
    const byID = new Map(rows.map((n) => [n.node_id, n]));
    const replacement = new Map(),
        digests = [],
        expanded = new Set(expand_digest_ids);
    for (const row of rows.filter((n) => n.node_type === "digest")) {
        const members = row.payload?.members ?? {};
        const valid =
            row.status === "current" && Object.entries(members).every(([id, v]) => byID.get(id)?.version === v);
        if (
            !fold ||
            !valid ||
            expanded.has(row.node_id) ||
            focus.some((id) => id === row.node_id || Object.hasOwn(members, id))
        )
            continue;
        digests.push(row);
        for (const id of Object.keys(members)) if (!replacement.has(id)) replacement.set(id, row.node_id);
    }
    const nodes = rows.filter((n) => n.node_type !== "digest" && !replacement.has(n.node_id));
    nodes.push(
        ...digests,
        ...rows.filter((n) => n.node_type === "digest" && (focus.includes(n.node_id) || expanded.has(n.node_id))),
    );
    const relations = edges
        .filter((e) => e.kind !== "covers" || expanded.has(e.source_node_id) || focus.includes(e.source_node_id))
        .flatMap((e) => {
            const src = replacement.get(e.source_node_id) ?? e.source_node_id,
                dst = replacement.get(e.target_node_id) ?? e.target_node_id;
            if (src === dst && (src !== e.source_node_id || dst !== e.target_node_id)) return [];
            return [
                {
                    ...e,
                    source_node_id: src,
                    target_node_id: dst,
                    original_source_node_id: e.source_node_id,
                    original_target_node_id: e.target_node_id,
                },
            ];
        });
    return { rows: nodes, edges: relations, folded: replacement.size };
}
