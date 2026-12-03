import test from "node:test";
import assert from "node:assert/strict";
import { automatorHandlers, decide } from "../src/automator.js";
import { consolidationTools } from "../src/tools/consolidation.js";
import { searchRecords } from "../src/record-query.js";
import { createGoal, finishGoal, fixtureFinding } from "./fixtures.js";
import { freshStore } from "./pg.js";
import { filterSerial } from "../src/serial.js";

const PLANNER = { kind: "session", id: 10, role: "planner" };
const CURATOR = { kind: "session", id: 5, role: "curator" };

/** 目标 goalID 下一件任务 (调查 hypothesisID) 的一次派发, 交了这些端口各一条支持它的知识库, 各带一条日志. 返回 {dispatchID, knowledge}. */
async function work(store, goalID, hypothesisID, ports, sessionID = 21) {
    const { dispatchID } = await store.createTaskWithDispatch({
        goalID,
        subject: `扫端口 ${goalID}:${ports.join(",")}`,
        action: "扫端口",
        reason: "摸底",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "扫主机的端口",
        hypothesisIDs: [hypothesisID],
        createdBy: PLANNER,
    });
    await store._attachSession(dispatchID, sessionID);
    await store.startRun(dispatchID);
    const submission = {
        submission_id: `${dispatchID}:receipt`,
        status: "succeeded",
        summary: "扫完了",
        logs: ports.map((port) => ({ body: `${port}/tcp open`, summary: `${port}`, kind: "note" })),
        knowledge: ports.map((port, index) => ({
            claim: `端口 ${port} 开放`,
            quote_log: index,
            stance: "supports",
        })),
    };
    await store.reduceSubmission({ dispatchID, sessionID, submissionID: submission.submission_id }, submission);
    return { dispatchID, knowledge: await store.dispatchKnowledgeIDs(dispatchID) };
}

/** 目标 1 下一件任务, 交了 count 条支持假设"主机开放常见端口"的知识库. */
async function seeded(t, count = 2) {
    const store = await freshStore();
    t.after(async () => await store.close());
    const goalID = await createGoal(store, { title: "目标 1" });
    const hypothesisID = await store.createHypothesis({ claim: "主机开放常见端口", createdBy: PLANNER });
    const { dispatchID, knowledge } = await work(store, goalID, hypothesisID, [22, 80, 443].slice(0, count), 21);
    return { store, goalID, hypothesisID, dispatchID, knowledge };
}

