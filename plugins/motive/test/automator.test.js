import test from "node:test";
import assert from "node:assert/strict";
import { Store } from "../src/store.js";
import { automatorHandlers, decide as decideWith, wakesPlanner } from "../src/automator.js";
import { createGoal, eventIn, eventsIn, finishGoal, fixtureResource } from "./fixtures.js";
import { eventsBlock, plannerCompactedInput } from "../src/messages.js";
import { eventPage } from "../src/events.js";
import { toModel } from "../src/codes.js";
import { freshStore } from "./pg.js";
import { filterSerial } from "../src/serial.js";

/** 文字里的事件: 推来的事件本身, 连同游标指着的那段事件 (同 planner 用 motive__event_list 读到的), 写成事件块. */
const readText = async (store, text) =>
    eventsBlock(
        (
            await Array.fromAsync(eventsIn(text ?? ""), async (event) =>
                event.event === "planner.events"
                    ? (await eventPage(store, { after: event.last_read, limit: 100 })).events.filter(
                          (item) => item.seq <= event.head,
                      )
                    : [event],
            )
        ).flat(),
    );
/** planner 照游标用 motive__event_list 读完新事件 (它的游标随之前移). */
const plannerReads = async (store) =>
    await eventPage(store, { after: await store.eventCursor(), limit: 100 }, { planner: true });

const PLANNER = 10;
const planner = (patch = {}) => ({
    label: "planner",
    session_id: PLANNER,
    role: "motive:cp-planner",
    pinned: true,
    status: "stopped",
    phase: "none",
    round: 2,
    end_reason: "natural",
    stop_reason: "",
    ...patch,
});
const keys = (actions) =>
    actions.map((action) =>
        `${action.type} ${action.label ?? action.key ?? action.session_id} ${action.label ? (action.key ?? "") : ""}`.trim(),
    );
/** 重试计划 (set_retry) 与左栏元数据 (set_session) 各有专门测试, 这里默认过滤掉. */
const decide = async (store, request) =>
    (await decideWith(store, request)).filter((action) => action.type !== "set_retry" && action.type !== "set_session");

/**
 * 一个工作空间: 一个进行中的目标, planner 已建且已登记. 它首轮照游标读完了事件, 没派工 (还没派过活的目标不提醒), 这一轮已结束
 * (round 1), 游标在最新的事件.
 */
async function workspace(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    await createGoal(store, "目标", { remark: "- X 为真" });
    const first = await decide(store, { event: { source: "wake" }, sessions: [] });
    assert.deepEqual(keys(first), ["start_session planner"]);
    await plannerReads(store);
    const stop = { source: "harness", kind: "Stop", session_id: PLANNER };
    assert.deepEqual(
        await decide(store, { event: stop, sessions: [planner({ round: 1 })] }),
        [],
        "还没派过活的目标不提醒",
    );
    return store;
}

let decisionSeq = 0;
/** 用户在第一个目标上做决定: 经 goal.decided 叫醒 planner. */
const userDecision = async (store, content) =>
    await store.emit("goal.decided", (await store.goals())[0].nodeID, `goal.decided:test:${++decisionSeq}`, {
        content,
    });

test("deciding twice on a settled snapshot writes nothing the second time", async (t) => {
    const store = await workspace(t);
    const stop = { source: "harness", kind: "Stop", session_id: PLANNER };
    await decide(store, { event: stop, sessions: [planner({ round: 1 })] });
    const version = await store.version();
    const writes = store.writes;
    assert.deepEqual(await decide(store, { event: { source: "timer" }, sessions: [planner({ round: 1 })] }), []);
    assert.equal(store.writes, writes);
    assert.equal(await store.version(), version);
});

test("with no goal or active external task in progress no planner is created and nothing happens", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    await store.emit("resource.changed", null, "resource.changed:1", { content: "只是一句话" });
    assert.deepEqual(await decide(store, { event: { source: "wake" }, sessions: [] }), []);
});

