// planner 规划工具: 跨团队目标委派与收尾, 假设, 任务创建/账本/重试/撤回.
import { AUTOMATOR } from "../automator.js";
import { registry } from "../templates.js";
import {
    knowledgeRefs,
    json,
    nodeID,
    nodeIDs,
    oneLine,
    persistedIDs,
    plannerScope,
    selfTeamTemplates,
    toolScope,
    truncate,
    withNotes,
} from "./scope.js";
import { filterSerial } from "../serial.js";

/** 写任务工具返回带 wake 信号, 促使宿主在本次调用返回后立即唤醒 Automator. */
const woke = (output) => ({ output, wake: AUTOMATOR.id });

const MAX_HYPOTHESES = 20;
const executingRoleEnum = () => registry().allExecutingRoles();

function goalStateText(goal) {
    if (goal.status === "met") return "has been met";
    if (goal.status === "abandoned") return "was abandoned";
    return goal.finished ? "was closed by the planner" : `has status ${goal.status}`;
}
/** 校验任务绑定的目标必须为本团队活跃未收尾目标. */
export async function servedGoal(
    store,
    goalID,
    refused = (goal) => `${goal}. No further tasks may be created for this goal.`,
) {
    if (!goalID) throw new Error("goal_id is required and must identify an active goal served by the task");
    const goal = await store.goalByID(goalID);
    if (!goal) throw new Error(await store.missingText(goalID, "goal"));
    if (!(await store.goals(true)).some((item) => item.nodeID === goal.nodeID))
        throw new Error(await refused(`${await store.labelOf(goal.nodeID)} ${goalStateText(goal)}`));
    return goal;
}

const TASK_PROPERTIES = {
    asset_refs: { ...nodeIDs, description: "Optional IDs of related assets" },
    subject: {
        type: "string",
        minLength: 1,
        description: "Single-line task title naming the subject and the problem to solve",
    },
    summary: {
        type: "string",
        minLength: 1,
        description:
            "Task body delivered to the assignee, including the subject, requested work, expected result and applicable constraints",
    },
    goal_id: { ...nodeID, description: "Goal served by this task" },
    detail: { type: "string", description: "Detailed work description. Defaults to summary." },
    rationale: {
        type: "string",
        description:
            "Reason motivating the task, including the evidence behind it and the question its result can answer",
    },
    role: {
        type: "string",
        get enum() {
            return ["", ...executingRoleEnum()];
        },
        description:
            "Execution role within the current team. Defaults to the current team's executor when omitted. Specify another intra-team role when its function is required.",
    },
    knowledge_refs: {
        ...nodeIDs,
        description: "Optional IDs of existing knowledge records that motivated the task and inform its execution",
    },
    hypothesis_id: {
        ...nodeID,
        description: "Optional hypothesis tested by this task",
    },
    hypothesis_ids: {
        ...nodeIDs,
        maxItems: MAX_HYPOTHESES,
        description:
            "Optional IDs of hypotheses that the same observations can test together, including competing explanations",
    },
    blocked_by: {
        ...nodeIDs,
        description: "Optional prerequisite task IDs. This task starts after those tasks finish.",
    },
};

async function taskFields(store, scope, input) {
    const executors = registry().executingRoles(await store.templateID());
    const role = String(input.role ?? "").trim() || (await store.slotRole("executor"));
    if (!executors.includes(role))
        throw new Error(
            `role must be one of ${executors.join("/")} in the current team. Cross-team delegation uses motive__goal_create.`,
        );
    const goal = await servedGoal(store, input.goal_id);
    const assets = await store.knownAssetRefs(input.asset_refs);
    const refs = await knowledgeRefs(store, persistedIDs(input.knowledge_refs ?? [], "knowledge_refs"));
    const blockedBy = persistedIDs(input.blocked_by ?? [], "blocked_by");
    for (const id of blockedBy)
        if (!(await store.taskByID(id))) throw new Error(await store.missingText(id, "task", "blocked_by"));
    return {
        goal,
        notes: [...refs.notes, ...assets.notes],
        fields: {
            reason: String(input.rationale ?? "").trim(),
            role,
            spec: { role },
            goalID: goal.nodeID,
            assetIDs: assets.ids,
            basisKnowledgeIDs: refs.ids,
            blockedBy,
            createdBy: scope.createdBy,
        },
    };
}