test("consolidation: the new entry takes over logs, tests, conclusions, outputs, and references; old entries are removed with the relations pointing at them; hypotheses stay consistent; the planner is told when a removed entry was used by an in-progress goal", async (t) => {
    const { store, goalID, hypothesisID, knowledge } = await seeded(t, 3);
    const [n22, n80, n443] = knowledge;
    const { taskID: cited } = await store.createTaskWithDispatch({
        goalID,
        subject: "看 22 上的服务",
        action: "看服务",
        reason: "端口开着",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "看 22 上跑的是什么",
        basisKnowledgeIDs: [n22],
        createdBy: PLANNER,
    });
    const findingID = await fixtureFinding(store, {
        title: "SSH 对外",
        derivationReason: "22 开放",
        basisKnowledgeIDs: [n22],
        createdBy: CURATOR,
    });
    const otherGoal = await createGoal(store, { title: "目标 2" });
    await finishGoal(store, {
        goalID: otherGoal,
        summary: "端口列出来了",
        knowledgeIDs: [n22, n80],
        createdBy: PLANNER,
    });
    assert.deepEqual(
        (await store.relations({ target: otherGoal, kind: "concludes" })).map((r) => r.sourceNodeID),
        [n22, n80],
    );
    const events = await store.eventHead();

    const { knowledgeID: merged, merged: heads } = await store.mergeKnowledge({
        knowledgeIDs: [n22, n80],
        claim: "主机开放 22 与 80",
        reason: "同一台主机的端口",
        createdBy: CURATOR,
    });
    assert.deepEqual(heads, [n22, n80]);
    for (const id of [n22, n80]) {
        assert.equal(await store.nodeByID(id), null, "旧条目删去");
        assert.deepEqual(
            await store._all(
                "SELECT kind FROM relations WHERE workspace_id=$ws AND (source_node_id=? OR target_node_id=?)",
                id,
                id,
            ),
            [],
            "没有关系再指向旧条目",
        );
    }
    assert.equal((await store.knowledgeLogIDs(merged)).length, 2, "日志取并集");
    assert.deepEqual(
        (await store.relations({ source: merged, kind: "verifies" })).map((r) => [r.targetNodeID, r.value]),
        [[hypothesisID, "supports"]],
    );
    assert.ok((await store.relations({ source: cited, target: merged, kind: "basis" })).length, "任务的依据连到新条目");
    assert.ok(
        (await store.relations({ source: findingID, target: merged, kind: "basis" })).length,
        "发现的依据连到新条目",
    );
    assert.equal((await store.hypothesisByID(hypothesisID)).status, "valid", "假设状态不变");
    assert.deepEqual((await store.hypothesisBasis(hypothesisID)).sort(), [merged, n443].sort());
    assert.deepEqual(
        (await store.relations({ target: otherGoal, kind: "concludes" })).map((r) => r.sourceNodeID),
        [merged],
        "目标收尾的依据跟着改连",
    );
    assert.deepEqual(
        (await store.goalKnowledge(goalID)).map((item) => item.nodeID),
        [merged, n443].sort((a, b) => (a === merged ? -1 : b === merged ? 1 : 0)),
        "产出旧条目的提交连到新条目, 目标名下按它认",
    );
    const merges = (await store.events({ after: events })).filter((event) => event.triggerKind === "knowledge.merged");
    assert.deepEqual(
        merges.map((event) => [event.triggerNodeID, event.payload.merged]),
        [[merged, [n22, n80]]],
        "进行中的目标用到旧条目: 一条事件告诉 planner 换成了哪一条",
    );
    assert.deepEqual(
        (await searchRecords(store, "knowledge", {})).items.map((item) => item.node_id).sort(),
        [merged, n443].sort(),
    );
    await assert.rejects(
        async () => await store.mergeKnowledge({ knowledgeIDs: [n22, n443], claim: "再来", createdBy: CURATOR }),
        /knowledge .* not found/,
        "删去的编号不再认得",
    );
});

test("consolidation: entries that both support and refute the same hypothesis are not merged; when only one valid entry remains it is returned as is; all invalid is an error", async (t) => {
    const { store, knowledge } = await seeded(t, 2);
    const [a, b] = knowledge;
    const other = await store.createHypothesis({ claim: "80 上是 nginx", createdBy: PLANNER });
    await store.relate({
        sourceNodeID: a,
        kind: "verifies",
        targetNodeID: other,
        value: "supports",
        createdBy: CURATOR,
    });
    await store.relate({
        sourceNodeID: b,
        kind: "verifies",
        targetNodeID: other,
        value: "refutes",
        createdBy: CURATOR,
    });
    await assert.rejects(
        async () => await store.mergeKnowledge({ knowledgeIDs: [a, b], claim: "合在一起", createdBy: CURATOR }),
        /claims cannot be merged/,
    );
    assert.equal((await store.knowledgeByID(a)).status, "valid", "整笔回滚");
    await store.update(b, { status: "invalid" });
    const single = await store.mergeKnowledge({ knowledgeIDs: [a, b], claim: "合在一起", createdBy: CURATOR });
    assert.deepEqual([single.knowledgeID, single.unchanged], [a, true]);
    assert.match(single.notes[0], /invalid/);
    await store.update(a, { status: "invalid" });
    await assert.rejects(
        async () => await store.mergeKnowledge({ knowledgeIDs: [a, b], claim: "合在一起", createdBy: CURATOR }),
        /No valid knowledge records to merge/,
    );
});

