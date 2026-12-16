// 记录检索: Motive 自有五类记录 (goal / knowledge / log / hypothesis / task) 走详情表检索;
// 漏洞与资源作为 graph_nodes 桩节点仅供 @ 引用检索, 资源密码永不存储于本库.
import { nodeLabel, nodeSummary } from "./content.js";

/** 桩节点 payload 里全部字符串与数字值拼成的文本; 键名 (title, summary, address 等) 不参与检索. */
const PAYLOAD_VALUES =
    "(SELECT string_agg(v #>> '{}',chr(10)) FROM jsonb_path_query(n.payload,'strict $.**') v WHERE jsonb_typeof(v) IN ('string','number'))";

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
        fields: ["n.remark", PAYLOAD_VALUES],
    },
    resource: {
        table: null,
        fields: ["n.remark", PAYLOAD_VALUES],
    },
};

/** Motive 自身向会话暴露 <type>_search / <type>_get 的记录类型 (漏洞与资源归 Ocellus). */
export const RECORD_TYPES = ["goal", "knowledge", "log", "hypothesis", "task"];

export const SEARCH_SCHEMA = {
    type: "object",
    properties: {
        query: {
            type: "string",
            description:
                "Space-separated keywords, ignoring case. Like a search engine, a record matching any keyword is listed, and records matching more keywords come first. An empty query lists all records.",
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

/**
 * 关键词检索, 同常见搜索引擎: 按空白分词, 命中任一词即入选; rank 为命中词数 (多词时用于排序, 绑定参数同 args).
 * all 时改为每个词都须以子串命中 (输入联想越打越窄), 此时不排序.
 * 列名由调用方固定, 关键词只作为绑定参数; 大小写折叠在库里对正文与关键词同用 lower(), 仅去重按小写合并.
 */
export function keywordFilter(fields, query = "", { all = false } = {}) {
    if (typeof query !== "string") throw new Error("query must be a string");
    const words = query.trim().split(/\s+/u).filter(Boolean);
    const args = [...new Map(words.map((word) => [word.toLowerCase(), word])).values()];
    const body = fields.map((field) => `COALESCE(${field},'')`).join("||chr(10)||");
    const hits = args.map(() => `strpos(lower(${body}),lower(?))>0`);
    return {
        condition: hits.length ? `(${hits.join(all ? " AND " : " OR ")})` : "TRUE",
        args,
        rank: !all && hits.length > 1 ? hits.map((hit) => `(${hit})::int`).join("+") : "",
    };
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

/**
 * 检索指定类型记录 (供 <type>_search 与 @ 引用共用): 关键词命中任一词即入选, 命中词多的在前, 其次按时间倒序; 默认过滤冷记录.
 * @ 引用联想传 all, 改为所有词都须命中.
 */
export async function searchRecords(
    store,
    type,
    { query = "", offset = 0, limit = 50, include_cold = false, status = null } = {},
    { all = false } = {},
) {
    const config = RECORDS[type];
    if (!config) throw new Error("Unsupported record type");
    if (!Number.isInteger(offset) || offset < 0 || !Number.isInteger(limit) || limit < 1 || limit > 200)
        throw new Error("offset must be a nonnegative integer and limit must be an integer from 1 to 200");
    const { condition, args, rank } = keywordFilter(["n.summary", ...config.fields], query, { all });
    const filters = [include_cold ? "" : " AND NOT n.cold", status ? " AND n.status=?" : ""].join("");
    const from = config.table
        ? `FROM ${config.table} d JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=d.node_id
           WHERE d.workspace_id=$ws AND ${condition}${filters}`
        : `FROM graph_nodes n
           WHERE n.workspace_id=$ws AND n.node_type=? AND ${condition}${filters}`;
    const params = [...(config.table ? [] : [type]), ...args, ...(status ? [status] : [])];
    const total = (await store._get(`SELECT count(*) n ${from}`, ...params)).n;
    const rows = await store._all(
        `SELECT n.node_id,n.node_type,n.status,n.created_at,n.updated_at ${from} ORDER BY ${rank ? `${rank} DESC,` : ""}n.created_at DESC,n.rowid DESC LIMIT ? OFFSET ?`,
        ...params,
        ...(rank ? args : []),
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