export function planningTools(stores) {
    return [
        {
            name: "goal_create",
            description:
                "Publishes a cross-team goal to another working team in this workspace (optionally linked to an active parent goal).",
            readOnly: false,
            schema: {
                type: "object",
                properties: {
                    team_id: {
                        type: "integer",
                        minimum: 1,
                        description: "Target team ID in this workspace (must be another team, not the current team)",
                    },
                    title: {
                        type: "string",
                        minLength: 1,
                        description: "Clear, verifiable goal title",
                    },
                    remark: { type: "string", description: "Optional goal context or constraints" },
                    parent_goal_id: {
                        ...nodeID,
                        description: "Optional active parent goal ID when delegating a sub-goal",
                    },
                },
                required: ["team_id", "title"],
                additionalProperties: false,
            },
            async call(ctx, input, env) {
                const scope = await plannerScope(stores, env);
                const targetTeam = Number(input.team_id) || 0;
                const currentTeam = scope.store.teamID || 0;
                let myTeam = currentTeam;
                let validTarget = targetTeam > 0 && targetTeam !== currentTeam;
                if (validTarget && typeof ctx?.call === "function") {
                    const listed = await ctx.call("team.list", { self_templates: selfTeamTemplates() });
                    myTeam = Number(listed?.current_team_id) || currentTeam;
                    validTarget = targetTeam !== myTeam && (listed?.teams ?? []).some((item) => item.id === targetTeam);
                }
                if (!validTarget) throw new Error("goal_create targets another team in this workspace");
                const created = await scope.store.createGoal({
                    title: input.title,
                    remark: input.remark ?? "",
                    teamID: targetTeam,
                    sourceTeamID: myTeam,
                    parentGoalID: input.parent_goal_id ?? null,
                    createdBy: scope.createdBy,
                });
                if (typeof ctx?.call === "function") {
                    await ctx.call("automator.wake", { automator: AUTOMATOR.id, team_id: targetTeam });
                }
                const record = await scope.store.goalRecord(created.goalID);
                return json({
                    goal_id: created.goalID,
                    code: created.shortID,
                    team_id: targetTeam,
                    status: "open",
                    goal: record,
                });
            },
        },
        {
            name: "goal_finish",
            description:
                "Marks an active goal as met with a final conclusion summary and supporting knowledge_refs, cascading closure to unfinished dispatches.",
            readOnly: false,
            schema: {
                type: "object",
                properties: {
                    goal_id: { ...nodeID, description: "Active goal ID to mark as met" },
                    summary: {
                        type: "string",
                        minLength: 1,
                        description: "Final conclusion, findings impact and limitations for this goal",
                    },
                    knowledge_refs: {
                        ...nodeIDs,
                        description: "Supporting knowledge record IDs establishing the goal conclusion",
                    },
                },
                required: ["goal_id", "summary"],
                additionalProperties: false,
            },
            async call(ctx, input, env) {
                const scope = await plannerScope(stores, env);
                const goal = await scope.store.goalByID(input.goal_id);
                if (!goal) throw new Error(await scope.store.missingText(input.goal_id, "goal"));
                const label = await scope.store.labelOf(goal.nodeID);
                if (goal.teamID && scope.store.teamID && goal.teamID !== scope.store.teamID) {
                    throw new Error(`${label} belongs to another team`);
                }
                if (goal.status !== "open") {
                    throw new Error(`${label} has already been ${goal.status}. Requested operation: close.`);
                }
                if (goal.finished) {
                    throw new Error(`${label} is already closed`);
                }
                const knowledgeIDs = persistedIDs(input.knowledge_refs ?? [], "knowledge_refs");
                const result = await scope.store.finishGoal(goal.nodeID, {
                    summary: input.summary,
                    knowledgeIDs,
                    createdBy: scope.createdBy,
                });
                const text = withNotes(`${label} is closed. No further tasks may be created.`, result.notes);
                if (typeof ctx?.call === "function") {
                    for (const sid of result.stoppedSessions) {
                        await ctx.call("session.stop", { session_id: sid });
                    }
                    if (result.wakeAll) {
                        await ctx.call("automator.wake", { automator: AUTOMATOR.id });
                    } else {
                        for (const tid of result.wakeTeams) {
                            await ctx.call("automator.wake", { automator: AUTOMATOR.id, team_id: tid });
                        }
                    }
                    return text;
                }
                return woke(text);
            },
        },
        {
            name: "hypothesis_create",
            description:
                "Records one possible explanation for an observation, including a tentative idea. Competing explanations are separate hypotheses that later evidence can distinguish.",
            readOnly: false,
            schema: {
                type: "object",
                properties: {
                    claim: {
                        type: "string",
                        minLength: 1,
                        description: "Scope, proposed mechanism and observable prediction",
                    },
                    reason: {
                        type: "string",
                        description:
                            "Optional reasoning, including observed facts, inferences, unresolved premises and alternative explanations",
                    },
                    asset_refs: { ...nodeIDs, description: "Optional IDs of assets associated with this hypothesis" },
                    refute_if: {
                        type: "string",
                        description:
                            "Optional observation that would refute the hypothesis, preferably one that distinguishes competing explanations",
                    },
                    knowledge_refs: {
                        ...nodeIDs,
                        description: "Optional IDs of existing knowledge records that suggested the hypothesis",
                    },
                },
                required: ["claim"],
                additionalProperties: false,
            },
            async call(_ctx, input, env) {
                const scope = await plannerScope(stores, env);
                const refs = await knowledgeRefs(
                    scope.store,
                    persistedIDs(input.knowledge_refs ?? [], "knowledge_refs"),
                );
                const assets = await scope.store.knownAssetRefs(input.asset_refs);
                refs.notes.push(...assets.notes);
                const existing = await scope.store.hypothesisByClaim(input.claim);
                if (existing) {
                    await scope.store.linkAssets(existing.nodeID, assets.ids, { createdBy: scope.createdBy });
                    return withNotes(
                        `Hypothesis ${existing.nodeID} already records the same claim, "${truncate(oneLine(existing.claim), 240)}" (status: ${existing.status}). No new record was created. Its ID can be referenced in task_create.hypothesis_id for further testing.`,
                        refs.notes,
                    );
                }
                const id = await scope.store.createHypothesis({
                    claim: input.claim,
                    reason: input.reason ?? "",
                    refuteIf: input.refute_if,
                    assetIDs: assets.ids,
                    basisKnowledgeIDs: refs.ids,
                    createdBy: scope.createdBy,
                });
                return withNotes(
                    `Hypothesis ${id} created with status undetermined. Evidence submitted by an assigned task can support or refute it and update its status.`,
                    refs.notes,
                );
            },
        },
        {
            name: "task_create",
            description:
                "Assigns a specific piece of work. The summary identifies its subject, the requested work and the expected result.",
            readOnly: false,
            schema: {
                type: "object",
                properties: TASK_PROPERTIES,
                required: ["goal_id", "subject", "summary"],
                additionalProperties: false,
            },
            async call(_ctx, input, env) {
                const scope = await plannerScope(stores, env);
                const { store } = scope;
                const subject = String(input.subject ?? "").trim();
                const { goal, notes, fields } = await taskFields(store, scope, input);
                const summary = String(input.summary ?? "").trim();
                if (!subject || !summary) throw new Error("subject and summary are required");
                const action = String(input.detail ?? "").trim() || summary;
                const hypothesisIDs = persistedIDs(
                    [...(input.hypothesis_id ? [input.hypothesis_id] : []), ...(input.hypothesis_ids ?? [])],
                    "hypothesis_ids",
                );
                if (hypothesisIDs.length > MAX_HYPOTHESES)
                    throw new Error(
                        `A task may investigate at most ${MAX_HYPOTHESES} hypotheses. Additional hypotheses require separate tasks.`,
                    );
                for (const id of hypothesisIDs)
                    if (!(await store.hypothesisByID(id))) throw new Error(await store.missingText(id, "hypothesis"));
                const receipt = await store.createTaskWithDispatch({
                    ...fields,
                    subject,
                    action,
                    spec: fields.spec,
                    hypothesisIDs,
                    summary,
                });
                const dispatch = await store.dispatchByID(receipt.dispatchID);
                const output = json({
                    task_id: receipt.taskID,
                    dispatch_id: receipt.dispatchID,
                    label: dispatch.label,
                    task_key: dispatch.label,
                    goal_id: goal.nodeID,
                    title: subject,
                    status: (await store.taskByID(receipt.taskID)).status,
                    dispatch_status: dispatch.status,
                    duplicate: receipt.duplicate,
                    ...(receipt.duplicate || receipt.redispatched
                        ? { note: await sameSubjectNote(store, receipt) }
                        : {}),
                    ...(notes.length ? { notes } : {}),
                });
                return receipt.duplicate ? output : woke(output);
            },
        },
        {
            name: "task_hands",
            description: "Lists active assignments and the people or roles working on them.",
            readOnly: true,
            schema: {
                type: "object",
                properties: { task_id: { ...nodeID, description: "Optional ID to limit results to one task" } },
                additionalProperties: false,
            },
            async call(_ctx, input, env) {
                const { store } = await toolScope(stores, env);
                const active = await filterSerial(
                    await store.dispatches(),
                    async (item) =>
                        (await store.dispatchActive(item)) && (!input.task_id || item.taskID === input.task_id),
                );
                if (!active.length) return "No tasks are currently running.";
                return (
                    await Array.fromAsync(
                        active,
                        async (item) =>
                            `- Task ${item.taskID} -> Dispatch ${item.nodeID} -> Session ${store.sessionOfDispatch(item) ?? "pending registration"} (${item.role}, ${await dispatchState(store, item.taskID)})`,
                    )
                ).join("\n");
            },
        },
        {
            name: "task_retry",
            description: "Retries an unsuccessful task when its approach is still worth pursuing.",
            readOnly: false,
            schema: {
                type: "object",
                properties: {
                    task_id: { ...nodeID, description: "ID of the task to retry" },
                    reason: {
                        type: "string",
                        minLength: 1,
                        description: "Why another attempt is worthwhile and what the assignee should take into account",
                    },
                },
                required: ["task_id", "reason"],
                additionalProperties: false,
            },
            async call(_ctx, input, env) {
                const scope = await plannerScope(stores, env);
                const reason = String(input.reason ?? "").trim();
                if (!reason) throw new Error("reason cannot be empty");
                const checkGoal = async (goalID) =>
                    await servedGoal(
                        scope.store,
                        goalID,
                        async (goal) => `${await scope.store.labelOf(input.task_id)} cannot be retried because ${goal}`,
                    );
                const result = await scope.store.retryTask(input.task_id, {
                    reason,
                    createdBy: scope.createdBy,
                    servedGoal: checkGoal,
                });
                return woke(json(result));
            },
        },
        {
            name: "task_withdraw",
            description: "Withdraws work that is under way and is no longer worth pursuing.",
            readOnly: false,
            schema: {
                type: "object",
                properties: {
                    task_id: { ...nodeID, description: "ID of the task to withdraw" },
                    reason: { type: "string", description: "Optional reason for withdrawing the task" },
                },
                required: ["task_id"],
                additionalProperties: false,
            },
            async call(_ctx, input, env) {
                const { store } = await plannerScope(stores, env);
                return woke(json(await store.withdrawTask(input.task_id, String(input.reason ?? "").trim())));
            },
        },
    ];
}

async function sameSubjectNote(store, { taskID, redispatched }) {
    const task = await store.labelOf(taskID);
    if (redispatched) {
        const last = await store.dispatchByID(redispatched);
        const state = last?.status ?? "abandoned";
        return `The previous dispatch of ${task} ended (${state}) without a result and cannot resume. A new dispatch was created with the original task body.`;
    }
    const dispatch = await store.dispatchOf(taskID);
    const next = {
        succeeded: "Repeating the work requires a revised task body or a new subject",
        abandoned: "This dispatch was abandoned. A new attempt requires a revised task",
        failed: "The existing task can resume through motive__task_retry",
    }[dispatch?.status];
    return `${task} already uses this subject. Latest dispatch: ${await dispatchState(store, taskID)}. No new dispatch was created${next ? `. ${next}` : "."}`;
}

export async function dispatchState(store, taskID) {
    return (await store.dispatchOf(taskID))?.status ?? "-";
}
