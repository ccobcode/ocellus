// 会话正文与事件渲染 (planner 推送, 执行任务输入与催办, 整合输入); 内部使用内部 id, 发给会话时经 codes.js 转为短编号.
import { oneLine, truncate } from "./tools/scope.js";
import { PLANNER_TEXT_DEFAULTS, renderPlannerText } from "./planner-texts.js";
import { registry, executes, slotOf } from "./templates.js";
import { FINDING_REFUTED, isValid, specOf, clipText } from "./model.js";
import { filterSerial } from "./serial.js";
import { UUID } from "./graph-contract.js";

const unique = (values) => [...new Set(values)];
const annotation = (kind, id) => `@{${kind}:${id}}`;
const annotations = (kind, ids) => unique(ids).map((id) => annotation(kind, id));
const SUBMISSION_TOOLS = {
    executor: "task_finish",
    recon: "task_finish",
    reviewer: "goal_review_submit",
};
const submitHint = (dispatch) => `motive__${SUBMISSION_TOOLS[slotOf(dispatch.role)]}`;

/** 渲染 planner 模板正文 (优先采用工作空间团队模板自定义文本, 否则用默认值). */
async function plannerText(store, kind, values) {
    const template = registry().templates.get(await store.templateID());
    return renderPlannerText(template?.plannerTexts?.[kind] ?? PLANNER_TEXT_DEFAULTS[kind], values);
}
const DISPATCH_BASIS = { max: 15, chars: 300 };
/** 附带前 DISPATCH_BASIS.max 条依据知识库陈述 (其余仅列 ID), 避免执行会话逐条回查. */
async function basisFields(store, ids) {
    return await Array.fromAsync(ids, async (id, index) => {
        const knowledge = annotation("knowledge", id);
        if (index >= DISPATCH_BASIS.max) return knowledge;
        const item = await store.knowledgeByID(id);
        return item ? { knowledge, claim: clipLine(item.claim, DISPATCH_BASIS.chars) } : knowledge;
    });
}
const HYPOTHESIS_BASIS = 5;
/** 装配待验证假设摘要 (含状态, 推翻条件与前 HYPOTHESIS_BASIS 条有效依据, 供反驳时经 cites 引用). */
async function hypothesisFields(store, ids) {
    return await Array.fromAsync(ids, async (id) => {
        const hypothesis = annotation("hypothesis", id);
        const item = await store.hypothesisByID(id);
        if (!item) return hypothesis;
        const basis = await store.hypothesisBasis(id);
        return compact({
            hypothesis,
            claim: item.claim,
            status: item.status,
            refute_if: item.refuteIf,
            basis: await Array.fromAsync(basis.slice(0, HYPOTHESIS_BASIS), async (ref) =>
                compact({
                    knowledge: annotation("knowledge", ref),
                    claim: truncate(oneLine((await store.knowledgeByID(ref))?.claim ?? ""), 240),
                }),
            ),
            more:
                basis.length > HYPOTHESIS_BASIS
                    ? `Additional supporting records: ${basis.length - HYPOTHESIS_BASIS}.`
                    : null,
        });
    });
}
const LINE_CHARS = 160;
const clipLine = (value, chars = LINE_CHARS) => truncate(oneLine(value), chars * 3);
const activeResources = async (store) => (await store.resources()).filter(isValid);

/** 生成事件游标块 (供新 planner 首轮或上下文压缩后按 motive__event_list 补读). */
async function cursorBlock(store) {
    const from = await store.eventCursor();
    const to = await store.eventHead();
    return push("planner.events", "Event cursor", {
        last_read: from,
        head: to,
        new_events: Math.max(0, to - from),
        summary: to > from ? `Current cursor: ${from}. Latest event sequence: ${to}.` : "No new events.",
    });
}
export async function plannerInput(store) {
    return await plannerText(store, "baseline", { cursor: await cursorBlock(store) });
}

