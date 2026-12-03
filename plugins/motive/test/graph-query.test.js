import { createGoal, updateGoal } from "./fixtures.js";
import test from "node:test";
import assert from "node:assert/strict";
import { queryGraph } from "../src/graph-query.js";
import { freshStore } from "./pg.js";

test("depth strictly keeps direction: forward does not turn to siblings, backward does not turn to shared parents; cycles can be written and are not expanded twice", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const actor = { kind: "user", id: "user" };
    const node = async (claim) => await store.createKnowledge({ claim, createdBy: actor });
    const [a, b, c, d, sibling, otherParent] = await Array.fromAsync(["A", "B", "C", "D", "S", "P"], node);
    const link = async (from, to) =>
        await store.relate({ sourceNodeID: from, kind: "supersedes", targetNodeID: to, createdBy: actor });
    // A → B → C → D, B → S, P → D
    for (const pair of [
        [a, b],
        [b, c],
        [c, d],
        [b, sibling],
        [otherParent, d],
    ])
        await link(...pair);
    const ids = (view) => new Set(view.nodes.map((n) => n.id));
    assert.deepEqual(ids(await queryGraph(store, { node_id: c, in_depth: 2, out_depth: 0 })), new Set([a, b, c]));
    assert.deepEqual(ids(await queryGraph(store, { node_id: c, in_depth: 0, out_depth: 2 })), new Set([c, d]));
    assert.deepEqual(ids(await queryGraph(store, { node_id: c, in_depth: 1, out_depth: 1 })), new Set([b, c, d]));
    await link(d, b);
    await link(c, c);
    const loop = await queryGraph(store, { node_id: c, in_depth: 0, out_depth: 20 });
    assert.deepEqual(ids(loop), new Set([b, c, d, sibling]));
    assert.equal(loop.nodes.length, 4);
    assert(loop.relations.some((r) => r.from === c && r.to === c));
    assert(!ids(loop).has(a));
    assert(!ids(loop).has(otherParent));
    await assert.rejects(async () => await queryGraph(store, { node_id: "missing" }), /Node not found/);
});

test("cold chain: after a goal ends its process records turn cold, folded by default into one goal summary; valid knowledge entries and their logs stay in the hot graph; originals are kept and can be expanded; the summary updates after changes; hypotheses reinvestigated by a new goal turn hot again", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const actor = { kind: "session", id: 10, role: "planner" };
    const goal = await createGoal(store, { title: "目标 1" });
    const other = await createGoal(store, { title: "目标 2" });
    const hypothesisID = await store.createHypothesis({ claim: "X 成立", createdBy: actor });
    const { taskID, dispatchID } = await store.createTaskWithDispatch({
        goalID: goal,
        subject: "核对",
        action: "核对",
        reason: "依据",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "核对原件",
        hypothesisIDs: [hypothesisID],
        createdBy: actor,
    });
    await store._run("UPDATE dispatches SET session_id=20 WHERE workspace_id=$ws AND node_id=?", dispatchID);
    await store.startRun(dispatchID);
    const submission = {
        submission_id: `${dispatchID}:receipt`,
        status: "succeeded",
        summary: "已核对",
        logs: [{ body: "原文", summary: "观察", kind: "note" }],
        knowledge: [{ claim: "具体事实", quote_log: 0 }],
    };
    await store.reduceSubmission({ dispatchID, sessionID: 20, submissionID: submission.submission_id }, submission);
    const [knowledgeEntry] = await store.dispatchKnowledgeIDs(dispatchID);
    const [logID] = await store.knowledgeLogIDs(knowledgeEntry);
    const coldOf = async (id) =>
        (await store._get("SELECT cold FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", id)).cold;
    assert.equal((await queryGraph(store, { overview: true })).folded_nodes, 0, "进行中的目标不折叠");
    assert.equal(await coldOf(taskID), false);

    await updateGoal(store, goal, { status: "met" });
    for (const id of [taskID, hypothesisID]) assert.equal(await coldOf(id), true, id);
    for (const id of [goal, knowledgeEntry, logID])
        assert.equal(await coldOf(id), false, "有效的知识库与它的日志是热的");
    const full = await queryGraph(store, { overview: true, include_cold: true });
    const beforeRead = await store.version();
    const folded = await queryGraph(store, { overview: true });
    assert.equal(await store.version(), beforeRead, "折叠的读取不写数据库");
    const digest = folded.nodes.find((n) => n.node_type === "digest");
    assert.equal(digest.id, `digest:${goal}`);
    assert.match(digest.summary, /^Process records for closed goal "目标 1": task 1, hypothesis 1/);
    for (const id of [taskID, hypothesisID]) assert(!folded.nodes.some((n) => n.id === id), id);
    for (const id of [goal, knowledgeEntry])
        assert(
            folded.nodes.some((n) => n.id === id),
            id,
        );
    assert(
        folded.relations.some((r) => r.from === digest.id && r.to === knowledgeEntry && r.type === "produces"),
        "任务产出知识库的关系接在摘要上",
    );
    const expanded = await queryGraph(store, { overview: true, expand_digest_ids: [digest.id] });
    for (const n of full.nodes) assert(expanded.nodes.some((e) => e.id === n.id));
    const focus = await queryGraph(store, { node_id: taskID, in_depth: 0, out_depth: 0 });
    assert.deepEqual(
        focus.nodes.map((n) => n.id),
        [taskID],
        "以原节点为视角自动展开",
    );
    const version = (await store.nodeByID(digest.id)).version;
    await store._run("UPDATE tasks SET reason='改过的依据' WHERE workspace_id=$ws AND node_id=?", taskID);
    assert((await store.nodeByID(digest.id)).version > version, "原件变了, 摘要随写事务更新");

    // 别的 (进行中的) 目标的任务再调查这个假设: 它回到热
    await store.createTaskWithDispatch({
        goalID: other,
        subject: "再核对",
        action: "核对",
        reason: "依据",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "再核对",
        hypothesisIDs: [hypothesisID],
        createdBy: actor,
    });
    assert.equal(await coldOf(hypothesisID), false);
});