test("reasoning batch: between sending and completion, every decision resends it with the same key (whether or not the planner is running; the host dedupes by key); it completes when a round ends and is not sent again", async (t) => {
    const store = await workspace(t);
    await userDecision(store, "补充");
    const [sent] = await decide(store, { event: { source: "wake" }, sessions: [planner()] });
    assert.match(sent.key, /^batch:[0-9a-f-]+$/);
    assert.match(sent.text, /^# New events\n\n```events\n/);
    assert.deepEqual(
        eventsIn(await readText(store, sent.text)).map(({ event, title, content }) => ({ event, title, content })),
        [{ event: "goal.decided", title: "Goal updated", content: "补充" }],
    );
    assert.deepEqual(keys(await decide(store, { event: { source: "timer" }, sessions: [planner()] })), [
        `send planner ${sent.key}`,
    ]);
    assert.deepEqual(
        keys(
            await decide(store, {
                event: { source: "timer" },
                sessions: [planner({ status: "running", phase: "running", round: 3 })],
            }),
        ),
        [`send planner ${sent.key}`],
        "planner 在跑时也再发: 送出的动作可能没执行",
    );
    const done = { source: "harness", kind: "Stop", session_id: PLANNER };
    assert.deepEqual(keys(await decide(store, { event: done, sessions: [planner({ round: 3 })] })), [
        `send planner ${sent.key}`,
    ]);
    assert.equal(await store.openReasoning(), null, "planner 结束一轮即完成这一批");
    assert.deepEqual(
        await decide(store, { event: { source: "timer" }, sessions: [planner({ round: 3 })] }),
        [],
        "完成之后不再发",
    );
});

/** 把 planner 的接续退避提前到现在 (假装已经等够). */
const expire = async (store) => {
    await store.db.query("UPDATE planners SET next_retry_at=NULL");
};

test("reasoning batch: the planner's round did not end normally — the first time it is asked to continue immediately, from the second consecutive time with backoff (60 / 300 / 900 s); after a round ends normally the batch completes and the count resets", async (t) => {
    const store = await workspace(t);
    await userDecision(store, "补充");
    const [sent] = await decide(store, { event: { source: "wake" }, sessions: [planner()] });
    const failure = {
        source: "harness",
        kind: "StopFailure",
        session_id: PLANNER,
        payload: { error: "unknown", error_details: "超时" },
    };
    const failed = (round) => planner({ round, end_reason: "error" });
    // 退避的长度从记下失败之前取的时刻量起 (记下失败时取的时刻不早于它), 与判定跑多久无关
    const delaySince = async (at) => (await store.currentPlanner()).nextRetryAt - at;
    const clock = () => Math.floor(Date.now() / 1000);
    // 批次没完成时每次判定都按原 key 再发这一批 (宿主去重), 下面只看接续
    const resent = `send planner ${sent.key}`;
    const actions = await decide(store, { event: failure, sessions: [failed(3)] });
    assert.deepEqual(keys(actions), [resent, `send planner ${sent.key}:3`]);
    const resume = actions.at(-1);
    assert.equal(resume.key, `${sent.key}:3`, "失败当下就接续");
    assert.equal(
        eventIn(resume.text, "planner.continued").body_markdown,
        "接续当前批次, 核对已完成动作, 运行中的任务, 未决目标结果与可用原语, 处理尚未完成的派工, 接续突破口与下游控制链.",
    );
    assert.equal((await store.currentPlanner()).retries, 1);
    assert.ok(await store.openReasoning(), "批次还没完成");
    // 接续的那一轮又失败: 连续第二次, 等 1 分钟
    const second = clock();
    assert.deepEqual(keys(await decide(store, { event: failure, sessions: [failed(4)] })), [resent], "失败当下不催");
    assert.deepEqual(
        keys(await decide(store, { event: { source: "timer" }, sessions: [failed(4)] })),
        [resent],
        "退避未到期",
    );
    assert.equal((await store.currentPlanner()).retries, 2);
    assert.ok((await delaySince(second)) >= 60);
    await expire(store);
    assert.deepEqual(keys(await decide(store, { event: { source: "timer" }, sessions: [failed(4)] })), [
        resent,
        `send planner ${sent.key}:4`,
    ]);
    // 连续第三次, 等 5 分钟
    const third = clock();
    await decide(store, { event: { source: "timer" }, sessions: [failed(5)] });
    assert.equal((await store.currentPlanner()).retries, 3);
    assert.ok((await delaySince(third)) >= 300);
    const stop = { source: "harness", kind: "Stop", session_id: PLANNER };
    await decide(store, { event: stop, sessions: [planner({ round: 6 })] });
    assert.equal(await store.openReasoning(), null, "正常结束一轮即完成");
    assert.equal((await store.currentPlanner()).retries, 0, "连续失败次数归零");
});

test("planner failure: a round without a batch (a message the user sent directly) is also resumed immediately on failure, then with backoff, reason taken from StopFailure; from the 5th consecutive failure it retries slowly every 30 minutes, does not enter the to-do list, and new events still queue meanwhile; delivered after a normal round (D14)", async (t) => {
    const store = await workspace(t);
    const failure = (round, reason = "404 Not Found") => ({
        event: {
            source: "harness",
            kind: "StopFailure",
            session_id: PLANNER,
            payload: { error: "unknown", error_details: reason },
        },
        sessions: [planner({ round, end_reason: "error" })],
    });
    const timer = (round) => ({
        event: { source: "timer" },
        sessions: [planner({ round, end_reason: "error" })],
    });
    const [retry] = await decide(store, failure(3));
    assert.equal(retry.key, "retry:planner:3", "失败当下就接续");
    assert.match(eventIn(retry.text, "planner.retried").body_markdown, /^上一轮没有正常结束 \(404 Not Found\)\n\n/);
    assert.deepEqual(
        [(await store.currentPlanner()).retries, (await store.currentPlanner()).lastError],
        [1, "404 Not Found"],
    );
    for (const round of [4, 5, 6]) {
        assert.deepEqual(await decide(store, failure(round)), [], "连续失败: 退避未到期");
        await expire(store);
        assert.deepEqual(keys(await decide(store, timer(round))), [`send planner retry:planner:${round}`]);
    }
    // 连续第 5 次: 用尽, 之后每 30 分钟慢速重试; 不提请用户 (重试计划之外没有动作), 新事件照常入队但不送
    await userDecision(store, "补一句");
    const stopped = await decide(store, failure(7));
    assert.deepEqual(stopped, []);
    const planned = await store.currentPlanner();
    assert.deepEqual([planned.retries, planned.lastError, planned.exhaustedAt > 0], [5, "404 Not Found", true]);
    assert.ok(planned.nextRetryAt - Math.floor(Date.now() / 1000) >= 1799, "30 分钟后再试");
    assert.deepEqual(await decide(store, timer(7)), [], "慢速重试未到期");
    assert.ok(
        (await store.pendingTriggers()).some((item) => item.triggerKind === "goal.decided"),
        "新事件照常入队",
    );
    await expire(store);
    assert.deepEqual(keys(await decide(store, timer(7))), ["send planner retry:planner:7"], "到期后照常接续");
    // 慢速重试的那一轮又失败: 用尽的时间不变, 再等 30 分钟
    await decide(store, failure(8));
    const again = await store.currentPlanner();
    assert.deepEqual([again.retries, again.exhaustedAt], [6, planned.exhaustedAt]);
    assert.ok(again.nextRetryAt - Math.floor(Date.now() / 1000) >= 1799);
    // 接续成功一轮: 归零, 攒着的事件照常送达同一个 planner 会话
    const resumed = await decide(store, { event: { source: "timer" }, sessions: [planner({ round: 9 })] });
    assert.match(
        await readText(store, resumed.map((action) => action.text ?? action.input ?? "").join("\n")),
        /补一句/,
    );
    assert.deepEqual(
        {
            ...(await store._get(
                "SELECT retries,exhausted_at FROM planners WHERE workspace_id=$ws AND label='planner'",
            )),
        },
        {
            retries: 0,
            exhausted_at: null,
        },
    );
});

test("reasoning batch: a host restart interrupted the planner's round (Stop is not delivered) — recognized from end_reason in the snapshot and resumed immediately", async (t) => {
    const store = await workspace(t);
    await userDecision(store, "补充");
    const [sent] = await decide(store, { event: { source: "wake" }, sessions: [planner()] });
    const restarted = planner({ round: 3, end_reason: "restart" });
    assert.deepEqual(keys(await decide(store, { event: { source: "timer" }, sessions: [restarted] })), [
        `send planner ${sent.key}`,
        `send planner ${sent.key}:3`,
    ]);
    assert.equal((await store.currentPlanner()).failedRound, 3);
});

test("the planner's retry plan is reported to the host via set_retry: attempt number, backoff count, next time; not resent when the host already has the same; after exhaustion attempt exceeds max; cleared after a round ends normally, including on other labels (W1)", async (t) => {
    const store = await workspace(t);
    const retries = async (sessions, event = { source: "timer" }) =>
        (await decideWith(store, { event, sessions })).filter((action) => action.type === "set_retry");
    const failure = {
        source: "harness",
        kind: "StopFailure",
        session_id: PLANNER,
        payload: { error: "unknown", error_details: "404 Not Found" },
    };
    const failed = (round, plan = null) => planner({ round, end_reason: "error", retry_plan: plan });
    // 时间以判定开始的时刻为准 (库里记的是取整的秒): 断言不受判定本身耗时的影响
    let startedAt = Date.now();
    const [first] = await retries([failed(3)], failure);
    const { nextRetryAt } = await store.currentPlanner();
    assert.deepEqual(first, {
        type: "set_retry",
        label: "planner",
        attempt: 1,
        max: 4,
        next_at: new Date(nextRetryAt * 1000).toISOString(),
    });
    assert.ok(
        Date.parse(first.next_at) > startedAt - 1000 && Date.parse(first.next_at) <= Date.now(),
        "第一次重试就是现在",
    );
    // 宿主按自己的格式记下时间 (不带毫秒): 同一个计划不再发
    const recorded = { attempt: 1, max: 4, next_at: first.next_at.replace(".000Z", "Z") };
    assert.deepEqual(await retries([failed(3, recorded)]), []);
    // 重启打断的一轮同样算没正常结束; 连续第二次起按退避, 第 5 次起 attempt 超过 max, 下一次在 30 分钟后
    startedAt = Date.now();
    const [second] = await retries([planner({ round: 4, end_reason: "restart", retry_plan: recorded })]);
    assert.deepEqual([second.attempt, second.max], [2, 4]);
    assert.ok(Date.parse(second.next_at) - startedAt >= 59 * 1000, "1 分钟后");
    startedAt = Date.now();
    for (const round of [5, 6, 7]) await retries([planner({ round, end_reason: "restart", retry_plan: recorded })]);
    const [exhausted] = await retries([planner({ round: 7, end_reason: "restart", retry_plan: recorded })]);
    assert.deepEqual([exhausted.attempt, exhausted.max], [5, 4]);
    assert.ok(Date.parse(exhausted.next_at) - startedAt >= 1799 * 1000);
    // 正常结束一轮: 清掉 (只带标签); 别的标签上残留的计划也清掉
    const other = {
        label: "task:x:1",
        session_id: 9,
        role: "motive:cp-assignee",
        status: "stopped",
        phase: "none",
        round: 1,
    };
    assert.deepEqual(await retries([planner({ round: 8, retry_plan: recorded }), { ...other, retry_plan: recorded }]), [
        { type: "set_retry", label: "planner" },
        { type: "set_retry", label: "task:x:1" },
    ]);
    assert.deepEqual(await retries([planner({ round: 8, retry_plan: null })]), [], "宿主已清掉: 不再发");
});

const plan = async (store, subject, extra = {}) =>
    await store.createTaskWithDispatch({
        subject,
        action: subject,
        reason: "r",
        goalID: (await store.goals())[0].nodeID,
        createdBy: { kind: "session", id: PLANNER, role: "planner" },
        summary: `做${subject}`,
        ...extra,
    });

test("dispatch: createTaskWithDispatch creates ready dispatch with label task:<task id>:1; decide starts it and resends start_session without double-counting run until the session appears", async (t) => {
    const store = await workspace(t);
    const b = await plan(store, "乙");
    const label = (await store.dispatchByID(b.dispatchID)).label;
    assert.equal(label, `task:${b.taskID}:1`);
    const started = await decide(store, { event: { id: 8, source: "timer" }, sessions: [planner()] });
    assert.deepEqual(keys(started), [`start_session ${label}`], "ready 的立即开工");
    assert.equal(started[0].role, "motive:cp-assignee");
    assert.equal(eventIn(started[0].input, "task.assigned").body_markdown, "做乙");
    assert.equal((await store.dispatchByID(b.dispatchID)).run, 1, "开了第一轮");
    // 动作没执行成 (会话快照还没出现): 派发已经 running 且 session 未出现, 不重复递增 run
    assert.deepEqual(await decide(store, { event: { id: 9, source: "timer" }, sessions: [planner()] }), []);
    assert.equal((await store.dispatchByID(b.dispatchID)).run, 1, "同一轮不重复计");
});

test("session metadata and domain hooks: set_session keeps planner pinned and syncs attention for paused/failed dispatches; session.interrupted pauses and session.input resumes; notify_session fires once per terminal outcome", async (t) => {
    const store = await workspace(t);
    const a = await plan(store, "甲");
    const labelA = (await store.dispatchByID(a.dispatchID)).label;
    await store.startRun(a.dispatchID);
    const work = (patch = {}) => ({
        label: labelA,
        session_id: 41,
        role: "motive:cp-assignee",
        pinned: false,
        attention: "",
        status: "running",
        phase: "running",
        round: 1,
        ...patch,
    });
    // Planner missing pinned gets pinned:true; matching snapshot emits nothing
    const pinFix = (
        await decideWith(store, {
            event: { source: "timer" },
            sessions: [planner({ pinned: false }), work()],
        })
    ).filter((action) => action.type === "set_session");
    assert.deepEqual(pinFix, [{ type: "set_session", label: "planner", pinned: true }]);
    assert.deepEqual(
        (await decideWith(store, { event: { source: "timer" }, sessions: [planner({ pinned: true }), work()] })).filter(
            (action) => action.type === "set_session",
        ),
        [],
    );

    // session.interrupted -> pauses dispatch and marks attention: "paused"
    const handlers = automatorHandlers({ for: () => store });
    const interrupted = await handlers["session-interrupted"](
        {},
        {
            event: { source: "domain", kind: "session.interrupted", payload: { label: labelA, session_id: 41 } },
            team: { id: 0, workspace_id: 1, template: "cyber-proactive" },
            sessions: [planner(), work({ status: "stopped", phase: "none" })],
        },
    );
    assert.equal((await store.dispatchByID(a.dispatchID)).status, "paused");
    assert.deepEqual(
        interrupted.actions.filter((action) => action.type === "set_session"),
        [{ type: "set_session", label: labelA, attention: "paused" }],
    );

    // session.input -> resumes paused dispatch back to running and clears attention
    const resumed = await handlers["session-input"](
        {},
        {
            event: { source: "domain", kind: "session.input", payload: { label: labelA, session_id: 41 } },
            team: { id: 0, workspace_id: 1, template: "cyber-proactive" },
            sessions: [planner(), work({ attention: "paused", status: "running", phase: "running", round: 2 })],
        },
    );
    assert.equal((await store.dispatchByID(a.dispatchID)).status, "running");
    assert.deepEqual(
        resumed.actions.filter((action) => action.type === "set_session"),
        [{ type: "set_session", label: labelA, attention: "" }],
    );

    // Failed dispatch marks attention: "failed"
    await store.failDispatch(a.dispatchID, "出错了", { notify: false });
    const failedMeta = (
        await decideWith(store, {
            event: { source: "timer" },
            sessions: [planner(), work({ status: "stopped", phase: "none" })],
        })
    ).filter((action) => action.type === "set_session");
    assert.deepEqual(failedMeta, [{ type: "set_session", label: labelA, attention: "failed" }]);

    // External session-created task emits notify_session once when reaching terminal status
    const ext = await store.createStandaloneTask({
        title: "外部排查",
        detail: "排查详情",
        sourceKind: "session",
        sourceSessionID: 99,
        createdBy: { kind: "session", id: "99" },
    });
    await store.startRun(ext.dispatchID);
    await store.reduceSubmission(
        { dispatchID: ext.dispatchID, sessionID: 42, submissionID: "ext-done" },
        { submission_id: "ext-done", status: "succeeded", summary: "排查完毕" },
    );
    const firstNotice = (await decide(store, { event: { source: "wake" }, sessions: [planner()] })).filter(
        (action) => action.type === "notify_session",
    );
    assert.equal(firstNotice.length, 1);
    assert.equal(firstNotice[0].session_id, 99);
    assert.match(firstNotice[0].text, /排查完毕/);
    const secondNotice = (await decide(store, { event: { source: "timer" }, sessions: [planner()] })).filter(
        (action) => action.type === "notify_session",
    );
    assert.deepEqual(secondNotice, [], "同一终态不重复通知");
});

test("an idle goal is normal: once a goal's only dispatched work has failed, later rounds queue no reminder and wake no one; the goal stays open and workable", async (t) => {
    const store = await workspace(t);
    const goalID = (await store.goals(true))[0].nodeID;
    const stop = { source: "harness", kind: "Stop", session_id: PLANNER };
    let rounds = 1;
    const next = async () => await decide(store, { event: stop, sessions: [planner({ round: ++rounds })] });
    const { dispatchID } = await plan(store, "甲");
    await store.startRun(dispatchID);
    await next();
    await store.failDispatch(dispatchID, "The user stopped the execution session", { notify: false });
    await next();
    for (let i = 0; i < 3; i++) {
        const actions = await next();
        assert.deepEqual(batches(actions), [], "没有叫醒 planner 的事件");
    }
    assert.deepEqual(
        (await store.goals(true)).map((goal) => goal.nodeID),
        [goalID],
    );
});

test("goal close (finishGoal while work runs): in-progress tasks under it ask their executing sessions to submit the latest results (send keys deduped), waiting tasks are abandoned and do not start; outcomes submitted afterwards are still recorded without waking the planner", async (t) => {
    const store = await workspace(t);
    const goalID = (await store.goals(true))[0].nodeID;
    const [a, b] = [await plan(store, "甲"), await plan(store, "乙")];
    const [keyA, keyB] = await Array.fromAsync(
        [a, b],
        async (item) => (await store.dispatchByID(item.dispatchID)).label,
    );
    await store.startRun(a.dispatchID);
    await finishGoal(store, {
        goalID,
        summary: "结果已写明",
        createdBy: { kind: "session", id: String(PLANNER), role: "planner" },
    });
    const work = {
        label: keyA,
        session_id: 41,
        role: "motive:cp-assignee",
        status: "running",
        phase: "running",
        round: 1,
    };
    const actions = await decide(store, { event: { source: "timer" }, sessions: [planner(), work] });
    assert.deepEqual(
        actions.filter((action) => action.label === keyA).map((action) => [action.type, action.key]),
        [["send", `wrap-up:${keyA}`]],
    );
    assert.match(actions.find((action) => action.key === `wrap-up:${keyA}`).text, /goal is closing/);
    assert.ok(!actions.some((action) => action.label === keyB), "等开工的不开工");
    assert.equal((await store.dispatchByID(b.dispatchID)).status, "abandoned");
    assert.equal(
        await store.emit("task.completed", a.taskID, `task.completed:${a.taskID}`),
        true,
        "结局照记在事件列表上",
    );
    const late = (await store.pendingTriggers()).find((item) => item.triggerKind === "task.completed");
    assert.equal(await wakesPlanner(store, late), false, "目标在收尾: 结局不叫醒 planner");
});

test("pinning: the planner's start_session carries pinned (also when switching to a new label), task sessions do not", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    await createGoal(store, "目标");
    const [first] = await decide(store, { event: { source: "wake" }, sessions: [] });
    assert.deepEqual(
        [first.type, first.label, first.pinned, first.title],
        ["start_session", "planner", true, "Planner"],
    );
    const gone = planner({ status: "deleted" });
    const [replacement] = await decide(store, { event: { source: "timer" }, sessions: [gone] });
    assert.deepEqual([replacement.label, replacement.pinned, replacement.title], ["planner:2", true, "Planner"]);
    const { dispatchID } = await plan(store, "甲");
    const key = (await store.dispatchByID(dispatchID)).label;
    const current = planner({ label: "planner:2", session_id: 11 });
    const [start] = await decide(store, { event: { source: "timer" }, sessions: [gone, current] });
    assert.deepEqual([start.type, start.label], ["start_session", key]);
    assert.ok(!("pinned" in start), "任务会话不置顶");
});

