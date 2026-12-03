import test from "node:test";
import assert from "node:assert/strict";
import { fakeHost, startPlugin } from "./host.js";
import { open } from "../src/db.js";

const idOf = (text, kind) => text.match(new RegExp(`@\\{(?:motive/)?${kind}:([^}]+)\\}`))?.[1];

test("multi-team isolation: two Motive teams in one workspace run independent planners and cursors while sharing the workspace blackboard", async (t) => {
    const host = await fakeHost(await startPlugin(t), { enabled: false });
    const teamA = await host.addTeam({ name: "Proactive Squad", template: "cyber-proactive" });
    const teamB = await host.addTeam({ name: "Research Squad", template: "research" });

    await host.user.createGoal({ title: "Team A goal", team_id: teamA.id });
    await host.user.createGoal({ title: "Team B goal", team_id: teamB.id });

    const planners = [...host.sessions.values()].filter((s) => s.label === "planner");
    assert.equal(planners.length, 2, "each team starts its own planner session");
    const plannerA = planners.find((s) => s.teamID === teamA.id);
    const plannerB = planners.find((s) => s.teamID === teamB.id);
    assert.equal(plannerA?.role, "motive:cp-planner");
    assert.equal(plannerB?.role, "motive:res-planner");

    const storeA = (await open(host.db, 1)).forTeam(teamA.id, teamA.template);
    const storeB = (await open(host.db, 1)).forTeam(teamB.id, teamB.template);
    t.after(async () => await storeA.close());
    t.after(async () => await storeB.close());
    const goalACode = await host.codeOf((await storeA.goals(true))[0].nodeID);
    await assert.rejects(
        () =>
            host.toolOf(plannerA)("task_create", {
                goal_id: goalACode,
                role: "res-assignee",
                subject: "Cross-team role attempt",
                summary: "Should be rejected",
            }),
        /role must be one of cp-recon\/cp-assignee\/cp-auditor in the current team\. Cross-team delegation uses motive__goal_create\./,
    );

    const written = await host.http("knowledge-create", {
        method: "POST",
        body: { claim: "Shared workspace fact from workspace" },
    });
    assert.equal(written.status, 200);
    const searchB = await host.toolOf(plannerB)("knowledge_search", { keywords: "Shared workspace fact" });
    assert.equal(searchB.items.length, 1);
    const gotB = await host.toolOf(plannerB)("knowledge_get", { node_id: written.body.data.knowledge_id });
    assert.equal(gotB.detail.claim, "Shared workspace fact from workspace");

    assert.equal(storeA.plannerReader(), `planner:${teamA.id}`);
    assert.equal(storeB.plannerReader(), `planner:${teamB.id}`);
    assert.equal((await storeA.currentPlanner())?.sessionID, plannerA.id);
    assert.equal((await storeB.currentPlanner())?.sessionID, plannerB.id);
});

test("standalone external task: assigned Motive team executes a standalone task without a goal, finishes with result, and notifies source session via notify_session", async (t) => {
    const host = await fakeHost(await startPlugin(t), {
        agents: {
            planner: async () => {},
            assignee: async ({ tool }) => {
                await tool("knowledge_create", { claim: "Verified standalone task result on disk" });
                await tool("task_finish", { summary: "Completed standalone check cleanly", remaining: [] });
            },
        },
    });
    const userChat = host.addUserSession(1);
    const teamID = host.switchOf(1).id;
    const created = await host.user.createTask(
        {
            title: "Check configuration drift",
            detail: "Inspect workspace config files and summarize any drift.",
            criteria: "Report exact summary",
            team_id: teamID,
            source_session_id: userChat.id,
        },
        1,
        { kind: "session" },
    );
    assert.equal(created.goal_id, null);
    assert.equal(created.team_id, teamID);

    await host.run();

    const finished = await host.task(created.task_id);
    assert.equal(finished.status, "succeeded", `expected succeeded, got ${finished.status} (${finished.end_reason})`);
    assert.equal(finished.result, "Completed standalone check cleanly");
    assert.equal(finished.goal_id, null);
    assert.deepEqual(host.errors, []);
    assert.equal(host.notifications.length, 1, "caller session notified once via notify_session");
    assert.equal(host.notifications[0].session_id, userChat.id);
    assert.match(host.notifications[0].text, /Completed standalone check cleanly/);
});

