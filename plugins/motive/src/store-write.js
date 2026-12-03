// 黑板唯一写入层 (见 @docs/motive/blackboard-semantic-model.md §6): 节点与关系经 create/relate/unrelate/remove, 其余表经 put/patch/drop;
// 触发器仅同步图节点派生列, 全部语句按 workspace_id=$ws 隔离 (见 store-scope.js).
import { randomUUID } from "node:crypto";
import { ACTOR_KINDS, now, sameJSON } from "./model.js";
import { CODE_LETTERS } from "./codes.js";
import { cleanJSON } from "./clean.js";
import { RELATION_RULES, RELATION_VALUES } from "./graph-contract.js";

const str = (value) => String(value ?? "");

/** 节点种类 -> 详情表与主键; 桩节点与摘要直接存于 graph_nodes. */
export const NODE_ROWS = {
    goal: ["goals", "node_id"],
    log: ["logs", "node_id"],
    knowledge: ["knowledge", "node_id"],
    hypothesis: ["hypotheses", "node_id"],
    task: ["tasks", "node_id"],
    goal_review: ["goal_reviews", "node_id"],
};
/** 仅允许经 create / relate / unrelate / remove 增删的图表. */
const GRAPH_TABLES = new Set(["graph_nodes", "relations", ...Object.values(NODE_ROWS).map(([table]) => table)]);

/** 按外键依赖顺序优先删除的节点种类. */
const REMOVE_ORDER = ["goal_review", "task"];

/** 列占位符: _at 时间列按 Unix 秒经 to_timestamp(?) 写入, 其余列用 ?. */
export const slot = (column) => (column.endsWith("_at") ? "to_timestamp(?)" : "?");

/** 将 where 对象转为 SQL 条件 (支持等值, null, 数组 IN 与 not/lt/lte/gt/gte 比较). */
function whereSQL(where) {
    const parts = [];
    const args = [];
    for (const [column, value] of Object.entries(where)) {
        if (value === null) parts.push(`"${column}" IS NULL`);
        else if (Array.isArray(value)) {
            parts.push(value.length ? `"${column}" IN (${value.map(() => slot(column)).join(",")})` : "FALSE");
            args.push(...value);
        } else if (typeof value === "object") {
            const [op, operand] = Object.entries(value)[0];
            const sign = { not: "IS DISTINCT FROM", lt: "<", lte: "<=", gt: ">", gte: ">=" }[op];
            if (!sign) throw new Error(`Unknown comparison ${op}`);
            parts.push(`"${column}" ${sign} ${slot(column)}`);
            args.push(operand);
        } else {
            parts.push(`"${column}"=${slot(column)}`);
            args.push(value);
        }
    }
    return { sql: parts.length ? parts.join(" AND ") : "TRUE", args };
}

/** 序列化列值: undefined 转为 null, 对象与数组经 cleanJSON 序列化为 JSON 文本. */
const toSQL = (value) =>
    value === undefined ? null : value !== null && typeof value === "object" ? JSON.stringify(cleanJSON(value)) : value;

