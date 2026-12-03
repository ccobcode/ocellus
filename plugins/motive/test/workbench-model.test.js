import test from "node:test";
import { statusText, statusTone } from "../src/status.js";
import assert from "node:assert/strict";
import {
    AWAY_MS,
    PAUSED,
    automatorOff,
    baselineOf,
    createdOf,
    displayNodeOf,
    taskStatus,
    isNewSince,
    newestFirst,
    nodeDisplayState,
    stanceCounts,
    dispatchDisplayStatus,
} from "../web/motive/workbench-model.js";

test("taskStatus: shows only the dispatch status when there is a dispatch, the task's own status only when there is none", () => {
    const view = (extra) => ({
        status: "in_progress",
        dispatch_status: "",
        ...extra,
    });
    assert.deepEqual(taskStatus(view({ dispatch_status: "abandoned" }), "in_progress"), {
        status: "abandoned",
        of: "dispatch",
    });
    assert.deepEqual(taskStatus(view({ dispatch_status: "failed" }), "in_progress"), {
        status: "failed",
        of: "dispatch",
    });
    assert.deepEqual(taskStatus(view({ dispatch_status: "paused" }), "in_progress"), {
        status: "paused",
        of: "dispatch",
    });
    // 还没有派发
    assert.deepEqual(taskStatus(view({}), "in_progress"), { status: "in_progress", of: "task" });
    assert.deepEqual(taskStatus(undefined, "in_progress"), { status: "in_progress", of: "task" });
});

test("with team paused, dispatches with status running display as paused (display only); unchanged when the team was not read or reading failed", () => {
    assert.deepEqual({ status: PAUSED.status, hint: PAUSED.hint }, { status: "paused", hint: "工作团队已暂停" });
    assert.deepEqual(
        [statusText("paused"), statusText("paused", "en"), statusTone("paused")],
        ["已暂停", "Paused", "muted"],
    );
    assert.equal(automatorOff({ enabled: false, loading: false, error: null }), true);
    for (const sw of [
        { enabled: true, loading: false, error: null },
        { enabled: false, loading: true, error: null },
        { enabled: false, loading: false, error: "网络不通" },
    ])
        assert.equal(automatorOff(sw), false, JSON.stringify(sw));
    assert.equal(dispatchDisplayStatus("running", true), "paused");
    assert.equal(dispatchDisplayStatus("running", false), "running");
    for (const status of ["ready", "failed", "succeeded", "abandoned", "paused"])
        assert.equal(dispatchDisplayStatus(status, true), status);
    const view = (extra) => ({ dispatch_status: "", ...extra });
    assert.deepEqual(taskStatus(view({ dispatch_status: "running" }), "in_progress", true), {
        status: "paused",
        of: "dispatch",
    });
    assert.deepEqual(taskStatus(view({ dispatch_status: "running" }), "in_progress", false), {
        status: "running",
        of: "dispatch",
    });
    assert.deepEqual(taskStatus(view({ dispatch_status: "running" }), "in_progress"), {
        status: "running",
        of: "dispatch",
    });
    assert.deepEqual(taskStatus({ status: "in_progress" }, "in_progress", true), {
        status: "in_progress",
        of: "task",
    });
    assert.equal(nodeDisplayState({ kind: "dispatch", state: "running" }, true), "paused");
    assert.equal(nodeDisplayState({ kind: "dispatch", state: "running" }, false), "running");
    assert.equal(nodeDisplayState({ kind: "task", state: "in_progress" }, true), "in_progress");
    assert.equal(nodeDisplayState({ kind: "hypothesis", state: "undetermined" }, true), "undetermined");
});