test("cross-team goal delegation: planner delegates a goal to another team via motive__goal_create and subscribes only to goal-level transitions without task events", async (t) => {
    const plannerAInputs = [];
    let delegatedResult = null;

    const host = await fakeHost(await startPlugin(t), {
        enabled: false,
        agents: {
            planner: async ({ input, history, tool }) => {
                plannerAInputs.push(input);
                let goalCode = idOf(history, "goal");
                if (!delegatedResult) {
                    const listed = await tool("goal_list", {});
                    goalCode ??= listed.items.find((g) => g.team_id === listed.current_team_id)?.code;
                    const other = listed.teams.find((tm) => !tm.is_current_team && tm.template === "research");
                    assert.ok(other, "goal_list exposes Research Squad as another team");
                    await assert.rejects(
                        () => tool("goal_create", { team_id: listed.current_team_id, title: "Self goal" }),
                        /targets another team/,
                    );
                    delegatedResult = await tool("goal_create", {
                        team_id: other.id,
                        parent_goal_id: goalCode,
                        title: "Investigate upstream CVE impact",
                    });
                    return;
                }
                if (/Delegated goal \\?"Investigate upstream CVE impact\\?" .* transitioned to met/.test(input)) {
                    if (!goalCode) {
                        const listed = await tool("goal_list", {});
                        goalCode = listed.items.find((g) => g.team_id === listed.current_team_id)?.code;
                    }
                    await tool("goal_finish", {
                        goal_id: goalCode,
                        summary: "Upstream CVE investigation delegated and confirmed met.",
                    });
                }
            },
            "res-planner": async ({ history, input, tool }) => {
                const subGoalCode = idOf(history, "goal");
                if (/task\.completed/.test(input)) {
                    await tool("goal_finish", {
                        goal_id: subGoalCode,
                        summary: "Confirmed CVE-2026-0001 does not affect production build.",
                    });
                    return;
                }
                const created = await tool("task_create", {
                    goal_id: subGoalCode,
                    role: "res-assignee",
                    subject: "Verify CVE-2026-0001 reachability",
                    summary: "Check dependency tree and call graph.",
                });
                assert.ok(created.dispatch_id, "task_create synchronously creates dispatch");
                assert.equal(created.dispatch_status, "ready");
            },
            "res-assignee": async ({ tool }) => {
                await tool("task_finish", {
                    summary: "Call graph does not invoke vulnerable symbol.",
                    remaining: [],
                });
            },
        },
    });

    const teamA = await host.addTeam({ name: "Proactive Squad", template: "cyber-proactive" });
    const teamB = await host.addTeam({ name: "Research Squad", template: "research" });

    const parentGoal = await host.user.createGoal({ title: "Ship release readiness", team_id: teamA.id });
    const badTask = await host.user.createTask({
        title: "Cross-team task under Team A goal",
        goal_id: parentGoal.id,
        team_id: teamB.id,
    });
    assert.equal(badTask.status, 409);

    await host.run();

    assert.ok(delegatedResult?.goal_id, "planner A created cross-team goal on Team B");
    const subGoal = await host.goal(delegatedResult.goal_id);
    assert.equal(subGoal.team_id, teamB.id);
    assert.equal(subGoal.source_team_id, teamA.id);
    assert.equal(subGoal.parent_goal_id, parentGoal.id);
    assert.equal(subGoal.status, "met", "Team B advanced and met the delegated goal");
    assert.equal(
        (await host.goal(parentGoal.id)).status,
        "met",
        "Team A closed parent goal after receiving met transition",
    );
    assert.deepEqual(host.errors, []);

    const joinedA = plannerAInputs.join("\n\n");
    assert.doesNotMatch(
        joinedA,
        /"event":"task\.(submitted|completed|abandoned)"/,
        "Team A planner never receives Team B's task-level events",
    );
    assert.match(
        joinedA,
        /Delegated goal \\?"Investigate upstream CVE impact\\?" \(.*\) transitioned to met/,
        "Team A planner receives goal-level transition event when Team B's goal becomes met",
    );
});
