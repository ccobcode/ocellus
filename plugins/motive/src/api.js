// 数据路由 (/api/v1/plugins/motive/<path>, 清单见 ROUTES): 工作空间取宿主派生的 {id} 段, 响应遵循 {code, data}; 写入后按需唤醒团队 Automator.
import { eventPage } from "./events.js";
import { nodeContent, nodeLabel } from "./content.js";
import { REFERENCE_DIRECTIONS } from "./graph-contract.js";
import { queryGraph } from "./graph-query.js";
import { AUTOMATOR } from "./automator.js";
import { parseCode } from "./codes.js";
import { dependedEnd, dependentEnd } from "./store-read.js";
import { USER_ACTOR, specOf } from "./model.js";
import { both, textIn } from "./i18n.js";

const DEFAULT_GRAPH_LIMIT = 20000;
/** 选择框按输入现查时 limit 的上限 (同宿主的列表接口). */
const MAX_OPTIONS = 200;
const MAX_GRAPH_LIMIT = 100000;

export const ROUTES = [
    { name: "ocellus-batch", method: "POST", path: "workspaces/{id}/ocellus-batch" },
    { name: "config-get", method: "GET", path: "workspaces/{id}/config" },
    { name: "config-set", method: "PUT", path: "workspaces/{id}/config" },
    { name: "goals-list", method: "GET", path: "workspaces/{id}/goals" },
    { name: "goal-create", method: "POST", path: "workspaces/{id}/goals" },
    { name: "goal-update", method: "PUT", path: "workspaces/{id}/goals/{goal_id}" },
    { name: "goal-finish", method: "POST", path: "workspaces/{id}/goals/{goal_id}/finish" },
    { name: "goal-consolidation", method: "GET", path: "workspaces/{id}/goals/{goal_id}/consolidation" },
    { name: "goal-consolidate", method: "POST", path: "workspaces/{id}/goals/{goal_id}/consolidation" },
    { name: "tasks-list", method: "GET", path: "workspaces/{id}/tasks" },
    { name: "task-create", method: "POST", path: "workspaces/{id}/tasks" },
    { name: "task-pause", method: "POST", path: "workspaces/{id}/tasks/{task_id}/pause" },
    { name: "task-continue", method: "POST", path: "workspaces/{id}/tasks/{task_id}/continue" },
    { name: "task-retry", method: "POST", path: "workspaces/{id}/tasks/{task_id}/retry" },
    { name: "task-cancel", method: "POST", path: "workspaces/{id}/tasks/{task_id}/cancel" },
    { name: "graph", method: "GET", path: "workspaces/{id}/graph" },
    { name: "node", method: "GET", path: "workspaces/{id}/nodes/{node_id}" },
    { name: "workbench", method: "GET", path: "workspaces/{id}/workbench" },
    { name: "events", method: "GET", path: "workspaces/{id}/events" },
    { name: "knowledge-create", method: "POST", path: "workspaces/{id}/knowledge" },
];

const text = (value) => String(value ?? "");
const oneLine = (value) => text(value).trim().split(/\s+/).filter(Boolean).join(" ");
const ok = (data) => ({ status: 200, body: { code: 200, data } });
const failure = (status, message) => ({ status, body: { code: status, message: String(message) } });
const say = (request, en, zh) => textIn(both(en, zh), request?.locale);
const noGoal = (request) => say(request, "This workspace has no such goal", "这个工作空间里没有这个目标");
const noTask = (request) => say(request, "This workspace has no such task", "这个工作空间里没有这个任务");
const rfc3339 = (seconds) => (seconds ? new Date(seconds * 1000).toISOString() : null);

export function nodeView(node, shortID = null) {
    let detail = "";
    let state = "";
    switch (node.nodeType) {
        case "goal":
            [detail, state] = [node.finishSummary || node.closedReason || node.remark, node.status];
            break;
        case "log":
            detail = node.body;
            break;
        case "knowledge":
            [detail, state] = [node.statusReason, node.status];
            break;
        case "hypothesis":
            [detail, state] = [node.reason, node.status];
            break;
        case "task":
            [detail, state] = [`${node.action}\n${node.reason}`, node.status];
            break;
        case "finding":
            [detail, state] = [node.detail || node.summary, node.status];
            break;
        case "resource":
            [detail, state] = [node.summary || [node.kind, node.address].filter(Boolean).join(" · "), node.status];
            break;
        case "goal_review":
            [detail, state] = [node.reason, node.recommendation];
            break;
        case "host":
            [detail, state] = [(node.assets ?? []).map((asset) => asset.label).join(", "), node.status];
            break;
        case "asset":
            [detail, state] = [node.protocol || "", node.status];
            break;
        default:
            [detail, state] = [node.summary || "", node.status || ""];
    }
    const title = nodeLabel(node);
    const { dependsOn: _d, dependedBy: _b, ...meta } = node;
    return {
        kind: node.nodeType,
        node_type: node.nodeType,
        id: node.nodeID,
        short_id: shortID,
        title: oneLine(title),
        content: nodeContent(node),
        text: title,
        detail,
        state,
        created_by: { kind: node.createdByKind, id: node.createdByID },
        meta,
    };
}

