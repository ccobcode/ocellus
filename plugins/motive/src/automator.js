// motive:automator: 按库内目标, 任务与派发期望态与宿主会话快照机械对账 (动作按标签与 key 幂等).
import {
    batchText,
    consolidationPrompt,
    continueText,
    continueDispatchText,
    findingWritePrompt,
    nudgeText,
    plannerCompactedInput,
    plannerInput,
    retryPlannerText,
    push,
    sendText,
    resumeText,
    retryText,
    residentCompactedText,
    residentDispatchText,
    dispatchInput,
    taskOutcomeNotice,
    wrapUpText,
} from "./messages.js";
import { roleName, roles } from "./roles.js";
import { RETRY_BACKOFF } from "./store-tasks.js";
import { writingLabel } from "./store-goals.js";
import { AUTOMATOR_ACTOR, GOAL_TERMINAL, TASK_TERMINAL, now, roundsEnded } from "./model.js";
import { isResident, executes } from "./templates.js";
import { toModel } from "./codes.js";
import { both } from "./i18n.js";
import { filterSerial, findSerial, someSerial } from "./serial.js";

/** 产物与用户事件立即投递. */
export async function wakesPlanner(store, trigger) {
    if (await store.lateOutcome(trigger)) return false;
    switch (trigger.triggerKind) {
        case "host.surveyed":
        case "survey.batch":
        case "probe.finished":
        case "artifacts.recorded":
        case "knowledge.created":
        case "knowledge.refuted":
        case "knowledge.superseded":
        case "finding.created":
        case "finding.refuted":
        case "resource.created":
        case "hypothesis.changed":
        case "task.submitted":
        case "task.abandoned":
        case "dispatch.failed":
        case "goal.created":
        case "goal.decided":
        case "resource.changed":
            return true;
        case "task.completed":
            return trigger.payload?.task_by !== "automator";
        default:
            return false;
    }
}
/** 执行会话自主停止却未提交时的催办上限 (超限后派发判失败; restart 中断不计入). */
const MAX_NUDGES = 3;
/** 仅交产物未交回执时的接续次数上限 (超限判失败提示拆分任务). */
const MAX_CONTINUATIONS = 10;
/** 宿主重启导致的中断: 自动续跑且不计入催办次数. */
const imposedStop = (session) => session?.end_reason === "restart";
/** planner 正常结束原因集合; 其余原因按退避续跑. */
const PLANNER_DONE = new Set(["natural", "stop"]);
const LIVE_SESSION = new Set(["running", "idle"]);

export const AUTOMATOR = {
    id: "automator",
    name: both("Blackboard Team", "黑板协作团队"),
    description: both(
        "Coordinates multi-role planning, execution, review, and shared blackboard knowledge for workspace goals and tasks",
        "围绕工作空间的目标与任务分工规划, 执行, 审查并沉淀共享黑板知识",
    ),
    // 动态读取注册表以响应模板热更新.
    get roles() {
        return roles().map((role) => roleName(role.name));
    },
    team: true,
    rules: [
        { name: "session-started", on: { hook: "SessionStart" } },
        { name: "planner-compacted", on: { hook: "PostCompact" } },
        { name: "session-done", on: { hook: "Stop" } },
        { name: "session-failed", on: { hook: "StopFailure" } },
        { name: "wake", on: { wake: true } },
        { name: "watchdog", on: { every: 60 } },
        { name: "session-interrupted", on: { domain: "session.interrupted" } },
        { name: "session-input", on: { domain: "session.input" } },
        { name: "drop-state", on: { domain: "workspace.deleted" } },
        { name: "session-purged", on: { domain: "session.purged" } },
    ],
};