/** 把上一批送出的时间往前挪 (假装过了这么多秒). */
const batches = (actions) => actions.filter((action) => action.type === "send" && /^batch:/.test(action.key));

test("a running task writing a knowledge entry notifies the planner immediately; in-run increments use their own delivery key", async (t) => {
    const store = await workspace(t);
    await store.emit("knowledge.created", null, "knowledge.created:a");
    const [first] = batches(await decide(store, { event: { source: "wake" }, sessions: [planner()] }));
    assert.deepEqual(
        eventsIn(await readText(store, first.text))
            .map((event) => event.event)
            .filter((event) => event === "knowledge.created"),
        ["knowledge.created"],
    );
    const busy = planner({ status: "running", phase: "running", round: 3 });
    await store.emit("knowledge.created", null, "knowledge.created:b");
    const [again, cut] = batches(await decide(store, { event: { source: "wake" }, sessions: [busy] }));
    assert.equal(again.key, first.key);
    assert.notEqual(cut.key, first.key);
    assert.deepEqual(
        eventsIn(await readText(store, cut.text)).map((event) => event.event),
        ["knowledge.created"],
        "插进运行中的一轮的那一次只覆盖新到的事件",
    );
    assert.equal(
        (await store.batchTriggers((await store.openReasoning()).batchID)).filter(
            (item) => item.triggerKind === "knowledge.created",
        ).length,
        2,
    );
});

