// 并发: 两个连接池 (同两个边车进程, 插件重载时新旧并存) 同时写同一个库. 同一工作空间的写事务按工作空间的 advisory 锁排队,
// 先读再写的序号 (事件序号, 短编号) 不重不漏; 别的工作空间不排在后面; 一个进程的提交另一个进程读到的版本也变.
import test from "node:test";
import assert from "node:assert/strict";
import { open } from "../src/db.js";
import { freshDatabase } from "./pg.js";

const USER = { kind: "user", id: "user" };
const range = (n) => Array.from({ length: n }, (_, i) => i);

async function twoProcesses(t, workspaceID = 1) {
    const url = await freshDatabase();
    const a = await open(url, workspaceID);
    const b = await open(url, workspaceID);
    t.after(async () => {
        await a.close();
        await b.close();
    });
    return { url, a, b };
}

test("events written at once from two processes get unique, gapless sequence numbers", async (t) => {
    const { a, b } = await twoProcesses(t);
    const results = await Promise.all([
        ...range(15).map((i) => a.emit("events.cleared", null, `a:${i}`, {}, USER)),
        ...range(15).map((i) => b.emit("events.cleared", null, `b:${i}`, {}, USER)),
    ]);
    assert.ok(results.every(Boolean));
    const seqs = (await a.events({ after: 0 })).map((event) => event.seq);
    assert.deepEqual(
        seqs,
        range(30).map((i) => i + 1),
    );
});

test("nodes created at once from two processes get unique, consecutive short codes", async (t) => {
    const { a, b } = await twoProcesses(t);
    const ids = await Promise.all([
        ...range(10).map((i) => a.createKnowledge({ claim: `A ${i}`, createdBy: USER })),
        ...range(10).map((i) => b.createKnowledge({ claim: `B ${i}`, createdBy: USER })),
    ]);
    const codes = await Promise.all(ids.map((id) => a.codeOf(id)));
    assert.deepEqual(
        [...codes].sort((x, y) => Number(x.slice(1)) - Number(y.slice(1))),
        range(20).map((i) => `n${i + 1}`),
    );
});

test("a write transaction holds back writes to the same workspace from another process, not writes to another workspace", async (t) => {
    const { url, a, b } = await twoProcesses(t);
    const other = await open(url, 2);
    t.after(async () => await other.close());
    let release;
    const gate = new Promise((resolve) => {
        release = resolve;
    });
    let locked;
    const lockHeld = new Promise((resolve) => {
        locked = resolve;
    });
    const order = [];
    const holding = a._transaction(async () => {
        locked(); // 事务开始时已经拿到这个工作空间的锁
        await a.put("workspace_config", { key: "first", value: "a" });
        await gate;
        order.push("a commits");
    });
    await lockHeld;
    const waiting = b.put("workspace_config", { key: "second", value: "b" }).then(() => order.push("b commits"));
    await other.put("workspace_config", { key: "elsewhere", value: "c" });
    order.push("other workspace commits");
    await new Promise((r) => setTimeout(r, 100));
    assert.deepEqual(order, ["other workspace commits"], "b waits for a's lock; workspace 2 does not");
    release();
    await Promise.all([holding, waiting]);
    assert.deepEqual(order, ["other workspace commits", "a commits", "b commits"]);
});

test("a commit from another process changes the version this process reads; a read does not", async (t) => {
    const { a, b } = await twoProcesses(t);
    const before = await a.version();
    await b.goals();
    assert.equal(await a.version(), before);
    await b.put("workspace_config", { key: "template", value: "cyber-proactive" });
    assert.notEqual(await a.version(), before);
});

test("a failed write transaction rolls back and releases the workspace lock", async (t) => {
    const { a, b } = await twoProcesses(t);
    await assert.rejects(
        a._transaction(async () => {
            await a.put("workspace_config", { key: "kept", value: "no" });
            throw new Error("boom");
        }),
        /boom/,
    );
    await b.put("workspace_config", { key: "after", value: "yes" });
    const keys = (await b._all("SELECT key FROM workspace_config WHERE workspace_id=$ws ORDER BY key")).map(
        (row) => row.key,
    );
    assert.deepEqual(keys, ["after"]);
});