const send = (label, text, key) => ({ type: "send", label, text, ...(key ? { key } : {}) });
const stop = (label) => ({ type: "stop_session", label });
const startDispatchSession = async (store, dispatch, withInput) => ({
    type: "start_session",
    label: dispatch.label,
    role: roleName(dispatch.role),
    title: (await store.taskByID(dispatch.taskID))?.subject ?? dispatch.nodeID,
    ...(withInput ? { input: await dispatchInput(store, dispatch) } : {}),
});
/** 前置任务状态: done 已完成, pending 活跃推进中, dead 终态失败或放弃. */
async function dependencyState(store, task) {
    if (!task) return "dead";
    if (task.status === "completed") return "done";
    const dispatch = await store.dispatchOf(task.nodeID);
    return task.status === "in_progress" && dispatch && (await store.dispatchActive(dispatch)) ? "pending" : "dead";
}
/** 外部会话发起的任务到达终态或失败时, 每种状态按幂等键经 notify_session 回传一次. */
async function notifyCallerAction(store, dispatch) {
    if (!["succeeded", "failed", "abandoned"].includes(dispatch.status)) return [];
    if (dispatch.notifiedStatus === dispatch.status) return [];
    const task = await store.taskByID(dispatch.taskID);
    if (!task || task.sourceKind !== "session" || !(task.sourceSessionID > 0)) return [];
    await store.markDispatchNotified(dispatch.nodeID, dispatch.status);
    return [
        {
            type: "notify_session",
            session_id: task.sourceSessionID,
            key: `task-outcome:${dispatch.nodeID}:${dispatch.run}:${dispatch.status}`,
            text: taskOutcomeNotice(task, dispatch),
        },
    ];
}

/** 单条派发对账: 终态/暂停停会话并按需回传发起方, ready 检查前置后开工, running 照看执行轮次. */
async function dispatchActions(store, dispatch, { event, byLabel, own }) {
    const actions = [];
    const resident = isResident(dispatch.role) ? await store.resident(dispatch.role) : null;
    const label = resident ? resident.label : dispatch.label;
    const session = byLabel.get(label);
    const current = !resident || (await store.residentDispatch(label))?.nodeID === dispatch.nodeID;
    const ownsSession = !resident || resident.dispatchID === dispatch.nodeID;
    const place = { label, current, resident };
    const status = dispatch.status;

    if (status === "abandoned") {
        if (ownsSession && LIVE_SESSION.has(session?.status)) actions.push(stop(label));
        actions.push(...(await notifyCallerAction(store, dispatch)));
        return actions;
    }
    if (status === "succeeded") {
        if (executes(dispatch.role) && ownsSession && LIVE_SESSION.has(session?.status)) actions.push(stop(label));
        actions.push(...(await notifyCallerAction(store, dispatch)));
        return actions;
    }
    if (status === "paused") {
        if (ownsSession && LIVE_SESSION.has(session?.status)) actions.push(stop(label));
        await store.clearDispatchRetry(dispatch.nodeID);
        return actions;
    }
    if (status === "failed") {
        actions.push(...(await notifyCallerAction(store, dispatch)));
        return actions;
    }
    if (status === "ready") {
        actions.push(...(await startDispatch(store, dispatch, session, place)));
        return actions;
    }
    if (status === "running" && current) {
        actions.push(...(await careSession(store, dispatch, session, { event, own, ...place })));
        const after = await store.dispatchByID(dispatch.nodeID);
        if (after && after.status !== "running") actions.push(...(await notifyCallerAction(store, after)));
    }
    return actions;
}

/** 启动 ready 派发: 校验目标活跃与前置完成, 原会话已删时替换重派, 否则新建或续跑会话. */
async function startDispatch(store, dispatch, session, place = {}) {
    if (dispatch.goalID) {
        const goal = await store.goalByID(dispatch.goalID);
        if (goal?.status !== "open" || (await store.goalWrappingUp(dispatch.goalID))) return [];
    }
    const dependencies = await Array.fromAsync(
        await store.taskDependencies(dispatch.taskID),
        async (id) => await store.taskByID(id),
    );
    const stuck = await findSerial(
        dependencies,
        async (dependency) => (await dependencyState(store, dependency)) === "dead",
    );
    if (stuck) {
        await store.failDispatch(
            dispatch.nodeID,
            `Prerequisite task ${stuck?.nodeID} (${stuck?.subject}) is incomplete`,
        );
        return await notifyCallerAction(store, await store.dispatchByID(dispatch.nodeID));
    }
    if (await someSerial(dependencies, async (dependency) => (await dependencyState(store, dependency)) !== "done"))
        return [];
    if (place.resident) return await startResidentDispatch(store, dispatch, session, place);
    if (session?.status === "deleted") {
        const nextID = await store.replaceDispatch(
            dispatch.nodeID,
            "The execution session was deleted. Task dispatched again.",
            AUTOMATOR_ACTOR,
        );
        const next = await store.dispatchByID(nextID);
        return await startDispatch(store, next, null, { label: next.label, current: true, resident: null });
    }
    if (dispatch.status !== "running") {
        // 任务并发门控: 达到工作空间上限时留在 ready 等待空位.
        if (await store.taskConcurrencyReached()) return [];
        await store.startRun(dispatch.nodeID);
    }
    const current = await store.dispatchByID(dispatch.nodeID);
    if (!session) return [await startDispatchSession(store, current, true)];
    const key = `resume:${current.label}:${current.run}`;
    const sent = await store.dispatchRetry(dispatch.nodeID);
    const text = sent?.sentKey === key ? sent.sentText : resumeText(current);
    await store.clearDispatchRemark(dispatch.nodeID);
    return [await continuation(store, current, session, text, key)];
}

