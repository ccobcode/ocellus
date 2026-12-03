import test from "node:test";
import assert from "node:assert/strict";
import {
    CATS,
    NONE,
    catCards,
    duration,
    isTried,
    laneOrder,
    lensCards,
    listEvents,
    noteOf,
    readGraph,
    whoShort,
} from "../web/motive/chain-model.js";

const node = (kind, id, extra = {}) => ({
    kind,
    id,
    title: id,
    state: extra.state ?? "",
    created_at: extra.at ?? 100,
    created_by: extra.by ?? { kind: "session", id: "9" },
    meta: extra.meta ?? {},
});
const edge = (src, rel, dst, at = 200) => ({
    edge_id: `${src[1]}-${rel}-${dst[1]}`,
    source_node_type: src[0],
    source_node_id: src[1],
    rel,
    target_node_type: dst[0],
    target_node_id: dst[1],
    created_at: at,
    connected_by: { kind: "session", id: "9" },
});

/** 两个目标: g1 进行中 (任务 t1 执行出知识库 i1, i1 被 i2 推翻, 假设 h 由 i1 检验), g2 已达成 (知识库 i3 由会话 20 的派发登记). */
const data = {
    nodes: [
        node("goal", "g1", { state: "open", at: 10, by: { kind: "user", id: "user" } }),
        node("goal", "g2", { state: "met", at: 5, by: { kind: "user", id: "user" } }),
        node("task", "t1", {
            state: "completed",
            at: 20,
            meta: {
                spec: JSON.stringify({ goalID: "g1" }),
                role: "assignee",
                dispatches: [
                    { id: "k1", state: "succeeded", sessionID: 11, startedAt: 21, endedAt: 63, role: "assignee" },
                ],
            },
            by: { kind: "session", id: "1" },
        }),
        node("task", "t2", {
            state: "in_progress",
            at: 30,
            meta: {
                spec: JSON.stringify({ goalID: "g1" }),
                dispatches: [{ id: "k2", state: "ready", role: "assignee" }],
            },
            by: { kind: "session", id: "1" },
        }),
        node("task", "t3", {
            state: "completed",
            at: 8,
            meta: {
                spec: JSON.stringify({ goalID: "g2" }),
                dispatches: [{ id: "k3", state: "succeeded", sessionID: 20, role: "assignee" }],
            },
            by: { kind: "session", id: "1" },
        }),
        node("knowledge", "i1", {
            state: "invalid",
            at: 40,
            by: { kind: "session", id: "11" },
        }),
        node("knowledge", "i2", {
            state: "valid",
            meta: {},
            at: 50,
            by: { kind: "session", id: "11" },
        }),
        node("knowledge", "i3", {
            state: "valid",
            meta: {},
            at: 9,
            by: { kind: "session", id: "20" },
        }),
        node("log", "l1", { meta: { kind: "file" } }),
        node("hypothesis", "h", { state: "undetermined", at: 15, by: { kind: "session", id: "1" } }),
        node("goal_review", "r", { meta: { goalID: "g2", recommendation: "continue" } }),
    ],
    edges: [
        edge(["task", "t1"], "produces", ["knowledge", "i1"], 40),
        edge(["task", "t1"], "produces", ["knowledge", "i2"], 50),
        edge(["knowledge", "i1"], "verifies", ["hypothesis", "h"], 41),
        edge(["task", "t1"], "targets", ["hypothesis", "h"], 20),
        edge(["task", "t2"], "blocked_by", ["task", "t1"], 30),
        edge(["knowledge", "i1"], "basis", ["log", "l1"], 40),
        edge(["knowledge", "i2"], "refutes", ["knowledge", "i1"], 51),
        edge(["goal_review", "r"], "reviews", ["goal", "g2"], 70),
    ],
};
const m = readGraph(data, { now: 100 });

test("readGraph: produces reads as task → knowledge entry, tests is knowledge entry → hypothesis, refutes is new knowledge entry → old knowledge entry; basis, prerequisite, and investigates read as edges", () => {
    const rels = m.rels.map((r) => `${r.kind}:${r.src}>${r.dst}`).sort();
    assert.deepEqual(rels, [
        "basis:i1>l1",

        "blocked_by:t2>t1",
        "produces:t1>i1",
        "produces:t1>i2",
        "refutes:i2>i1",
        "reviews:r>g2",
        "targets:t1>h",
        "verifies:i1>h",
    ]);
    assert.equal(m.rels.find((r) => r.kind === "targets" && r.dst === "h").tests, true);
    assert.equal(m.nodes.get("l1").lk, "file");
    assert.equal(m.dispatchesOf.get("t1")[0].started, 21);
});

