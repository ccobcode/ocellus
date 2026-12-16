// 只读工具: 目标列表, 事件列表, 记录检索/详情与关联链 (readOnly 工具同步暴露给宿主 BaseRole).
import { RECORD_TYPES, SEARCH_SCHEMA, searchRecords } from "../record-query.js";
import { fromModel } from "../codes.js";
import { CHAIN_BUDGET, graphInput, graphPage, graphSchema } from "../graph-query.js";
import { json, oneID, selfTeamTemplates, toolScope } from "./scope.js";
import { EVENT_SCHEMA, eventPage } from "../events.js";
import { slotOf } from "../templates.js";

/** 剥除关系内部 id 与推理批次 id (无短编号映射). */
const link = ({ id: _id, sourceReasoningBatchID: _batch, ...rest }) => rest;
async function detail(store, type, id, connections = null) {
    const node = await store.nodeDetails(id, connections);
    if (!node || node.nodeType !== type) throw new Error(await store.missingText(id, type));
    return { ...node, dependsOn: node.dependsOn.map(link), dependedBy: node.dependedBy.map(link) };
}
const read = (stores, name, description, schema, run) => ({
    name,
    description,
    readOnly: true,
    schema,
    call: async (ctx, input, env) => {
        const scope = await toolScope(stores, env);
        return json(await run(scope, input ?? {}, ctx));
    },
});

export function readTools(stores) {
    return [
        read(
            stores,
            "goal_list",
            "Lists workspace goals (open, met, abandoned), including team assignment, parent goal, remark, finish summary and available workspace teams.",
            {
                type: "object",
                properties: {
                    status: {
                        type: "string",
                        enum: ["all", "open", "met", "abandoned"],
                        description: "Filter by status (defaults to all)",
                    },
                    only_open: {
                        type: "boolean",
                        description: "When true, list only active open goals",
                    },
                    team_id: { type: "integer", minimum: 1, description: "Optional target team ID filter" },
                },
                additionalProperties: false,
            },
            async ({ store }, input, ctx) => {
                const status = String(input.status ?? "").trim();
                const onlyOpen = Boolean(input.only_open);
                const teamID = Number(input.team_id) || 0;
                const list = (await store.goals()).filter(
                    (g) =>
                        (!onlyOpen || (g.status === "open" && !g.finished)) &&
                        (!status || status === "all" || g.status === status) &&
                        (!teamID || g.teamID === teamID),
                );
                const items = await Array.fromAsync(list, async (g) => await store._goalRecordView(g));
                let currentTeamID = store.teamID || 0;
                let teams = [];
                if (typeof ctx?.call === "function") {
                    try {
                        const listed = await ctx.call("team.list", { self_templates: selfTeamTemplates() });
                        currentTeamID = Number(listed?.current_team_id) || currentTeamID;
                        teams = (listed?.teams ?? []).map((item) => ({
                            id: item.id,
                            name: item.name,
                            template: item.template,
                            is_current_team: item.id === currentTeamID,
                        }));
                    } catch {
                        // Host without team.list falls back to current store team ID.
                    }
                }
                return { items, total: items.length, current_team_id: currentTeamID, teams };
            },
        ),
        read(
            stores,
            "event_list",
            "Lists workspace events from oldest to newest. Each entry includes its sequence number (seq), time, author and content. head is the latest sequence, planner_read is the planner's receipt cursor, and next_after is the next page position. Reading forward from the cursor as the planner advances it through the events read.",
            EVENT_SCHEMA,
            async ({ store, role }, input) => await eventPage(store, input, { planner: slotOf(role) === "planner" }),
        ),
        ...RECORD_TYPES.flatMap((type) => [
            {
                ...read(
                    stores,
                    `${type}_search`,
                    `Searches ${type} record titles, summaries and bodies. An empty query lists all records. Returns a page of summaries, the total and next_offset.`,
                    SEARCH_SCHEMA,
                    async ({ store }, input) => await searchRecords(store, type, input),
                ),
                rawOutput: true,
            },
            {
                ...read(
                    stores,
                    `${type}_get`,
                    `Returns raw JSON for a ${type} node, including its graph fields, detail row and incoming, outgoing, refs and referenced_by relations. Column names, internal IDs, JSON text and content retain their original values.`,
                    oneID("node_id", "Node short code or internal ID"),
                    async ({ store }, input) => {
                        const id = await fromModel(store, input.node_id);
                        const result = await store.nodeRecord(id);
                        if (!result || result.node_type !== type) throw new Error(await store.missingText(id, type));
                        return result;
                    },
                ),
                rawOutput: true,
            },
        ]),
        ...["digest"].map((type) =>
            read(
                stores,
                `${type}_get`,
                `Returns raw details, incoming and outgoing edges, references and reverse references for a ${type} node. Digests also list the original IDs they cover.`,
                oneID(`${type}_id`, "Node ID"),
                async ({ store }, input) => await detail(store, type, input[`${type}_id`]),
            ),
        ),
        read(
            stores,
            "graph_chain",
            "Returns node types, IDs, summaries, times and relations from a given node or, by default, the current task or consolidation goal. Incoming and outgoing traversal have independent depths and each follows only its own direction. refs and referenced_by identify references in each direction. Detail tools return full content. Process records for closed goals are folded into digests by default. include_cold: true expands them. overview: true selects the entire graph. Subsequent pages use the graph version and both offsets.",
            graphSchema,
            async ({ store, taskID, goalID }, input) => {
                const focus = taskID ?? goalID ?? null;
                return await graphPage(store, graphInput(input, focus), CHAIN_BUDGET);
            },
        ),
    ];
}