/** 启动常驻专家派发 (pinned: true): 专家串行执行, 仅在空闲且会话 stopped 时派发. */
async function startResidentDispatch(store, dispatch, session, { label, resident }) {
    const busy = await store.residentDispatch(label);
    if (busy && busy.nodeID !== dispatch.nodeID) return [];
    if (session && session.status !== "stopped") return [];
    if (dispatch.status !== "running") await store.startRun(dispatch.nodeID);
    await store.assignResident(resident, dispatch.nodeID, session?.session_id ?? null);
    const current = await store.dispatchByID(dispatch.nodeID);
    if (!session) {
        return [
            {
                type: "start_session",
                label,
                role: roleName(current.role),
                pinned: true,
                title: (await store.resident(current.role)).role,
                input: await residentDispatchText(store, current),
            },
        ];
    }
    const key = `${current.label}:${current.run}`;
    const sent = await store.dispatchRetry(dispatch.nodeID);
    const lead = current.run > 1 || current.remark ? resumeText(current) : "";
    const text = sent?.sentKey === key ? sent.sentText : await residentDispatchText(store, current, lead);
    await store.clearDispatchRemark(dispatch.nodeID);
    return [await continuation(store, current, session, text, key)];
}

async function continuation(store, dispatch, session, text, key, original = text) {
    await store.recordSent(dispatch.nodeID, roundsEnded(session), original, key);
    return send(session.label, text, key);
}

async function careSession(store, dispatch, session, { event, own, label = dispatch.label, resident = null }) {
    if (dispatch.status !== "running" || !session) return [];
    if (session.status === "deleted") {
        await store.failDispatch(dispatch.nodeID, "The execution session was deleted");
        return [];
    }
    const wrapUp =
        dispatch.goalID && (await store.goalWrappingUp(dispatch.goalID))
            ? [send(label, wrapUpText(dispatch), `wrap-up:${dispatch.label}`)]
            : [];
    return [...wrapUp, ...(await careRound(store, dispatch, session, { event, own, label, resident }))];
}