test("wake scope: tasks the planner dispatched wake it when they end, system-initiated ones do not; user events and artifact events from users and executors all wake it", async (t) => {
    const store = await workspace(t);
    const trigger = (triggerKind, triggerNodeID = null, payload = {}) => ({ triggerKind, triggerNodeID, payload });
    const mine = await plan(store, "甲");
    // 结局事件记下了任务的产生者: planner 派的叫醒它, 系统登记的 (验收审查, 综合) 不叫醒
    const done = (taskID, by) => trigger("task.completed", taskID, { task_id: taskID, task_by: by });
    assert.equal(await wakesPlanner(store, done(mine.taskID, "session")), true);
    assert.equal(await wakesPlanner(store, done(mine.taskID, "automator")), false);
    for (const kind of ["task.abandoned", "dispatch.failed", "goal.created", "goal.decided", "resource.changed"])
        assert.equal(await wakesPlanner(store, trigger(kind)), true, kind);
    for (const kind of [
        "knowledge.created",
        "knowledge.refuted",
        "finding.created",
        "finding.refuted",
        "resource.created",
        "hypothesis.changed",
        "survey.batch",
        "probe.finished",
    ])
        assert.equal(await wakesPlanner(store, trigger(kind)), true, kind);
    // 用户与执行者写回的知识库都立即投递.
    const { knowledgeID } = await store.recordUserKnowledge({ claim: "A 成立" });
    assert.equal(await wakesPlanner(store, trigger("knowledge.created", knowledgeID)), true);
    await store._run(
        "UPDATE graph_nodes SET created_by_kind='session',created_by_id='41' WHERE workspace_id=$ws AND node_id=?",
        knowledgeID,
    );
    assert.equal(await wakesPlanner(store, trigger("knowledge.created", knowledgeID)), true);
});