test("consolidation is user-initiated, can be requested any time, one at a time; after the session ends the program deletes nothing on the curator's behalf", async (t) => {
    const { store, goalID, hypothesisID, dispatchID, knowledge } = await seeded(t, 1);
    const other = await createGoal(store, { title: "目标 2" });
    const snapshot = (sessions = []) => ({
        event: { source: "wake" },
        sessions,
    });
    const starts = (actions) =>
        actions.filter((action) => action.type === "start_session" && action.label.startsWith("consolidate:"));

    assert.deepEqual(starts(await decide(store, snapshot())), [], "不自动整合");
    assert.equal(await store.consolidationBlocker(goalID), "", "进行中, 名下只有一条也能请求");
    await store.requestConsolidation(goalID);
    await assert.rejects(
        async () => await store.requestConsolidation(other),
        /is waiting for a session\. Only one consolidation/,
    );
    const [session] = starts(await decide(store, snapshot()));
    assert.equal(session.label, `consolidate:${goalID}`);
    assert.equal(session.role, "motive:cp-curator");
    assert.match(session.input, /is in progress\. Its knowledge records are ready for consolidation/);
    assert.match(session.input, /Tasks for this goal \(\d+\)/);
    assert.match(session.input, /Events received by the planner: \d+/);
    await assert.rejects(
        async () => await store.requestConsolidation(goalID),
        /Consolidation for this goal is in progress/,
    );
    await assert.rejects(
        async () => await store.requestConsolidation(other),
        /is in progress\. Only one consolidation/,
    );
    const running = [{ label: session.label, session_id: 31, status: "running", phase: "running", round: 1 }];
    assert.deepEqual(starts(await decide(store, snapshot(running))), []);

    // 合并是普通工具: 谁能用由角色的工具清单定, 执行会话调也照做
    const [merge] = consolidationTools({ for: () => store });
    const env = {
        workspace_id: 1,
        session_id: 21,
        automator: "motive:automator",
        label: (await store.dispatchByID(dispatchID)).label,
    };
    assert.equal(
        JSON.parse(await merge.call({}, { knowledge_ids: knowledge, claim: "x" }, env)).knowledge_id,
        knowledge[0],
    );

    const events = await store.eventHead();
    const stopped = [{ label: session.label, session_id: 31, status: "stopped", phase: "none", round: 1 }];
    assert.deepEqual(starts(await decide(store, snapshot(stopped))), [], "会话一轮做完, 整合结束");
    assert.ok(await store.dispatchByID(dispatchID), "程序不替 curator 删任何东西");
    assert.ok(await store.hypothesisByID(hypothesisID));
    assert.ok((await store.eventHead()) >= events);
    assert.equal(await store.pendingConsolidation(), null);
    await store.requestConsolidation(other);
    assert.equal(starts(await decide(store, snapshot(stopped)))[0].label, `consolidate:${other}`);
});

test("consolidation session labels: reopening for the same goal adds a sequence number, skipping labels the host already has; can be requested with only one entry under the goal", async (t) => {
    const { store, goalID } = await seeded(t, 3);
    const sessions = (labels) =>
        labels.map((label, n) => ({ label, session_id: 50 + n, status: "stopped", phase: "none", round: 1 }));
    const run = async (labels) =>
        (
            await decide(store, {
                event: { source: "wake" },
                sessions: sessions(labels),
            })
        )
            .filter((action) => action.type === "start_session" && action.label.startsWith("consolidate:"))
            .map((action) => action.label);
    await store.requestConsolidation(goalID);
    assert.deepEqual(await run([]), [`consolidate:${goalID}`]);
    await store.nextConsolidation(new Map(sessions([`consolidate:${goalID}`]).map((s) => [s.label, s])));
    await store.requestConsolidation(goalID);
    assert.deepEqual(await run([`consolidate:${goalID}`, `consolidate:${goalID}:2`]), [`consolidate:${goalID}:3`]);
    assert.equal((await store.consolidationOf(goalID)).sessions, 3);
    assert.equal(
        (await store.identityOfLabel(`consolidate:${goalID}:3`)).goalID,
        goalID,
        "带序号的标签也认得出整合的目标",
    );

    const { store: thin, goalID: single } = await seeded(t, 1);
    await assert.doesNotReject(async () => await thin.requestConsolidation(single));
});

test("goal page consolidation route: reads the entry count and how many times it has run; a request is recorded and wakes Automator; 400 when it cannot start", async (t) => {
    const { routeHandlers } = await import("../src/api.js");
    const { store, goalID } = await seeded(t, 2);
    const routes = routeHandlers({ for: () => store, existing: () => store });
    const woke = [];
    const ctx = { call: async (name, args) => void woke.push([name, args]) };
    const request = { path_values: { id: "1", goal_id: goalID } };
    const read = await routes["goal-consolidation"](ctx, request);
    assert.deepEqual(
        { ...read.body.data, version: undefined },
        { knowledge: 2, sessions: 0, requested: false, blocker: "", version: undefined },
    );
    const asked = await routes["goal-consolidate"](ctx, request);
    assert.equal(asked.status, 200);
    assert.equal(asked.body.data.requested, true);
    assert.deepEqual(woke, [["automator.wake", { automator: "automator" }]]);
    const missing = await routes["goal-consolidate"](ctx, { path_values: { id: "1", goal_id: "missing" } });
    assert.equal(missing.status, 404);
    const again = await routes["goal-consolidate"](ctx, request);
    assert.equal(again.status, 400);
    assert.match(again.body.message, /Consolidation for this goal is waiting for a session/);
});