/** 照看停止态执行轮次: 上游错误按退避重试, restart 自动续跑, 未交回执则接续或催办直至超限判失败. */
async function careRound(store, dispatch, session, { event, own, label = dispatch.label, resident = null }) {
    const tag = resident ? `${label}/${dispatch.label}` : label;
    const rounds = roundsEnded(session);
    if (session.status === "running") return [];
    if (own(session) && event.payload?.background_tasks?.some((task) => task.type === "shell")) return [];
    const sent = await store.dispatchRetry(dispatch.nodeID);
    if (sent?.sentKey && rounds <= sent.sentRound) {
        return [await continuation(store, dispatch, session, sent.sentText, sent.sentKey)];
    }
    if (own(session) && event.kind === "StopFailure") {
        const failure = await store.recordDispatchFailure(dispatch.nodeID, rounds, event.payload?.error_details);
        if (failure.exhausted) {
            await store.failDispatch(
                dispatch.nodeID,
                `The execution session failed for ${failure.attempts} consecutive rounds due to an upstream error: ${failure.error}`,
            );
            return [];
        }
    }
    const retry = await store.dispatchRetry(dispatch.nodeID);
    if (retry?.attempts && retry.failedRound >= rounds) {
        if (retry.nextRetryAt === null || retry.nextRetryAt <= now())
            return [
                await continuation(
                    store,
                    dispatch,
                    session,
                    retryText(dispatch, retry),
                    `retry:${tag}:${retry.attempts}`,
                ),
            ];
        return [];
    }
    if (session.status !== "stopped") return [];
    const last = await store.submissionForDispatch(dispatch.nodeID);
    const key = `nudge:${tag}:${rounds}`;
    if (imposedStop(session)) {
        const text = last?.status === "running" ? continueDispatchText(dispatch) : nudgeText(dispatch);
        return [await continuation(store, dispatch, session, text, key)];
    }
    if (last?.status === "running" && !retry?.nudges) {
        if ((await store.productSubmissions(dispatch.nodeID)) > MAX_CONTINUATIONS) {
            await store.failDispatch(
                dispatch.nodeID,
                `The task is still incomplete after ${MAX_CONTINUATIONS} continuations and needs to be split into smaller tasks`,
            );
            return [];
        }
        await store.recordNudge(dispatch.nodeID, rounds);
        return [
            await continuation(
                store,
                dispatch,
                session,
                continueDispatchText(dispatch),
                `continue:${tag}:${last.submissionID}`,
            ),
        ];
    }
    if ((await store.recordNudge(dispatch.nodeID, rounds)) > MAX_NUDGES) {
        await store.failDispatch(
            dispatch.nodeID,
            `The execution session has not submitted the task after ${MAX_NUDGES} reminders`,
        );
        return [];
    }
    return [await continuation(store, dispatch, session, nudgeText(dispatch), key)];
}

/**
 * 单次对账入口: 会话对账 -> planner 批次与重试 -> 派发对账 -> 启停 planner 与推送批次 ->
 * 知识整合 -> 发现成稿 -> 孤儿会话清理 -> 会话置顶/状态与重试计划同步.
 */