test("the planner always reuses the current session: past 64K or even 1M it still delivers increments to the same session, leaving compaction to the Harness", async (t) => {
    const store = await workspace(t);
    let round = 2;
    for (const tokens of [64_000, 256_000, 1_000_000]) {
        await userDecision(store, `上下文 ${tokens} 时的新要求`);
        const current = planner({ round, context_tokens: tokens });
        const actions = await decide(store, { event: { source: "wake" }, sessions: [current] });
        assert.ok(actions.every((action) => !["start_session", "stop_session"].includes(action.type)));
        const [sent] = batches(actions);
        assert.equal(sent.label, "planner");
        assert.match(await readText(store, sent.text), new RegExp(`上下文 ${tokens} 时的新要求`));
        assert.equal((await store.currentPlanner()).sessionID, PLANNER);
        assert.equal((await store.currentPlanner()).sequence, 1);
        assert.ok(await store.identityOfLabel("planner"), "原会话持续保有规划身份");
        await decide(store, {
            event: { source: "harness", kind: "Stop", session_id: PLANNER },
            sessions: [planner({ round: ++round, context_tokens: tokens })],
        });
        assert.equal(await store.openReasoning(), null);
    }
});

test("user decisions on tasks: cancel stops the running execution session and wakes the planner with the reason; retrying a failed task sends resume directly to the existing session without waking the planner", async (t) => {
    const store = await workspace(t);
    const [a, b] = [await plan(store, "甲"), await plan(store, "乙")];
    const [keyA, keyB] = await Array.fromAsync(
        [a, b],
        async (item) => (await store.dispatchByID(item.dispatchID)).label,
    );
    for (const item of [a, b]) await store.startRun(item.dispatchID);
    const work = (key, id, status) => ({
        label: key,
        session_id: id,
        role: "motive:cp-assignee",
        status,
        ...(status === "running" ? { phase: "running", round: 2 } : { phase: "none", round: 1 }),
    });
    const sessions = [planner(), work(keyA, 41, "running"), work(keyB, 42, "stopped")];
    await store.failDispatch(b.dispatchID, "失败", { notify: false });
    await store.cancelTask(a.taskID, "改用公开的配置");
    await store.retryTask(b.taskID, { reason: "重试" });
    const actions = await decide(store, { event: { source: "timer" }, sessions });
    assert.ok(actions.some((action) => action.type === "stop_session" && action.label === keyA));
    assert.deepEqual(
        [(await store.dispatchByID(a.dispatchID)).status, (await store.taskByID(a.taskID)).status],
        ["abandoned", "abandoned"],
    );
    const [batch] = batches(actions);
    const [abandoned] = eventsIn(await readText(store, batch.text)).filter((event) => event.event === "task.abandoned");
    assert.deepEqual(
        [abandoned.event, abandoned.status, abandoned.title, abandoned.reason],
        ["task.abandoned", "abandoned", "甲", "Cancelled by the user: 改用公开的配置"],
    );
    assert.equal(abandoned.note, undefined);
    assert.deepEqual(
        await filterSerial(
            (await store.batchTriggers((await store.openReasoning()).batchID)).map((item) => item.triggerKind),
            async (kind) => await wakesPlanner(store, { triggerKind: kind }),
        ),
        ["task.abandoned"],
    );
    assert.deepEqual(
        actions.filter((action) => action.label === keyB).map((action) => [action.type, action.key]),
        [["send", `resume:${keyB}:2`]],
        "重试: 直接向原会话发接续",
    );
});

