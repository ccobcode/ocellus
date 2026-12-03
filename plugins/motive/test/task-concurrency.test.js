// 工作空间最大任务并发: 配置在 workspace_config 里往返, runningTaskCount 只数在跑的任务派发, taskConcurrencyReached 据此门控.
import test from "node:test";
import assert from "node:assert/strict";
import { createGoal } from "./fixtures.js";
import { freshStore } from "./pg.js";

const PLANNER = { kind: "session", id: 10, role: "planner" };

async function makeDispatch(store, goalID, subject) {
    const { dispatchID } = await store.createTaskWithDispatch({
        goalID,
        subject,
        action: "scan",
        reason: "probe",
        role: "assignee",
        spec: { role: "assignee" },
        summary: subject,
        createdBy: PLANNER,
    });
    return dispatchID;
}

test("max task concurrency defaults to 12, round-trips positive values, and clamps non-positive to unlimited", async () => {
    const store = await freshStore();

    assert.equal(await store.maxTaskConcurrency(), 12, "default is 12");
    assert.equal(await store.setMaxTaskConcurrency(2), 2);
    assert.equal(await store.maxTaskConcurrency(), 2);
    assert.equal(await store.setMaxTaskConcurrency(-5), 0, "negative means unlimited");
    assert.equal(await store.maxTaskConcurrency(), 0);
    assert.equal(await store.setMaxTaskConcurrency("3"), 3, "numeric string is accepted");
    assert.equal(await store.maxTaskConcurrency(), 3);
});

test("runningTaskCount counts only running task dispatches, and the gate trips at the cap", async () => {
    const store = await freshStore();
    const goalID = await createGoal(store, "goal", { remark: "- X is true" });
    const d1 = await makeDispatch(store, goalID, "task one");
    const d2 = await makeDispatch(store, goalID, "task two");
    await makeDispatch(store, goalID, "task three");

    await store.setMaxTaskConcurrency(2);
    assert.equal(await store.runningTaskCount(), 0, "ready dispatches are not running yet");
    assert.equal(await store.taskConcurrencyReached(), false);

    await store.startRun(d1);
    assert.equal(await store.runningTaskCount(), 1);
    assert.equal(await store.taskConcurrencyReached(), false, "one running, cap two: room left");

    await store.startRun(d2);
    assert.equal(await store.runningTaskCount(), 2);
    assert.equal(await store.taskConcurrencyReached(), true, "two running, cap two: at the cap");

    await store.setMaxTaskConcurrency(3);
    assert.equal(await store.taskConcurrencyReached(), false, "raising the cap frees a slot");

    // 不限 (0) 时门控永不触发.
    await store.setMaxTaskConcurrency(0);
    assert.equal(await store.taskConcurrencyReached(), false, "unlimited never gates");
});
