// 记录检索: Motive 自有五类记录 (goal / knowledge / log / hypothesis / task) 走详情表检索;
// 发现与资源作为 graph_nodes 桩节点仅供 @ 引用检索, 资源密码永不存储于本库.
import { nodeLabel, nodeSummary } from "./content.js";

const RECORDS = {
    goal: { table: "goals", fields: ["d.title", "d.remark", "d.finish_summary", "d.closed_reason"] },
    knowledge: { table: "knowledge", fields: ["d.claim", "d.source_reason", "d.status_reason"] },
    log: { table: "logs", fields: ["d.summary", "d.body"] },
    hypothesis: { table: "hypotheses", fields: ["d.claim", "d.reason", "d.refute_if"] },
    task: {
        table: "tasks",
        fields: [
            "d.subject",
            "d.action",
            "d.reason",
            "(d.receipt->>'summary')",
            "(d.receipt->>'remaining')",
            "(SELECT string_agg(t.summary,chr(10) ORDER BY t.rowid) FROM dispatches t WHERE t.workspace_id=$ws AND t.task_id=d.node_id)",
        ],
    },
    finding: {
        table: null,
        fields: ["n.remark", "n.payload::text"],
    },
    resource: {
        table: null,
        fields: ["n.remark", "n.payload::text"],
    },
};

/** Motive 自身向会话暴露 <type>_search / <type>_get 的记录类型 (发现与资源归 Ocellus). */
export const RECORD_TYPES = ["goal", "knowledge", "log", "hypothesis", "task"];

export const SEARCH_SCHEMA = {
    type: "object",
    properties: {
        keywords: {
            type: "string",
            description:
                "Space-separated keywords. Each must occur in the title, summary or body, ignoring case. Empty keywords list all records.",
        },
        offset: { type: "integer", minimum: 0, description: "Number of matching records to skip. Defaults to 0." },
        limit: {
            type: "integer",
            minimum: 1,
            maximum: 200,
            description: "Maximum records per page, from 1 to 200. Defaults to 50.",
        },
        include_cold: {
            type: "boolean",
            description:
                "Includes cold records in addition to the default active records. Cold records include refuted or superseded knowledge, tasks under closed goals, hypotheses no longer under investigation and logs supporting only those records.",
        },
    },
    additionalProperties: false,
};

/** 列名由调用方固定, 关键词只作为绑定参数. */
export function keywordFilter(fields, keywords = "") {
    if (typeof keywords !== "string") throw new Error("keywords must be a string");
    const args = [...new Set(keywords.trim().toLowerCase().split(/\s+/u).filter(Boolean))];
    const body = fields.map((field) => `COALESCE(${field},'')`).join("||chr(10)||");
    return { condition: args.length ? args.map(() => `strpos(lower(${body}),?)>0`).join(" AND ") : "TRUE", args };
}

const brief = (value) => (String(value ?? "").length > 300 ? `${String(value).slice(0, 300)}...` : String(value ?? ""));

async function item(store, row) {
    const node = await store._typedNode(row.node_type, row.node_id);
    return {
        ...row,
        code: await store.codeOf(row.node_id),
        title: brief(nodeLabel({ ...node, nodeType: row.node_type })),
        summary: brief(nodeSummary({ ...node, nodeType: row.node_type })),
    };
}

export async function recordBrief(store, type, id) {
    const config = RECORDS[type];
    if (!config) throw new Error("Unsupported record type");
    const row = config.table
        ? await store._get(
              `SELECT n.node_id,n.node_type,n.status,n.created_at,n.updated_at FROM ${config.table} d
               JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=d.node_id WHERE d.workspace_id=$ws AND n.node_id=?`,
              id,
          )
        : await store._get(
              `SELECT n.node_id,n.node_type,n.status,n.created_at,n.updated_at FROM graph_nodes n
               WHERE n.workspace_id=$ws AND n.node_type=? AND n.node_id=?`,
              type,
              id,
          );
    return row ? await item(store, row) : null;
}

/** 检索指定类型记录 (供 <type>_search 与 @ 引用共用): 关键词按空白分词全命中, 默认过滤冷记录, 按时间倒序. */
export async function searchRecords(
    store,
    type,
    { keywords = "", offset = 0, limit = 50, include_cold = false, status = null } = {},
) {
    const config = RECORDS[type];
    if (!config) throw new Error("Unsupported record type");
    if (!Number.isInteger(offset) || offset < 0 || !Number.isInteger(limit) || limit < 1 || limit > 200)
        throw new Error("offset must be a nonnegative integer and limit must be an integer from 1 to 200");
    const { condition, args } = keywordFilter(["n.summary", ...config.fields], keywords);
    const filters = [include_cold ? "" : " AND NOT n.cold", status ? " AND n.status=?" : ""].join("");
    const from = config.table
        ? `FROM ${config.table} d JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=d.node_id
           WHERE d.workspace_id=$ws AND ${condition}${filters}`
        : `FROM graph_nodes n
           WHERE n.workspace_id=$ws AND n.node_type=? AND ${condition}${filters}`;
    const params = [...(config.table ? [] : [type]), ...args, ...(status ? [status] : [])];
    const total = (await store._get(`SELECT count(*) n ${from}`, ...params)).n;
    const rows = await store._all(
        `SELECT n.node_id,n.node_type,n.status,n.created_at,n.updated_at ${from} ORDER BY n.created_at DESC,n.rowid DESC LIMIT ? OFFSET ?`,
        ...params,
        limit,
        offset,
    );
    return {
        items: await Array.fromAsync(rows, async (row) => await item(store, row)),
        total,
        offset,
        limit,
        next_offset: offset + rows.length < total ? offset + rows.length : null,
    };
}
