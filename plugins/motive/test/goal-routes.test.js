// Motive 原生目标的工作空间路由：目标的生命周期与跨团队委托都在 Motive 里。
import test from "node:test";
import assert from "node:assert/strict";
import { routeHandlers } from "../src/api.js";
import { freshStore } from "./pg.js";

async function harness(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    const calls = [];
    const ctx = {
        call: async (name, args) => {
            calls.push({ name, args });
            return { ok: true };
        },
    };
    const routes = routeHandlers({
        for: (wsID, teamID = 0) => (teamID ? store.forTeam(teamID) : store),
        existing: () => store,
    });
    const callRoute = async (name, { body, path_values = {}, query } = {}, id = "1") => {
        const res = await routes[name](ctx, { path_values: { id, ...path_values }, body, query });
        assert.equal(res.status, 200, JSON.stringify(res.body));
        return res.body.data;
    };
    return { store, calls, callRoute };
}

test("native goals: goal lifecycle (create, update, finish with concludes, reopen, abandon with session stop cascade, cross-team delegated notice) runs natively in Motive", async (t) => {
    const { store, calls, callRoute } = await harness(t);

    const created = await callRoute("goal-create", {
        body: { title: "Audit auth service", remark: "- Verify JWT validation", team_id: 2 },
    });
    assert.equal(created.code, "g1");
    assert.equal(created.status, "open");
    assert.equal(created.team_id, 2);
    assert.deepEqual(
        calls.filter((c) => c.name === "automator.wake"),
        [{ name: "automator.wake", args: { automator: "automator", team_id: 2 } }],
    );

    // Prepare a library entry under team 2 and finish goal with concludes ref via short code
    const kID = await store.createLibrary({
        claim: "JWT alg=none rejected",
        createdBy: { kind: "session", id: "21" },
    });
    const kCode = await store.codeOf(kID);
    await callRoute("goal-finish", {
        path_values: { goal_id: created.code },
        body: { summary: "JWT validation verified", library_refs: [kCode, "n999"] },
    });
    assert.equal((await store.goalByID(created.id)).status, "met");
    assert.equal((await store.goalByID(created.id)).finished, true);
    assert.deepEqual(
        (await store.relations({ target: created.id, kind: "concludes" })).map((relation) => relation.sourceNodeID),
        [kID],
    );

    // Reopen clears finished flag so goal becomes workable again
    await callRoute("goal-update", {
        path_values: { goal_id: created.id },
        body: { status: "open" },
    });
    assert.equal((await store.goalByID(created.id)).status, "open");
    assert.equal((await store.goalByID(created.id)).finished, false);

    // Running task under goal: abandoning goal cascades abandon to dispatch and stops running session
    const teamStore = store.forTeam(2);
    const { dispatchID } = await teamStore.createTaskWithDispatch({
        subject: "Inspect refresh token",
        action: "Inspect",
        reason: "Follow-up",
        role: "assignee",
        goalID: created.id,
        summary: "Inspect refresh token",
        createdBy: { kind: "session", id: "10", role: "planner" },
    });
    await teamStore._attachSession(dispatchID, 77);
    await teamStore.startRun(dispatchID);
    calls.length = 0;
    await callRoute("goal-update", {
        path_values: { goal_id: created.id },
        body: { status: "abandoned", reason: "Out of scope" },
    });
    assert.equal((await teamStore.dispatchByID(dispatchID)).status, "abandoned");
    assert.ok(calls.some((c) => c.name === "session.stop" && c.args.session_id === 77));

    // Reopen parent goal and create delegated sub-goal on team 3 from team 2
    await callRoute("goal-update", {
        path_values: { goal_id: created.id },
        body: { status: "open" },
    });
    const sub = await store.forTeam(3).createGoal({
        title: "Sub-team check",
        teamID: 3,
        sourceTeamID: 2,
        parentGoalID: created.code,
        createdBy: { kind: "session", id: "10" },
    });
    calls.length = 0;
    await callRoute("goal-finish", {
        path_values: { goal_id: sub.goalID },
        body: { summary: "Confirmed safe" },
    });
    const sourceEvents = (await store.forTeam(2).pendingTriggers()).filter((e) => e.triggerKind === "goal.decided");
    assert.ok(sourceEvents.some((e) => e.payload.delegated_goal_id === sub.goalID && e.payload.status === "met"));
    assert.ok(calls.some((c) => c.name === "automator.wake" && c.args.team_id === 2));
});