export const writeMethods = {
    /** 写语句唯一入口 (事务外自动开事务); 仅在 rowCount > 0 时递增 writes 以保持版本号稳定. */
    async _run(sql, ...args) {
        if (!this.depth) return await this._transaction(async () => await this._run(sql, ...args));
        const result = await this._call(sql, args);
        const changes = result.rowCount ?? 0;
        if (changes > 0) this.writes++;
        return { changes, rows: result.rows };
    },
    async _list(sql, ...args) {
        return (await this._all(sql, ...args)).map((row) => Object.values(row)[0]);
    },

    // ---- 行: 节点之外的表, 以及详情行的更新 ----

    /**
     * 插入本工作空间一行 (图表禁止直接调用); conflict 支持 "ignore" 或 {on, set} (仅当 updated_at 外的列有变化时更新).
     */
    async put(table, row, { conflict } = {}) {
        if (GRAPH_TABLES.has(table)) throw new Error(`Rows in ${table} are created with create or relate`);
        const columns = Object.keys(row);
        let tail = "";
        if (conflict === "ignore") tail = " ON CONFLICT DO NOTHING";
        else if (conflict) {
            const set = conflict.set ?? [];
            const compared = set.filter((c) => c !== "updated_at");
            tail = ` ON CONFLICT(${["workspace_id", ...conflict.on].map((c) => `"${c}"`).join(",")}) DO ${
                compared.length
                    ? `UPDATE SET ${set.map((c) => `"${c}"=excluded."${c}"`).join(",")} WHERE ${compared
                          .map((c) => `"${table}"."${c}" IS DISTINCT FROM excluded."${c}"`)
                          .join(" OR ")}`
                    : "NOTHING"
            }`;
        }
        return (
            await this._run(
                `INSERT INTO "${table}"("workspace_id",${columns.map((c) => `"${c}"`).join(",")}) VALUES($ws,${columns.map(slot).join(",")})${tail}`,
                ...Object.values(row).map(toSQL),
            )
        ).changes;
    },
    /** 仅当 updated_at 之外至少一列发生变化时更新匹配行, 避免无变更递增版本号. */
    async patch(table, where, fields) {
        const columns = Object.keys(fields);
        const compared = columns.filter((c) => c !== "updated_at");
        if (!compared.length) return 0;
        const cond = whereSQL(where);
        return (
            await this._run(
                `UPDATE "${table}" SET ${columns.map((c) => `"${c}"=${slot(c)}`).join(",")} WHERE workspace_id=$ws AND ${cond.sql} AND (${compared
                    .map((c) => `"${c}" IS DISTINCT FROM ${slot(c)}`)
                    .join(" OR ")})`,
                ...Object.values(fields).map(toSQL),
                ...cond.args,
                ...compared.map((c) => toSQL(fields[c])),
            )
        ).changes;
    },
    async drop(table, where) {
        if (GRAPH_TABLES.has(table)) throw new Error(`Rows in ${table} are deleted with unrelate or remove`);
        const cond = whereSQL(where);
        return (await this._run(`DELETE FROM "${table}" WHERE workspace_id=$ws AND ${cond.sql}`, ...cond.args)).changes;
    },

    // ---- 节点 ----

    /** 创建图节点, 分配短编号并写入对应详情表; ifMissing 为真且编号已存在时直接返回已有编号. */
    async create(type, fields = {}, { by, id = null, node = {}, ifMissing = false } = {}) {
        const [table, key] = NODE_ROWS[type] ?? [];
        const given = id ?? (key ? fields[key] : null) ?? null;
        if (
            ifMissing &&
            given &&
            (await this._get("SELECT 1 FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", str(given)))
        )
            return str(given);
        const nodeID = await this._createNode(type, by, { id: given, node });
        if (table) {
            const detail = { ...fields, [key]: nodeID };
            await this._run(
                `INSERT INTO "${table}"("workspace_id",${Object.keys(detail)
                    .map((c) => `"${c}"`)
                    .join(",")}) VALUES($ws,${Object.keys(detail).map(slot).join(",")})`,
                ...Object.values(detail).map(toSQL),
            );
        }
        return nodeID;
    },
    /** 仅创建 graph_nodes 行与短编号 (create 的第一步, 亦供无详情节点测试使用). */
    async _createNode(type, by, { id = null, node = {} } = {}) {
        if (!ACTOR_KINDS.includes(by?.kind) || !str(by?.id)) throw new Error(`${type} requires an explicit producer`);
        const row = {
            node_id: str(id ?? randomUUID()),
            node_type: type,
            created_by_kind: by.kind,
            created_by_id: str(by.id),
            created_at: now(),
            ...node,
        };
        await this._run(
            `INSERT INTO graph_nodes(workspace_id,${Object.keys(row).join(",")}) VALUES($ws,${Object.keys(row).map(slot).join(",")})`,
            ...Object.values(row).map(toSQL),
        );
        if (CODE_LETTERS[type]) await this._assignCode(CODE_LETTERS[type], row.node_id);
        return row.node_id;
    },
    /** 更新节点详情行; 无独立详情表的种类直接更新 graph_nodes 并递增 version. */
    async update(id, fields) {
        const row = await this._get("SELECT * FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", str(id));
        if (!row) throw new Error(`Node ${id} not found`);
        const detail = NODE_ROWS[row.node_type];
        if (detail) {
            const [table, key] = detail;
            return await this.patch(table, { [key]: str(id) }, fields);
        }
        const compared = Object.keys(fields).filter((c) => c !== "updated_at" && c !== "version");
        const differs = (c) => {
            const value = fields[c] ?? null;
            return value !== null && typeof value === "object" ? !sameJSON(value, row[c]) : value !== row[c];
        };
        if (!compared.some(differs)) return 0;
        return await this.patch(
            "graph_nodes",
            { node_id: str(id) },
            {
                ...fields,
                version: fields.version ?? (Number(row.version) || 1) + 1,
                updated_at: fields.updated_at ?? now(),
            },
        );
    },
    /** 为内部 id 分配单调递增短编号 (已分配的保持原值), 返回短编号. */
    async _assignCode(letter, ref) {
        await this._run(
            `INSERT INTO short_ids(workspace_id,kind,seq,ref) SELECT $ws,?,COALESCE(MAX(seq),0)+1,? FROM short_ids
             WHERE workspace_id=$ws AND kind=? ON CONFLICT(workspace_id,ref) DO NOTHING`,
            letter,
            str(ref),
            letter,
        );
        return await this.codeOf(ref);
    },

    // ---- 关系 ----

    /** 关系唯一写入口: 按 RELATION_RULES 校验端点与值; concludes 按 source_submission_id 去重, 其余按 (source, kind, target) 去重. */
    async relate({
        sourceNodeID,
        kind,
        targetNodeID,
        value = null,
        createdBy,
        sourceSubmissionID = null,
        sourceReasoningBatchID = null,
        reason = "",
        position = 0,
        relationID = null,
    }) {
        const rule = RELATION_RULES[kind];
        if (!rule) throw new Error(`Unregistered relation ${kind}`);
        const src = (
            await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", str(sourceNodeID))
        )?.node_type;
        const dst = (
            await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", str(targetNodeID))
        )?.node_type;
        if (!src || !dst) throw new Error("Missing relation endpoint");
        if (!rule.some(([s, d]) => s === src && d === dst))
            throw new Error(`Invalid relation ${src} -${kind}-> ${dst}`);
        if (value === null ? kind === "concludes" : !RELATION_VALUES[kind]?.includes(value))
            throw new Error(`Invalid value for relation ${kind}: ${value}`);
        if (!ACTOR_KINDS.includes(createdBy?.kind) || !str(createdBy?.id))
            throw new Error("A relation must have a creator");
        if (
            await this._get(
                `SELECT 1 FROM relations WHERE workspace_id=$ws AND source_node_id=? AND kind=? AND target_node_id=?
                 AND (kind!='concludes' OR COALESCE(source_submission_id,'')=?)`,
                str(sourceNodeID),
                kind,
                str(targetNodeID),
                str(sourceSubmissionID ?? ""),
            )
        )
            return false;
        return (
            (
                await this._run(
                    `INSERT INTO relations(workspace_id,relation_id,source_node_id,kind,target_node_id,value,created_by_kind,created_by_id,source_submission_id,
                    source_reasoning_batch_id,reason,position,created_at) VALUES($ws,?,?,?,?,?,?,?,?,?,?,?,to_timestamp(?)) ON CONFLICT DO NOTHING`,
                    relationID ?? randomUUID(),
                    str(sourceNodeID),
                    kind,
                    str(targetNodeID),
                    value,
                    createdBy.kind,
                    str(createdBy.id),
                    sourceSubmissionID,
                    sourceReasoningBatchID,
                    str(reason),
                    Number(position) || 0,
                    now(),
                )
            ).changes > 0
        );
    },
    async unrelate(where) {
        const cond = whereSQL(where);
        return (await this._run(`DELETE FROM relations WHERE workspace_id=$ws AND ${cond.sql}`, ...cond.args)).changes;
    },
    async revalue(relationID, fields) {
        return await this.patch("relations", { relation_id: str(relationID) }, fields);
    },

    /** 删除提交行前清空关联关系的 source_submission_id, 先去重会冲突的 concludes 边. */
    async _detachSubmissions(submissions) {
        if (!submissions.length) return;
        await this._run(
            `DELETE FROM relations WHERE workspace_id=$ws AND source_submission_id=ANY(:subs::text[]) AND kind='concludes'
             AND EXISTS (SELECT 1 FROM relations o WHERE o.workspace_id=$ws AND o.source_node_id=relations.source_node_id AND o.kind='concludes' AND o.target_node_id=relations.target_node_id
                 AND o.rowid!=relations.rowid
                 AND (o.source_submission_id IS NULL OR (o.source_submission_id=ANY(:subs::text[]) AND o.rowid<relations.rowid)))`,
            { subs: submissions },
        );
        await this.patch("relations", { source_submission_id: submissions }, { source_submission_id: null });
    },
    /**
     * 删节点唯一入口: 删任务时级联清理其派发与执行提交, 并将外部产出链折叠至所属目标; 清理关联关系, 投影声明与详情行.
     * 返回 {removed, folded, dropped, missing} (dropped 排除 produces 与 covers).
     */
    async remove(ids, { by }) {
        const given = [...new Set(ids.map(str))];
        const typeOf = new Map(
            (
                await this._all(
                    "SELECT node_id,node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=ANY(?::text[])",
                    given,
                )
            ).map((row) => [row.node_id, row.node_type]),
        );
        const missing = given.filter((id) => !typeOf.has(id));
        const set = [...typeOf.keys()];
        if (!set.length) return { removed: [], folded: [], dropped: [], missing };
        const inSet = set;
        const ofType = (type) => set.filter((id) => typeOf.get(id) === type);
        const removedTasks = ofType("task");
        const removedDispatches = removedTasks.length
            ? await this._list(
                  "SELECT node_id FROM dispatches WHERE workspace_id=$ws AND task_id=ANY(?::text[])",
                  removedTasks,
              )
            : [];
        const removedSubmissions = removedDispatches.length
            ? await this._list(
                  "SELECT submission_id FROM execution_submissions WHERE workspace_id=$ws AND dispatch_id=ANY(?::text[])",
                  removedDispatches,
              )
            : [];
        // 集合外的结果, 来自删去任务的产出关系或删去提交记下的关系: 改由那个目标产出
        const produced = [
            ...(removedTasks.length
                ? await this._all(
                      `SELECT r.target_node_id id,r.source_node_id task_id FROM relations r
                       WHERE r.workspace_id=$ws AND r.kind='produces' AND r.source_node_id=ANY(?::text[])`,
                      removedTasks,
                  )
                : []),
            ...(removedSubmissions.length
                ? await this._all(
                      `SELECT r.source_node_id id,d.task_id task_id FROM relations r
                       JOIN execution_submissions s ON s.workspace_id=$ws AND s.submission_id=r.source_submission_id
                       JOIN dispatches d ON d.workspace_id=$ws AND d.node_id=s.dispatch_id
                       WHERE r.workspace_id=$ws AND r.source_submission_id=ANY(?::text[])`,
                      removedSubmissions,
                  )
                : []),
        ];
        const folded = [];
        for (const { id, task_id: taskID } of produced) {
            const type = (await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", id))
                ?.node_type;
            if (!type || typeOf.has(id) || !RELATION_RULES.produces.some(([s, d]) => s === "goal" && d === type))
                continue;
            const goalID = await this._goalOfTask(taskID);
            if (
                goalID &&
                !typeOf.has(goalID) &&
                (await this.relate({ sourceNodeID: goalID, kind: "produces", targetNodeID: id, createdBy: by }))
            )
                folded.push({ goalID, nodeID: id });
        }
        const dropped = (
            await this._all(
                `SELECT source_node_id,kind,target_node_id FROM relations WHERE workspace_id=$ws AND target_node_id=ANY(:set::text[])
             AND source_node_id<>ALL(:set::text[]) AND kind NOT IN ('produces','covers')
             ORDER BY created_at,rowid`,
                { set: inSet },
            )
        ).map((row) => ({ sourceNodeID: row.source_node_id, kind: row.kind, targetNodeID: row.target_node_id }));
        if (removedDispatches.length) {
            await this.patch("goal_reviews", { dispatch_id: removedDispatches }, { dispatch_id: null });
            await this.patch("residents", { dispatch_id: removedDispatches }, { dispatch_id: null });
        }
        if (removedSubmissions.length) {
            await this._detachSubmissions(removedSubmissions);
            await this.drop("execution_submissions", { submission_id: removedSubmissions });
        }
        if (removedDispatches.length) await this.drop("dispatches", { node_id: removedDispatches });
        // 仅删被删桩自身拥有的投影声明; 其余节点指向它的声明保留, 供节点重新投影时恢复边.
        await this._run(
            "DELETE FROM relations WHERE workspace_id=$ws AND (source_node_id=ANY(:set::text[]) OR target_node_id=ANY(:set::text[]))",
            { set: inSet },
        );
        await this._run("DELETE FROM ocellus_links WHERE workspace_id=$ws AND owner_node_id=ANY(:set::text[])", {
            set: inSet,
        });
        const order = [...REMOVE_ORDER, ...new Set(set.map((id) => typeOf.get(id)))];
        for (const type of [...new Set(order)]) {
            const of = ofType(type);
            if (!of.length) continue;
            const [table, key] = NODE_ROWS[type] ?? [];
            if (table) await this._run(`DELETE FROM "${table}" WHERE workspace_id=$ws AND "${key}"=ANY(?::text[])`, of);
            await this._run("DELETE FROM graph_nodes WHERE workspace_id=$ws AND node_id=ANY(?::text[])", of);
        }
        return {
            removed: set.map((id) => ({ id, type: typeOf.get(id) })),
            folded,
            dropped,
            missing,
        };
    },
    /**
     * 将桩 from 归并至 into: 迁移关系与 ocellus_links (去除重边与自环) 后删除 from;
     * into 缺失时直接重命名并继承短编号, into 已存在时保留 into 节点并释放 from 短编号.
     */
    async mergeNode(from, into, { by }) {
        const fromID = str(from);
        const intoID = str(into);
        if (!fromID || !intoID || fromID === intoID) return false;
        const type = (await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", fromID))
            ?.node_type;
        if (!type) return false;
        const intoType = (
            await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", intoID)
        )?.node_type;
        if (intoType && intoType !== type) throw new Error(`Cannot merge ${type} ${fromID} into ${intoType} ${intoID}`);
        const ids = { from: fromID, into: intoID };
        if (!intoType) {
            await this._run(
                `INSERT INTO graph_nodes(workspace_id,node_id,node_type,created_by_kind,created_by_id,created_at,summary,status,detail_ref,version,
                 updated_at,payload,cold,key,remark,deleted_at)
                 SELECT workspace_id,:into,node_type,created_by_kind,created_by_id,created_at,summary,status,detail_ref,version,updated_at,payload,
                 cold,CASE WHEN key=:from THEN :into ELSE key END,remark,deleted_at FROM graph_nodes WHERE workspace_id=$ws AND node_id=:from`,
                ids,
            );
            await this._run("UPDATE short_ids SET ref=:into WHERE workspace_id=$ws AND ref=:from", ids);
        }
        const moved = (column) => `CASE WHEN r.${column}=:from THEN :into ELSE r.${column} END`;
        await this._run(
            `DELETE FROM relations r WHERE r.workspace_id=$ws AND (r.source_node_id=:from OR r.target_node_id=:from) AND (
                ${moved("source_node_id")}=${moved("target_node_id")}
                OR EXISTS (SELECT 1 FROM relations o WHERE o.workspace_id=$ws AND o.source_node_id=${moved("source_node_id")}
                    AND o.kind=r.kind AND o.target_node_id=${moved("target_node_id")} AND o.source_node_id<>:from AND o.target_node_id<>:from
                    AND (r.kind<>'concludes' OR COALESCE(o.source_submission_id,'')=COALESCE(r.source_submission_id,''))))`,
            ids,
        );
        await this._run(
            `UPDATE relations SET source_node_id=CASE WHEN source_node_id=:from THEN :into ELSE source_node_id END,
             target_node_id=CASE WHEN target_node_id=:from THEN :into ELSE target_node_id END
             WHERE workspace_id=$ws AND (source_node_id=:from OR target_node_id=:from)`,
            ids,
        );
        const link = (column) => `CASE WHEN ${column}=:from THEN :into ELSE ${column} END`;
        await this._run(
            `INSERT INTO ocellus_links(workspace_id,owner_node_id,kind,source_node_id,target_node_id)
             SELECT workspace_id,${link("owner_node_id")},kind,${link("source_node_id")},${link("target_node_id")} FROM ocellus_links
             WHERE workspace_id=$ws AND (owner_node_id=:from OR source_node_id=:from OR target_node_id=:from) ON CONFLICT DO NOTHING`,
            ids,
        );
        await this._run(
            "DELETE FROM ocellus_links WHERE workspace_id=$ws AND (owner_node_id=:from OR source_node_id=:from OR target_node_id=:from)",
            ids,
        );
        await this.remove([fromID], { by });
        return true;
    },
    async _goalOfTask(taskID) {
        const goalID = (
            await this._get("SELECT spec->>'goalID' g FROM tasks WHERE workspace_id=$ws AND node_id=?", str(taskID))
        )?.g;
        return goalID &&
            (await this._get(
                "SELECT 1 FROM graph_nodes WHERE workspace_id=$ws AND node_id=? AND node_type='goal'",
                goalID,
            ))
            ? goalID
            : null;
    },

    /** 单事务清空本工作空间全部表 (推迟外键约束, 末尾删 graph_nodes, 标记 cleared 跳过版本递增). */
    async clearWorkspace() {
        return await this._transaction(async () => {
            await this.db.transaction.client.query("SET CONSTRAINTS ALL DEFERRED");
            this.db.transaction.cleared = true;
            const tables = [...this.db.tables].sort((a, b) => (a === "graph_nodes") - (b === "graph_nodes"));
            let rows = 0;
            for (const table of tables)
                rows += (await this._run(`DELETE FROM "${table}" WHERE workspace_id=$ws`)).changes;
            return rows;
        });
    },

    /** 递增本工作空间库版本 (由 _transaction 在有实际行改动时提交前调用, 不计入 writes). */
    async _bumpVersion() {
        await this._call(
            `INSERT INTO workspace_versions(workspace_id,version) VALUES($ws,1)
             ON CONFLICT(workspace_id) DO UPDATE SET version=workspace_versions.version+1`,
            [],
        );
    },

    // ---- 事件 ----

    /** 写入事件行 (由 emit 调用): 同事务内取单调递增序号并经 event_keys 去重. */
    async _appendEvent(event) {
        if (!this.depth) return await this._transaction(() => this._appendEvent(event));
        const { kind, nodeID = null, key = null, teamID = null, payload = {}, actor } = event;
        const seq = (
            await this._get(
                `SELECT COALESCE(MAX(n),0)+1 n FROM (SELECT MAX(seq) n FROM reasoning_queue WHERE workspace_id=$ws
             UNION ALL SELECT MAX(seq) FROM event_keys WHERE workspace_id=$ws)`,
            )
        ).n;
        if (
            key !== null &&
            !(
                await this._run(
                    "INSERT INTO event_keys(workspace_id,key,seq) VALUES($ws,?,?) ON CONFLICT DO NOTHING",
                    str(key),
                    seq,
                )
            ).changes
        )
            return false;
        await this._run(
            `INSERT INTO reasoning_queue(workspace_id,team_id,queue_id,seq,trigger_kind,trigger_node_id,payload,created_by_kind,created_by_id,created_at)
             VALUES($ws,?,?,?,?,?,?,?,?,to_timestamp(?))`,
            teamID,
            randomUUID(),
            seq,
            kind,
            nodeID,
            toSQL(payload),
            actor.kind,
            str(actor.id),
            now(),
        );
        return true;
    },
};
