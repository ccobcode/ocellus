import { REFERENCE_DIRECTIONS, RELATION_RULES } from "./graph-contract.js";
import { walkGraph } from "./graph-walk.js";
import { coldView } from "./graph-cold.js";
import { ID } from "./codes.js";
// 唯一的图遍历: 入方向始终沿 target→source, 出方向始终沿 source→target. 两套队列不交叉, 不展开兄弟节点.
const depth = (n, fallback) => {
    if (n === undefined) return fallback;
    if (!Number.isInteger(n) || n < 0) throw new Error("Depth must be a nonnegative integer");
    return n;
};

export async function queryGraph(store, input = {}) {
    const incomingDepth = depth(input.in_depth, 1);
    const outgoingDepth = depth(input.out_depth, 1);
    const asked = await Array.fromAsync(
        [...new Set(input.node_ids ?? (input.node_id ? [input.node_id] : []))],
        async (id) => (await store.refOf(id)) ?? id,
    );
    if (!input.overview && !asked.length)
        throw new Error("No current graph position. Specify node_id or request an overview.");
    const rawRows = await store._graphNodeRows();
    const visible = new Set(rawRows.map((n) => n.node_id));
    const rawEdges = (
        await store._all("SELECT * FROM relations WHERE workspace_id=$ws ORDER BY created_at,rowid")
    ).filter((r) => visible.has(r.source_node_id) && visible.has(r.target_node_id));
    const ids = asked.filter((id) => visible.has(id));
    const skipped = await Array.fromAsync(
        asked.filter((id) => !visible.has(id)),
        async (id) => ({ id, reason: await store.notNodeReason(id, String) }),
    );
    if (input.node_id && skipped.length) throw new Error(`Node not found: ${input.node_id}`);
    const view = coldView(rawRows, rawEdges, {
        fold: !input.include_cold,
        focus: ids,
        expand_digest_ids: await Array.fromAsync(
            input.expand_digest_ids ?? [],
            async (id) => (await store.refOf(id)) ?? id,
        ),
    });
    const rows = view.rows;
    const byID = new Map(rows.map((row) => [row.node_id, row]));
    for (const id of ids) if (!byID.has(id)) throw new Error(`Node not found: ${id}`);
    const kinds = input.relation_types ? new Set(input.relation_types) : null;
    if (kinds) for (const kind of kinds) if (!RELATION_RULES[kind]) throw new Error(`Unknown relation type: ${kind}`);
    const allEdges = view.edges;
    const edges = allEdges.filter((edge) => (kinds ? kinds.has(edge.kind) : true));
    const { selected, before, after } = walkGraph(
        rows.map((r) => r.node_id),
        edges.map((e) => ({ from: e.source_node_id, to: e.target_node_id })),
        ids,
        incomingDepth,
        outgoingDepth,
    );
    if (input.overview) for (const row of rows) selected.add(row.node_id);
    const codes = await store.codes();
    const nodes = [...selected].map((id) => {
        const row = byID.get(id);
        return {
            id,
            short_id: codes.get(id) ?? null,
            node_type: row.node_type,
            summary: row.summary,
            status: row.status,
            created_at: row.created_at,
            updated_at: row.updated_at,
            version: row.version,
            detail_ref: row.detail_ref ?? {},
            in_distance: before.get(id) ?? null,
            out_distance: after.get(id) ?? null,
        };
    });
    // 只留已选节点之间的连线 (含循环与交叉连接), 不扩展新节点.
    const selectedEdges = edges.filter(
        (edge) => selected.has(edge.source_node_id) && selected.has(edge.target_node_id),
    );
    const relations = selectedEdges.map((edge) => ({
        id: edge.relation_id,
        from: edge.source_node_id,
        to: edge.target_node_id,
        type: edge.kind,
        value: edge.value,
        reason: edge.reason,
        created_at: edge.created_at,
        created_by: { kind: edge.created_by_kind, id: edge.created_by_id },
        original_from: edge.original_source_node_id,
        original_to: edge.original_target_node_id,
        source_submission_id: edge.source_submission_id,
        source_reasoning_batch_id: edge.source_reasoning_batch_id,
    }));
    const focus = new Set(ids);
    return {
        focus_node_ids: ids,
        in_depth: incomingDepth,
        out_depth: outgoingDepth,
        graph_version: await store.version(),
        nodes,
        relations,
        ...(skipped.length ? { skipped } : {}),
        folded_nodes: view.folded,
        incoming: relations.filter((r) => focus.has(r.to)).map((r) => r.id),
        outgoing: relations.filter((r) => focus.has(r.from)).map((r) => r.id),
        refs: relations
            .filter(
                (r) =>
                    (REFERENCE_DIRECTIONS[r.type] === "outgoing" && focus.has(r.from)) ||
                    (REFERENCE_DIRECTIONS[r.type] === "incoming" && focus.has(r.to)),
            )
            .map((r) => r.id),
        referenced_by: relations
            .filter(
                (r) =>
                    (REFERENCE_DIRECTIONS[r.type] === "outgoing" && focus.has(r.to)) ||
                    (REFERENCE_DIRECTIONS[r.type] === "incoming" && focus.has(r.from)),
            )
            .map((r) => r.id),
    };
}

