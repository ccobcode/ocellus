import test from "node:test";
import assert from "node:assert/strict";
import { eventPage } from "../src/events.js";
import { decisionEvent } from "../src/messages.js";
import { createGoal, finishGoal, fixtureResource, fixtureFinding, updateGoal } from "./fixtures.js";
import { RELATION_RULES, RELATION_VALUES } from "../src/graph-contract.js";
import { freshStore } from "./pg.js";

const PLANNER = { kind: "session", id: 10, role: "planner" };
const CURATOR = { kind: "session", id: 31, role: "curator" };

async function workspace(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    await store.addPlanner();
    await store.reconcileSessions([{ label: "planner", session_id: 10 }]);
    const goalID = await createGoal(store, "确认 X");
    let session = 40;
    const start = async (dispatchID) => {
        const sessionID = session++;
        await store.startRun(dispatchID);
        await store.reconcileSessions([{ label: (await store.dispatchByID(dispatchID)).label, session_id: sessionID }]);
        return { dispatchID, sessionID };
    };
    const dispatch = async (subject, extra = {}) => {
        const receipt = await store.createTaskWithDispatch({
            subject,
            action: subject,
            reason: "需要事实",
            goalID,
            createdBy: PLANNER,
            summary: `去${subject}`,
            ...extra,
        });
        return { ...receipt, ...(await start(receipt.dispatchID)) };
    };
    const submit = async (work, submission) =>
        await store.reduceSubmission(
            { dispatchID: work.dispatchID, sessionID: work.sessionID, submissionID: submission.submission_id },
            submission,
        );
    return { store, goalID, dispatch, start, submit };
}
const completed = async (store, taskID) =>
    (await store.events({ kinds: ["task.completed"] })).filter((item) => item.triggerNodeID === taskID);

test("outcome events keep their moment: after a redispatch the first dispatch's task.completed still carries the first receipt; after two reviews the first review event is unchanged; after node_remove titles and receipts remain", async (t) => {
    const { store, dispatch, start, submit } = await workspace(t);
    const work = await dispatch("扫端口");
    await submit(work, {
        submission_id: "s1",
        status: "succeeded",
        summary: "第一次: 22 开放",
        remaining: ["看 80"],
    });
    const again = await start(await store.redispatch(work.taskID, PLANNER));
    await submit(again, { submission_id: "s2", status: "succeeded", summary: "第二次: 80 也开放" });
    const [first, second] = (await completed(store, work.taskID)).map((trigger) => decisionEvent(trigger));
    assert.deepEqual(
        [first.summary, first.remaining, second.summary],
        ["第一次: 22 开放", ["看 80"], "第二次: 80 也开放"],
    );
    const [firstPayload] = (await completed(store, work.taskID)).map((trigger) => trigger.payload);
    assert.equal(firstPayload.dispatch_id, work.dispatchID);
    assert.equal(firstPayload.submission_id, "s1");

    const review = async (recommendation, submissionID) => {
        const task = await dispatch(`审查 ${recommendation}`, { role: "reviewer" });
        await submit(task, {
            submission_id: submissionID,
            status: "succeeded",
            summary: "审完",
            goal_reviews: [
                { goal_id: (await store.goals())[0].nodeID, recommendation, reason: `建议 ${recommendation}` },
            ],
        });
        return task;
    };
    const continued = await review("continue", "r1");
    await review("uncertain", "r2");
    const [reviewed] = (await completed(store, continued.taskID)).map((trigger) => decisionEvent(trigger));
    assert.deepEqual(
        [reviewed.title, reviewed.recommendation, reviewed.reason],
        ["Goal review completed", "continue", "建议 continue"],
    );

    const before = (await eventPage(store)).events.filter((item) => item.event === "task.completed");
    await store.removeNodes({ nodeIDs: [work.taskID, continued.taskID], reason: "整理", createdBy: CURATOR });
    assert.equal(await store.taskByID(work.taskID), null);
    const after = (await eventPage(store)).events.filter((item) => item.event === "task.completed");
    assert.deepEqual(after, before, "titles, receipts and reviews stay with the events");
});

