import assert from "node:assert/strict";
import test from "node:test";
import { sessionLabel, sessionStatus } from "./meta.ts";

const t = (key) => key;

test("a resumed round immediately replaces the previous failure, before the round finishes", () => {
    for (const end_reason of ["api_error", "timeout"]) {
        const failed = { status: "stopped", phase: "none", round: 1, end_reason };
        assert.equal(sessionStatus(failed), "fail");
        assert.equal(sessionLabel(t, failed), "session.failed");
        const resumed = { ...failed, status: "running", phase: "running", round: 2 };
        assert.equal(sessionStatus(resumed), "run");
        assert.equal(sessionLabel(t, resumed), "session.state.running");
        const finished = { ...resumed, status: "stopped", phase: "none", end_reason: "natural" };
        assert.equal(sessionStatus(finished), "idle");
        assert.equal(sessionLabel(t, finished), "session.state.ready");
    }
});

test("background work, failed rounds with live children, and explicit stops remain distinct", () => {
    const cases = [
        ["idle", "natural", "", "run", "session.state.background"],
        ["idle", "api_error", "", "fail", "session.failed"],
        ["idle", "timeout", "", "fail", "session.failed"],
        ["stopped", "", "", "idle", "session.state.ready"],
        ["stopped", "natural", "", "idle", "session.state.ready"],
        ["stopped", "stop", "stop", "stop", "session.state.stopped"],
        ["stopped", "natural", "stop", "stop", "session.state.stopped"],
        ["stopped", "role_gone", "role_gone", "stop", "session.state.stopped"],
        ["stopped", "automator_gone", "automator_gone", "stop", "session.state.stopped"],
        ["running", "stop", "", "run", "session.state.running"],
    ];
    for (const [status, end_reason, stop_reason, glyph, label] of cases) {
        assert.equal(sessionStatus({ status, end_reason, stop_reason }), glyph);
        assert.equal(sessionLabel(t, { status, end_reason, stop_reason }), label);
    }
});
