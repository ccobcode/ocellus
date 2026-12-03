import assert from "node:assert/strict";
import { test } from "node:test";

import { KeyedQueue, Semaphore } from "./queue.mjs";

const tick = () => new Promise((resolve) => setImmediate(resolve));

test("Semaphore admits max holders and serves waiters in order", async () => {
    const sem = new Semaphore(2);
    await sem.acquire();
    await sem.acquire();
    const order = [];
    const third = sem.acquire().then(() => order.push("third"));
    const fourth = sem.acquire().then(() => order.push("fourth"));
    await tick();
    assert.equal(sem.active, 2);
    assert.equal(sem.queued, 2);
    sem.release();
    await third;
    sem.release();
    await fourth;
    assert.deepEqual(order, ["third", "fourth"]);
    assert.equal(sem.queued, 0);
});

test("KeyedQueue runs one key's tasks one at a time in order and other keys alongside", async () => {
    const q = new KeyedQueue();
    const log = [];
    let open;
    const blocked = new Promise((resolve) => {
        open = resolve;
    });
    const a1 = q.run("a", async () => {
        log.push("a1 start");
        await blocked;
        log.push("a1 end");
    });
    const a2 = q.run("a", async () => {
        log.push("a2");
        return "a2 result";
    });
    await q.run("b", async () => {
        log.push("b1");
    });
    await tick();
    assert.deepEqual(log, ["a1 start", "b1"]);
    open();
    await a1;
    assert.equal(await a2, "a2 result");
    assert.deepEqual(log, ["a1 start", "b1", "a1 end", "a2"]);
    await tick();
    assert.equal(q.size, 0);
});

test("KeyedQueue keeps going after a failed task", async () => {
    const q = new KeyedQueue();
    const failed = q.run("a", async () => {
        throw new Error("boom");
    });
    const next = q.run("a", async () => "next ran");
    await assert.rejects(failed, /boom/);
    assert.equal(await next, "next ran");
});