export function edgeView(connection) {
    return {
        edge_id: connection.id,
        source_node_type: connection.sourceNodeType,
        source_node_id: connection.sourceNodeID,
        rel: connection.kind,
        target_node_type: connection.targetNodeType,
        target_node_id: connection.targetNodeID,
        reason: connection.reason,
        connected_by: { kind: connection.createdByKind, id: connection.createdByID },
        source_submission_id: connection.sourceSubmissionID,
        created_at: connection.createdAt,
        ...(connection.kind === "concludes" ? { verdict: connection.value, at: connection.createdAt } : {}),
        ...(connection.kind === "verifies" ? { outcome: connection.value } : {}),
    };
}

function dispatchMeta(store, dispatch) {
    return {
        id: dispatch.nodeID,
        nodeID: dispatch.nodeID,
        taskID: dispatch.taskID,
        teamID: dispatch.teamID,
        role: dispatch.role,
        slot: dispatch.slot,
        summary: dispatch.summary,
        sessionID: store.sessionOfDispatch(dispatch),
        residentSessionID: dispatch.residentSessionID ?? null,
        status: dispatch.status,
        state: dispatch.status,
        label: dispatch.label,
        taskKey: dispatch.label,
        error: dispatch.error,
        endReason: dispatch.endReason,
        result: dispatch.result,
        createdAt: dispatch.createdAt,
        startedAt: dispatch.startedAt,
        endedAt: dispatch.endedAt,
        run: dispatch.run,
    };
}

async function withDispatches(store, node, prefetched = null) {
    if (node.nodeType !== "task") return node;
    const dispatches = prefetched
        ? (prefetched.dispatchesByTask.get(node.nodeID) ?? [])
        : await store.dispatchesOf(node.nodeID);
    return {
        ...node,
        dispatches: dispatches.map((dispatch) => dispatchMeta(store, dispatch)),
    };
}

async function codeLookup(store) {
    const codes = await store.codes();
    return async (ref) => codes.get(ref) ?? (await store.codeOf(ref));
}

export async function buildGraphData(store, workspaceID, limit = DEFAULT_GRAPH_LIMIT, input = {}) {
    const graph = await queryGraph(store, { overview: !input.node_id && !input.node_ids?.length, ...input });
    const selected = new Set(graph.nodes.slice(0, limit).map((n) => n.id));
    const byID = new Map(graph.nodes.map((n) => [n.id, n]));
    const details = new Map((await store.nodes([...selected], [])).map((n) => [n.nodeID, n]));
    const hasTask = graph.nodes.some((n) => selected.has(n.id) && n.node_type === "task");
    let prefetched = null;
    if (hasTask) {
        const dispatchesByTask = new Map();
        for (const dispatch of await store.dispatches()) {
            const list = dispatchesByTask.get(dispatch.taskID);
            if (list) list.push(dispatch);
            else dispatchesByTask.set(dispatch.taskID, [dispatch]);
        }
        prefetched = { dispatchesByTask };
    }
    const nodes = await Array.fromAsync(
        graph.nodes.filter((n) => selected.has(n.id)),
        async (n) => ({
            ...nodeView(await withDispatches(store, details.get(n.id), prefetched), n.short_id),
            ...n,
        }),
    );
    return {
        workspace_id: workspaceID,
        nodes,
        edges: graph.relations
            .filter((r) => selected.has(r.from) && selected.has(r.to))
            .map((r) => ({
                edge_id: r.id,
                source_node_id: r.from,
                target_node_id: r.to,
                source_node_type: byID.get(r.from).node_type,
                target_node_type: byID.get(r.to).node_type,
                rel: r.type,
                reason: r.reason,
                connected_by: r.created_by,
                source_submission_id: r.source_submission_id,
                source_reasoning_batch_id: r.source_reasoning_batch_id,
                original_source_node_id: r.original_from,
                original_target_node_id: r.original_to,
                created_at: r.created_at,
                verdict: r.value,
                outcome: r.value,
            })),
        counts: await store.countNodes(),
        truncated: selected.size < graph.nodes.length,
        total_nodes: graph.nodes.length,
        focus_node_ids: graph.focus_node_ids,
        in_depth: graph.in_depth,
        out_depth: graph.out_depth,
        graph_version: graph.graph_version,
    };
}