test("readGraph: a node's owning goal — the one recorded on a task; a knowledge entry follows the task whose execution produced it or the dispatch of the session that registered it; a hypothesis follows the knowledge entries that test it", () => {
    assert.equal(m.lane.get("t1"), "g1");
    assert.equal(m.lane.get("i1"), "g1");
    assert.equal(m.lane.get("i3"), "g2"); // 没有执行边: 登记它的会话 20 的派发 k3 属于任务 t3
    assert.equal(m.lane.get("h"), "g1");
    const orphan = readGraph({ nodes: [node("knowledge", "x")], edges: [] });
    assert.equal(orphan.lane.get("x"), NONE);
});

test("finding: belongs to goals via the knowledge entries it is based on; the description states how many knowledge entries it rests on; findings not judged false positive are under settled, false positives under excluded", () => {
    const g = readGraph({
        nodes: [
            node("goal", "g", { state: "open" }),
            node("task", "t", { meta: { spec: JSON.stringify({ goalID: "g" }) } }),
            node("knowledge", "i", { state: "valid", meta: {} }),
            node("finding", "f", { state: "confirmed", meta: { summary: "摘要", importance: 8 } }),
            node("finding", "old", { state: "false_positive" }),
        ],
        edges: [
            edge(["task", "t"], "produces", ["knowledge", "i"]),
            edge(["finding", "f"], "basis", ["knowledge", "i"]),
        ],
    });
    assert.equal(g.lane.get("f"), "g");
    assert.equal(g.nodes.get("f").summary, "摘要");
    assert.equal(g.nodes.get("f").importance, 8);
    assert.equal(noteOf(g, g.nodes.get("f")), "依据 1 条知识库");
    assert.ok(lensCards(g, "known").has("f"));
    assert.ok(lensCards(g, "tried").has("old"));
    const findings = CATS.known.find((cat) => cat.id === "findings");
    assert.deepEqual(
        catCards(g, findings).map((n) => n.id),
        ["f"],
    );
});

test("whoShort: the user is written as 'you', Automator as Motive, sessions by raw role name; the session that creates tasks or hypotheses is the planner", () => {
    assert.equal(whoShort(m, "user", "user"), "你");
    assert.equal(whoShort(m, "automator", "x"), "Motive");
    assert.equal(whoShort(m, "session", "1"), "planner");
    assert.equal(whoShort(m, "session", "11"), "assignee");
    assert.equal(whoShort(m, "session", "404"), "会话");
});

test("duration: seconds, minutes and seconds, hours and minutes", () => {
    assert.equal(duration(42), "42 秒");
    assert.equal(duration(185), "3 分 5 秒");
    assert.equal(duration(7440), "2 小时 4 分");
});

test("perspective: now holds in-progress goals and hypotheses and tasks yet to start; excluded holds refuted knowledge entries; settled holds met goals", () => {
    assert.deepEqual([...lensCards(m, "now")].sort(), ["g1", "h", "t2"]);
    assert.deepEqual([...lensCards(m, "tried")], ["i1"]);
    assert.equal(isTried(m, { kind: "knowledge", state: "superseded" }), true);
    assert.deepEqual([...lensCards(m, "known")], ["g2"]);
    assert.equal(lensCards(m, "all"), null);
    const ready = CATS.now.find((cat) => cat.id === "ready");
    assert.deepEqual(
        catCards(m, ready).map((n) => n.id),
        ["t2"],
    );
});

test("listEvents: newest first; node registrations, dispatch starts and ends, links (except execution); links sort before registrations at the same instant", () => {
    const events = listEvents(m);
    const times = events.map((e) => e.at);
    assert.deepEqual(
        times,
        [...times].sort((a, b) => b - a),
    );
    for (let i = 1; i < events.length; i++)
        if (events[i].at === events[i - 1].at) assert.ok(!events[i].from || events[i - 1].from, "同一时刻连接在前");
    assert.ok(events.some((e) => e.verb === "开始任务" && e.id === "t1"));
    assert.ok(events.some((e) => e.verb === "任务结束" && e.state === "succeeded"));
    assert.ok(events.some((e) => e.verb === '连接"推翻"' && e.from === "i2"));
    assert.ok(!events.some((e) => e.verb === '连接"产出"'));
});

test("readGraph: dispatches attach to their task, a review follows its goal, and a log follows the knowledge entries that reference it", () => {
    assert.equal(m.dispatchesOf.get("t1")[0].task, "t1");
    assert.equal(m.lane.get("r"), "g2");
    assert.equal(m.lane.get("l1"), "g1");
});

test("laneOrder: in-progress goals first (those with running work at the very front), then met ones, unowned last", () => {
    const order = laneOrder(m, [...m.nodes.keys()]);
    assert.deepEqual(order.slice(0, 2), ["g1", "g2"]);
    const orphan = readGraph({ nodes: [...data.nodes, node("knowledge", "x")], edges: data.edges });
    assert.equal(laneOrder(orphan, [...orphan.nodes.keys()]).at(-1), NONE);
});