test("PostCompact: report compaction and the current event cursor to the same planner, deduped per compaction event", async (t) => {
    const store = await workspace(t);
    const user = { kind: "user", id: "user" };
    await store.createKnowledge({ claim: "压缩之前的观察", createdBy: user });
    await fixtureResource(store, { resourceKind: "ssh", title: "测试身份", createdBy: user });
    const handlers = automatorHandlers({ for: () => store });
    const request = {
        event: { id: 101, source: "harness", kind: "PostCompact", session_id: PLANNER, payload: {} },
        team: { id: 0, workspace_id: 1, template: "cyber-proactive" },
        sessions: [planner({ status: "running", phase: "running", round: 3, context_tokens: 256_000 })],
    };
    const compact = async (req = request) =>
        (await handlers["planner-compacted"]({}, req)).actions.filter((action) => action.key?.startsWith("compact:"));
    const [sent] = await compact();
    assert.equal(sent.label, "planner");
    assert.equal(sent.key, "compact:planner:event:101");
    assert.equal(sent.text, await toModel(store, await plannerCompactedInput(store)));
    assert.doesNotMatch(sent.text, /secret-not-for-planner/);
    const cursor = eventIn(sent.text, "planner.events");
    assert.deepEqual([cursor.last_read, cursor.head], [await store.eventCursor(), await store.eventHead()]);
    assert.deepEqual(eventIn(sent.text, "planner.compacted"), {
        event: "planner.compacted",
        title: "Context compacted",
        summary: "Context compacted. The event cursor was preserved.",
    });
    assert.equal((await compact())[0].key, sent.key, "同一事件重投用相同 key, 由宿主去重");
    const [again] = await compact({ ...request, event: { ...request.event, id: 102 } });
    assert.equal(again.key, "compact:planner:event:102", "同一轮再次压缩仍补发游标");
    assert.equal(again.label, "planner");
    assert.equal((await store.currentPlanner()).sequence, 1);
    assert.deepEqual(
        await compact({ ...request, event: { ...request.event, id: 103, session_id: 99 } }),
        [],
        "其它会话压缩不向 planner 补发",
    );
});

