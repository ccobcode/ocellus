// 黑板只读层 (Store 混入): 图身份, 种类化详情, 关系与连线, 节点标题与错误文案.
import { OCELLUS_ID, REFERENCE_DIRECTIONS, UUID } from "./graph-contract.js";
import { camel, clipText, replaceAsync, titled } from "./model.js";
import { nodeLabel } from "./content.js";
import { NODE_ROWS } from "./store-write.js";
import { slotOf } from "./templates.js";

const str = (value) => String(value ?? "");
const NODE_TABLES = Object.fromEntries(
    Object.entries(NODE_ROWS)
        .filter(([type, [, key]]) => key === "node_id")
        .map(([type, [table]]) => [type, table]),
);
const UUID_PATTERN = new RegExp(`${OCELLUS_ID}|${UUID}`, "gi");
/** 文本中的内部 id 匹配: @{kind:id}, Ocellus 桩 id 或裸 UUID. */
const ID_PATTERN = new RegExp(`@\\{[a-z_]+:([^}]*)\\}|${OCELLUS_ID}|${UUID}`, "gi");
const oneLine = (value) => str(value).split(/\s+/).filter(Boolean).join(" ");
const TITLE_CHARS = 40;
/** 将详情行转为 camelCase, 带 nodeID 时补充 id 别名, goals 补充 text 别名. */
export function record(table, row) {
    const value = camel(row);
    if (value?.nodeID) value.id = value.nodeID;
    if (table === "goals" && value) value.text = value.title;
    return value;
}
/** 依赖方向约定: source 为依赖端 (dependsOn), target 为被依赖端 (dependedBy). */
export const dependentEnd = (connection) => connection.sourceNodeID;
export const dependedEnd = (connection) => connection.targetNodeID;
/** 按 source/target 分组缓存连线列表以加速批量详情装配. */
const CONNECTION_GROUPS = new WeakMap();
function connectionGroups(connections) {
    let groups = CONNECTION_GROUPS.get(connections);
    if (groups) return groups;
    groups = { dependent: new Map(), depended: new Map() };
    const add = (map, key, item) => {
        const list = map.get(key);
        if (list) list.push(item);
        else map.set(key, [item]);
    };
    for (const item of connections) {
        add(groups.dependent, dependentEnd(item), item);
        add(groups.depended, dependedEnd(item), item);
    }
    CONNECTION_GROUPS.set(connections, groups);
    return groups;
}
function dependency(connection, reverse) {
    const otherIsSrc = reverse;
    return {
        id: connection.id,
        rel: connection.kind,
        nodeID: otherIsSrc ? connection.sourceNodeID : connection.targetNodeID,
        nodeType: otherIsSrc ? connection.sourceNodeType : connection.targetNodeType,
        value: connection.value,
        createdByKind: connection.createdByKind,
        createdByID: connection.createdByID,
        sourceSubmissionID: connection.sourceSubmissionID,
        sourceReasoningBatchID: connection.sourceReasoningBatchID,
        reason: connection.reason,
        createdAt: connection.createdAt,
    };
}
export const readMethods = {
    async _graphNodeRows(ids = null) {
        if (ids && !ids.length) return [];
        return await this._all(
            `SELECT * FROM graph_nodes WHERE workspace_id=$ws${ids ? ` AND node_id IN (${ids.map(() => "?").join(",")})` : ""} ORDER BY created_at,rowid`,
            ...(ids ?? []).map(str),
        );
    },
    async nodeByID(id) {
        return record("graph_nodes", (await this._graphNodeRows([id]))[0]);
    },
    /** 图节点, 业务行与关系均保留原始列名, 编号和 JSON 值. */
    async nodeRecord(id) {
        const node = (await this._graphNodeRows([id]))[0];
        if (!node) return null;
        const [table, key] = NODE_ROWS[node.node_type] ?? [];
        const detail = table
            ? ((await this._get(`SELECT * FROM ${table} WHERE workspace_id=$ws AND "${key}"=?`, node.node_id)) ?? null)
            : (node.payload ?? null);
        const relations = await this._all(
            `SELECT r.* FROM relations r JOIN graph_nodes s ON s.workspace_id=$ws AND s.node_id=r.source_node_id
             JOIN graph_nodes d ON d.workspace_id=$ws AND d.node_id=r.target_node_id
             WHERE r.workspace_id=$ws AND (r.source_node_id=? OR r.target_node_id=?)
             ORDER BY r.created_at,r.rowid`,
            node.node_id,
            node.node_id,
        );
        const incoming = relations.filter((r) => r.target_node_id === node.node_id);
        const outgoing = relations.filter((r) => r.source_node_id === node.node_id);
        return {
            ...node,
            detail,
            incoming,
            outgoing,
            refs: [
                ...outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
                ...incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
            ],
            referenced_by: [
                ...incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
                ...outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
            ],
        };
    },
    async nodeIdentities() {
        return (await this._graphNodeRows()).map((row) => record("graph_nodes", row));
    },
    async nodeTitle(id) {
        const node = await this.nodeByID(id);
        if (!node) return null;
        const typed = { ...node, ...(await this._typedNode(node.nodeType, id)), nodeType: node.nodeType };
        return nodeLabel(typed);
    },
    async labelOf(id) {
        const node = await this.nodeByID(id);
        return node ? titled(node.nodeType, await this.nodeTitle(id), id) : str(id);
    },
    /** 将面向用户的文本中的内部 id 与 @{kind:id} 替换为截断后的节点标题, 无法解析的移除. */
    async withTitles(text) {
        const title = async (id) => {
            const value = oneLine(
                str(await this.nodeTitle((await this.refOf(id)) ?? id.trim())).replace(UUID_PATTERN, ""),
            );
            return value ? `"${clipText(value, TITLE_CHARS)}"` : "";
        };
        return (await replaceAsync(str(text), ID_PATTERN, async (match, annotated) => await title(annotated ?? match)))
            .replace(/\uff08\s*\uff09|\(\s*\)/g, "")
            .replace(/[ \t]{2,}/g, " ")
            .trim();
    },
    async _stubFromNode(type, node) {
        if (!node || node.nodeType !== type) return null;
        const details = node.payload ?? {};
        let stale = false;
        if (type === "digest")
            for (const [memberID, version] of Object.entries(details?.members ?? {}))
                if ((await this.nodeByID(memberID))?.version !== version) {
                    stale = true;
                    break;
                }
        const status = stale ? "stale" : node.status;
        const base = { ...node, ...(camel(details) ?? {}), status, detailRef: node.detailRef ?? {} };
        if (type === "host") {
            return {
                ...base,
                host: str(details?.host || node.summary),
                kind: str(details?.kind),
                source: str(details?.source),
                sources: Array.isArray(details?.sources) ? details.sources.map(str) : [],
                cdn: details?.cdn ? str(details.cdn) : null,
                cdnKind: details?.cdn_kind ? str(details.cdn_kind) : null,
                assetCount: Number(details?.asset_count) || 0,
                assets: Array.isArray(details?.assets) ? details.assets : [],
            };
        }
        if (type === "asset") {
            return {
                ...base,
                assetID: Number(details?.asset_id) || null,
                kind: str(details?.kind),
                host: str(details?.host),
                port: Number(details?.port) || null,
                transport: str(details?.transport),
                protocol: str(details?.protocol),
                title: str(details?.title),
            };
        }
        if (type === "resource") {
            const rawExtra =
                details?.extra && typeof details.extra === "object" && !Array.isArray(details.extra)
                    ? { ...details.extra }
                    : {};
            delete rawExtra.password;
            delete base.password;
            return {
                ...base,
                kind: str(details?.kind || "other"),
                title: str(details?.title),
                summary: str(details?.summary),
                address: str(details?.address),
                username: str(details?.username),
                source: str(details?.source),
                extra: rawExtra,
            };
        }
        if (type === "finding") {
            return {
                ...base,
                title: str(details?.title || node.summary),
                category: str(details?.category),
                severity: details?.severity ?? null,
                summary: str(details?.summary),
                detail: str(details?.detail),
                derivationReason: str(details?.derivation_reason ?? details?.derivationReason),
            };
        }
        return base;
    },
    async _typedNode(type, id) {
        const table = NODE_TABLES[type];
        if (!table) return await this._stubFromNode(type, await this.nodeByID(id));
        return record(
            table,
            await this._get(
                `SELECT d.*,n.node_type,n.created_by_kind,n.created_by_id FROM ${table} d
                 JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=d.node_id WHERE d.workspace_id=$ws AND d.node_id=?`,
                str(id),
            ),
        );
    },
    async _stubNodes(type) {
        const rows = await this._all(
            "SELECT * FROM graph_nodes WHERE workspace_id=$ws AND node_type=? ORDER BY created_at,rowid",
            str(type),
        );
        const stubs = [];
        for (const row of rows) stubs.push(await this._stubFromNode(type, record("graph_nodes", row)));
        return stubs.filter(Boolean);
    },
    /** 单查询批量读取同种节点 (详情表别名 d, 图表别名 n); tail 中额外关联表需自行限定 $ws. */
    async _typedNodes(type, tail, ...args) {
        const table = NODE_TABLES[type];
        if (!table) throw new Error(`Unknown node type ${type}`);
        return (
            await this._all(
                `SELECT d.*,n.node_type,n.created_by_kind,n.created_by_id FROM ${table} d
             JOIN graph_nodes n ON d.workspace_id=$ws AND n.workspace_id=$ws AND n.node_id=d.node_id ${tail}`,
                ...args,
            )
        ).map((row) => record(table, row));
    },
    async _endKind(id) {
        return (await this.nodeByID(id))?.nodeType ?? null;
    },
    /** planner 写入关系时关联当前开启的推理批次, 其余建立者返回 null. */
    async _batchOf(createdBy) {
        return createdBy?.kind === "session" && slotOf(createdBy.role) === "planner"
            ? ((await this.openReasoning())?.batchID ?? null)
            : null;
    },
    async relations({ source = null, target = null, kind = null } = {}) {
        const kinds = kind === null ? null : [kind].flat();
        const where = [
            source === null ? null : "r.source_node_id=?",
            target === null ? null : "r.target_node_id=?",
            kinds ? `r.kind IN (${kinds.map(() => "?").join(",")})` : null,
        ].filter(Boolean);
        return (
            await this._all(
                `SELECT r.*,s.node_type source_node_type,d.node_type target_node_type
             FROM relations r JOIN graph_nodes s ON s.workspace_id=$ws AND s.node_id=r.source_node_id
             LEFT JOIN graph_nodes d ON d.workspace_id=$ws AND d.node_id=r.target_node_id
             WHERE r.workspace_id=$ws${where.map((cond) => ` AND ${cond}`).join("")} ORDER BY r.created_at,r.rowid`,
                ...[source, target].filter((value) => value !== null).map(str),
                ...(kinds ?? []),
            )
        ).map(camel);
    },
    async relatedIDs(sourceNodeID, kind, targetNodeType = null) {
        return (await this.relations({ source: sourceNodeID, kind }))
            .filter((relation) => !targetNodeType || relation.targetNodeType === targetNodeType)
            .sort((a, b) => a.position - b.position)
            .map((relation) => relation.targetNodeID);
    },
    /** 仅返回持久化关系; 来源与结构边在写入事务同步落库. */
    async connections() {
        return (await this.relations()).map((row) => ({ ...row, id: row.relationID, derived: false }));
    },
    async targetsOf(taskID) {
        return { hypotheses: await this.relatedIDs(taskID, "targets", "hypothesis") };
    },
    async countNodes() {
        return Object.fromEntries(
            (
                await this._all(
                    "SELECT node_type kind,COUNT(*) count FROM graph_nodes WHERE workspace_id=$ws GROUP BY node_type",
                )
            ).map((row) => [row.kind, row.count]),
        );
    },
    /** 装配单节点详情 (含入出边, 引用方向与目标审查); connections 可复用预读结果. */
    async nodeDetails(id, connections = null) {
        const node = await this.nodeByID(id);
        if (!node) return null;
        const detail = (await this._typedNode(node.nodeType, id)) ?? node;
        if (node.nodeType === "goal") detail.finished = Boolean(detail.finished || detail.finishedAt);
        const all = connections ?? (await this.connections());
        const groups = connectionGroups(all);
        detail.incoming = groups.depended.get(id) ?? [];
        detail.outgoing = groups.dependent.get(id) ?? [];
        detail.refs = [
            ...detail.outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
            ...detail.incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
        ];
        detail.referencedBy = [
            ...detail.incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
            ...detail.outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
        ];
        detail.dependsOn = (groups.dependent.get(id) ?? []).map((item) => dependency(item, false));
        detail.dependedBy = (groups.depended.get(id) ?? []).map((item) => dependency(item, true));
        if (node.nodeType === "goal") {
            detail.reviewRefs = (
                await this._all(
                    "SELECT node_id id FROM goal_reviews WHERE workspace_id=$ws AND goal_id=? ORDER BY created_at,rowid",
                    id,
                )
            ).map((row) => row.id);
        }
        return detail;
    },
    /** 按创建先后批量装配节点详情 (每张详情表按批查询, 结果等价于逐个 nodeDetails). */
    async nodes(ids = null, connections = null) {
        if (ids && !ids.length) return [];
        const rows = await this._graphNodeRows(ids);
        const all = connections ?? (await this.connections());
        return await this._detailsOf(
            rows.map((row) => record("graph_nodes", row)),
            all,
            ids ? null : "all",
        );
    },
    /** 按表批量装配节点详情 (种类化字段, 连线与目标审查); scope="all" 读整表, 否则每 500 个 id 分段 IN 查询. */
    async _detailsOf(identities, connections, scope = null) {
        const byType = new Map();
        for (const node of identities) {
            if (!NODE_TABLES[node.nodeType]) continue;
            const list = byType.get(node.nodeType);
            if (list) list.push(node.nodeID);
            else byType.set(node.nodeType, [node.nodeID]);
        }
        const chunks = (ids) =>
            Array.from({ length: Math.ceil(ids.length / 500) }, (_, i) => ids.slice(i * 500, i * 500 + 500));
        const typed = new Map();
        for (const [type, ids] of byType) {
            const rows =
                scope === "all"
                    ? await this._typedNodes(type, "")
                    : (
                          await Array.fromAsync(chunks(ids), (part) =>
                              this._typedNodes(type, `WHERE d.node_id IN (${part.map(() => "?").join(",")})`, ...part),
                          )
                      ).flat();
            for (const row of rows) typed.set(row.nodeID, row);
        }
        const goals = identities.some((node) => node.nodeType === "goal");
        const reviews = new Map();
        if (goals)
            for (const row of await this._all(
                "SELECT goal_id,node_id id FROM goal_reviews WHERE workspace_id=$ws ORDER BY created_at,rowid",
            )) {
                const list = reviews.get(row.goal_id);
                if (list) list.push(row.id);
                else reviews.set(row.goal_id, [row.id]);
            }
        const groups = connectionGroups(connections);
        const details = [];
        for (const node of identities) {
            const id = node.nodeID;
            const detail =
                typed.get(id) ??
                (NODE_TABLES[node.nodeType]
                    ? await this._typedNode(node.nodeType, id)
                    : await this._stubFromNode(node.nodeType, node)) ??
                node;
            if (node.nodeType === "goal") detail.finished = Boolean(detail.finished || detail.finishedAt);
            detail.incoming = groups.depended.get(id) ?? [];
            detail.outgoing = groups.dependent.get(id) ?? [];
            detail.refs = [
                ...detail.outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
                ...detail.incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
            ];
            detail.referencedBy = [
                ...detail.incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
                ...detail.outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
            ];
            detail.dependsOn = (groups.dependent.get(id) ?? []).map((item) => dependency(item, false));
            detail.dependedBy = (groups.depended.get(id) ?? []).map((item) => dependency(item, true));
            if (node.nodeType === "goal") detail.reviewRefs = reviews.get(id) ?? [];
            details.push(detail);
        }
        return details;
    },
    /** 返回全部节点的创建顺序与 createdAt (优先种类表 created_at, 供图分页截取). */
    async nodeOrder() {
        const typed = {};
        for (const [type, table] of Object.entries(NODE_TABLES))
            typed[type] = new Map(
                (await this._all(`SELECT node_id,created_at FROM ${table} WHERE workspace_id=$ws`)).map((row) => [
                    row.node_id,
                    row.created_at,
                ]),
            );
        return (
            await this._all(
                "SELECT node_id,node_type,created_at FROM graph_nodes WHERE workspace_id=$ws ORDER BY created_at,rowid",
            )
        ).map((row) => {
            const own = typed[row.node_type];
            return {
                nodeID: row.node_id,
                createdAt: own?.has(row.node_id) ? own.get(row.node_id) : row.created_at,
            };
        });
    },
    /** 说明非图节点编号的原因 (派发或执行提交, 否则不存在); code 将内部 id 转为短编号. */
    async notNodeReason(id, code = async (ref) => (await this.codeOf(ref)) ?? str(ref)) {
        const text = str(id);
        const dispatch = await this._get("SELECT task_id FROM dispatches WHERE workspace_id=$ws AND node_id=?", text);
        if (dispatch) return `identifies a dispatch for task ${await code(dispatch.task_id)}, rather than a node`;
        const submission = await this._get(
            `SELECT s.dispatch_id,d.task_id FROM execution_submissions s
             LEFT JOIN dispatches d ON d.workspace_id=$ws AND d.node_id=s.dispatch_id
             WHERE s.workspace_id=$ws AND s.submission_id=?`,
            text,
        );
        if (submission)
            return `identifies an execution submission${submission.task_id ? ` for task ${await code(submission.task_id)}` : ""}, rather than a node`;
        const byLabel = await this._get("SELECT task_id FROM dispatches WHERE workspace_id=$ws AND label=?", text);
        if (byLabel) return `identifies the dispatch label for task ${await code(byLabel.task_id)}, rather than a node`;
        return "does not exist";
    },
};