test("timeline renders every kind from payload alone: with the graph emptied the events read exactly as before", async (t) => {
    const { store, goalID, dispatch, submit } = await workspace(t);
    const hypothesis = await store.createHypothesis({ claim: "X 成立", createdBy: PLANNER });
    const work = await dispatch("验证 X", { hypothesisIDs: [hypothesis] });
    const label = (await store.dispatchByID(work.dispatchID)).label;
    await submit(work, {
        submission_id: "s1",
        status: "running",
        knowledge: [{ claim: "X 成立", stance: "supports", hypothesis_ref: hypothesis }],
    });
    const [knowledge] = (await store.knowledge()).map((item) => item.nodeID);
    await fixtureFinding(store, {
        title: "X 的取值",
        basisKnowledgeIDs: [knowledge],
        sessionID: work.sessionID,
        taskLabel: label,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    await fixtureResource(store, {
        resourceKind: "ssh",
        title: "测试账号",
        summary: "登录",
        sessionID: work.sessionID,
        taskLabel: label,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    await submit(work, {
        submission_id: "s2",
        status: "succeeded",
        summary: "做完了",
        knowledge_updates: [{ id: knowledge, status: "invalid", reason: "看错了" }],
        remaining: ["复核"],
    });
    const failing = await dispatch("超时的任务");
    await store.failDispatch(failing.dispatchID, "上游一直出错");
    const dropped = await dispatch("撤回的任务");
    await store.abandonDispatch(dropped.dispatchID, "取消: 不需要了");
    await store.recordUserKnowledge({ claim: "用户说 Y", goalID });
    await updateGoal(store, goalID, { title: "确认 X 与 Y" });
    await store.removeNodes({ nodeIDs: [failing.taskID], reason: "不需要了", createdBy: CURATOR });
    const kinds = new Set((await store.events()).map((item) => item.triggerKind));
    for (const kind of [
        "goal.created",
        "knowledge.created",
        "knowledge.refuted",
        "hypothesis.changed",
        "finding.created",
        "resource.created",
        "task.completed",
        "dispatch.failed",
        "task.abandoned",
        "goal.decided",
        "node.removed",
    ])
        assert(kinds.has(kind), kind);
    const before = (await eventPage(store, { limit: 100 })).events;
    const kept = new Set(["reasoning_queue", "event_keys", "event_cursors"]);
    await store.db.query(`TRUNCATE ${[...store.db.tables].filter((name) => !kept.has(name)).join(",")}`);
    assert.equal((await store._get("SELECT count(*) n FROM graph_nodes WHERE workspace_id=$ws")).n, 0);
    assert.deepEqual((await eventPage(store, { limit: 100 })).events, before);
});

test("events_clear keeps dedupe keys: an event the planner received and curator cleared is not recorded again under the same key", async (t) => {
    const { store, goalID } = await workspace(t);
    const key = "goal.decided:1:t:edited";
    assert.equal(await store.emit("goal.decided", goalID, key, { content: "改了说明" }), true);
    const batch = await store.deliverReasoning({ plannerLabel: "planner", kind: "send", sentRounds: 1 });
    await store.completeReasoning(batch.batchID);
    assert.ok((await store.clearEvents({ createdBy: CURATOR })).cleared > 0);
    assert.equal((await store.events({ kinds: ["goal.decided"] })).length, 0);
    assert.equal(
        await store.emit("goal.decided", goalID, key, { content: "改了说明" }),
        false,
        "the key outlives the cleared body",
    );
});

test("every relation row obeys RELATION_RULES after a full flow: dispatch, submission, Ocellus sync, goal close, goal review, consolidation and node removal", async (t) => {
    const { store, goalID, dispatch, submit } = await workspace(t);
    const hypothesis = await store.createHypothesis({ claim: "X 成立", createdBy: PLANNER });
    const work = await dispatch("验证 X", { hypothesisIDs: [hypothesis] });
    const label = (await store.dispatchByID(work.dispatchID)).label;
    await submit(work, {
        submission_id: "s1",
        status: "succeeded",
        summary: "做完了",
        logs: [{ summary: "输出", body: "X=1" }],
        knowledge: [
            { claim: "X 为 1", quote_log: 0, stance: "supports", hypothesis_ref: hypothesis },
            { claim: "X 的来源是配置", quote_log: 0 },
        ],
    });
    const [first, second] = (await store.knowledge()).map((item) => item.nodeID);
    await fixtureFinding(store, {
        title: "X 的取值",
        basisKnowledgeIDs: [first],
        sessionID: work.sessionID,
        taskLabel: label,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    await finishGoal(store, { goalID, summary: "答上了", knowledgeIDs: [first], createdBy: PLANNER });
    const other = await createGoal(store, "第二个目标");
    const review = await dispatch("审查", { role: "reviewer", goalID: other });
    await submit(review, {
        submission_id: "r1",
        status: "succeeded",
        goal_reviews: [{ goal_id: other, recommendation: "abandon", reason: "做不下去" }],
    });
    await store.mergeKnowledge({ knowledgeIDs: [first, second], claim: "X 为 1, 来自配置", createdBy: CURATOR });
    await store.removeNodes({ nodeIDs: [work.taskID], reason: "整理", createdBy: CURATOR });
    const rows = await store._all(
        `SELECT r.kind,r.value,s.node_type src,d.node_type dst FROM relations r
         LEFT JOIN graph_nodes s ON s.workspace_id=$ws AND s.node_id=r.source_node_id
         LEFT JOIN graph_nodes d ON d.workspace_id=$ws AND d.node_id=r.target_node_id WHERE r.workspace_id=$ws`,
    );
    const kinds = new Set(rows.map((row) => row.kind));
    for (const kind of ["produces", "reviews", "concludes", "verifies"]) assert(kinds.has(kind), kind);
    for (const row of rows) {
        assert(RELATION_RULES[row.kind], row.kind);
        assert(
            RELATION_RULES[row.kind].some(([src, dst]) => src === row.src && dst === row.dst),
            `${row.src} -${row.kind}-> ${row.dst}`,
        );
        if (RELATION_VALUES[row.kind] && row.value !== null) assert(RELATION_VALUES[row.kind].includes(row.value));
    }
});
