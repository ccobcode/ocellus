// 常驻专家: 模板里标了常驻的执行者一位一个会话 (标签 resident:<专家名>), 先后办派给它的任务, 一次办一件. 测试用的团队声明在
// 运行时目录里 (同用户在 OCELLUS_HOME 里声明的), 只有 crew-dev 常驻.
import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { createGoal, eventIn } from "./fixtures.js";
import { freshStore } from "./pg.js";

const dataDir = mkdtempSync(path.join(tmpdir(), "motive-resident-"));
mkdirSync(path.join(dataDir, "templates", "crew"), { recursive: true });
writeFileSync(
    path.join(dataDir, "templates", "crew", "template.yaml"),
    `label: 常驻测试团队
roles:
    - name: crew-planner
      function: planner
    - name: crew-dev
      function: executor
      lifecycle: resident
    - name: crew-curator
      function: curator
    - name: crew-reviewer
      function: reviewer
`,
);
process.env.OCELLUS_PLUGIN_DATA_DIR = dataDir;
test.after(() => rmSync(dataDir, { recursive: true, force: true }));

const { reloadTemplates } = await import("../src/templates.js");
reloadTemplates();
const { open } = await import("../src/db.js");
const { eventPage } = await import("../src/events.js");
const { automatorHandlers, decide: decideWith } = await import("../src/automator.js");
const { executionTools } = await import("../src/tools/execution.js");
const { AUTOMATOR_ACTOR } = await import("../src/model.js");

const PLANNER = 10;
const RESIDENT = 51;
const LABEL = "resident:crew-dev";
const decide = async (store, request) =>
    (await decideWith(store, request)).filter((action) => action.type !== "set_retry" && action.type !== "set_session");
const keys = (actions) =>
    actions.map(
        (action) => `${action.type} ${action.label ?? action.key}${action.label && action.key ? ` ${action.key}` : ""}`,
    );
const planner = {
    label: "planner",
    session_id: PLANNER,
    role: "motive:crew-planner",
    pinned: true,
    status: "stopped",
    phase: "none",
    round: 1,
    end_reason: "natural",
    stop_reason: "",
};
/** 常驻会话的快照: 在跑 (running) 时第 round 轮在执行, 其余时候它已经结束 (patch 改结束与停止的原因). */
const resident = (status, round = 1, patch = {}) => ({
    label: LABEL,
    session_id: RESIDENT,
    role: "motive:crew-dev",
    pinned: true,
    status,
    phase: status === "running" ? "running" : "none",
    round,
    end_reason: "natural",
    stop_reason: "",
    ...patch,
});
/** 这一轮被停止打断. */
const cut = { end_reason: "stop", stop_reason: "stop" };

/** 一个用常驻测试团队的工作空间: planner 已建, 派给 crew-dev 两件互不依赖的任务 (均为 ready). */
async function workspace(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    await store.setTemplateID("crew");
    const goalID = await createGoal(store, { title: "目标", remark: "- X 为真" });
    assert.deepEqual(keys(await decide(store, { event: { source: "wake" }, sessions: [] })), ["start_session planner"]);
    await eventPage(store, { after: await store.eventCursor(), limit: 100 }, { planner: true }); // planner 照首轮的游标读完事件
    const plan = async (subject) =>
        await store.createTaskWithDispatch({
            subject,
            action: subject,
            reason: "r",
            role: "crew-dev",
            goalID,
            createdBy: { kind: "session", id: PLANNER, role: "planner" },
            summary: `做${subject}`,
        });
    const [a, b] = [await plan("甲"), await plan("乙")];
    const [keyA, keyB] = await Array.fromAsync(
        [a, b],
        async (item) => (await store.dispatchByID(item.dispatchID)).label,
    );
    return { store, goalID, a, b, keyA, keyB };
}