/** 单页关联链输出预算 (紧凑 JSON 字符数, 低于宿主 30000 字符截断线以防截断最新节点与连线). */
export const CHAIN_BUDGET = 12000;
export async function graphPage(store, input = {}, budget = CHAIN_BUDGET) {
    const graph = await queryGraph(store, input);
    if (input.graph_version && input.graph_version !== graph.graph_version)
        throw new Error("The graph changed. A new first page requires omitting graph_version and the offsets.");
    const offset = depth(input.offset, 0),
        edgeOffset = depth(input.relation_offset, 0);
    const limit = Math.min(depth(input.limit, 40), 200);
    if (!limit) throw new Error("limit must be greater than 0");
    const allNodes = graph.nodes,
        allRelations = graph.relations;
    const nodes = allNodes
        .slice(offset, offset + limit)
        .map((n) => ({ ...n, summary: n.summary.slice(0, 240), summary_truncated: n.summary.length > 240 }));
    const relations = allRelations
        .slice(edgeOffset, edgeOffset + limit * 3)
        .map(({ reason, ...r }) => ({ ...r, reason: reason.slice(0, 160), reason_truncated: reason.length > 160 }));
    const result = () => {
        const kept = new Set(relations.map((r) => r.id));
        return {
            ...graph,
            nodes,
            relations,
            incoming: graph.incoming.filter((id) => kept.has(id)),
            outgoing: graph.outgoing.filter((id) => kept.has(id)),
            refs: graph.refs.filter((id) => kept.has(id)),
            referenced_by: graph.referenced_by.filter((id) => kept.has(id)),
            total_nodes: allNodes.length,
            total_relations: allRelations.length,
            next_offset: offset + nodes.length < allNodes.length ? offset + nodes.length : null,
            next_relation_offset:
                edgeOffset + relations.length < allRelations.length ? edgeOffset + relations.length : null,
            page_note:
                "Nodes and relations are paginated independently. Subsequent pages keep the same starting point and graph_version and advance only non-null offsets. Relation endpoints may appear on other pages. detail_ref identifies the full record.",
        };
    };
    let value = result();
    while (JSON.stringify(value).length > budget && (nodes.length > 1 || relations.length > 1)) {
        if (relations.length > nodes.length || nodes.length <= 1) relations.pop();
        else nodes.pop();
        value = result();
    }
    return value;
}

export const graphSchema = {
    type: "object",
    additionalProperties: false,
    properties: {
        node_id: {
            type: "string",
            [ID]: true,
            description: "Starting node. Defaults to the current task or consolidation goal when applicable.",
        },
        node_ids: {
            type: "array",
            maxItems: 20,
            description: "Up to 20 starting nodes",
            items: { type: "string", [ID]: true },
        },
        in_depth: {
            type: "integer",
            minimum: 0,
            description:
                "Incoming edge depth. Defaults to 1. A depth of 0 skips incoming traversal. The traversal never reverses direction to reach sibling nodes.",
        },
        out_depth: {
            type: "integer",
            minimum: 0,
            description:
                "Outgoing edge depth, independent of incoming depth. Defaults to 1. A depth of 0 skips outgoing traversal.",
        },
        include_cold: {
            type: "boolean",
            description:
                "Expands original process records for met or abandoned goals. By default, tasks, reviews, inactive hypotheses, superseded library entries and their logs are folded into a goal digest.",
        },
        expand_digest_ids: {
            type: "array",
            items: { type: "string", [ID]: true },
            description:
                "IDs of digests whose original nodes should be expanded. Using an original node as the starting point also expands its digest.",
        },
        overview: {
            type: "boolean",
            description: "Returns a paginated overview of the entire graph, regardless of depth",
        },
        relation_types: {
            type: "array",
            description: "Registered relation types to traverse. Defaults to all types.",
            items: { type: "string", enum: Object.keys(RELATION_RULES) },
        },
        limit: { type: "integer", minimum: 1, maximum: 200, description: "Maximum nodes per page. Defaults to 40." },
        offset: { type: "integer", minimum: 0, description: "Starting node offset from next_offset" },
        relation_offset: {
            type: "integer",
            minimum: 0,
            description: "Starting relation offset from next_relation_offset",
        },
        graph_version: {
            type: "string",
            description: "Graph version returned by the previous page. A changed graph requires a new read.",
        },
    },
};
export function graphInput(input = {}, defaultNode = null) {
    const ids = input.node_id
        ? [input.node_id]
        : input.node_ids?.length
          ? input.node_ids
          : defaultNode
            ? [defaultNode]
            : [];
    return { ...input, node_ids: ids };
}