export async function decide(store, request = {}) {
    const { event = {}, sessions = [] } = request;
    const actions = [];
    const byLabel = new Map(sessions.map((session) => [session.label, session]));
    const own = (session) =>
        Boolean(session) && event.source === "harness" && Number(event.session_id) === Number(session.session_id);

    await store.reconcileSessions(sessions);
    let planner = await store.currentPlanner();
    if (planner && byLabel.get(planner.label)?.status === "deleted") planner = await store.addPlanner(sessions);
    const p = planner ? byLabel.get(planner.label) : null;
    const endedRounds = roundsEnded(p);
    if (p && p.status !== "running" && endedRounds > 0) {
        if (PLANNER_DONE.has(p.end_reason)) await store.resetPlannerRetries(planner.label);
        else {
            const before = planner.exhaustedAt;
            const error = own(p) && event.kind === "StopFailure" ? String(event.payload?.error_details ?? "") : "";
            const after = await store.recordPlannerFailure(planner.label, endedRounds, error);
            if (after?.exhaustedAt && !before)
                console.error(
                    `planner ${planner.label} failed to end normally ${after.retries} rounds in a row, retrying every 30 minutes: ${after.lastError || p.end_reason}`,
                );
        }
        planner = await store.currentPlanner();
    }
    const failing =
        p &&
        p.status !== "running" &&
        endedRounds > 0 &&
        !PLANNER_DONE.has(p.end_reason) &&
        planner.failedRound === endedRounds;
    const due = failing && (planner.nextRetryAt === null || planner.nextRetryAt <= now());

    const batch = await store.openReasoning();
    if (batch && batch.plannerLabel !== planner?.label) await store.cancelReasoning(batch.batchID);
    else if (batch && p) {
        for (const range of await store.batchSends(batch.batchID))
            actions.push(send(planner.label, await sendText(store, batch, range), range.key));
        if (p.status !== "running" && endedRounds > batch.sentRounds) {
            if (due) {
                actions.push(send(planner.label, await continueText(store), `batch:${batch.batchID}:${endedRounds}`));
            } else if (!failing) await store.completeReasoning(batch.batchID);
        }
    } else if (!batch && p && p.status !== "running" && endedRounds > 0 && due) {
        actions.push(
            send(planner.label, await retryPlannerText(store, planner), `retry:${planner.label}:${endedRounds}`),
        );
    }

    // 常驻会话已删时切换下一代并替换进行中/暂停中的派发.
    for (const resident of await store.residents()) {
        if (byLabel.get(resident.label)?.status !== "deleted") continue;
        const current = await store.residentDispatch(resident.label);
        await store.nextResident(resident.role);
        if (current && ["running", "paused"].includes(current.status))
            await store.replaceDispatch(
                current.nodeID,
                "The resident session was deleted. Task dispatched again.",
                AUTOMATOR_ACTOR,
            );
    }

    for (const dispatch of await store.teamDispatches()) {
        actions.push(...(await dispatchActions(store, dispatch, { event, byLabel, own })));
    }

    const openGoals = await store.goals(true);
    const externalDispatches = await store.activeExternalDispatches();
    if (!p && (openGoals.length || externalDispatches.length)) {
        planner ??= await store.addPlanner(sessions);
        if ((await store.openReasoning())?.plannerLabel !== planner.label)
            await store.deliverReasoning({ plannerLabel: planner.label, kind: "start", sentRounds: 0 });
        actions.push({
            type: "start_session",
            label: planner.label,
            role: roleName(await store.slotRole("planner")),
            pinned: true,
            title: "Planner",
            input: await plannerInput(store),
        });
    }

    if (p && !failing && (await batchDue(store))) {
        const open = await store.openReasoning();
        if (!open) {
            const next = await store.deliverReasoning({
                plannerLabel: planner.label,
                kind: "send",
                sentRounds: endedRounds,
                viaSend: true,
            });
            if (next) actions.push(send(planner.label, await sendText(store, next, next), `batch:${next.batchID}`));
        } else if (open.kind === "send" && p.status === "running" && open.plannerLabel === planner.label) {
            const added = await store.appendReasoning(open.batchID);
            if (added.length)
                actions.push(
                    send(
                        planner.label,
                        await batchText(store, { fromSeq: added[0].seq - 1, toSeq: added.at(-1).seq }),
                        added[0].sendKey,
                    ),
                );
        }
    }
    return [
        ...actions,
        ...(await consolidationActions(store, byLabel)),
        ...(await writingActions(store, byLabel)),
        ...(await orphanSessionActions(store, sessions)),
        ...(await sessionMetaActions(store, sessions)),
        ...(await retryPlanActions(store, sessions)),
    ];
}

/** 停止已删除任务 (node_remove) 残留的活跃派发会话. */
async function orphanSessionActions(store, sessions) {
    return (
        await filterSerial(
            sessions,
            async (session) =>
                /^task:/.test(String(session?.label ?? "")) &&
                LIVE_SESSION.has(session.status) &&
                !(await store.dispatchOfLabel(String(session.label))),
        )
    ).map((session) => stop(String(session.label)));
}

async function consolidationActions(store, byLabel) {
    const next = await store.nextConsolidation(byLabel);
    if (!next) return [];
    const goal = await store.goalByID(next.goalID);
    return [
        {
            type: "start_session",
            label: next.label,
            role: roleName(await store.slotRole("curator")),
            title: `Consolidation: ${goal.text}`,
            input: push("knowledge.consolidation", "Consolidate knowledge", {
                goal: `@{goal:${next.goalID}}`,
                body_markdown: await consolidationPrompt(store, next.goalID),
            }),
        },
    ];
}

const WRITING_LABEL = /^write:(.+?)(?::\d+)?$/;

