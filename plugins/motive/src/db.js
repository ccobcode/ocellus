// 共享黑板库 (PostgreSQL, 按 workspace_id 隔离): 管理连接池, 工作空间 Store 与删库清理; 表结构由宿主按 migrations/ 预建.
import { AsyncLocalStorage } from "node:async_hooks";
import pg from "pg";
import { Store } from "./store.js";
import { cleanParam } from "./clean.js";
import { compileSQL } from "./sql.js";

// BIGINT/NUMERIC 解析为 Number, TIMESTAMPTZ 解析为 Unix 秒整数 (写入侧以 to_timestamp(?) 对应).
const NUMBER_TYPES = new Set([pg.types.builtins.INT8, pg.types.builtins.NUMERIC]);
const parseTimestamp = pg.types.getTypeParser(pg.types.builtins.TIMESTAMPTZ);
export const types = {
    getTypeParser(oid, format) {
        if (NUMBER_TYPES.has(oid)) return (value) => (value === null ? null : Number(value));
        if (oid === pg.types.builtins.TIMESTAMPTZ)
            return (value) => (value === null ? null : Math.floor(parseTimestamp(value).getTime() / 1000));
        return pg.types.getTypeParser(oid, format);
    },
};

const WORKSPACE_TABLES = `SELECT c.table_name FROM information_schema.columns c
    JOIN information_schema.tables t ON t.table_schema=c.table_schema AND t.table_name=c.table_name
    WHERE c.table_schema=current_schema() AND c.column_name='workspace_id' AND t.table_type='BASE TABLE'
    ORDER BY c.table_name`;

/** 数据库实例: 持有连接池, 工作空间表清单, SQL 编译缓存与事务 AsyncLocalStorage. */
export class Database {
    constructor(pool, tables) {
        this.pool = pool;
        this.tables = new Set(tables);
        this.statements = new Map();
        this.transactions = new AsyncLocalStorage();
    }
    get transaction() {
        return this.transactions.getStore();
    }
    compiled(sql) {
        let entry = this.statements.get(sql);
        if (!entry) {
            entry = compileSQL(sql);
            this.statements.set(sql, entry);
        }
        return entry;
    }
    /** 事务内经事务连接执行, 否则经连接池执行, 参数先经 cleanParam 清洗. */
    query(text, values) {
        return (this.transaction?.client ?? this.pool).query(text, values?.map(cleanParam));
    }
    async close() {
        await this.pool.end();
    }
}

export async function openDatabase(url) {
    if (!url) throw new Error("A PostgreSQL connection string is required");
    const pool = new pg.Pool({ connectionString: url, types, allowExitOnIdle: true });
    try {
        const { rows } = await pool.query(WORKSPACE_TABLES);
        if (!rows.length)
            throw new Error("The blackboard schema has no tables; the host must run the migrations first");
        return new Database(
            pool,
            rows.map((row) => row.table_name),
        );
    } catch (error) {
        await pool.end();
        throw error;
    }
}

/** 打开单工作空间 Store (供测试与脚本使用; close 时关闭连接池). */
export async function open(url, workspaceID = 1) {
    return new Store(await openDatabase(url), workspaceID);
}

/** 按工作空间管理共享库的 Store 集合; 本进程已 drop 的工作空间拒绝后续读写以防在途调用写入残留行. */
export async function openStores(url) {
    const db = await openDatabase(url);
    const stores = new Map();
    const deleted = new Set();
    const workspaceOf = (workspaceID) => {
        const id = Number(workspaceID);
        if (!Number.isSafeInteger(id) || id <= 0) throw new Error("A valid workspace is required");
        return id;
    };
    return {
        for(workspaceID) {
            const id = workspaceOf(workspaceID);
            if (deleted.has(id)) throw Object.assign(new Error(`Workspace ${id} has been deleted`), { status: 404 });
            if (!stores.has(id)) stores.set(id, new Store(db, id));
            return stores.get(id);
        },
        /** 同 for, 已删除工作空间返回 null (供只读入口与迟到事件使用). */
        existing(workspaceID) {
            const id = workspaceOf(workspaceID);
            return deleted.has(id) ? null : this.for(id);
        },
        /** 单事务清空工作空间全部行, 并标记本进程拒绝后续读写 (在途 Store 报 404). */
        async drop(workspaceID) {
            const id = workspaceOf(workspaceID);
            const store = stores.get(id) ?? new Store(db, id);
            deleted.add(id);
            stores.delete(id);
            const rows = await store.clearWorkspace();
            store.deleted = true;
            return rows;
        },
        async close() {
            await db.close();
        },
    };
}