test("when sent actions were not executed (host recalls the same event, host restart): both the batch newly opened while the planner runs and the one cut into the round are resent with their original keys, resent once more when the round ends, then completed", async (t) => {
    const store = await workspace(t);
    const busy = planner({ status: "running", phase: "running", round: 3 });
    const sentKeys = (actions) => batches(actions).map((action) => action.key);
    // planner 在跑 (用户在和它聊), 没有开着的批次: 新开一批插进这一轮
    await store.emit("task.completed", null, "task.completed:y");
    const event = { id: 6, source: "harness", kind: "Stop", session_id: 42 };
    const [opened] = sentKeys(await decide(store, { event, sessions: [busy] }));
    assert.match(opened, /^batch:[0-9a-f-]+$/);
    assert.deepEqual(sentKeys(await decide(store, { event, sessions: [busy] })), [opened], "同一事件重调: 原 key 再发");
    // 这一轮还在跑时一次派发失败: 插进这一轮, 用自己的 key; 重调时两次都再发
    await store.emit("dispatch.failed", null, "dispatch.failed:x");
    const failed = { id: 7, source: "harness", kind: "Stop", session_id: 41 };
    const [, appended] = sentKeys(await decide(store, { event: failed, sessions: [busy] }));
    assert.match(appended, new RegExp(`^${opened}:`));
    assert.deepEqual(sentKeys(await decide(store, { event: failed, sessions: [busy] })), [opened, appended]);
    // 这一轮结束: 再发一次 (宿主去重, 没送到的这时送到), 批次完成, 触发项不再待处理
    const done = { id: 8, source: "harness", kind: "Stop", session_id: PLANNER };
    assert.deepEqual(sentKeys(await decide(store, { event: done, sessions: [planner({ round: 3 })] })), [
        opened,
        appended,
    ]);
    assert.equal(await store.openReasoning(), null);
    assert.deepEqual(
        sentKeys(await decide(store, { event: { id: 9, source: "timer" }, sessions: [planner({ round: 3 })] })),
        [],
    );
});

test("one decision is one transaction: on a mid-way throw everything it wrote rolls back (the host recall decides again from the original state)", async (t) => {
    const store = await workspace(t);
    await userDecision(store, "补充");
    const handlers = automatorHandlers({ for: () => store });
    const request = {
        event: { id: 1, source: "wake" },
        team: { id: 0, workspace_id: 1, template: "cyber-proactive" },
        sessions: [planner()],
    };
    const realSessions = request.sessions;
    // 这一批送出 (deliverReasoning) 之后, 判定的收尾几步 (逐个读会话快照) 抛错
    const deliver = Store.prototype.deliverReasoning;
    let delivered = false;
    Store.prototype.deliverReasoning = async function (...args) {
        const result = await deliver.apply(this, args);
        delivered = true;
        return result;
    };
    t.after(() => {
        Store.prototype.deliverReasoning = deliver;
    });
    request.sessions = new Proxy(realSessions, {
        get(target, prop, receiver) {
            if (delivered && prop === Symbol.iterator) throw new Error("宿主的快照坏了");
            return Reflect.get(target, prop, receiver);
        },
    });
    const before = (await store._get("SELECT COUNT(*) n FROM reasoning_batches WHERE workspace_id=$ws")).n;
    await store.emit("task.completed", null, "task.completed:z");
    await assert.rejects(async () => await handlers.wake({}, request), /快照坏了/);
    assert.equal(
        (await store._get("SELECT COUNT(*) n FROM reasoning_batches WHERE workspace_id=$ws")).n,
        before,
        "批次没留下",
    );
    assert.equal((await store.pendingTriggers()).length, 2, "触发项还在等");
    request.sessions = realSessions;
    const { actions } = await handlers.wake({}, request);
    assert.equal(batches(actions).length, 1, "重调时照常送出");
});

test("continuation after a retry: until the session finishes a new round every decision resends with the original key; not resent once the session finishes a round", async (t) => {
    const store = await workspace(t);
    const EXEC = 41;
    const { taskID, dispatchID } = await plan(store, "甲");
    const label = (await store.dispatchByID(dispatchID)).label;
    assert.deepEqual(keys(await decide(store, { event: { id: 3, source: "wake" }, sessions: [planner()] })), [
        `start_session ${label}`,
    ]);
    await store.db.query(`UPDATE dispatches SET session_id=${EXEC} WHERE node_id='${dispatchID}'`);
    const exec = (patch) => ({
        label,
        session_id: EXEC,
        role: "motive:cp-assignee",
        status: "running",
        phase: "running",
        round: 1,
        stop_reason: "",
        ...patch,
    });
    await store.failDispatch(dispatchID, "Upstream error exhausted");
    const stopped = exec({ status: "stopped", phase: "none", round: 1, end_reason: "api_error", stop_reason: "" });
    await store.retryTask(taskID, { reason: "重新跑" });
    const resumed = await decide(store, { event: { id: 6, source: "wake" }, sessions: [planner(), stopped] });
    const resumeKey = `resume:${label}:${(await store.dispatchByID(dispatchID)).run}`;
    const mine = resumed.filter((action) => action.label === label);
    assert.deepEqual(keys(mine), [`send ${label} ${resumeKey}`]);
    const text = mine[0].text;
    // send 没送达时, 之后的巡检都按原 key 原文再发
    for (const event of [
        { id: 8, source: "timer" },
        { id: 9, source: "timer" },
    ]) {
        const actions = (await decide(store, { event, sessions: [planner(), stopped] })).filter(
            (a) => a.label !== "planner",
        );
        assert.deepEqual(keys(actions), [`send ${label} ${resumeKey}`]);
        assert.equal(actions[0].text, text);
    }
    // 会话跑起来了 (接续生效): 不再发接续
    const ran = exec({ status: "running", phase: "running", round: 2 });
    assert.deepEqual(
        (await decide(store, { event: { id: 11, source: "timer" }, sessions: [planner(), ran] })).filter(
            (a) => a.label !== "planner",
        ),
        [],
    );
});