/** 漏洞成稿对账: 停止已删或已离开草稿态 (成稿或人工定论) 漏洞的成稿会话, 为归属本团队的草稿漏洞派发并照看 writer 会话. */
async function writingActions(store, byLabel) {
    const actions = [];
    for (const session of byLabel.values()) {
        const label = String(session?.label ?? "");
        if (!LIVE_SESSION.has(session?.status) || !label.startsWith("write:")) continue;
        const rest = label.slice("write:".length);
        const candidates = [rest, WRITING_LABEL.exec(label)?.[1]].filter(Boolean);
        const drafting = async (id) => {
            const node = await store.nodeByID(id);
            return node?.nodeType === "finding" && node.status === "draft";
        };
        if (!(await someSerial(candidates, drafting))) actions.push(stop(label));
    }
    const writerRole = await store.slotRole("writer");
    if (!writerRole) return actions;
    const drafts = await store.claimDraftFindings();
    for (const finding of drafts) {
        let round = 1;
        while (round <= MAX_NUDGES && byLabel.get(writingLabel(finding.nodeID, round))?.status === "deleted") {
            round++;
        }
        if (round > MAX_NUDGES) continue;
        const label = writingLabel(finding.nodeID, round);
        const session = byLabel.get(label);
        if (!session) {
            actions.push({
                type: "start_session",
                label,
                role: roleName(writerRole),
                title: `Finding: ${finding.title || finding.summary || finding.nodeID}`,
                input: await findingWritePrompt(store, finding),
            });
            continue;
        }
        if (session.status !== "stopped") continue;
        if (["stop", "retired", "shutdown"].includes(session.end_reason)) continue;
        const ended = roundsEnded(session);
        const ocellusID = Number(finding.ocellusId ?? finding.detailRef?.id ?? 0) || null;
        const targetHint = ocellusID ? `id "${ocellusID}"` : `@{finding:${finding.nodeID}}`;
        if (imposedStop(session)) {
            actions.push(
                send(
                    label,
                    `The host restarted before the draft was finalized. Verify the evidence for @{finding:${finding.nodeID}} and call ocellus__finding_update(${targetHint}, status: "confirmed" | "false_positive").`,
                    `write:${label}:restart:${ended}`,
                ),
            );
            continue;
        }
        if (ended <= MAX_NUDGES) {
            actions.push(
                send(
                    label,
                    `Finding @{finding:${finding.nodeID}} is still in draft status. Verify its evidence and call ocellus__finding_update(${targetHint}) with status "confirmed" or "false_positive".`,
                    `write:${label}:nudge:${ended}`,
                ),
            );
        }
    }
    return actions;
}

/** 同步团队会话的 pinned (仅当前 planner 与当代常驻专家) 与 attention (paused/failed), 仅与快照不同时发 set_session. */
async function sessionMetaActions(store, sessions) {
    const planner = await store.currentPlanner();
    const residentLabels = new Set((await store.residents()).map((item) => item.label));
    const actions = [];
    for (const session of sessions) {
        if (session.status === "deleted") continue;
        const label = String(session.label ?? "");
        const desiredPinned = label === planner?.label || residentLabels.has(label);
        const dispatch = await store.dispatchForSessionLabel(label);
        const desiredAttention =
            dispatch?.status === "paused" ? "paused" : dispatch?.status === "failed" ? "failed" : "";
        const needPin = desiredPinned !== Boolean(session.pinned);
        const needAttention = desiredAttention !== String(session.attention ?? "");
        if (!needPin && !needAttention) continue;
        actions.push({
            type: "set_session",
            label,
            ...(needPin ? { pinned: desiredPinned } : {}),
            ...(needAttention ? { attention: desiredAttention } : {}),
        });
    }
    return actions;
}

/** 上报 planner 与执行会话的重试计划 (set_retry): 正常结束或退避清空时清除, 仅与快照不同时发出. */
async function retryPlanActions(store, sessions) {
    const planner = await store.currentPlanner();
    return (
        await Array.fromAsync(sessions, async (session) => {
            if (session.status === "deleted") return [];
            let plan = null;
            if (session.label === planner?.label && planner.retries > 0) {
                plan = {
                    attempt: planner.retries,
                    max: RETRY_BACKOFF.length,
                    next_at: new Date(planner.nextRetryAt * 1000).toISOString(),
                };
            } else {
                const dispatch = await store.dispatchForSessionLabel(session.label);
                const retry = dispatch?.status === "running" ? await store.dispatchRetry(dispatch.nodeID) : null;
                if (retry?.attempts > 0 && retry.nextRetryAt !== null) {
                    plan = {
                        attempt: retry.attempts,
                        max: RETRY_BACKOFF.length,
                        next_at: new Date(retry.nextRetryAt * 1000).toISOString(),
                    };
                }
            }
            return samePlan(plan, session.retry_plan) ? [] : [{ type: "set_retry", label: session.label, ...plan }];
        })
    ).flat();
}
const samePlan = (a, b) =>
    !a || !b
        ? !a === !b
        : a.attempt === b.attempt && a.max === b.max && Date.parse(a.next_at) === Date.parse(b.next_at);