test("node removal: a task is removed with its dispatches, submissions, and sessions that only executed it; its results become outputs of the goal; goal reviews remain readable; other goals' references to removed nodes are removed too and written into the event; removing again changes nothing", async (t) => {
    const { store, goalID, hypothesisID, dispatchID, knowledge } = await seeded(t, 2);
    const { taskID } = await store.dispatchByID(dispatchID);
    const [n22, n80] = knowledge;
    const receipt = `${dispatchID}:receipt`;
    // 另一个目标的任务也调查这个假设
    const otherGoal = await createGoal(store, { title: "目标 2" });
    const { dispatchID: elsewhere } = await work(store, otherGoal, hypothesisID, [8080], 22);
    const otherTask = (await store.dispatchByID(elsewhere)).taskID;
    const findingID = await fixtureFinding(store, {
        title: "SSH 对外",
        derivationReason: "22 开放",
        basisKnowledgeIDs: [n22],
        sessionID: 21,
        taskLabel: (await store.dispatchByID(dispatchID)).label,
        createdBy: { kind: "session", id: 21 },
    });
    const { taskID: reviewTask, dispatchID: reviewDispatch } = await store.createTaskWithDispatch({
        goalID,
        subject: "审查",
        action: "审查",
        reason: "复核路线",
        role: "reviewer",
        spec: { role: "reviewer" },
        summary: "审查目标",
        createdBy: PLANNER,
    });
    await store.startRun(reviewDispatch);
    await store.reduceSubmission(
        { dispatchID: reviewDispatch, sessionID: 40, submissionID: `${reviewDispatch}:review` },
        {
            submission_id: `${reviewDispatch}:review`,
            status: "succeeded",
            goal_reviews: [{ goal_id: goalID, recommendation: "continue", reason: "继续推进", suggestions: [] }],
        },
    );
    const review = (await store.goalReviews(goalID)).at(-1);
    assert.equal(review.recommendation, "continue");
    const key = (await store.dispatchByID(dispatchID)).label;
    const head = await store.eventHead();
    const curator = { kind: "session", id: 31, role: "curator" };

    await assert.rejects(
        async () => await store.removeNodes({ nodeIDs: [n22], createdBy: curator }),
        /Only hypotheses and tasks can be removed/,
        "知识库不经删节点",
    );
    const removed = await store.removeNodes({
        nodeIDs: [taskID, reviewTask],
        reason: "结果都在知识库里",
        createdBy: curator,
    });
    for (const id of [taskID, reviewTask]) assert.equal(await store.nodeByID(id), null, `删去 ${id}`);
    for (const id of [dispatchID, review.dispatchID])
        assert.equal(await store.dispatchByID(id), null, `删去派发 ${id}`);
    assert.equal(await store.submissionByID(receipt), null, `删去提交 ${receipt}`);
    assert.deepEqual(
        removed.removed.map((node) => `${node.type}:${node.id}`).sort(),
        [`task:${taskID}`, `task:${reviewTask}`].sort(),
    );
    assert.equal(await store.dispatchOfLabel(key), null, "派发标签随之删去");
    assert.ok(await store.goalReviewByID(review.nodeID), "目标审查留着");
    assert.equal((await store.goalReviewByID(review.nodeID)).dispatchID, null, "指向删去的派发的列置空");
    assert.deepEqual(
        (await store.goalKnowledge(goalID)).map((item) => item.nodeID).sort(),
        [n22, n80].sort(),
        "结果改由目标产出, 仍在目标名下",
    );
    assert.deepEqual(
        await filterSerial(
            (await store.relations({ source: goalID, kind: "produces" })).map((r) => r.targetNodeID),
            async (id) => (await store.nodeByID(id))?.nodeType === "finding",
        ),
        [findingID],
    );
    assert.ok(
        (await store.relations({ source: goalID, target: n22, kind: "produces" })).length,
        "产出它的提交删去, 改由目标产出",
    );
    assert.ok((await store.knowledgeLogIDs(n22)).length, "知识库引用的日志留着");
    assert.ok(await store.hypothesisByID(hypothesisID), "没点名的假设留着");

    const gone = await store.removeNodes({ nodeIDs: [hypothesisID], reason: "结论已在知识库里", createdBy: curator });
    assert.ok(
        gone.dropped.some(
            (edge) => edge.sourceNodeID === otherTask && edge.kind === "targets" && edge.targetNodeID === hypothesisID,
        ),
        "别的目标的任务对它的调查一并删去",
    );
    assert.equal((await store.targetsOf(otherTask)).hypotheses.length, 0);
    const notices = (await store.events({ after: head })).filter((event) => event.triggerKind === "node.removed");
    assert.equal(notices.length, 2, "每次删节点一条事件");
    assert.equal(notices[0].payload.reason, "结果都在知识库里");
    assert.ok(notices[1].payload.dropped.some((edge) => edge.sourceNodeID === otherTask));

    const before = await store.eventHead();
    const again = await store.removeNodes({ nodeIDs: [taskID, hypothesisID], createdBy: curator });
    assert.deepEqual([again.removed, again.missing], [[], [taskID, hypothesisID]], "已经不在的跳过");
    assert.equal(await store.eventHead(), before, "没有改动不写事件");
});