test("node and relation continuation pages reassemble completely; a version change refuses to stitch different snapshots", async (t) => {
    const { graphPage } = await import("../src/graph-query.js");
    const store = await freshStore();
    t.after(async () => await store.close());
    const actor = { kind: "user", id: "user" };
    const ids = await Array.fromAsync(
        Array.from({ length: 30 }, (_, i) => i),
        async (i) => await store.createKnowledge({ claim: `N${i}`, createdBy: actor }),
    );
    for (let i = 1; i < ids.length; i++)
        await store.relate({ sourceNodeID: ids[i - 1], kind: "supersedes", targetNodeID: ids[i], createdBy: actor });
    const nodes = new Set(),
        relations = new Set();
    let offset = 0,
        relation_offset = 0,
        version;
    do {
        const page = await graphPage(store, {
            overview: true,
            limit: 3,
            offset,
            relation_offset,
            graph_version: version,
        });
        version = page.graph_version;
        for (const n of page.nodes) nodes.add(n.id);
        for (const r of page.relations) relations.add(r.id);
        offset = page.next_offset ?? page.total_nodes;
        relation_offset = page.next_relation_offset ?? page.total_relations;
    } while (offset < ids.length || relation_offset < ids.length - 1);
    assert.equal(nodes.size, ids.length);
    assert.equal(relations.size, ids.length - 1);
    await store.createKnowledge({ claim: "later", createdBy: actor });
    await assert.rejects(
        async () => await graphPage(store, { overview: true, graph_version: version }),
        /graph changed/,
    );
});

test("read-only queries derive default task focus without writing or calling the host, and require node_id or overview without a task/goal", async (t) => {
    const { readTools } = await import("../src/tools/read.js");
    const { AUTOMATOR_ACTOR } = await import("../src/model.js");
    const store = await freshStore();
    t.after(async () => await store.close());
    const tools = readTools({ for: () => store });
    const tool = tools.find((t) => t.name === "graph_chain");
    assert.equal(
        tools.find((item) => item.name === "session_get"),
        undefined,
    );
    const env = { workspace_id: 1, session_id: 71 };
    const calls = [];
    const ctx = { call: async (name, args) => void calls.push([name, args]) };
    const before = await store.version();
    await assert.rejects(async () => await tool.call(ctx, {}, env), /No current graph position/);
    const overview = JSON.parse(await tool.call(ctx, { overview: true }, env));
    assert.deepEqual(overview.nodes, []);
    assert.equal(calls.length, 0);
    assert.equal(await store.version(), before);

    const goalID = await createGoal(store, { title: "目标 1" });
    const { taskID, dispatchID } = await store.createTaskWithDispatch({
        goalID,
        subject: "核对",
        action: "核对",
        reason: "依据",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "核对",
        createdBy: { kind: "session", id: 10, role: "planner" },
    });
    const key = (await store.dispatchByID(dispatchID)).label;
    const knowledgeEntry = await store.createKnowledge({ claim: "temporary", createdBy: { kind: "user", id: "user" } });
    const afterWrite = await store.version();
    const once = JSON.parse(await tool.call(ctx, { node_id: knowledgeEntry }, env));
    assert.deepEqual(once.focus_node_ids, [knowledgeEntry]);
    const execEnv = { workspace_id: 1, session_id: 71, automator: AUTOMATOR_ACTOR.id, label: key };
    const focused = JSON.parse(await tool.call(ctx, {}, execEnv));
    assert.deepEqual(focused.focus_node_ids, [taskID]);
    assert.equal(calls.length, 0);
    assert.equal(await store.version(), afterWrite);
});