test("displayNodeOf: resolves task nodes to their latest dispatch status across detail, graph and lists while preserving kind", () => {
    const task = { kind: "task", id: "t1", state: "in_progress" };
    assert.deepEqual(displayNodeOf(task, { kind: "dispatch", state: "ready" }), {
        kind: "task",
        id: "t1",
        state: "ready",
    });
    assert.deepEqual(displayNodeOf(task, { kind: "dispatch", state: "running" }, true), {
        kind: "task",
        id: "t1",
        state: "paused",
    });
    assert.deepEqual(displayNodeOf(task, { kind: "dispatch", state: "failed" }), {
        kind: "task",
        id: "t1",
        state: "failed",
    });
    // Single-fetched node without graph model falls back to meta.dispatches
    const single = {
        kind: "task",
        id: "t2",
        state: "in_progress",
        meta: { dispatches: [{ status: "ready" }] },
    };
    assert.equal(displayNodeOf(single, null, false).state, "ready");
    // No dispatch falls back to task's own state
    assert.equal(displayNodeOf(task, null, false).state, "in_progress");
    // Non-task nodes stay unchanged
    const goal = { kind: "goal", id: "g1", state: "open" };
    assert.equal(displayNodeOf(goal, null, true), goal);
});

test("since last visit: returning after at least 5 minutes away is a new visit, with the departure time as baseline; shorter absences keep the previous baseline; the first visit marks nothing", () => {
    const left = 1_000_000;
    assert.equal(baselineOf(null, left), null, "第一次来没有记录");
    assert.equal(baselineOf({ at: "x" }, left), null);
    assert.equal(baselineOf({ at: left, base: 400 }, left + AWAY_MS), left, "离开满 5 分钟, 基准是离开的时间");
    assert.equal(baselineOf({ at: left, base: 400 }, left + AWAY_MS - 1), 400, "刷新或切走一会儿, 还是上一次的基准");
    assert.equal(baselineOf({ at: left }, left + 1000), null, "上一次就没有基准的, 照旧不标");
});

test("newly registered rows: new only when the creation time (seconds) is later than the baseline (milliseconds); newest first, later registrations first within the same second", () => {
    const node = (id, createdAt) => ({ id, meta: { createdAt } });
    assert.equal(createdOf(node("a", 1700)), 1700);
    assert.equal(createdOf({ kind: "item", created_at: 1800 }), 1800, "验收项的时间在 created_at");
    assert.equal(createdOf({}), 0, "没有时间的排最后, 也不算新");
    assert.equal(isNewSince(node("a", 1700), 1_699_999), true);
    assert.equal(isNewSince(node("a", 1700), 1_700_000), false, "正好在基准上的不算");
    assert.equal(isNewSince(node("a", 1700), null), false, "没有基准时都不算");
    const rows = [node("old", 100), node("same-1", 300), node("same-2", 300), node("mid", 200), {}];
    assert.deepEqual(
        newestFirst(rows).map((row) => row.id),
        ["same-2", "same-1", "mid", "old", undefined],
    );
    assert.deepEqual(
        rows.map((row) => row.id),
        ["old", "same-1", "same-2", "mid", undefined],
        "不改原来的数组",
    );
});

test("support and refute: counts tests edges pointing at each hypothesis, split by stance at knowledge entry submission; invalid or superseded knowledge entries and other relations are not counted", () => {
    const verifies = (src, dst, outcome) => ({ rel: "verifies", source_node_id: src, target_node_id: dst, outcome });
    const nodes = [
        { id: "i1", state: "valid" },
        { id: "i2", state: "valid" },
        { id: "i3", state: "invalid" },
        { id: "i5", state: "superseded" },
        { id: "h1", state: "undetermined" },
    ];
    const counts = stanceCounts(
        [
            verifies("i1", "h1", "supports"),
            verifies("i2", "h1", "refutes"),
            verifies("i3", "h1", "supports"),
            verifies("i5", "h1", "supports"),
            verifies("i4", "h1", "supports"),
            verifies("i1", "h2", "refutes"),
            verifies("i2", "h2", ""),
            { rel: "concludes", source_node_id: "h1", target_node_id: "f1", outcome: "supports" },
        ],
        nodes,
    );
    assert.deepEqual(counts.get("h1"), { supports: 2, refutes: 1 }, "i3 无效, i5 已取代不数; i4 不在图里照数");
    assert.deepEqual(counts.get("h2"), { supports: 0, refutes: 1 });
    assert.equal(counts.has("f1"), false);
    assert.equal(stanceCounts(undefined, undefined).size, 0);
});