test("one at a time: the first item creates the resident session with pinned=true and input (stating dispatch_id); the second waits until the first has ended and the whole session tree has stopped (subsessions too) before sending", async (t) => {
    const { store, a, b, keyA, keyB } = await workspace(t);
    const first = await decide(store, { event: { source: "timer" }, sessions: [planner] });
    assert.deepEqual(keys(first), [`start_session ${LABEL}`], "只派第一件, 第二件等着");
    assert.equal(first[0].role, "motive:crew-dev");
    assert.equal(first[0].pinned, true, "常驻会话建出时置顶");
    assert.match(first[0].input, /dispatch_id/);
    assert.equal(eventIn(first[0].input, "task.assigned").body_markdown, "做甲");
    assert.equal((await store.residentDispatch(LABEL)).nodeID, a.dispatchID);
    assert.deepEqual(await store.identityOfLabel(LABEL), {
        role: "crew-dev",
        dispatchID: a.dispatchID,
        taskID: a.taskID,
        resident: true,
    });

    assert.deepEqual(
        await decide(store, { event: { source: "timer" }, sessions: [planner, resident("running")] }),
        [],
        "甲在办时乙等",
    );
    await store.failDispatch(a.dispatchID, "上游错误用尽", { notify: false });
    assert.deepEqual(
        keys(await decide(store, { event: { source: "timer" }, sessions: [planner, resident("idle")] })),
        [],
        "会话这一轮停了而子会话还在跑 (idle): 乙接着等, 子会话的用量不落进乙的段",
    );
    const second = await decide(store, { event: { source: "timer" }, sessions: [planner, resident("stopped")] });
    const mine = second.filter((action) => action.label === LABEL);
    assert.deepEqual(keys(mine), [`send ${LABEL} ${keyB}:1`], "复用已有常驻会话直接发任务输入");
    assert.match(mine[0].text, /dispatch_id/);
    assert.match(mine[0].text, /做乙/);
    assert.equal((await store.residentDispatch(LABEL)).nodeID, b.dispatchID);
});

test("task_finish: in a resident session dispatch_id is required and must be the current item, a mismatch names the current one; errors when nothing is in progress", async (t) => {
    const { store, a, b } = await workspace(t);
    await decide(store, { event: { source: "timer" }, sessions: [planner] });
    const finish = executionTools({ for: () => store }).find((tool) => tool.name === "task_finish");
    const env = { automator: AUTOMATOR_ACTOR.id, label: LABEL, workspace_id: 1, session_id: RESIDENT };
    const code = a.dispatchID;
    await assert.rejects(
        async () => await finish.call({}, { summary: "做完了" }, env),
        new RegExp(`require dispatch_id. The current assignment is ${code}`),
    );
    await assert.rejects(
        async () => await finish.call({}, { dispatch_id: b.dispatchID, summary: "做完了" }, env),
        new RegExp(`does not match the current assignment ${code}`),
    );
    const result = await finish.call({}, { dispatch_id: a.dispatchID, summary: "做完了" }, env);
    const receipt = JSON.parse(result.output);
    assert.equal(receipt.persisted, true);
    await store.failDispatch(a.dispatchID, "停了", { notify: false });
    await decide(store, { event: { source: "timer" }, sessions: [planner, resident("running")] });
    await assert.rejects(
        async () => await finish.call({}, { dispatch_id: a.dispatchID, summary: "x" }, env),
        /No active task/,
    );
});

test("a formal receipt wakes Automator to clean up the current resident session; only after cleanup does the same session take the next item", async (t) => {
    const { store, a, b, keyB } = await workspace(t);
    await decide(store, { event: { source: "timer" }, sessions: [planner] });
    const run = async (status) =>
        await decide(store, { event: { source: "wake" }, sessions: [planner, resident(status)] });
    await run("running");

    const finish = executionTools({ for: () => store }).find((tool) => tool.name === "task_finish");
    const env = { automator: AUTOMATOR_ACTOR.id, label: LABEL, workspace_id: 1, session_id: RESIDENT };
    const progress = await finish.call({}, { dispatch_id: a.dispatchID }, env);
    assert.equal(typeof progress, "string");
    assert.equal((await store.dispatchByID(a.dispatchID)).status, "running");
    assert.deepEqual(await run("idle"), []);

    const input = { dispatch_id: a.dispatchID, summary: "做完了" };
    const { output, wake } = await finish.call({}, input, env);
    assert.equal(wake, "automator");
    assert.match(JSON.parse(output).task, /^Complete/);
    assert.equal(JSON.parse(await finish.call({}, input, env)).duplicate, true);

    for (const status of ["running", "idle"]) {
        const actions = await run(status);
        assert.deepEqual(keys(actions.filter((action) => action.label === LABEL)), [`stop_session ${LABEL}`]);
    }
    assert.deepEqual(keys((await run("stopped")).filter((action) => action.label === LABEL)), [
        `send ${LABEL} ${keyB}:1`,
    ]);
    assert.ok((await run("running")).every((action) => action.type !== "stop_session"));
    assert.equal((await store.residentDispatch(LABEL)).nodeID, b.dispatchID);
});