test("a removed dispatch still running: Automator stops the orphan session; later submissions from that session only record artifacts; reconciliation does not recreate its session node", async (t) => {
    const { store, goalID, hypothesisID } = await seeded(t, 1);
    const { dispatchID } = await store.createTaskWithDispatch({
        goalID,
        subject: "扫 8443",
        action: "扫端口",
        reason: "摸底",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "扫 8443",
        hypothesisIDs: [hypothesisID],
        createdBy: PLANNER,
    });
    await store.patch("dispatches", { node_id: dispatchID }, { session_id: 60 });
    await store.startRun(dispatchID);
    const key = (await store.dispatchByID(dispatchID)).label;
    const { taskID } = await store.dispatchByID(dispatchID);
    await store.removeNodes({ nodeIDs: [taskID], createdBy: { kind: "session", id: 31, role: "curator" } });

    const snapshot = (status) => ({
        event: { source: "wake" },
        sessions: [{ label: key, session_id: 60, status, phase: status === "running" ? "running" : "none", round: 1 }],
    });
    assert.deepEqual(
        (await decide(store, snapshot("running"))).filter((action) => action.type === "stop_session"),
        [{ type: "stop_session", label: key }],
    );
    assert.equal(await store.nodeByID("session:60"), null, "对账不把删去的派发的会话建回来");
    assert.deepEqual(
        (await decide(store, snapshot("stopped"))).filter((action) => action.type === "stop_session"),
        [],
        "会话停下后不再发",
    );

    const late = await store.reduceSubmission(
        { dispatchID, sessionID: 60, submissionID: "late" },
        {
            submission_id: "late",
            status: "succeeded",
            summary: "扫完了",
            logs: [{ body: "8443/tcp open", summary: "8443", kind: "note" }],
            knowledge: [{ claim: "端口 8443 开放", quote_log: 0 }],
        },
    );
    assert.match(late.notes.join("\n"), /This dispatch was removed/);
    assert.equal((await store.submissionByID("late")).dispatchID, null);
    assert.ok(
        (await store.knowledge()).some((item) => item.claim === "端口 8443 开放"),
        "产物照收",
    );
});

test("event clearing: write one events.cleared first, then delete those the planner already received; sequence numbers continue; nothing written when there is nothing to delete", async (t) => {
    const { store, goalID } = await seeded(t, 2);
    const curator = { kind: "session", id: 31, role: "curator" };
    const head = await store.eventHead();
    assert.ok(head > 2);
    assert.deepEqual(await store.clearEvents({ createdBy: curator }), { cleared: 0, through: 0 }, "planner 还没收到");
    await store.readEvents(0, head - 1);
    assert.deepEqual(await store.clearEvents({ createdBy: curator }), { cleared: head - 1, through: head - 1 });
    const left = await store.events({ after: 0 });
    assert.deepEqual(
        left.map((event) => event.seq),
        [head, head + 1],
        "没收到的留着, 清事件的那一条排在最后",
    );
    assert.equal(left.at(-1).triggerKind, "events.cleared");
    assert.deepEqual(left.at(-1).payload, { cleared: head - 1, through: head - 1 });
    assert.deepEqual(
        await store.clearEvents({ createdBy: curator }),
        { cleared: 0, through: head - 1 },
        "再清一次没有可删的",
    );
    await store.emit("goal.decided", goalID, "goal.decided:test", { content: "after clear" });
    assert.equal(await store.eventHead(), head + 2, "序号不回退");
});