export async function plannerCompactedInput(store) {
    return [
        await plannerInput(store),
        push("planner.compacted", "Context compacted", {
            summary: "Context compacted. The event cursor was preserved.",
        }),
    ].join("\n\n");
}

export async function batchText(store, range) {
    const events = await store.events({ after: range.fromSeq, to: range.toSeq });
    return `# New events\n\n${eventsBlock(events.map((trigger) => timelineEvent(trigger)))}`;
}
export const sendText = async (store, batch, range) =>
    batch.kind === "send" ? await batchText(store, range) : await plannerInput(store);

export function timelineEvent(trigger) {
    return compact({
        seq: trigger.seq,
        at: trigger.createdAt ? new Date(trigger.createdAt * 1000).toISOString() : null,
        actor:
            trigger.createdByKind === "session"
                ? annotation("session", trigger.createdByID)
                : trigger.createdByKind === "user"
                  ? "user"
                  : "automator",
        ...decisionEvent(trigger),
    });
}

export function resumeText(dispatch) {
    const remark = dispatch?.remark || "";
    return dispatchPush(dispatch, "task.resumed", "Task resumed", {
        reason: remark,
        instructions: `The task can resume from the interruption. Earlier submissions remain recorded. The completion receipt is submitted with ${submitHint(dispatch)}.`,
    });
}
export function taskOutcomeNotice(task, dispatch) {
    return push("task.outcome", task?.subject || "Task update", {
        task: annotation("task", task?.nodeID ?? dispatch.taskID),
        status: dispatch.status,
        result: dispatch.result || task?.result || "",
        reason: dispatch.endReason || dispatch.error || "",
    });
}
export const continueText = async (store) =>
    push("planner.continued", "Continue reasoning", { body_markdown: await plannerText(store, "continuation", {}) });
export const retryPlannerText = async (store, planner) =>
    push("planner.retried", "Retry reasoning", {
        body_markdown: await plannerText(store, "retry", { error: planner.lastError ? ` (${planner.lastError})` : "" }),
    });

const UUID_PATTERN = new RegExp(UUID, "gi");
/** 构造派发任务输入: 附加来源, 依据, 待验证假设, 有效资源索引与派发正文快照. */
export async function dispatchInput(
    store,
    dispatch,
    { event = "task.assigned", title, instructions, resident = false } = {},
) {
    const task = await store.taskByID(dispatch.taskID);
    title ??= task?.subject ?? dispatch.subject;
    const spec = specOf(task?.spec);
    const from = task?.createdByKind === "session" ? annotation("session", task.createdByID) : null;
    const submit_with = submitHint(dispatch);
    const fields = {
        from,
        instructions,
        submit_with,
        dispatch_id: resident ? dispatch.nodeID : null,
        submission_note: resident ? `This assignment uses dispatch_id ${dispatch.nodeID} for submissions.` : null,
    };
    if (!executes(dispatch.role))
        return dispatchPush(dispatch, event, title, { ...fields, body_markdown: dispatch.summary });
    const hypotheses = await hypothesisFields(store, (await store.targetsOf(dispatch.taskID)).hypotheses);
    const resources = await activeResources(store);
    return dispatchPush(dispatch, event, title, {
        ...fields,
        task: annotation("task", dispatch.taskID),
        basis: await basisFields(store, await store.taskStatedBasisIDs(dispatch.taskID)),
        hypotheses,
        hypothesis_note:
            hypotheses.length > 1
                ? "The hypothesis_id on each knowledge record identifies the hypothesis it tests."
                : null,
        goal: spec.goalID ? annotation("goal", spec.goalID) : null,
        prerequisites: annotations("task", await store.taskDependencies(dispatch.taskID)),
        resources: resources.length
            ? {
                  refs: annotations(
                      "resource",
                      resources.map((item) => item.nodeID),
                  ),
                  lookup: "ocellus__resource_get",
              }
            : null,
        open_goals: annotations(
            "goal",
            (await store.goals(true)).map((goal) => goal.nodeID),
        ),
        body_markdown: dispatch.summary,
    });
}
/** 常驻会话任务输入 (携带 dispatch_id 区分归属). */
export const residentDispatchText = async (store, dispatch, lead = "") =>
    [lead, await dispatchInput(store, dispatch, { resident: true })].filter(Boolean).join("\n\n");