async function batchDue(store) {
    return await someSerial(await store.pendingTriggers(), async (trigger) => await wakesPlanner(store, trigger));
}

async function compacted(store, request) {
    const actions = await decide(store, request);
    const planner = await store.currentPlanner();
    const session = planner && request.sessions?.find((item) => item.label === planner.label);
    const mine = session && Number(request.event?.session_id) === Number(session.session_id);
    const squeezed = request.sessions?.find((item) => Number(item.session_id) === Number(request.event?.session_id));
    const resident = squeezed ? await store.residentByLabel(squeezed.label) : null;
    const current = resident ? await store.residentDispatch(resident.label) : null;
    return [
        ...(current
            ? [
                  send(
                      resident.label,
                      await residentCompactedText(store, current),
                      `compact:${resident.label}:event:${request.event.id}`,
                  ),
              ]
            : []),
        ...(mine
            ? [
                  send(
                      planner.label,
                      await plannerCompactedInput(store),
                      `compact:${planner.label}:event:${request.event.id}`,
                  ),
              ]
            : []),
        ...actions,
    ];
}

/** 将发往会话正文中的内部 id 替换为短编号. */
async function forSession(store, action) {
    if (action.type === "send" || action.type === "notify_session")
        return { ...action, text: await toModel(store, action.text) };
    if (action.type === "start_session" && action.input)
        return { ...action, input: await toModel(store, action.input) };
    return action;
}

/** 控制台手动中断团队顶层会话 (session.interrupted): 关联派发转 paused, 随后对账标注 attention="paused". */
async function onSessionInterrupted(store, request) {
    const label = String(request.event?.payload?.label ?? "");
    const dispatch = label ? await store.dispatchForSessionLabel(label) : null;
    if (dispatch && ["ready", "running"].includes(dispatch.status)) {
        await store.pauseDispatch(dispatch.nodeID);
    }
    return await decide(store, request);
}

/** 控制台向团队顶层会话发送输入或重试 (session.input): 关联的 paused/failed 派发回到 running, 随后清 attention. */
async function onSessionInput(store, request) {
    const label = String(request.event?.payload?.label ?? "");
    const dispatch = label ? await store.dispatchForSessionLabel(label) : null;
    if (dispatch && ["paused", "failed"].includes(dispatch.status)) {
        await store.resumeFromInput(dispatch.nodeID);
    }
    return await decide(store, request);
}

/** 规则处理器工厂: 宿主经 automator.invoke 按规则名调用, 在事务内执行并将输出转短编号. */
export function automatorHandlers(stores) {
    const rule = (fn) => async (_ctx, request) => {
        const team = request.team ?? {};
        const store = stores.for(team.workspace_id).forTeam(team.id, team.template);
        const actions = await store._transaction(async () => {
            const regular = await fn(store, request);
            return await Array.fromAsync(regular, async (action) => await forSession(store, action));
        });
        return { actions };
    };
    return {
        "session-started": rule(decide),
        "planner-compacted": rule(compacted),
        "session-done": rule(decide),
        "session-failed": rule(decide),
        wake: rule(decide),
        watchdog: rule(decide),
        "session-interrupted": rule(onSessionInterrupted),
        "session-input": rule(onSessionInput),
        async "session-purged"(_ctx, request) {
            const store = stores.existing(request.team?.workspace_id ?? request.event?.payload?.workspace_id);
            const id = Number(request.event?.payload?.session_id) || 0;
            if (store && id > 0) await store.forgetSession(id);
            return null;
        },
        async "drop-state"(_ctx, request) {
            const id = Number(request.event?.payload?.workspace_id ?? request.team?.workspace_id ?? 0);
            const rows = id > 0 ? await stores.drop(id) : 0;
            if (rows) console.error(`workspace ${id} deleted, ${rows} rows removed`);
            return null;
        },
    };
}
