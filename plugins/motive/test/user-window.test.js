// 普通会话 (用户的窗口, 不在本插件 Automator 名下) 在 Motive 上只读: 宿主把 readOnly 工具放进普通会话; 写工具只认 Automator 名下的会话.
import test from "node:test";
import assert from "node:assert/strict";
import { executionTools } from "../src/tools/execution.js";
import { planningTools } from "../src/tools/planning.js";
import { createGoal } from "./fixtures.js";
import { startPlugin } from "./host.js";
import { freshStore } from "./pg.js";

/** 用户的窗口: 会话 99, 宿主给的 env 不带 Automator 与标签. */
const USER_WINDOW = { workspace_id: 1, session_id: 99 };
const parse = (output) => JSON.parse(typeof output === "string" ? output : output.output);

async function fixture(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    await createGoal(store, "普通会话只读");
    const stores = { for: () => store };
    const tools = Object.fromEntries(
        [...executionTools(stores), ...planningTools(stores)].map((tool) => [tool.name, tool]),
    );
    const call = async (name, input) => parse(await tools[name].call({}, input, USER_WINDOW));
    return { store, call };
}

test("user window sessions cannot write: records, receipts, hypotheses and tasks are refused and nothing is recorded", async (t) => {
    const { store, call } = await fixture(t);
    const goal = (await store.goals(true))[0].nodeID;
    const version = await store.version();
    for (const [name, input] of [
        ["log_create", { quote: "curl -I https://a.test -> 200" }],
        ["knowledge_create", { claim: "a.test 在线" }],
        ["task_finish", { summary: "x" }],
    ])
        await assert.rejects(call(name, input), /no active task/, name);
    for (const [name, input] of [
        ["hypothesis_create", { claim: "a.test 是测试环境" }],
        ["task_create", { goal_id: goal, subject: "x", summary: "x" }],
    ])
        await assert.rejects(call(name, input), /Only the current planner/, name);
    assert.equal(await store.version(), version);
});

test("manifest: write tools stay out of BaseRole; Motive exposes 32 reasoning and process tools", async (t) => {
    const plugin = await startPlugin(t);
    const manifest = await plugin.request("plugin.manifest");
    assert.equal(manifest.agent.tools.length, 32);
    assert.deepEqual(
        manifest.agent.tools.filter((tool) => tool.base),
        [],
    );
});
