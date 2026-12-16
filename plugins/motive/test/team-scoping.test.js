// 同一工作空间多个团队共用黑板时的归属边界: 事件清理, 批次作废, 草稿漏洞认领, 知识整合占用与任务并发计数.
import test from "node:test";
import assert from "node:assert/strict";
import { ROUND_TIMEOUT, now } from "../src/model.js";
import { createGoal, updateGoal } from "./fixtures.js";
import { freshStore } from "./pg.js";

const USER = { kind: "user", id: "user" };
const PLANNER = { kind: "session", id: 10, role: "planner" };
const TEMPLATE = "cyber-proactive";

async function teams(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    return { store, a: store.forTeam(1, TEMPLATE), b: store.forTeam(2, TEMPLATE) };
}

test("event clearing by one team keeps shared events another team has not read and that team's own events", async (t) => {
    const { a, b } = await teams(t);
    await createGoal(b, "b is still working", { silent: true });
    for (const i of [1, 2, 3, 4]) await a.emit("events.cleared", null, `shared:${i}`, {}, USER);
    await b.emit("goal.created", null, "b:private", {}, USER);
    const head = await a.eventHead();
    await a.readEvents(0, head);
    await b.readEvents(0, 2);

    const result = await a.clearEvents({ createdBy: USER });
    assert.equal(result.through, head);
    assert.equal(result.cleared, 2, "only the shared events team b already read");
    assert.deepEqual(
        (await b.events({ after: 0 })).map((event) => event.seq),
        [3, 4, 5, 6],
        "team b still receives its unread shared events, its own event and the clearing notice",
    );
});

test("a team with nothing left to plan no longer holds shared events back with its old cursor", async (t) => {
    const { a, b } = await teams(t);
    const goalID = await createGoal(b, "b works on it", { silent: true });
    for (const i of [1, 2, 3, 4]) await a.emit("events.cleared", null, `shared:${i}`, {}, USER);
    const head = await a.eventHead();
    await a.readEvents(0, head);
    await b.readEvents(0, 2);
    assert.equal((await a.clearEvents({ createdBy: USER })).cleared, 2, "b still has a goal: its cursor holds");
    const later = await a.eventHead();
    await a.readEvents(head, later);
    assert.equal((await a.clearEvents({ createdBy: USER })).cleared, 0, "nothing past b's cursor goes while b plans");

    await updateGoal(b, goalID, { status: "abandoned", silent: true });
    assert.equal(await b.plannerWanted(), false);
    const result = await a.clearEvents({ createdBy: USER });
    assert.equal(result.through, later);
    assert.equal(result.cleared, later - 2, "b has nothing to plan: its old cursor at 2 no longer pins the rest");
});

test("cancelling an open reasoning batch keeps the relations written in it and drops only their batch lineage", async (t) => {
    const { a } = await teams(t);
    const goalID = await createGoal(a, "goal", { remark: "- X" });
    const knowledgeID = await a.createKnowledge({ claim: "a fact", createdBy: USER });
    const batch = await a.deliverReasoning({ plannerLabel: "planner", kind: "start" });
    assert.ok(batch?.batchID);
    await a.relate({
        sourceNodeID: goalID,
        kind: "produces",
        targetNodeID: knowledgeID,
        createdBy: PLANNER,
        sourceReasoningBatchID: batch.batchID,
    });

    await a.cancelReasoning(batch.batchID);
    assert.equal(await a.openReasoning(), null);
    const [relation] = await a.relations({ source: goalID, kind: "produces" });
    assert.equal(relation.targetNodeID, knowledgeID);
    assert.equal(relation.sourceReasoningBatchID, null);
});

test("an unowned draft finding is claimed by the first team that reconciles it, never by two teams", async (t) => {
    const { a, b } = await teams(t);
    await a.syncOcellus({
        items: [
            {
                op: "upsert",
                node_id: "ocellus:finding:7",
                node_type: "finding",
                key: "ocellus:finding:7",
                summary: "Standalone draft",
                status: "draft",
                detail_ref: { source: "ocellus", type: "finding", id: 7, tool: "ocellus__finding_get" },
                payload: { ocellus_id: 7, title: "Standalone draft", severity: "medium", summary: "Unscoped" },
            },
        ],
    });
    const claims = await Promise.all([a.claimDraftFindings(), b.claimDraftFindings()]);
    assert.deepEqual(
        claims.map((drafts) => drafts.length).sort(),
        [0, 1],
        "two teams reconciling at once: exactly one claims the draft",
    );
    const [owner, other] = claims[0].length ? [a, b] : [b, a];
    assert.deepEqual(await other.claimDraftFindings(), [], "the other team does not write a claimed draft");
    assert.deepEqual(
        (await owner.claimDraftFindings()).map((item) => item.nodeID),
        ["ocellus:finding:7"],
        "the claim holds on later rounds",
    );
});

test("a consolidation runs in its goal's team: another team neither takes the request nor releases the running one", async (t) => {
    const { a, b } = await teams(t);
    const goalID = await createGoal(a, "goal", { remark: "- X", team_id: 1 });
    await a.requestConsolidation(goalID);
    assert.equal(await b.nextConsolidation(new Map()), null, "team b does not take team a's request");
    const next = await a.nextConsolidation(new Map());
    assert.equal(next?.goalID, goalID);
    assert.equal(await b.nextConsolidation(new Map()), null);
    assert.equal(
        (await a.consolidationOf(goalID)).activeLabel,
        next.label,
        "team b cannot see team a's session, so it leaves the slot alone",
    );
});

test("a consolidation team a no longer reconciles is released by any team once it outlasts the curator's round", async (t) => {
    const { a, b } = await teams(t);
    const goalID = await createGoal(a, "goal", { remark: "- X", team_id: 1 });
    await a.requestConsolidation(goalID);
    const next = await a.nextConsolidation(new Map());
    await a.patch("goal_consolidations", { goal_id: goalID }, { started_at: now() - ROUND_TIMEOUT.curator + 60 });
    assert.equal(await b.nextConsolidation(new Map()), null, "still within the round: team a owns the judgment");
    assert.equal((await a.consolidationOf(goalID)).activeLabel, next.label);

    await a.patch("goal_consolidations", { goal_id: goalID }, { started_at: now() - ROUND_TIMEOUT.curator - 60 });
    assert.equal(await b.nextConsolidation(new Map()), null);
    assert.equal((await a.consolidationOf(goalID)).activeLabel, null, "team b released the abandoned slot");
    const other = await createGoal(b, "b goal", { remark: "- Y", team_id: 2 });
    await b.requestConsolidation(other);
    assert.equal((await b.nextConsolidation(new Map()))?.goalID, other, "the slot is free for the next request");
});

test("resident dispatches do not take task concurrency slots", async (t) => {
    const { store } = await teams(t);
    const goalID = await createGoal(store, "goal", { remark: "- X" });
    const dispatches = [];
    for (const subject of ["one", "two"]) {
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
        await store.startRun(dispatchID);
        dispatches.push(dispatchID);
    }
    assert.equal(await store.runningTaskCount(), 2);
    await store.put("residents", {
        team_id: 0,
        label: "resident:x",
        role: "x",
        generation: 1,
        dispatch_id: dispatches[1],
    });
    assert.equal(await store.runningTaskCount(), 1);
});