test("host purges a session: its submissions without a dispatch are removed and dispatch session links are cleared while records it wrote stay; sessions already deleted in the snapshot are cleaned the same way", async (t) => {
    const { store, goalID } = await seeded(t, 1);
    // 派发删去之后执行会话 99 交的一笔不挂派发
    const removed = await store.createTaskWithDispatch({
        goalID,
        subject: "查主机名",
        action: "查",
        reason: "测试",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "查主机名",
        createdBy: PLANNER,
    });
    await store.removeNodes({ nodeIDs: [removed.taskID], createdBy: CURATOR });
    const written = await store.reduceSubmission(
        { dispatchID: removed.dispatchID, sessionID: 99, submissionID: "late-99" },
        { submission_id: "late-99", status: "running", knowledge: [{ claim: "主机名是 h1" }] },
    );
    const [knowledgeID] = written.ids.knowledge;
    assert.equal((await store.submissionByID("late-99")).dispatchID, null);
    const handlers = automatorHandlers({ existing: () => store, for: () => store });
    await handlers["session-purged"](
        {},
        {
            team: { id: 0, workspace_id: 1, template: "cyber-proactive" },
            event: { kind: "session.purged", payload: { workspace_id: 1, session_id: 99 } },
        },
    );
    assert.equal(await store.submissionByID("late-99"), null, "不挂派发的提交随会话删去");
    assert.ok(await store.knowledgeByID(knowledgeID), "它写下的知识库留着");
    assert.equal((await store.nodeByID(knowledgeID)).createdByID, "99", "建立者照旧记着它");

    const { dispatchID } = await store.createTaskWithDispatch({
        goalID,
        subject: "核对清理",
        action: "核对",
        reason: "测试",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "核对",
        createdBy: PLANNER,
    });
    await store.patch("dispatches", { node_id: dispatchID }, { session_id: 77 });
    await store.createSubmission({
        submission_id: "orphan-77",
        session_id: 77,
        status: "running",
        payload: {},
        payload_hash: "h77",
        created_at: 1,
    });
    await store.reconcileSessions([{ label: "planner:1", session_id: 77, status: "deleted" }]);
    assert.equal(await store.submissionByID("orphan-77"), null, "快照里已删的会话清掉不挂派发的提交");
    assert.equal((await store.dispatchByID(dispatchID)).sessionID, null, "快照里已删的会话置空派发的 session_id");
});

test("provenance notes merge into one: the old entries' notes are deduped and joined; when none has one, the consolidation reason is used", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const by = { kind: "user", id: "user" };
    const [a, b, c] = await Array.fromAsync(
        ["来自 A 文档", "来自 B 实测", "来自 A 文档"],
        async (note, n) => await store.createKnowledge({ claim: `事实 ${n}`, sourceReason: note, createdBy: by }),
    );
    const merged = await store.mergeKnowledge({
        knowledgeIDs: [a, b, c],
        claim: "合起来",
        reason: "同一对象",
        createdBy: by,
    });
    assert.equal((await store.knowledgeByID(merged.knowledgeID)).sourceReason, "来自 A 文档; 来自 B 实测");
    const [d, e] = await Array.fromAsync(
        ["x", "y"],
        async (claim) => await store.createKnowledge({ claim, createdBy: by }),
    );
    const bare = await store.mergeKnowledge({ knowledgeIDs: [d, e], claim: "xy", reason: "同一对象", createdBy: by });
    assert.equal((await store.knowledgeByID(bare.knowledgeID)).sourceReason, "同一对象");
    const event = (await store.events({ after: 0 })).findLast((item) => item.triggerKind === "knowledge.merged");
    assert.equal(event.payload.reason, "同一对象");
});
