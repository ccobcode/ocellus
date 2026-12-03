import test from "node:test";
import assert from "node:assert/strict";
import { KIND_SHAPE, lookOf } from "../web/motive/look.js";
import { COLUMN_X, LANE_GAP, LaneLayout } from "../web/motive/graph3d/layout.js";

test("lookOf: logs use one style, reviews are rings, the rest by status: open is hollow, concluded is solid, color only for status", () => {
    assert.deepEqual(lookOf({ kind: "log" }), { tone: "ink", solid: true });
    assert.deepEqual(lookOf({ kind: "knowledge", state: "valid" }), { tone: "ink", solid: true });
    assert.deepEqual(lookOf({ kind: "task", state: "in_progress" }), { tone: "live", solid: false });
    assert.deepEqual(lookOf({ kind: "goal", state: "met" }), { tone: "success", solid: true });
    assert.deepEqual(lookOf({ kind: "knowledge", state: "invalid" }), { tone: "muted", solid: true });
    assert.deepEqual(lookOf({ kind: "host", state: "active" }), { tone: "ink", solid: true });
    assert.deepEqual(lookOf({ kind: "asset", state: "active" }), { tone: "ink", solid: true });
    for (const kind of ["goal", "knowledge", "finding", "resource", "log", "task", "host", "asset"]) {
        assert.equal(kind in KIND_SHAPE, false, `${kind} uses unified Lucide icon instead of KIND_SHAPE`);
    }
    assert.equal(lookOf({ kind: "goal_review", state: "continue" }).solid, true);
});

test("LaneLayout: three columns by kind, one horizontal band per cluster stacked downward; existing positions stay put, new nodes grow from near their neighbors", () => {
    const layout = new LaneLayout();
    const nodes = [
        { key: "goal:a", kind: "goal", lane: "a" },
        { key: "task:x", kind: "task", lane: "a" },
        { key: "knowledge:y", kind: "knowledge", lane: "a" },
        { key: "goal:b", kind: "goal", lane: "b" },
    ];
    const first = layout.place(nodes, ["a", "b"], [["task:x", "knowledge:y", 1]]);
    assert.equal(first.get("task:x").x, COLUMN_X[0]);
    assert.equal(first.get("knowledge:y").x, COLUMN_X[1]);
    assert.equal(first.get("goal:a").x, COLUMN_X[2]);
    assert.ok(Math.abs(first.get("goal:a").y) < LANE_GAP / 2);
    assert.ok(Math.abs(first.get("goal:b").y + LANE_GAP) < LANE_GAP / 2);
    const grown = layout.place(
        [...nodes, { key: "knowledge:z", kind: "knowledge", lane: "a" }],
        ["a", "b"],
        [["knowledge:z", "goal:a", 1]],
    );
    for (const node of nodes) assert.deepEqual(grown.get(node.key), first.get(node.key));
    assert.ok(Math.abs(grown.get("knowledge:z").y - first.get("goal:a").y) < LANE_GAP / 2);
});
