// 工作空间黑板库 (Store): 事务, 版本, 短编号与团队模板解析; 领域读写由 store-*.js 混入 (见 @docs/motive/blackboard-semantic-model.md).
import { getRandomValues } from "node:crypto";
import { refreshCold } from "./graph-cold.js";
import { DEFAULT_TEMPLATE, registry } from "./templates.js";
import { CODE_LETTERS, HOST_ASSET_LETTERS, parseCode } from "./codes.js";
import { scopeProblems } from "./store-scope.js";
import { writeMethods } from "./store-write.js";
import { readMethods } from "./store-read.js";
import { eventMethods } from "./store-events.js";
import { goalMethods } from "./store-goals.js";
import { taskMethods } from "./store-tasks.js";
import { recordMethods } from "./store-records.js";

const str = (value) => String(value ?? "");
/** 进程唯一标记, 写入 Store 版本号以区分插件重载前后的实例. */
const PROCESS_MARK = getRandomValues(new Uint32Array(1))[0].toString(36);
let storeSeq = 0;

/** 进程内提交写事务的累计次数, 供 runtime.js 判断单次宿主调用是否写库. */
let commits = 0;
export const committedWrites = () => commits;

/** 工作空间写事务级 PostgreSQL advisory 锁前缀, 跨进程串行化同一工作空间的写事务. */
const LOCK_NAMESPACE = "motive:";

export class Store {
    constructor(db, workspaceID, { teamID = 0, template = "", wsState = null, mark = null } = {}) {
        this.db = db;
        this.workspaceID = Number(workspaceID);
        this.teamID = Number(teamID) || 0;
        this.activeTemplate = String(template || "").trim() || null;
        this.mark = mark ?? `${PROCESS_MARK}-${++storeSeq}`;
        /** 同一工作空间跨团队视图共享的写入计数, 同步时间与删除标记. */
        this._wsState = wsState ?? { writes: 0, syncedAt: null, deleted: false };
    }
    /** 派生同一工作空间的团队视图: 共享黑板与写入计数, 隔离 planner, residents, batches, dispatches 与 cursor. */
    forTeam(teamID, template = "") {
        const id = Number(teamID) || 0;
        const tpl = String(template || "").trim() || null;
        if (id === this.teamID && tpl === this.activeTemplate) return this;
        return new Store(this.db, this.workspaceID, {
            teamID: id,
            template: tpl ?? "",
            wsState: this._wsState,
            mark: this.mark,
        });
    }
    get writes() {
        return this._wsState.writes;
    }
    set writes(value) {
        this._wsState.writes = value;
    }
    get syncedAt() {
        return this._wsState.syncedAt;
    }
    set syncedAt(value) {
        this._wsState.syncedAt = value;
    }
    get deleted() {
        return this._wsState.deleted;
    }
    set deleted(value) {
        this._wsState.deleted = value;
    }
    plannerReader() {
        return this.teamID > 0 ? `planner:${this.teamID}` : "planner";
    }
    get depth() {
        return this.db.transaction?.depth ?? 0;
    }
    async close() {
        return await this.db.close();
    }
    /** 工作空间版本号 (进程标记.库提交版本.本实例写次数), 供纯读路由做无变更短路 (回滚也可能递增一次, 仅多回一次全量). */
    async version() {
        const row = await this._get("SELECT version FROM workspace_versions WHERE workspace_id=$ws");
        return `${this.mark}.${row?.version ?? 0}.${this.writes}`;
    }
    /** 编译语句并强制校验工作空间作用域 (见 store-scope.js). */
    _stmt(sql) {
        const entry = this.db.compiled(sql);
        if (entry.problems === undefined) entry.problems = scopeProblems(sql, this.db.tables);
        if (entry.problems.length)
            throw new Error(`SQL is not scoped to the workspace (${entry.problems.join("; ")}): ${sql}`);
        return entry;
    }
    /** 执行语句: $ws 绑定当前工作空间, 首参为普通对象时按命名参数绑定, 否则按位置绑定. */
    async _call(sql, args) {
        if (this.deleted)
            throw Object.assign(new Error(`Workspace ${this.workspaceID} has been deleted`), { status: 404 });
        const statement = this._stmt(sql);
        const [first, ...rest] = args;
        const named =
            first !== null && typeof first === "object" && !Array.isArray(first) && !ArrayBuffer.isView(first);
        const values = statement.bind(this.workspaceID, named ? first : null, named ? rest : args);
        return this.db.query(statement.text, values);
    }
    /** 读一行并剥除内部列 workspace_id 与 rowid. */
    async _get(sql, ...args) {
        const row = (await this._call(sql, args)).rows[0];
        if (row) {
            delete row.workspace_id;
            delete row.rowid;
        }
        return row ?? null;
    }
    async _all(sql, ...args) {
        const { rows } = await this._call(sql, args);
        for (const row of rows) {
            delete row.workspace_id;
            delete row.rowid;
        }
        return rows;
    }
    /**
     * 原子写事务: 嵌套调用经 SAVEPOINT 隔离; 最外层持工作空间级 advisory 锁并经 AsyncLocalStorage 复用连接,
     * 有实际行改动时提交前重算冷热并递增 workspace_versions.
     */
    async _transaction(fn) {
        const current = this.db.transaction;
        if (current) {
            const point = `sp${current.depth++}`;
            await current.client.query(`SAVEPOINT ${point}`);
            try {
                const result = await fn();
                await current.client.query(`RELEASE ${point}`);
                return result;
            } catch (error) {
                await current.client.query(`ROLLBACK TO ${point}; RELEASE ${point}`);
                throw error;
            } finally {
                current.depth--;
            }
        }
        const client = await this.db.pool.connect();
        const context = { client, depth: 1, cleared: false };
        const before = this.writes;
        try {
            return await this.db.transactions.run(context, async () => {
                await client.query("BEGIN");
                try {
                    await client.query("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", [
                        `${LOCK_NAMESPACE}${this.workspaceID}`,
                    ]);
                    const result = await fn();
                    const changed = this.writes !== before;
                    if (changed && !context.cleared) {
                        // ponytail: 写事务整图重算冷热与摘要; 大图写入成为瓶颈时按受影响的目标增量维护.
                        await refreshCold(this);
                        await this._bumpVersion();
                    }
                    await client.query("COMMIT");
                    if (changed) commits++;
                    return result;
                } catch (error) {
                    await client.query("ROLLBACK").catch(() => {});
                    throw error;
                }
            });
        } finally {
            client.release();
        }
    }