/** 常驻会话上下文压缩后重发当前任务, 防止摘要丢失 dispatch_id. */
export const residentCompactedText = async (store, dispatch) =>
    await dispatchInput(store, dispatch, {
        event: "task.compacted",
        title: "Current task after compaction",
        instructions: "Context compacted. The current assignment follows. Earlier submissions remain recorded.",
        resident: true,
    });
export const continueDispatchText = (dispatch) =>
    dispatchPush(dispatch, "task.continued", "Continue task", {
        instructions: `The submitted outputs are recorded. The task is still in progress in this session and its receipt is pending. The receipt uses ${submitHint(dispatch)} and includes a summary.`,
    });
export const wrapUpText = (dispatch) =>
    dispatchPush(dispatch, "task.wrap_up", "Wrap up task", {
        instructions: `The goal is closing or has been met. New work is out of scope. The final receipt uses ${submitHint(dispatch)} with a summary and lists unfinished work in remaining.`,
    });
export const nudgeText = (dispatch) =>
    dispatchPush(dispatch, "task.reminded", "Task reminder", {
        instructions: `The task receipt is pending. Earlier submissions remain recorded. The completion receipt uses ${submitHint(dispatch)}.`,
    });
export const retryText = (dispatch, retry) =>
    dispatchPush(dispatch, "task.retried", "Retry task", {
        error: retry.lastError,
        instructions: `An upstream error interrupted the previous round. Earlier submissions remain recorded. The task can resume from the interruption. The completion receipt uses ${submitHint(dispatch)}.`,
    });

function spentText(seconds) {
    if (seconds < 60) return "under 1 min";
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) return `${minutes} min`;
    const hours = Math.floor(minutes / 60);
    return minutes % 60 ? `${hours} h ${minutes % 60} min` : `${hours} h`;
}
const tokensText = (n) => (n < 10000 ? String(n) : `${(n / 1000).toFixed(1)}k`);
const compact = (event) =>
    Object.fromEntries(
        Object.entries(event).filter(
            ([, value]) =>
                value !== undefined && value !== null && value !== "" && !(Array.isArray(value) && !value.length),
        ),
    );