async function codeTarget(store, value) {
    const ref = await store.refOf(value);
    if (!ref) return null;
    const { letter, seq } = parseCode(value);
    return { ref, id: ref, code: `${letter}${seq}` };
}

export async function nodeData(store, value) {
    const nodeID = (await codeTarget(store, value))?.id ?? value;
    const codeOf = await codeLookup(store);
    const connections = await store.connections();
    const details = await store.nodeDetails(nodeID, connections);
    if (!details) return null;
    const node = nodeView(await withDispatches(store, details), await codeOf(nodeID));
    const edges = (pick) =>
        connections.filter((connection) => pick(connection) === nodeID).map((item) => edgeView(item));
    const incoming = edges((r) => r.targetNodeID),
        outgoing = edges((r) => r.sourceNodeID);
    return {
        ...node,
        depends_on: edges(dependentEnd),
        depended_by: edges(dependedEnd),
        incoming,
        outgoing,
        refs: [
            ...outgoing.filter((r) => REFERENCE_DIRECTIONS[r.rel] === "outgoing"),
            ...incoming.filter((r) => REFERENCE_DIRECTIONS[r.rel] === "incoming"),
        ],
        referenced_by: [
            ...incoming.filter((r) => REFERENCE_DIRECTIONS[r.rel] === "outgoing"),
            ...outgoing.filter((r) => REFERENCE_DIRECTIONS[r.rel] === "incoming"),
        ],
    };
}

async function refOfNode(store, details, code) {
    const view = nodeView(await withDispatches(store, details), code);
    const lastDispatch = view.kind === "task" ? view.meta?.dispatches?.at(-1) : null;
    return {
        kind: view.kind,
        id: view.id,
        short_id: code,
        title: view.title,
        modelTitle: oneLine(view.text) || `${view.kind} ${code}`,
        state: lastDispatch?.status || view.state || null,
    };
}

export async function refNode(store, code) {
    const target = await codeTarget(store, code);
    if (!target) return null;
    const details = await store.nodeDetails(target.id, []);
    return details ? await refOfNode(store, details, target.code) : null;
}

const REF_LAZY_READS = 50;
export async function refNodes(store) {
    const codeOf = await codeLookup(store);
    let reads = 0;
    let all = null;
    const detailsOf = async (id) => {
        if (!all && ++reads <= REF_LAZY_READS) return await store.nodeDetails(id, []);
        all ??= new Map((await store.nodes(null, [])).map((node) => [node.nodeID, node]));
        return all.get(id);
    };
    const entries = [];
    for (const id of [...new Set((await store.nodeIdentities()).map((n) => n.nodeID))].reverse()) {
        const shortID = await codeOf(id);
        if (shortID)
            entries.push({ short_id: shortID, read: async () => refOfNode(store, await detailsOf(id), shortID) });
    }
    return entries;
}

export async function goalView(store, goal, allGoals = null) {
    const record = await store._goalRecordView(goal);
    const tasks = await store.tasksOfGoal(goal.nodeID);
    const dispatches = await store.dispatchesOfGoal(goal.nodeID);
    const activeTasks = tasks.filter((item) => item.status === "in_progress").length;
    const subGoals = allGoals
        ? allGoals.filter((item) => item.parentGoalID === goal.nodeID).length
        : (await store.goals()).filter((item) => item.parentGoalID === goal.nodeID).length;
    const parent = goal.parentGoalID ? await store.goalByID(goal.parentGoalID) : null;
    const reviews = await store.goalReviews(goal.nodeID);
    return {
        ...record,
        parent_goal_title: parent?.title ?? "",
        tasks_total: tasks.length,
        tasks_active: activeTasks,
        dispatches_total: dispatches.length,
        sub_goals: subGoals,
        reviews_total: reviews.length,
        created_at: rfc3339(record.created_at),
        updated_at: rfc3339(record.updated_at),
        closed_at: rfc3339(record.closed_at),
        finished_at: rfc3339(record.finished_at),
    };
}

