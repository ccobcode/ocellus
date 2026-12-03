import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { test } from "node:test";

registerHooks({
    resolve(specifier, context, next) {
        if (specifier === "@/agent/lib/meta") return next(new URL("../lib/meta.ts", import.meta.url).href, context);
        return next(specifier, context);
    },
});

const { buildTeamRoster, isStandingTeamSession } = await import("./team-roster.ts");

const base = (id, patch = {}) => ({
    id,
    workspace_id: 1,
    root_session_id: id,
    depth: 0,
    role: "motive:assignee",
    title: `Session ${id}`,
    model: "",
    thinking: "",
    effort: "",
    status: "stopped",
    phase: "none",
    round: 1,
    end_reason: "natural",
    team_id: 2,
    team_name: "Generic Team",
    automator_id: "motive:automator",
    label: `task:${id}:1`,
    pinned: false,
    attention: "",
    created_at: "2026-11-24T00:00:00Z",
    updated_at: "2026-11-24T00:00:00Z",
    ...patch,
});

test("buildTeamRoster keeps pinned standing members, running/idle, and attention/failed sessions and drops plain stopped ephemeral runs", () => {
    const planner = base(1, {
        role: "motive:planner",
        label: "planner",
        pinned: true,
        updated_at: "2026-11-24T00:05:00Z",
    });
    const resident = base(2, {
        role: "motive:recon",
        label: "resident:recon",
        pinned: true,
        updated_at: "2026-11-24T00:04:00Z",
    });
    const activeWorker = base(3, { status: "running", phase: "running", updated_at: "2026-11-24T00:02:00Z" });
    const bgWorker = base(4, { status: "idle", updated_at: "2026-11-24T00:01:00Z" });
    const failedRound = base(5, { end_reason: "api_error" });
    const attentionFailed = base(6, { end_reason: "natural", attention: "failed" });
    const attentionPaused = base(7, { end_reason: "natural", attention: "paused" });
    const completedHistory = base(8, { end_reason: "natural" });
    const userChat = base(9, {
        team_id: null,
        team_name: null,
        automator_id: null,
        label: null,
        pinned: null,
        attention: null,
    });

    assert.equal(isStandingTeamSession(planner), true);
    assert.equal(isStandingTeamSession(resident), true);
    assert.equal(isStandingTeamSession(activeWorker), false);

    const roster = buildTeamRoster({
        sessions: [
            completedHistory,
            attentionFailed,
            attentionPaused,
            failedRound,
            bgWorker,
            activeWorker,
            resident,
            planner,
            userChat,
        ],
    });

    assert.equal(roster.groups.length, 1);
    assert.equal(roster.groups[0].name, "Generic Team");
    assert.equal(roster.running, 2);
    assert.equal(roster.total, 7);
    assert.equal(roster.groups[0].viewing, null);
    assert.deepEqual(
        roster.groups[0].items.map((i) => [i.session.id, i.status]),
        [
            [1, "idle"],
            [2, "idle"],
            [3, "run"],
            [4, "run"],
            [7, "pause"],
            [6, "fail"],
            [5, "fail"],
        ],
    );
});

test("buildTeamRoster emits one named section per team (running teams first) and attaches temporary viewing rows to their owning team", () => {
    const teamA = base(10, { team_id: 1, team_name: "Ops Runner", pinned: true, status: "stopped" });
    const teamB = base(20, { team_id: 2, team_name: "Research Team", pinned: true, status: "stopped" });
    const teamBWorker = base(21, { team_id: 2, team_name: "Research Team", status: "running" });
    const historyB = base(22, { team_id: 2, team_name: "Research Team", status: "stopped", end_reason: "natural" });
    const historyC = base(30, { team_id: 3, team_name: "Archive Team", status: "stopped", end_reason: "natural" });

    const roster = buildTeamRoster({
        sessions: [teamA, teamB, teamBWorker, historyB],
        activeSession: historyB,
    });

    assert.deepEqual(
        roster.groups.map((g) => g.name),
        ["Research Team", "Ops Runner"],
    );
    assert.equal(roster.groups[0].viewing?.session.id, 22);
    assert.equal(roster.groups[1].viewing, null);

    const viewingAlone = buildTeamRoster({
        sessions: [teamA],
        activeSession: historyC,
    });
    assert.deepEqual(
        viewingAlone.groups.map((g) => [g.name, g.items.length, g.viewing?.session.id ?? null]),
        [
            ["Ops Runner", 1, null],
            ["Archive Team", 0, 30],
        ],
    );

    const focusedLive = buildTeamRoster({
        sessions: [teamA, teamB, teamBWorker, historyB],
        activeSession: teamBWorker,
    });
    assert.equal(focusedLive.groups[0].viewing, null);
});