/** 渲染 ```events JSON Lines 块 (围栏长度始终大于内容中最长反引号串, 见 @docs/runtime/plugin-protocol.md). */
export function eventsBlock(events) {
    const body = events.map((event) => JSON.stringify(event)).join("\n");
    const fence = "`".repeat(Math.max(2, ...Array.from(body.matchAll(/`+/g), (run) => run[0].length)) + 1);
    return `${fence}events\n${body}\n${fence}`;
}

export const push = (event, title, fields = {}) => eventsBlock([compact({ event, title, ...fields })]);
const dispatchPush = (dispatch, event, title, fields) =>
    push(event, title, { task: annotation("task", dispatch.taskID), ...fields });
const more = (n, text) => (n ? [`${text}: ${n}`] : []);
const receiptFields = (payload) => ({
    spent: payload.spent_seconds !== undefined ? spentText(payload.spent_seconds) : "",
    tokens: payload.tokens ? tokensText(payload.tokens) : "",
    summary: payload.summary,
    products: [
        ...(payload.products ?? []).map((node) => `${annotation(node.type, node.id)} ${node.text}`),
        ...more(payload.products_more, "Additional output records"),
        ...(payload.files ?? []).map((file) => `file ${file}`),
        ...more(payload.files_more, "Additional files"),
    ],
    hypotheses: (payload.hypotheses ?? []).map(
        (item) => `${annotation("hypothesis", item.id)} ${item.status}: ${item.claim}`,
    ),
    remaining: payload.remaining,
    returned: payload.returned,
    notes: [...(payload.notes ?? []), ...more(payload.notes_more, "Additional notes")],
});

const reportFields = (payload) => ({
    new_assets: [...(payload.assets_new ?? []), ...more(payload.assets_new_more, "Additional new assets")],
    merged_assets: [...(payload.assets_merged ?? []), ...more(payload.assets_merged_more, "Additional merged assets")],
    new_hosts: [
        ...(payload.hosts ?? []).map(
            (item) =>
                `${annotation("host", item.id)} ${item.host ?? ""}${item.method ? ` (${item.method})` : ""}${item.survey_id ? `, survey ${item.survey_id}` : ""}`,
        ),
        ...more(payload.hosts_more, "Additional new hosts"),
    ],
});

/** 仅依据事件快照 payload 渲染事件对象 (纯函数, 零查库). */
export function decisionEvent(trigger) {
    const session = trigger.payload?.session_id;
    return compact({
        event: trigger.triggerKind,
        from: session ? annotation("session", session) : null,
        ...decisionEventBody(trigger),
    });
}
function decisionEventBody({ triggerKind: kind, triggerNodeID: id, payload = {} }) {
    switch (kind) {
        case "host.surveyed":
            return {
                title: "Host assets discovered",
                host: annotation("host", id),
                content: payload.content,
                assets: payload.asset_count,
            };
        case "survey.batch":
            return {
                title: payload.host ? `Survey results reported: ${payload.host}` : "Survey results reported",
                host: annotation("host", id),
                surveys: payload.surveys,
                observations: payload.observations,
                ...reportFields(payload),
                derived: payload.derived,
                progress: payload.progress,
            };
        case "probe.finished":
            return {
                status: payload.outcome,
                title: [payload.outcome === "failed" ? "Resource probe failed" : "Resource probed", payload.resource]
                    .filter(Boolean)
                    .join(": "),
                resource: annotation("resource", id),
                probe: payload.probe_id,
                summary: payload.summary,
                reason: payload.error,
                new_resources: [
                    ...(payload.resources ?? []).map((item) =>
                        [annotation("resource", item.id), item.text].filter(Boolean).join(" "),
                    ),
                    ...more(payload.resources_more, "Additional new resources"),
                ],
                known_resources: payload.resources_known,
                ...reportFields(payload),
                networks: [...(payload.networks ?? []), ...more(payload.networks_more, "Additional networks")],
            };
        case "artifacts.recorded":
            return {
                title: "Artifacts recorded",
                task: payload.task_id ? annotation("task", payload.task_id) : null,
                record: payload.record_id ? annotation(payload.record_type, payload.record_id) : null,
                status: payload.status,
                knowledge: (payload.knowledge_ids ?? []).map((ref) => annotation("knowledge", ref)),
                logs: (payload.log_ids ?? []).map((ref) => annotation("log", ref)),
                files: payload.files,
                reviews: (payload.reviews ?? []).map((ref) => annotation("goal_review", ref)),
                goal: payload.goal_id ? annotation("goal", payload.goal_id) : null,
            };
        case "goal.created":
            return {
                title: "New goal",
                created_by: payload.created_by || "user",
                goal: annotation("goal", id),
                content: payload.content,
            };
        case "goal.decided":
            return { title: "Goal updated", goal: annotation("goal", id), content: payload.content };
        case "resource.changed":
            return {
                title: "Resource change",
                resource: payload.resource_id ? annotation("resource", payload.resource_id) : null,
                content: payload.content,
            };
        case "knowledge.created":
            return {
                title: "New knowledge",
                knowledge: annotation("knowledge", id),
                claim: payload.claim,
                goal: payload.goal_id ? annotation("goal", payload.goal_id) : null,
                note: payload.goal_title ? `Submitted by the user for the goal "${payload.goal_title}".` : null,
            };
        case "knowledge.merged":
            return {
                title: "Knowledge merged",
                knowledge: annotation("knowledge", id),
                claim: clipLine(payload.claim),
                merged: (payload.merged ?? []).map((ref) => annotation("knowledge", ref)),
                note: "The original records were merged into a new record. Their IDs are no longer valid.",
            };
        case "node.removed": {
            const removed = payload.removed ?? [];
            const kindOf = new Map(removed.map((node) => [node.id, node.type]));
            const ref = (nodeID) => annotation(kindOf.get(nodeID) ?? payload.types?.[nodeID] ?? "node", nodeID);
            const named = removed.filter((node) => ["task", "hypothesis"].includes(node.type));
            return {
                title: "Nodes removed",
                removed: named.map((node) => ref(node.id)),
                along: removed.length - named.length || null,
                reason: payload.reason || null,
                folded: (payload.folded ?? []).map((edge) => ref(edge.nodeID)),
                dropped: (payload.dropped ?? []).map(
                    (edge) => `${ref(edge.sourceNodeID)} -${edge.kind}-> ${ref(edge.targetNodeID)}`,
                ),
                note: "These nodes and their dispatches and submissions were removed. Their IDs are no longer valid. The goal retains their outputs.",
            };
        }
        case "events.cleared":
            return {
                title: "Events cleared",
                cleared: payload.cleared,
                through: payload.through,
                note: `Delivered events through sequence ${payload.through} were cleared. The event list continues from this entry.`,
            };
        case "knowledge.superseded":
            return {
                old_knowledge_id: payload.old_knowledge_id,
                old_revision: payload.old_revision,
                new_knowledge_id: payload.new_knowledge_id,
                new_revision: payload.new_revision,
                reason: payload.reason,
            };
        case "knowledge.refuted":
            return {
                status: "invalid",
                title: "Knowledge invalid",
                knowledge: annotation("knowledge", id),
                claim: payload.claim,
                reason: payload.reason,
                refuted_by: (payload.refuted_by ?? []).map((ref) => annotation("knowledge", ref)),
                superseded_by: (payload.superseded_by ?? []).map((ref) => annotation("knowledge", ref)),
            };
        case "hypothesis.changed":
            return {
                status: payload.status,
                title: `Hypothesis ${payload.status ?? "unknown"}`,
                hypothesis: annotation("hypothesis", id),
                claim: payload.claim,
                basis: (payload.basis ?? []).map((ref) => annotation("knowledge", ref)),
            };
        case "finding.created":
            return {
                title: payload.title || "New finding",
                finding: annotation("finding", id),
                summary: payload.summary,
            };
        case "finding.refuted":
            return {
                status: FINDING_REFUTED,
                title: payload.title || "Finding marked false positive",
                finding: annotation("finding", id),
                superseded_by: payload.by ? [annotation("finding", payload.by)] : [],
            };
        case "resource.created":
            // 资源事件省略明文凭证.
            return {
                title: payload.title || "New resource",
                resource: annotation("resource", id),
                kind: payload.kind,
                summary: payload.summary,
            };
        case "task.submitted":
            return {
                title: payload.subject || "New task submitted",
                task: id ? annotation("task", id) : null,
                goal: payload.goal_id ? annotation("goal", payload.goal_id) : null,
                detail: payload.detail || null,
                criteria: payload.criteria || null,
                created_by: payload.source_kind || "user",
            };
        case "task.completed":
            if (payload.review_kind === "goal")
                return {
                    status: "completed",
                    title: "Goal review completed",
                    task: payload.review_id ? null : annotation("task", id),
                    review: payload.review_id,
                    recommendation: payload.recommendation,
                    reason: payload.reason,
                    suggestions: payload.suggestions,
                };
            return {
                status: "completed",
                title: payload.subject ?? "",
                task: id ? annotation("task", id) : null,
                goal: payload.goal_id ? annotation("goal", payload.goal_id) : null,
                ...receiptFields(payload),
            };
        case "task.abandoned":
            return {
                status: "abandoned",
                title: payload.subject ?? "",
                task: id ? annotation("task", id) : null,
                goal: payload.goal_id ? annotation("goal", payload.goal_id) : null,
                reason: payload.reason || "Task abandoned",
                ...receiptFields(payload),
            };
        case "dispatch.failed":
            return {
                status: "failed",
                title: payload.subject ?? "",
                task: payload.task_id ? annotation("task", payload.task_id) : "",
                reason: payload.reason ?? "",
                ...receiptFields(payload),
            };
        default:
            return { node: id };
    }
}

// ---- 整合会话输入 ----

const knowledgeLine = (knowledge, chars = 300) => `Knowledge ${knowledge.nodeID}: ${clipText(knowledge.claim, chars)}`;
const GOAL_STATE_WORDS = { open: "in progress", met: "met", abandoned: "abandoned" };
const CONSOLIDATION_KNOWLEDGE = 150;
const CONSOLIDATION_OTHERS = 60;
const CONSOLIDATION_TASKS = 80;

/** 从图上预展开整合输入: 目标知识库, 同主机/资产关联知识库, 已查假设, 候选归并组与任务清单 (超出上限标明条数). */
export async function consolidationPrompt(store, goalID) {
    const goal = await store.goalByID(goalID);
    const own = await store.goalKnowledge(goalID);
    const ownIDs = new Set(own.map((knowledge) => knowledge.nodeID));
    const targetWord = new Map();
    const assetsOf = async (id) =>
        (await store.relations({ target: id, kind: "asset_ref" })).map((relation) => {
            targetWord.set(relation.sourceNodeID, relation.sourceNodeType === "host" ? "Host" : "Asset");
            return relation.sourceNodeID;
        });
    const verified = async (id) => await store.relations({ source: id, kind: "verifies" });
    const assets = unique((await Array.fromAsync(own, async (knowledge) => await assetsOf(knowledge.nodeID))).flat());
    const onAsset = async (assetID) =>
        (
            await filterSerial(
                await store.relations({ source: assetID, kind: "asset_ref" }),
                async (relation) =>
                    relation.targetNodeType === "knowledge" &&
                    isValid(await store.knowledgeByID(relation.targetNodeID)),
            )
        ).map((relation) => relation.targetNodeID);
    const others = await Array.fromAsync(
        unique((await Array.fromAsync(assets, onAsset)).flat()).filter((id) => !ownIDs.has(id)),
        async (id) => await store.knowledgeByID(id),
    );
    const tasks = await store.tasksOfGoal(goalID);
    const received = (await store.events({ to: await store.eventCursor() })).length;
    const hypotheses = (
        await Array.fromAsync(
            unique(
                (await Array.fromAsync(tasks, async (task) => (await store.targetsOf(task.nodeID)).hypotheses)).flat(),
            ),
            async (id) => await store.hypothesisByID(id),
        )
    ).filter(Boolean);
    const line = async (knowledge) => {
        const tags = [
            ...(await assetsOf(knowledge.nodeID)).map((assetID) => `${targetWord.get(assetID)} ${assetID}`),
            ...(await verified(knowledge.nodeID)).map(
                (relation) => `${relation.value ?? "tests"} hypothesis ${relation.target_node_id}`,
            ),
        ];
        return `- ${knowledgeLine(knowledge, 400)}${tags.length ? ` (${tags.join(", ")})` : ""}`;
    };
    const listed = async (items, max) => [
        ...(await Array.fromAsync(items.slice(0, max), line)),
        ...(items.length > max ? [`Additional knowledge records: ${items.length - max}.`] : []),
    ];
    const shown = new Set([...own, ...others].map((knowledge) => knowledge.nodeID));
    const groups = [
        ...(await Array.fromAsync(assets, async (assetID) => [
            `${targetWord.get(assetID)} ${assetID}`,
            (await onAsset(assetID)).filter((id) => shown.has(id)),
        ])),
        ...(await Array.fromAsync(hypotheses, async (hypothesis) => [
            `Hypothesis ${hypothesis.nodeID}`,
            (await store.validKnowledgeOf(hypothesis.nodeID))
                .map((knowledge) => knowledge.nodeID)
                .filter((id) => shown.has(id)),
        ])),
    ].filter(([, ids]) => ids.length > 1);
    return [
        `Goal "${goal.text}" (${goalID}) is ${GOAL_STATE_WORDS[goal.status] ?? goal.status}. Its knowledge records are ready for consolidation.`,
        `Valid knowledge for this goal (${own.length}):\n${(await listed(own, CONSOLIDATION_KNOWLEDGE)).join("\n")}`,
        others.length
            ? `Valid knowledge from other goals or sessions on the same hosts or assets (${others.length}):\n${(await listed(others, CONSOLIDATION_OTHERS)).join("\n")}`
            : null,
        hypotheses.length
            ? `Hypotheses investigated by this goal's tasks:\n${(
                  await Array.fromAsync(
                      hypotheses,
                      async (hypothesis) =>
                          `- Hypothesis ${hypothesis.nodeID} (${hypothesis.status}): ${clipText(hypothesis.claim, 300)}${
                              (await store.hypothesisBasis(hypothesis.nodeID)).length
                                  ? `; evidence: ${(await store.hypothesisBasis(hypothesis.nodeID)).join(", ")}`
                                  : ""
                          }`,
                  )
              ).join("\n")}`
            : null,
        groups.length
            ? `Candidate groups sharing a host, an asset or a hypothesis:\n${groups.map(([head, ids]) => `- ${head}: ${ids.join(", ")}`).join("\n")}`
            : null,
        tasks.length
            ? `Tasks for this goal (${tasks.length}):\n${[
                  ...tasks
                      .slice(0, CONSOLIDATION_TASKS)
                      .map((task) => `- Task ${task.nodeID} (${task.status}): ${clipText(task.subject, 120)}`),
                  ...(tasks.length > CONSOLIDATION_TASKS
                      ? [`Additional tasks: ${tasks.length - CONSOLIDATION_TASKS}.`]
                      : []),
              ].join("\n")}`
            : null,
        `Events received by the planner: ${received}.`,
    ]
        .filter(Boolean)
        .join("\n\n");
}

/** 派给团队 writer 角色的草稿成稿输入: 附带 Ocellus 数字编号 (供 ocellus__finding_get / finding_update 直接调用) 与关联证据列表. */
export async function findingWritePrompt(store, finding) {
    const ocellusID = Number(finding.ocellusId ?? finding.detailRef?.id ?? 0) || null;
    const rawGoal = String(finding.goalId ?? finding.payload?.goal_id ?? "").trim();
    const goal = rawGoal ? await store.goalByID(rawGoal) : null;
    const basisIDs = await store.findingKnowledgeIDs(finding.nodeID);
    const assetRels = await store.relations({ target: finding.nodeID, kind: "asset_ref" });
    return push("finding.write", "Finalize draft finding", {
        ocellus_finding_id: ocellusID ?? finding.nodeID,
        finding: annotation("finding", finding.nodeID),
        ...(goal ? { goal: annotation("goal", goal.nodeID), goal_title: goal.text } : {}),
        title: finding.title || finding.summary || "",
        ...(finding.severity ? { severity: finding.severity } : {}),
        ...(finding.category ? { category: finding.category } : {}),
        ...(finding.summary ? { draft_summary: finding.summary } : {}),
        ...(basisIDs.length ? { basis: await basisFields(store, basisIDs) } : {}),
        ...(assetRels.length
            ? {
                  assets: annotations(
                      "asset",
                      assetRels.map((rel) => rel.sourceNodeID),
                  ),
              }
            : {}),
        instructions: ocellusID
            ? `Read the full draft with ocellus__finding_get(id: "${ocellusID}"), verify linked evidence, and finalize with ocellus__finding_update(id: "${ocellusID}", status: "confirmed" | "false_positive", ...).`
            : `Read the full draft with ocellus__finding_get, verify linked evidence, and finalize with ocellus__finding_update(status: "confirmed" | "false_positive", ...).`,
    });
}