/** 批量装配任务视图的整表索引 (关系, 短编号, 派发, 目标), 代替逐个任务查库; 语义同 store.relatedIDs, codeOf, dispatchesOf 与 goalByID. */
export async function taskLookup(store) {
    const bySource = new Map();
    for (const relation of await store.relations()) {
        const key = `${relation.sourceNodeID}\n${relation.kind}`;
        const list = bySource.get(key);
        if (list) list.push(relation);
        else bySource.set(key, [relation]);
    }
    for (const list of bySource.values()) list.sort((a, b) => a.position - b.position);
    const dispatchesByTask = new Map();
    for (const dispatch of await store.dispatches()) {
        const list = dispatchesByTask.get(dispatch.taskID);
        if (list) list.push(dispatch);
        else dispatchesByTask.set(dispatch.taskID, [dispatch]);
    }
    for (const list of dispatchesByTask.values()) list.sort((a, b) => a.dispatchSeq - b.dispatchSeq);
    const goals = new Map((await store.goals()).map((goal) => [goal.nodeID, goal]));
    const codes = await store.codes();
    return {
        relatedIDs: (source, kind, targetNodeType = null) =>
            (bySource.get(`${source}\n${kind}`) ?? [])
                .filter((relation) => !targetNodeType || relation.targetNodeType === targetNodeType)
                .map((relation) => relation.targetNodeID),
        codeOf: (ref) => codes.get(ref) ?? null,
        dispatchesOf: (taskID) => dispatchesByTask.get(taskID) ?? [],
        goalByID: (id) => goals.get(id) ?? null,
    };
}

export async function taskView(store, task, lookup = null) {
    const from = lookup ?? store;
    const dispatches = await from.dispatchesOf(task.nodeID);
    const dispatch = dispatches.at(-1) ?? null;
    const submission = dispatch ? await store.submissionForDispatch(dispatch.nodeID) : null;
    const spec = specOf(task.spec);
    const goalID = dispatch?.goalID ?? spec.goalID ?? null;
    const goal = goalID ? await from.goalByID(goalID) : null;
    const hypotheses = await from.relatedIDs(task.nodeID, "targets", "hypothesis");
    return {
        id: task.nodeID,
        task_id: task.nodeID,
        code: await from.codeOf(task.nodeID),
        team_id: dispatch?.teamID ?? task.teamID ?? 0,
        source_kind: task.sourceKind || "team",
        source_session_id: task.sourceSessionID ?? null,
        subject: task.subject,
        title: task.subject,
        action: task.action,
        detail: task.action,
        reason: task.reason,
        criteria: task.criteria || spec.criteria || "",
        role: dispatch?.role ?? task.role,
        status: task.status,
        dispatch_status: dispatch?.status ?? "",
        execution_status: submission?.status ?? dispatch?.status ?? "",
        hypothesis_id: hypotheses[0] ?? null,
        hypothesis_ids: hypotheses,
        goal_id: goalID,
        goal_title: goal?.text ?? "",
        dispatch_id: dispatch?.nodeID ?? null,
        label: dispatch?.label ?? null,
        task_key: dispatch?.label ?? null,
        summary: submission?.summary ?? dispatch?.result ?? task.result ?? "",
        result: dispatch?.result || task.result || submission?.summary || "",
        error: dispatch?.error ?? "",
        end_reason: dispatch?.endReason || dispatch?.error || "",
        blocked_by: await from.relatedIDs(task.nodeID, "blocked_by"),
        knowledge_refs: await from.relatedIDs(task.nodeID, "basis", "knowledge"),
        session_id: store.sessionOfDispatch(dispatch),
        dispatches: dispatches.length,
        created_at: rfc3339(task.createdAt),
        updated_at: rfc3339(task.updatedAt),
        started_at: rfc3339(dispatch?.startedAt),
        ended_at: rfc3339(dispatch?.endedAt),
    };
}

