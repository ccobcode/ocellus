import assert from "node:assert/strict";
import test from "node:test";
import { agentEn } from "./en.ts";
import { agentZhCN } from "./zh-CN.ts";

test("slash command descriptions and parameter hints stay English in both interface languages", () => {
    const keys = Object.keys(agentEn).filter((key) => /^slash\..+\.(args|hint)$/.test(key));
    assert.ok(keys.includes("slash.compact.args"));
    assert.ok(keys.includes("slash.compact.hint"));
    for (const key of [...keys, "slash.busy"]) {
        assert.ok(agentEn[key].length > 0, key);
        assert.doesNotMatch(agentEn[key], /\p{Script=Han}/u, key);
        assert.equal(agentZhCN[key], agentEn[key], key);
    }
});