    // ---- 短编号 (见 codes.js): 建节点时分配, 内部 id 唯一映射 ----

    async codeOf(ref) {
        const row = await this._get("SELECT kind,seq FROM short_ids WHERE workspace_id=$ws AND ref=?", str(ref));
        if (HOST_ASSET_LETTERS.includes(row?.kind) && !(await this.nodeByID(ref))) return null;
        return row ? `${row.kind}${row.seq}` : null;
    }
    async codes() {
        return new Map(
            (
                await this._all(
                    `SELECT i.ref,i.kind||i.seq code FROM short_ids i LEFT JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=i.ref
                 WHERE i.workspace_id=$ws AND (n.node_id IS NOT NULL OR i.kind NOT IN (${HOST_ASSET_LETTERS.map((letter) => `'${letter}'`).join(",")}))`,
                )
            ).map((row) => [row.ref, row.code]),
        );
    }
    async refOf(code) {
        const parsed = parseCode(code);
        if (!parsed) return null;
        const row = await this._get(
            "SELECT ref FROM short_ids WHERE workspace_id=$ws AND kind=? AND seq=?",
            parsed.letter,
            parsed.seq,
        );
        if (HOST_ASSET_LETTERS.includes(parsed.letter) && row && !(await this.nodeByID(row.ref))) return null;
        return row?.ref ?? null;
    }

    async kindOfRef(ref) {
        const row = await this._get("SELECT kind FROM short_ids WHERE workspace_id=$ws AND ref=?", str(ref));
        if (!row) return null;
        if (HOST_ASSET_LETTERS.includes(row.kind) && !(await this.nodeByID(ref))) return null;
        return Object.keys(CODE_LETTERS).find((kind) => CODE_LETTERS[kind] === row.kind) ?? null;
    }
    /** 编号缺失或类型不匹配时的错误文案 (存在但类型不同时写明实际类型). */
    async missingText(id, kind, lead = "") {
        const actual = await this.kindOfRef(id);
        return actual && actual !== kind
            ? `${lead ? `${lead}: ` : ""}${str(id)} has type ${actual}. Expected ${kind}.`
            : `${lead ? `${lead}: ` : ""}${kind} ${str(id)} not found`;
    }

    // ---- 团队模板 ----

    async templateID() {
        if (this.activeTemplate && registry().has(this.activeTemplate)) return this.activeTemplate;
        return (await this.chosenTemplateID()) ?? DEFAULT_TEMPLATE;
    }
    async chosenTemplateID() {
        const value = (await this._get("SELECT value FROM workspace_config WHERE workspace_id=$ws AND key='template'"))
            ?.value;
        return value && registry().has(value) ? value : null;
    }
    async setTemplateID(id) {
        const value = String(id ?? "").trim();
        if (!registry().has(value)) throw new Error(`No team template named ${value}`);
        await this.put("workspace_config", { key: "template", value }, { conflict: { on: ["key"], set: ["value"] } });
        return value;
    }
    async slotRole(slot) {
        return await registry().slotRole(await this.templateID(), slot);
    }

    // ---- 任务并发上限 (默认 12, 0 表示不限) ----

    async maxTaskConcurrency() {
        const row = await this._get(
            "SELECT value FROM workspace_config WHERE workspace_id=$ws AND key='max_task_concurrency'",
        );
        if (!row) return 12;
        const n = Number.parseInt(row.value ?? "", 10);
        return Number.isInteger(n) && n >= 0 ? n : 12;
    }
    async setMaxTaskConcurrency(limit) {
        const n = Number.parseInt(limit, 10);
        const value = String(Number.isInteger(n) && n > 0 ? n : 0);
        await this.put(
            "workspace_config",
            { key: "max_task_concurrency", value },
            {
                conflict: { on: ["key"], set: ["value"] },
            },
        );
        return Number.parseInt(value, 10);
    }
    async runningTaskCount() {
        return Number(
            (
                await this._get(
                    "SELECT count(*) AS n FROM dispatches WHERE workspace_id=$ws AND status='running' AND label LIKE 'task:%'",
                )
            )?.n ?? 0,
        );
    }
    async taskConcurrencyReached() {
        const cap = await this.maxTaskConcurrency();
        return cap > 0 && (await this.runningTaskCount()) >= cap;
    }
}
Object.assign(Store.prototype, writeMethods, readMethods, eventMethods, goalMethods, taskMethods, recordMethods);