test("cancel the current item: stop this round, keep the session, then go on to the next item", async (t) => {
    const { store, a, b, keyB } = await workspace(t);
    await decide(store, { event: { source: "timer" }, sessions: [planner] });
    await store.cancelTask(a.taskID, "取消");
    const cancelled = await decide(store, { event: { source: "timer" }, sessions: [planner, resident("running")] });
    assert.deepEqual(keys(cancelled.filter((action) => action.label === LABEL)), [`stop_session ${LABEL}`]);
    assert.equal((await store.dispatchByID(a.dispatchID)).status, "abandoned");
    const next = await decide(store, { event: { source: "timer" }, sessions: [planner, resident("stopped", 1, cut)] });
    assert.deepEqual(keys(next.filter((action) => action.label === LABEL)), [`send ${LABEL} ${keyB}:1`]);
    assert.equal((await store.residentDispatch(LABEL)).nodeID, b.dispatchID);
});

test("resident session deleted: switch to the next-generation label; the current item abandons this dispatch and is redispatched with the original body, starting in the next-generation session", async (t) => {
    const { store, a, b } = await workspace(t);
    await decide(store, { event: { source: "timer" }, sessions: [planner] });
    const actions = await decide(store, { event: { source: "timer" }, sessions: [planner, resident("deleted")] });
    assert.equal((await store.resident("crew-dev")).label, `${LABEL}:2`);
    assert.equal((await store.dispatchByID(a.dispatchID)).status, "abandoned");
    assert.equal((await store.dispatchesOf(a.taskID)).length, 2, "原任务按正文再派一次");
    assert.equal((await store.dispatchOf(a.taskID)).status, "ready");
    const started = actions.filter((action) => action.label === `${LABEL}:2`);
    assert.deepEqual(keys(started), [`start_session ${LABEL}:2`], "下一代会话建出来, 带着乙的输入");
    assert.equal(started[0].pinned, true);
    assert.equal((await store.residentDispatch(`${LABEL}:2`)).nodeID, b.dispatchID);
});

test("after context compaction the current item's task input is resent (deduped per event)", async (t) => {
    const { store } = await workspace(t);
    await decide(store, { event: { source: "timer" }, sessions: [planner] });
    const handlers = automatorHandlers({ for: () => store });
    const { actions } = await handlers["planner-compacted"](
        {},
        {
            event: { id: 51, source: "harness", kind: "PostCompact", session_id: RESIDENT, payload: {} },
            team: { id: 0, workspace_id: 1, template: "crew" },
            sessions: [planner, resident("running", 3)],
        },
    );
    const resent = actions.filter((action) => action.label === LABEL && action.type === "send");
    assert.deepEqual(keys(resent), [`send ${LABEL} compact:${LABEL}:event:51`]);
    assert.match(resent[0].text, /Context compacted/);
    assert.match(resent[0].text, /dispatch_id/);
    assert.match(resent[0].text, /做甲/);

    await store.failDispatch((await store.residentDispatch(LABEL)).nodeID, "停了", { notify: false });
    const sent = (
        await decide(store, { event: { source: "timer" }, sessions: [planner, resident("stopped", 3)] })
    ).find((action) => action.type === "send" && action.label === LABEL);
    assert.match(sent.text, /做乙/);
});
