// 测试库: 每次建一个随机 schema, 执行 migrations/ 里 goose 迁移的 Up 段 (宿主启动边车前做的同一件事), 测试进程结束时删去.
// 连接串取 TEST_DATABASE_URL (测试可以在这个库里建删 schema).
import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { after } from "node:test";
import { fileURLToPath } from "node:url";
import pg from "pg";
import { open, openStores, types } from "../src/db.js";

const base = process.env.TEST_DATABASE_URL;
if (!base) {
    console.error(
        "TEST_DATABASE_URL is not set: point it at a PostgreSQL database where the tests may create and drop schemas",
    );
    process.exit(1);
}

const dir = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "migrations");
/** 各迁移文件 Up 段的 SQL, 按文件名的先后. */
const UP = readdirSync(dir)
    .filter((name) => name.endsWith(".sql"))
    .sort()
    .map((name) => {
        const text = readFileSync(path.join(dir, name), "utf8");
        const up = text.split(/^-- \+goose Down\b.*$/m)[0].split(/^-- \+goose Up\b.*$/m)[1] ?? "";
        return up.replace(/^-- \+goose Statement(Begin|End)\b.*$/gm, "");
    })
    .join("\n");

const schemas = [];
let seq = 0;

/** 带 search_path 的连接串: 连到 base 指的库, 默认 schema 是 schema. options 的写法同宿主给的 (空格编码为 %20). */
export function urlFor(schema) {
    const url = new URL(base);
    url.searchParams.delete("options");
    const query = url.search ? `${url.search}&` : "?";
    url.search = "";
    return `${url}${query}options=${encodeURIComponent(`-c search_path=${schema}`)}`;
}

const PREFIX = "motive_test_";
let swept = null;

/** 进程已经不在的测试留下的 schema (测试进程被中断时来不及删): 本进程第一次建库前删去. */
async function sweepStale(client) {
    const { rows } = await client.query("SELECT nspname FROM pg_namespace WHERE nspname LIKE $1", [
        `${PREFIX.replace(/_/g, "\\_")}%`,
    ]);
    for (const { nspname } of rows) {
        const pid = Number(nspname.slice(PREFIX.length).split("_")[0]);
        if (pid === process.pid || alive(pid)) continue;
        // 并行的测试进程可能同时在删同一个: 删不掉的留给下一次
        await client.query(`DROP SCHEMA IF EXISTS ${nspname} CASCADE`).catch(() => {});
    }
}
const alive = (pid) => {
    try {
        process.kill(pid, 0);
        return true;
    } catch (error) {
        return error.code === "EPERM";
    }
};

/** 一个建好表的空库 (新的 schema), 返回它的连接串. */
export async function freshDatabase() {
    const schema = `${PREFIX}${process.pid}_${++seq}_${Math.random().toString(36).slice(2, 8)}`;
    const client = new pg.Client({ connectionString: base });
    await client.connect();
    try {
        swept ??= await sweepStale(client);
        await swept;
        await client.query(`CREATE SCHEMA ${schema}`);
        await client.query(`SET search_path TO ${schema}`);
        await client.query(UP);
    } finally {
        await client.end();
    }
    schemas.push(schema);
    return urlFor(schema);
}

/** 新库上一个工作空间的 Store. */
export async function freshStore(workspaceID = 1) {
    return await open(await freshDatabase(), workspaceID);
}

/** 新库上的 openStores. */
export async function freshStores() {
    return await openStores(await freshDatabase());
}

after(async () => {
    if (!schemas.length) return;
    const client = new pg.Client({ connectionString: base });
    await client.connect();
    try {
        for (const schema of schemas.splice(0)) await client.query(`DROP SCHEMA IF EXISTS ${schema} CASCADE`);
    } finally {
        await client.end();
    }
});

/**
 * 库里各表全部行的记号 (含行版本 xmin): 任何一行被写过 (插入, 修改, 删除, 改成同样的值也算), 记号就变. 检查只读的路径不写库用.
 */
export async function writeMark(db) {
    const parts = [];
    for (const table of [...db.tables].sort())
        parts.push(
            (
                await db.query(
                    `SELECT md5(COALESCE(string_agg(x, ',' ORDER BY x), '')) m FROM (SELECT xmin::text || ':' || t::text x FROM "${table}" t) s`,
                )
            ).rows[0].m,
        );
    return parts.join(".");
}

/** 用一条单独的连接在 url 指的库上执行一条 SQL, 返回行 (测试断言与改时间用). */
export async function query(url, text, values = []) {
    const client = new pg.Client({ connectionString: url, types });
    await client.connect();
    try {
        return (await client.query(text, values)).rows;
    } finally {
        await client.end();
    }
}