test("paused dispatch reconciles mechanically: stops a live session, stays silent once stopped, and resumes nudging once status returns to running", async (t) => {
    const store = await workspace(t);
    const [a, b] = [await plan(store, "甲"), await plan(store, "乙")];
    const [keyA, keyB] = await Array.fromAsync(
        [a, b],
        async (item) => (await store.dispatchByID(item.dispatchID)).label,
    );
    for (const item of [a, b]) await store.startRun(item.dispatchID);
    await store.pauseDispatch(a.dispatchID);
    const work = (key, id, patch = {}) => ({
        label: key,
        session_id: id,
        role: "motive:cp-assignee",
        status: "stopped",
        phase: "none",
        round: 1,
        end_reason: "natural",
        stop_reason: "",
        ...patch,
    });
    const naturalStop = (id, session) => ({
        id,
        source: "harness",
        kind: "Stop",
        session_id: session,
        payload: { stop_hook_active: false },
    });
    const of = (actions, key) => keys(actions.filter((action) => action.label === key || action.key === key));

    // Paused dispatch with a live session: Automator mechanically stops the session.
    assert.deepEqual(
        of(
            await decide(store, {
                event: { id: 2, source: "timer" },
                sessions: [planner(), work(keyA, 41, { status: "running", phase: "running" }), work(keyB, 42)],
            }),
            keyA,
        ),
        [`stop_session ${keyA}`],
        "paused dispatch stops a still-running execution session",
    );

    // Paused dispatch with a stopped session: converged, zero actions on timer or Stop.
    const sessions = [planner(), work(keyA, 41, { stop_reason: "stop" }), work(keyB, 42)];
    assert.deepEqual(
        of(await decide(store, { event: { id: 3, source: "timer" }, sessions }), keyA),
        [],
        "timer keeps paused dispatch silent",
    );
    assert.deepEqual(
        of(await decide(store, { event: naturalStop(4, 41), sessions }), keyA),
        [],
        "own Stop keeps paused dispatch silent (not failed, not canceled, not nudged)",
    );
    assert.equal((await store.dispatchByID(a.dispatchID)).status, "paused");
    assert.deepEqual(of(await decide(store, { event: naturalStop(5, 42), sessions }), keyB), [
        `send ${keyB} nudge:${keyB}:1`,
    ]);

    // Once resumed to running, Automator mechanically resumes care if it stops without a receipt.
    await store.resumeFromInput(a.dispatchID);
    assert.deepEqual(
        of(
            await decide(store, {
                event: naturalStop(6, 41),
                sessions: [planner(), work(keyA, 41, { round: 2 }), work(keyB, 42)],
            }),
            keyA,
        ),
        [`send ${keyA} nudge:${keyA}:2`],
    );
});

test("subscription: the planner is pushed the events themselves and the cursor advances on delivery; the cursor-only first round gets no events cut in, and events it did not read are pushed as usual afterwards", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    await createGoal(store, "目标", { remark: "- X 为真" });
    const [start] = await decide(store, { event: { source: "wake" }, sessions: [] });
    assert.equal(start.type, "start_session");
    assert.deepEqual(
        [eventIn(start.input, "planner.events").last_read, eventIn(start.input, "planner.events").head],
        [0, await store.eventHead()],
        "首轮只给游标",
    );
    await userDecision(store, "首轮里补的一句");
    assert.deepEqual(
        await decide(store, {
            event: { source: "wake" },
            sessions: [planner({ status: "running", phase: "running", round: 1 })],
        }),
        [],
        "只给游标的那一轮不插事件",
    );
    const stop = { source: "harness", kind: "Stop", session_id: PLANNER };
    const [pushed] = await decide(store, { event: stop, sessions: [planner({ round: 1 })] });
    assert.equal(await store.eventCursor(), 0, "首轮没读: 游标不动");
    assert.equal(eventIn(pushed.text, "planner.events"), undefined, "推的不是游标");
    assert.deepEqual(
        eventsIn(pushed.text).map((event) => [event.seq, event.event]),
        (await store.events()).map((event) => [event.seq, event.triggerKind]),
        "游标之后的事件本身, 连同序号",
    );
    await decide(store, { event: stop, sessions: [planner({ round: 2 })] });
    assert.equal(await store.eventCursor(), await store.eventHead(), "送达: 游标前移到这一批的最后一个");

    const received = await store.eventCursor();
    await userDecision(store, "后续补充");
    await eventPage(store, { after: received });
    assert.equal(await store.eventCursor(), received, "别人读不动 planner 的游标");
    await eventPage(store, { after: received, kinds: ["goal.decided"] }, { planner: true });
    assert.equal(await store.eventCursor(), received, "按种类筛着读不算读到了这一段");
    await eventPage(store, { after: received }, { planner: true });
    assert.equal(await store.eventCursor(), await store.eventHead(), "planner 从游标往后读到的, 游标随之前移");
    await decide(store, { event: stop, sessions: [planner({ round: 3 })] });
    assert.deepEqual(
        await decide(store, { event: { source: "timer" }, sessions: [planner({ round: 3 })] }),
        [],
        "读过的不再推",
    );
});