async function workbench(store, workspaceID) {
    const graph = await buildGraphData(store, workspaceID, DEFAULT_GRAPH_LIMIT, { include_cold: true });
    const lookup = await taskLookup(store);
    const tasks = await Array.fromAsync(await store.latestTasks(), async (task) => await taskView(store, task, lookup));
    const goals = await Array.fromAsync(await store.goals(), async (goal) => ({
        ...goal,
        code: await store.codeOf(goal.nodeID),
        record: await store.goalRecord(goal.nodeID),
        review_refs: (await store.goalReviews(goal.nodeID)).map((review) => review.nodeID),
    }));
    const knowledge = (await store.knowledge()).map((item) => ({
        ...item,
        log_refs: lookup.relatedIDs(item.nodeID, "basis", "log"),
    }));
    const hypotheses = (await store.hypotheses()).map((hypothesis) => ({
        ...hypothesis,
        knowledge_refs: lookup.relatedIDs(hypothesis.nodeID, "basis", "knowledge"),
        log_refs: lookup.relatedIDs(hypothesis.nodeID, "basis", "log"),
    }));
    return {
        workspace_id: workspaceID,
        summary: {
            goals_total: goals.length,
            goals_met: goals.filter((goal) => goal.status === "met").length,
            tasks_total: tasks.length,
            tasks_in_progress: tasks.filter((task) => task.status === "in_progress").length,
            tasks_completed: tasks.filter((task) => task.status === "completed").length,
            knowledge_total: knowledge.length,
            hypotheses_total: hypotheses.length,
            edges_total: graph.edges.length,
        },
        // 黑板只按连线类型, 两端与验证结论计数 (支持/反驳, 依据数); 完整连线经 graph 路由读取.
        graph: {
            ...graph,
            edges: graph.edges.map(({ source_node_id, target_node_id, rel, outcome }) => ({
                source_node_id,
                target_node_id,
                rel,
                outcome,
            })),
        },
        goals,
        knowledge,
        logs: await store.logs(),
        hypotheses,
        tasks,
        goal_reviews: await store.goalReviews(),
    };
}

async function goalIDOfRoute(store, request) {
    const raw = text(request.path_values?.goal_id).trim();
    if (!raw) return null;
    const id = (await store.refOf(raw)) ?? raw;
    return (await store.goalByID(id)) ? id : null;
}

async function taskIDOfRoute(store, request) {
    const raw = text(request.path_values?.task_id).trim();
    if (!raw) return null;
    const id = (await store.refOf(raw)) ?? raw;
    return (await store.taskByID(id)) ? id : null;
}

async function createKnowledge(store, body, request) {
    const claim = text(body.claim).trim();
    if (!claim) return failure(400, say(request, "claim must not be empty", "claim不能为空"));
    const logRefs = Array.isArray(body.log_refs) ? body.log_refs : [];
    if (logRefs.some((value) => typeof value !== "string" || !value.trim()))
        return failure(400, say(request, "log_refs must be an array of node IDs", "log_refs必须是节点ID数组"));
    let goalID = null;
    if (body.goal_id != null && text(body.goal_id).trim() !== "") {
        const raw = text(body.goal_id).trim();
        const resolved = (await store.refOf(raw)) ?? raw;
        if (!(await store.goalByID(resolved))) return failure(400, noGoal(request));
        goalID = resolved;
    }
    const material = text(body.text).trim();
    const result = await store.recordUserKnowledge({
        claim,
        summary: text(body.summary).trim() || "Knowledge material recorded by the user",
        body: material,
        logIDs: logRefs,
        withLog: Boolean(material),
        goalID,
    });
    return ok({
        knowledge_id: result.knowledgeID,
        log_id: result.logID,
        created_by: USER_ACTOR,
        status: "valid",
    });
}

async function consolidationView(store, goalID) {
    const record = await store.consolidationOf(goalID);
    return {
        knowledge: (await store.goalKnowledge(goalID)).length,
        sessions: record?.sessions ?? 0,
        requested: Boolean(record?.requestedAt),
        blocker: await store.consolidationBlocker(goalID),
    };
}
async function goalConsolidation(store, request) {
    const goalID = await goalIDOfRoute(store, request);
    if (!goalID) return failure(404, noGoal(request));
    return ok(await consolidationView(store, goalID));
}
async function requestConsolidation(store, request) {
    const goalID = await goalIDOfRoute(store, request);
    if (!goalID) return failure(404, noGoal(request));
    await store.requestConsolidation(goalID);
    return ok(await consolidationView(store, goalID));
}

/** 写入落库后异步唤醒 Automator, 唤醒失败仅记日志. */
async function wake(ctx, workspaceID, teamID = 0) {
    if (typeof ctx?.call !== "function") return;
    try {
        await ctx.call("automator.wake", {
            automator: AUTOMATOR.id,
            ...(teamID > 0 ? { team_id: teamID } : {}),
        });
    } catch (error) {
        console.error(`waking the Automator failed (workspace ${workspaceID}): ${error?.message ?? error}`);
    }
}

async function stopSession(ctx, sessionID) {
    if (!(sessionID > 0) || typeof ctx?.call !== "function") return;
    try {
        await ctx.call("session.stop", { session_id: sessionID });
    } catch (error) {
        console.error(`stopping session #${sessionID} failed: ${error?.message ?? error}`);
    }
}

export function routeHandlers(stores) {
    const handle =
        (fn, { wakes = false } = {}) =>
        async (ctx, request) => {
            const workspaceID = Number(request.path_values?.id) || 0;
            if (workspaceID <= 0) return failure(400, say(request, "Invalid workspace id", "工作空间id不合法"));
            let response;
            try {
                const store = stores.for(workspaceID);
                response = await fn(store, workspaceID, request, ctx);
            } catch (error) {
                return failure(Number.isInteger(error?.status) ? error.status : 400, error?.message ?? error);
            }
            if (wakes && response.status === 200) await wake(ctx, workspaceID);
            return response;
        };
    const write = (fn) =>
        handle((store, _workspaceID, request, ctx) => fn(store, request.body ?? {}, request, ctx), { wakes: true });
    const versioned = (fn) =>
        handle(async (store, workspaceID, request) => {
            const version = await store.version();
            if ([request.query?.v].flat()[0] === version) return ok({ unchanged: true, version });
            const response = await fn(store, workspaceID, request);
            const data = response.body?.data;
            return response.status === 200 && data && typeof data === "object" && !Array.isArray(data)
                ? ok({ ...data, version })
                : response;
        });
    const query = (request) =>
        Object.fromEntries(Object.entries(request.query ?? {}).map(([k, v]) => [k, [v].flat()[0]]));

    return {
        "ocellus-batch": handle(async (store, workspaceID, request, ctx) => {
            const res = await store.syncOcellus(request.body ?? {});
            if (res.wake) await wake(ctx, workspaceID);
            return ok({
                applied: res.applied,
                rejected: res.rejected,
                signaled: res.signaled,
                woke: res.wake,
            });
        }),
        "config-get": handle(async (store) => ok({ max_task_concurrency: await store.maxTaskConcurrency() })),
        "config-set": write(async (store, body) =>
            ok({ max_task_concurrency: await store.setMaxTaskConcurrency(body.max_task_concurrency) }),
        ),
        // 选择框的选项按输入带 q (标题或短编号, 不区分大小写) 与 limit (至多 MAX_OPTIONS) 现查, 选中项按 ids (逗号分隔的编号) 取名字
        "goals-list": versioned(async (store, _id, request) => {
            const q = query(request);
            const statusFilter = text(q.status).trim();
            const teamFilter = Number(q.team_id) || 0;
            const parentFilter = q.parent_goal_id ? ((await store.refOf(q.parent_goal_id)) ?? q.parent_goal_id) : "";
            const needle = text(q.q).trim().toLowerCase();
            const limit = q.limit === undefined || q.limit === "" ? 0 : Number(q.limit);
            if (!Number.isInteger(limit) || limit < 0 || limit > MAX_OPTIONS)
                return failure(400, say(request, `invalid limit: ${q.limit}`, `limit 不合法: ${q.limit}`));
            const ids = text(q.ids).trim()
                ? await Array.fromAsync(
                      text(q.ids).split(","),
                      async (id) => (await store.refOf(id.trim())) ?? id.trim(),
                  )
                : null;
            const all = await store.goals();
            const filtered = all
                .filter(
                    (g) =>
                        (!statusFilter || statusFilter === "all" || g.status === statusFilter) &&
                        (!teamFilter || g.teamID === teamFilter) &&
                        (!parentFilter || g.parentGoalID === parentFilter) &&
                        (!ids || ids.includes(g.nodeID)),
                )
                .toSorted(
                    (a, b) =>
                        (a.status === "open" ? 0 : 1) - (b.status === "open" ? 0 : 1) || b.updatedAt - a.updatedAt,
                );
            const matched = [];
            for (const g of filtered) {
                if (limit > 0 && matched.length === limit) break;
                const fields = needle ? [g.title, await store.codeOf(g.nodeID)] : [];
                if (!needle || fields.some((v) => text(v).toLowerCase().includes(needle))) matched.push(g);
            }
            const items = await Array.fromAsync(matched, async (g) => await goalView(store, g, all));
            return ok({ items });
        }),
        "goal-create": handle(async (store, workspaceID, request, ctx) => {
            const body = request.body ?? {};
            const title = text(body.title).trim();
            if (!title) return failure(400, say(request, "title must not be empty", "目标标题不能为空"));
            const teamID = Number(body.team_id) || 0;
            const rawParent = text(body.parent_goal_id).trim();
            const created = await store.forTeam(teamID).createGoal({
                title,
                remark: text(body.remark),
                teamID,
                parentGoalID: rawParent || null,
                createdBy: USER_ACTOR,
            });
            if (created.wakeAll) await wake(ctx, workspaceID);
            else for (const tid of created.wakeTeams) await wake(ctx, workspaceID, tid);
            const goal = await store.goalByID(created.goalID);
            return ok(await goalView(store, goal));
        }),
        "goal-update": handle(async (store, workspaceID, request, ctx) => {
            const goalID = await goalIDOfRoute(store, request);
            if (!goalID) return failure(404, noGoal(request));
            const body = request.body ?? {};
            const res = await store.updateGoal(goalID, {
                ...(body.title !== undefined ? { title: body.title } : {}),
                ...(body.remark !== undefined ? { remark: body.remark } : {}),
                ...(body.status !== undefined ? { status: body.status } : {}),
                reason: text(body.reason),
                createdBy: USER_ACTOR,
            });
            for (const sid of res.stoppedSessions) await stopSession(ctx, sid);
            if (res.wakeAll) await wake(ctx, workspaceID);
            else for (const tid of res.wakeTeams) await wake(ctx, workspaceID, tid);
            return ok(await goalView(store, await store.goalByID(goalID)));
        }),
        "goal-finish": handle(async (store, workspaceID, request, ctx) => {
            const goalID = await goalIDOfRoute(store, request);
            if (!goalID) return failure(404, noGoal(request));
            const body = request.body ?? {};
            const res = await store.finishGoal(goalID, {
                summary: text(body.summary),
                knowledgeIDs: Array.isArray(body.knowledge_refs) ? body.knowledge_refs : [],
                createdBy: USER_ACTOR,
            });
            for (const sid of res.stoppedSessions) await stopSession(ctx, sid);
            if (res.wakeAll) await wake(ctx, workspaceID);
            else for (const tid of res.wakeTeams) await wake(ctx, workspaceID, tid);
            return ok(await goalView(store, await store.goalByID(goalID)));
        }),
        "tasks-list": versioned(async (store, _id, request) => {
            const q = query(request);
            const goalFilter = q.goal_id ? ((await store.refOf(q.goal_id)) ?? q.goal_id) : "";
            const teamFilter = q.team_id ? Number(q.team_id) : 0;
            const statusFilter = q.status || "";
            const list = goalFilter ? (await store.tasksOfGoal(goalFilter)).reverse() : await store.latestTasks();
            const lookup = await taskLookup(store);
            const items = (await Array.fromAsync(list, async (task) => await taskView(store, task, lookup))).filter(
                (item) =>
                    (!teamFilter || item.team_id === teamFilter) &&
                    (!statusFilter || item.dispatch_status === statusFilter || item.status === statusFilter),
            );
            return ok({ items });
        }),
        "task-create": handle(async (store, workspaceID, request, ctx) => {
            const body = request.body ?? {};
            const title = text(body.title).trim();
            if (!title) return failure(400, say(request, "title must not be empty", "任务标题不能为空"));
            const teamID = Number(body.team_id) || 0;
            const rawGoal = text(body.goal_id).trim();
            const goalID = rawGoal ? ((await store.refOf(rawGoal)) ?? rawGoal) : null;
            const sourceKind = ["user", "session", "team", "automator"].includes(body.source_kind)
                ? body.source_kind
                : "user";
            const sourceSessionID = Number(body.source_session_id) || null;
            const createdBy =
                sourceKind === "session" && sourceSessionID
                    ? { kind: "session", id: String(sourceSessionID) }
                    : USER_ACTOR;
            const created = await store.forTeam(teamID).createStandaloneTask({
                title,
                detail: text(body.detail),
                criteria: text(body.criteria),
                rationale: text(body.rationale),
                goalID,
                teamID,
                role: text(body.role),
                sourceKind,
                sourceSessionID,
                createdBy,
            });
            await wake(ctx, workspaceID, created.teamID);
            return ok(await taskView(store, await store.taskByID(created.taskID)));
        }),
        "task-pause": handle(async (store, workspaceID, request, ctx) => {
            const taskID = await taskIDOfRoute(store, request);
            if (!taskID) return failure(404, noTask(request));
            const dispatch = await store.dispatchOf(taskID);
            if (!dispatch) return failure(409, say(request, "Task has no active dispatch", "任务尚未派发"));
            const { dispatch: paused, sessionID } = await store.pauseDispatch(dispatch.nodeID);
            if (sessionID) await stopSession(ctx, sessionID);
            await wake(ctx, workspaceID, paused.teamID);
            return ok(await taskView(store, await store.taskByID(taskID)));
        }),
        "task-continue": handle(async (store, workspaceID, request, ctx) => {
            const taskID = await taskIDOfRoute(store, request);
            if (!taskID) return failure(404, noTask(request));
            const dispatch = await store.dispatchOf(taskID);
            if (!dispatch) return failure(409, say(request, "Task has no dispatch", "任务尚未派发"));
            const { dispatch: resumed } = await store.continueDispatch(dispatch.nodeID, text(request.body?.reason));
            await wake(ctx, workspaceID, resumed.teamID);
            return ok(await taskView(store, await store.taskByID(taskID)));
        }),
        "task-retry": handle(async (store, workspaceID, request, ctx) => {
            const taskID = await taskIDOfRoute(store, request);
            if (!taskID) return failure(404, noTask(request));
            const res = await store.retryTask(taskID, { reason: text(request.body?.reason), createdBy: USER_ACTOR });
            await wake(ctx, workspaceID, res.team_id);
            return ok(await taskView(store, await store.taskByID(taskID)));
        }),
        "task-cancel": handle(async (store, workspaceID, request, ctx) => {
            const taskID = await taskIDOfRoute(store, request);
            if (!taskID) return failure(404, noTask(request));
            const res = await store.cancelTask(taskID, text(request.body?.reason));
            if (res.session_id) await stopSession(ctx, res.session_id);
            await wake(ctx, workspaceID, res.team_id);
            return ok(await taskView(store, await store.taskByID(taskID)));
        }),
        events: handle(async (store, _id, request) => {
            const q = query(request);
            try {
                return ok(
                    await eventPage(store, {
                        after: q.after === undefined ? 0 : Number(q.after),
                        limit: q.limit === undefined ? 50 : Number(q.limit),
                        kinds: q.kinds ? String(q.kinds).split(",").filter(Boolean) : [],
                    }),
                );
            } catch (error) {
                return failure(400, error.message);
            }
        }),
        graph: versioned(async (store, workspaceID, request) => {
            const limit = Number([request.query?.limit].flat()[0]);
            return ok(
                await buildGraphData(
                    store,
                    workspaceID,
                    Number.isInteger(limit) && limit > 0 && limit <= MAX_GRAPH_LIMIT ? limit : DEFAULT_GRAPH_LIMIT,
                    {
                        include_cold: [request.query?.cold].flat()[0] !== "true",
                        ...Object.fromEntries(
                            ["node_id", "in_depth", "out_depth", "overview", "expand_digest_ids"]
                                .filter((k) => request.query?.[k] !== undefined)
                                .map((k) => {
                                    const v = [request.query[k]].flat()[0];
                                    return [
                                        k,
                                        k.endsWith("_depth")
                                            ? Number(v)
                                            : k === "overview"
                                              ? v === "true"
                                              : k === "expand_digest_ids"
                                                ? String(v).split(",").filter(Boolean)
                                                : v,
                                    ];
                                }),
                        ),
                    },
                ),
            );
        }),
        node: versioned(async (store, _workspaceID, request) => {
            const nodeID = text(request.path_values?.node_id);
            const node = await nodeData(store, nodeID);
            return node
                ? ok(node)
                : failure(
                      404,
                      say(request, `This workspace has no node ${nodeID}`, `这个工作空间里没有节点 ${nodeID}`),
                  );
        }),
        workbench: versioned(async (store, workspaceID) => ok(await workbench(store, workspaceID))),
        "goal-consolidation": versioned(
            async (store, _workspaceID, request) => await goalConsolidation(store, request),
        ),
        "goal-consolidate": handle(async (store, _workspaceID, request) => await requestConsolidation(store, request), {
            wakes: true,
        }),
        "knowledge-create": write(createKnowledge),
    };
}
