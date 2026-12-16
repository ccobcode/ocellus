// 会话登记与任务, 以 Store 的方法混入: planner 与常驻专家的登记, 会话对账与身份, 任务与派发的完整生命周期, 重试与催办, 执行提交的入口.
import { randomUUID } from "node:crypto";
import {
    AUTOMATOR_ACTOR,
    GOAL_TERMINAL,
    TASK_LIVE,
    TASK_TERMINAL,
    USER_ACTOR,
    camel,
    now,
    sameJSON,
    specOf,
    taskKey,
} from "./model.js";
import { reduceExecutionSubmission } from "./submission.js";
import { record } from "./store-read.js";
import { filterSerial, forEachSerial } from "./serial.js";
import { slotOf } from "./templates.js";

const str = (value) => String(value ?? "");
const unique = (values) => [...new Set(values)];
/** 上游错误退避秒数: 首次立即重试, 随后按 60/300/900s 退避; 第 5 次执行失败判派发失败, planner 转入慢速重试. */
export const RETRY_BACKOFF = [0, 60, 300, 900];
/** planner 重试退避耗尽后的慢速重试间隔 (秒). */
const PLANNER_SLOW_RETRY = 1800;
/** 提取任务调查的假设 ID (去重保序, 写入 targets 关系). */
const targetIDs = (r) => ({
    hypotheses: unique(
        [...(r.hypothesisIDs ?? []), ...(r.hypothesisID ? [r.hypothesisID] : [])].map(str).filter(Boolean),
    ),
});
export const plannerLabel = (sequence) => (sequence === 1 ? "planner" : `planner:${sequence}`);
export function plannerSequence(label) {
    if (label === "planner") return 1;
    const match = /^planner:([1-9]\d*)$/.exec(str(label));
    return match ? Number(match[1]) : 0;
}
export const residentLabel = (role, generation) =>
    generation === 1 ? `resident:${role}` : `resident:${role}:${generation}`;
const labelTarget = (label) => (/^task:.+/.test(str(label)) ? str(label) : null);

export const taskMethods = {
    async currentPlanner() {
        return camel(
            await this._get(
                "SELECT * FROM planners WHERE workspace_id=$ws AND team_id=? ORDER BY sequence DESC LIMIT 1",
                this.teamID,
            ),
        );
    },
    /** 登记新 planner 标签, 序号跳过库内及宿主快照已有序号以避免碰撞. */
    async addPlanner(sessions = []) {
        if (!this.depth) return await this._transaction(() => this.addPlanner(sessions));
        const taken = Math.max(
            0,
            (
                await this._get(
                    "SELECT COALESCE(MAX(sequence),0) value FROM planners WHERE workspace_id=$ws AND team_id=?",
                    this.teamID,
                )
            ).value,
            ...sessions.map((session) => plannerSequence(session.label)),
        );
        await this.put("planners", { team_id: this.teamID, label: plannerLabel(taken + 1), sequence: taken + 1 });
        return await this.currentPlanner();
    },
    /** 记录 planner 异常轮次并按 RETRY_BACKOFF 排程接续 (同一轮去重; 第 5 次起记 exhausted_at 并转入 PLANNER_SLOW_RETRY). */
    async recordPlannerFailure(label, round, error = "") {
        const planner = await this._get(
            "SELECT failed_round,retries,error,exhausted_at FROM planners WHERE workspace_id=$ws AND team_id=? AND label=?",
            this.teamID,
            label,
        );
        if (!planner) return null;
        if (planner.failed_round === round) {
            if (str(error).trim() && !planner.error)
                await this.patch("planners", { team_id: this.teamID, label }, { error: str(error).trim() });
            return await this.currentPlanner();
        }
        const retries = planner.retries + 1;
        const exhausted = retries > RETRY_BACKOFF.length;
        await this.patch(
            "planners",
            { team_id: this.teamID, label },
            {
                failed_round: round,
                retries,
                next_retry_at: now() + (exhausted ? PLANNER_SLOW_RETRY : RETRY_BACKOFF[retries - 1]),
                error: str(error).trim(),
                exhausted_at: planner.exhausted_at ?? (exhausted ? now() : null),
            },
        );
        return await this.currentPlanner();
    },
    async resetPlannerRetries(label) {
        const row = await this._get(
            "SELECT retries,exhausted_at FROM planners WHERE workspace_id=$ws AND team_id=? AND label=?",
            this.teamID,
            label,
        );
        if (row && (row.retries > 0 || row.exhausted_at !== null))
            await this.patch(
                "planners",
                { team_id: this.teamID, label },
                { retries: 0, next_retry_at: null, error: "", exhausted_at: null },
            );
    },
    /** 返回常驻专家当代登记 (未登记时返回只读第 1 代视图, 首次 assignResident 时落库). */
    async resident(role) {
        const row = await this._get(
            "SELECT * FROM residents WHERE workspace_id=$ws AND team_id=? AND role=? ORDER BY generation DESC LIMIT 1",
            this.teamID,
            str(role),
        );
        return row
            ? camel(row)
            : { label: residentLabel(str(role), 1), role: str(role), generation: 1, sessionID: null, dispatchID: null };
    },
    async nextResident(role) {
        const generation = (await this.resident(role)).generation + 1;
        await this.put("residents", {
            team_id: this.teamID,
            label: residentLabel(str(role), generation),
            role: str(role),
            generation,
        });
        return await this.resident(role);
    },
    async residents() {
        return (
            await this._all(
                `SELECT * FROM residents r WHERE r.workspace_id=$ws AND r.team_id=?
             AND generation=(SELECT MAX(generation) FROM residents WHERE workspace_id=$ws AND team_id=r.team_id AND role=r.role) ORDER BY role`,
                this.teamID,
            )
        ).map(camel);
    },
    async residentByLabel(label) {
        return camel(
            await this._get(
                "SELECT * FROM residents WHERE workspace_id=$ws AND team_id=? AND label=?",
                this.teamID,
                str(label),
            ),
        );
    },
    /** 绑定常驻专家当前派发 (未登记时一并落库) 并在已知 sessionID 时挂接常驻会话. */
    async assignResident(resident, dispatchID, sessionID = null) {
        await this.put(
            "residents",
            {
                team_id: this.teamID,
                label: resident.label,
                role: resident.role,
                generation: resident.generation,
                dispatch_id: dispatchID,
            },
            { conflict: { on: ["team_id", "label"], set: ["dispatch_id"] } },
        );
        if (sessionID) await this._attachSession(dispatchID, Number(sessionID), { resident: true });
    },
    async _attachSession(dispatchID, sessionID, { resident = false } = {}) {
        await this.patch(
            "dispatches",
            { node_id: str(dispatchID) },
            resident ? { resident_session_id: sessionID } : { session_id: sessionID },
        );
    },
    sessionOfDispatch(dispatch) {
        return dispatch?.sessionID ?? dispatch?.residentSessionID ?? null;
    },
    /** 返回常驻专家处于活跃态 (ready/running/paused) 的派发, 终态或空闲时返回 null. */
    async residentDispatch(label) {
        const row = await this.residentByLabel(label);
        const dispatch = row?.dispatchID ? await this.dispatchByID(row.dispatchID) : null;
        if (!dispatch) return null;
        return TASK_LIVE.has(dispatch.status) ? dispatch : null;
    },
    async dispatchOfLabel(label) {
        const target = labelTarget(label);
        if (!target) return null;
        const row = await this._get(
            "SELECT node_id FROM dispatches WHERE workspace_id=$ws AND team_id=? AND label=?",
            this.teamID,
            target,
        );
        if (row) return row.node_id;
        if (this.teamID === 0) {
            return (
                (await this._get("SELECT node_id FROM dispatches WHERE workspace_id=$ws AND label=? LIMIT 1", target))
                    ?.node_id ?? null
            );
        }
        return null;
    },
    async dispatchForSessionLabel(label) {
        const resident = await this.residentByLabel(label);
        if (resident?.dispatchID) return await this.dispatchByID(resident.dispatchID);
        const dispatchID = await this.dispatchOfLabel(label);
        return dispatchID ? await this.dispatchByID(dispatchID) : null;
    },
    /** 会话被宿主彻底删除时清理其无派发提交并置空 dispatches/tasks 会话引用, 保留领域节点及其建立者. */
    async forgetSession(id) {
        const sessionID = Number(id) || 0;
        if (!(sessionID > 0)) return 0;
        const unattached = await this._list(
            "SELECT submission_id FROM execution_submissions WHERE workspace_id=$ws AND dispatch_id IS NULL AND session_id=?",
            sessionID,
        );
        return await this._transaction(async () => {
            let changed = 0;
            if (unattached.length) {
                await this._detachSubmissions(unattached);
                changed += await this.drop("execution_submissions", { submission_id: unattached });
            }
            changed += await this.patch("dispatches", { session_id: sessionID }, { session_id: null });
            changed += await this.patch(
                "dispatches",
                { resident_session_id: sessionID },
                { resident_session_id: null },
            );
            changed += await this.patch("tasks", { source_session_id: sessionID }, { source_session_id: null });
            return changed;
        });
    },
    async reconcileSessions(sessions) {
        await this._transaction(async () => {
            for (const session of sessions) {
                const id = Number(session.session_id) || 0;
                const label = str(session.label);
                const gone = session.status === "deleted";
                if (id && gone) await this.forgetSession(id);
                const resident = id ? await this.residentByLabel(label) : null;
                if (resident) {
                    if (resident.sessionID !== id)
                        await this.patch("residents", { team_id: this.teamID, label }, { session_id: id });
                    const dispatch = resident.dispatchID && !gone ? await this.dispatchByID(resident.dispatchID) : null;
                    if (dispatch && dispatch.residentSessionID == null)
                        await this._attachSession(dispatch.nodeID, id, { resident: true });
                    continue;
                }
                const dispatchID = labelTarget(label) ? await this.dispatchOfLabel(label) : null;
                if (labelTarget(label) && !dispatchID) continue;
                const row =
                    !id || gone
                        ? null
                        : dispatchID
                          ? await this._get(
                                "SELECT session_id FROM dispatches WHERE workspace_id=$ws AND node_id=?",
                                dispatchID,
                            )
                          : await this._get(
                                "SELECT session_id FROM planners WHERE workspace_id=$ws AND team_id=? AND label=?",
                                this.teamID,
                                label,
                            );
                if (!row || row.session_id === id) continue;
                await this.patch("dispatches", { session_id: id }, { session_id: null });
                await this.patch("planners", { session_id: id }, { session_id: null });
                if (dispatchID) await this._attachSession(dispatchID, id);
                else await this.patch("planners", { team_id: this.teamID, label }, { session_id: id });
            }
        });
    },
    /** 按顶层会话标签解析 Automator 名下身份 (当前 planner, consolidate:, write:, resident:, task:). */
    async identityOfLabel(label) {
        if (!label) return null;
        if ((await this.currentPlanner())?.label === label)
            return { role: await this.slotRole("planner"), dispatchID: null, taskID: null };
        if (str(label).startsWith("consolidate:")) {
            const rest = str(label).slice("consolidate:".length);
            const stripped = rest.replace(/:[1-9]\d*$/, "");
            const row =
                (await this._get(
                    "SELECT goal_id FROM goal_consolidations WHERE workspace_id=$ws AND active_label=?",
                    label,
                )) ??
                (await this._get(
                    "SELECT goal_id FROM goal_consolidations WHERE workspace_id=$ws AND goal_id=?",
                    rest,
                )) ??
                (stripped !== rest
                    ? await this._get(
                          "SELECT goal_id FROM goal_consolidations WHERE workspace_id=$ws AND goal_id=?",
                          stripped,
                      )
                    : null);
            if (row?.goal_id) {
                return {
                    role: await this.slotRole("curator"),
                    dispatchID: null,
                    taskID: null,
                    goalID: row.goal_id,
                    consolidation: true,
                };
            }
        }
        if (str(label).startsWith("write:")) {
            const rest = str(label).slice("write:".length);
            const stripped = rest.replace(/:[1-9]\d*$/, "");
            const finding =
                (await this.findingByID(rest)) ?? (stripped !== rest ? await this.findingByID(stripped) : null);
            if (finding) {
                return {
                    role: await this.slotRole("writer"),
                    dispatchID: null,
                    taskID: null,
                    findingID: finding.nodeID,
                    writing: true,
                };
            }
        }
        const resident = await this.residentByLabel(label);
        if (resident) {
            const current = await this.residentDispatch(label);
            return {
                role: resident.role,
                dispatchID: current?.nodeID ?? null,
                taskID: current?.taskID ?? null,
                resident: true,
            };
        }
        const dispatchID = await this.dispatchOfLabel(label);
        const dispatch = dispatchID ? await this.dispatchByID(dispatchID) : null;
        return dispatch ? { role: dispatch.role, dispatchID: dispatch.nodeID, taskID: dispatch.taskID } : null;
    },
    _mayPlan(createdBy) {
        return (
            createdBy?.kind === "automator" || (createdBy?.kind === "session" && slotOf(createdBy.role) === "planner")
        );
    },
    /** 仅 abandoned 视作可重派结束 (failed 保留原地重试). */
    dispatchOver(dispatch) {
        return dispatch?.status === "abandoned";
    },
    /** 终态判定 (succeeded 或 abandoned). */
    dispatchSettled(dispatch) {
        return Boolean(dispatch && TASK_TERMINAL.has(dispatch.status));
    },
    /** 创建用户或会话发起的外部任务与首次派发 (ready), 并向目标团队发出 task.submitted. */
    async createStandaloneTask({
        title,
        detail = "",
        criteria = "",
        rationale = "",
        goalID = null,
        teamID = this.teamID,
        role = "",
        sourceKind = "user",
        sourceSessionID = null,
        createdBy = USER_ACTOR,
    }) {
        const subject = str(title).trim();
        if (!subject) throw Object.assign(new Error("Task title cannot be empty"), { status: 400 });
        const ownerTeam = Number(teamID) || this.teamID || 0;
        const targetStore = this.forTeam(ownerTeam);
        return await this._transaction(async () => {
            let resolvedGoalID = null;
            if (goalID) {
                const goal = await this.goalByID(goalID);
                if (!goal) throw Object.assign(new Error(await this.missingText(goalID, "goal")), { status: 404 });
                if (GOAL_TERMINAL.has(goal.status))
                    throw Object.assign(new Error("Goal is already closed"), { status: 409 });
                if (ownerTeam > 0 && goal.teamID > 0 && goal.teamID !== ownerTeam)
                    throw Object.assign(new Error("Task team does not match the goal's team"), { status: 409 });
                resolvedGoalID = goal.nodeID;
            }
            const execRole = str(role).trim() || (await targetStore.slotRole("executor"));
            const detailText = str(detail).trim();
            const criteriaText = str(criteria).trim();
            const prompt = [
                subject,
                detailText ? `\nDetails:\n${detailText}` : "",
                criteriaText ? `\nAcceptance criteria:\n${criteriaText}` : "",
            ]
                .filter(Boolean)
                .join("\n");
            const at = now();
            const spec = {
                goalID: resolvedGoalID,
                role: execRole,
                external: true,
                ...(criteriaText ? { criteria: criteriaText } : {}),
            };
            const taskID = await this.create(
                "task",
                {
                    team_id: ownerTeam,
                    source_kind: sourceKind,
                    source_session_id: sourceSessionID ? Number(sourceSessionID) : null,
                    subject,
                    action: detailText || subject,
                    reason: str(rationale).trim(),
                    criteria: criteriaText,
                    role: execRole,
                    spec,
                    status: "in_progress",
                    result: "",
                    created_at: at,
                    updated_at: at,
                },
                { by: createdBy },
            );
            const dispatchID = await targetStore._insertDispatch({
                taskID,
                goalID: resolvedGoalID,
                role: execRole,
                prompt,
                dispatchSeq: 1,
            });
            const dispatch = await this.dispatchByID(dispatchID);
            await targetStore.emit("task.submitted", taskID, `task.submitted:${taskID}`, {
                task_id: taskID,
                subject,
                detail: detailText,
                criteria: criteriaText,
                goal_id: resolvedGoalID,
                source_kind: sourceKind,
            });
            return { taskID, dispatchID, label: dispatch.label, teamID: ownerTeam };
        });
    },
    /** planner 创建任务与第 1 次派发 (须绑定目标); 同 subject 内容一致时幂等返回 (上次 abandoned 则重派). */
    async createTaskWithDispatch(r) {
        return await this._transaction(async () => {
            const prompt = str(r.summary).trim();
            if (!prompt) throw new Error("A dispatch requires a task body (summary)");
            if (!r.goalID || !(await this.goalByID(r.goalID)))
                throw new Error("A task must serve an existing goal (goal_id)");
            await this.validateAssetRefs(r.assetIDs ?? []);
            const spec = { ...(r.spec ?? {}), goalID: r.goalID };
            const role = str(r.role) || (await this.slotRole("executor"));
            const existing = (
                await this._typedNodes(
                    "task",
                    "WHERE d.subject=? ORDER BY d.created_at DESC,d.rowid DESC LIMIT 1",
                    str(r.subject).trim(),
                )
            )[0];
            const last = existing && (await this.dispatchOf(existing.nodeID));
            if (existing) {
                const same = (a, b) => JSON.stringify(a ?? []) === JSON.stringify(b ?? []);
                const targets = await this.targetsOf(existing.nodeID);
                const unchanged =
                    existing.action === str(r.action) &&
                    existing.reason === str(r.reason) &&
                    existing.role === role &&
                    sameJSON(existing.spec, spec) &&
                    same(targets.hypotheses, targetIDs(r).hypotheses) &&
                    same(await this.taskStatedBasisIDs(existing.nodeID), r.basisKnowledgeIDs) &&
                    same(await this.taskDependencies(existing.nodeID), r.blockedBy) &&
                    last?.summary === prompt;
                if (unchanged) {
                    if (this.dispatchOver(last))
                        return {
                            taskID: existing.nodeID,
                            dispatchID: await this.redispatch(existing.nodeID, r.createdBy),
                            duplicate: false,
                            redispatched: last.nodeID,
                        };
                    return { taskID: existing.nodeID, dispatchID: last.nodeID, duplicate: true };
                }
                if (!last || !this.dispatchSettled(last)) {
                    const state = last ? last.status : "not yet dispatched";
                    throw new Error(
                        `${await this.labelOf(existing.nodeID)} already uses this subject and is still open (${state}). Changing its content requires withdrawal with motive__task_withdraw and creation of a new task.`,
                    );
                }
            }
            const taskID = await this._createTask({ ...r, id: r.taskID ?? r.id ?? null, role });
            const dispatchID = await this._createDispatch({
                taskID,
                goalID: r.goalID,
                role,
                summary: prompt,
                createdBy: r.createdBy,
            });
            return { taskID, dispatchID, duplicate: false };
        });
    },
    async _createTask(r) {
        if (!this._mayPlan(r.createdBy)) throw new Error("Only the planner can create tasks");
        if (!(await this.goalByID(r.goalID))) throw new Error("A task must identify its goal");
        const spec = { ...(r.spec ?? {}), goalID: r.goalID };
        const id = await this.create(
            "task",
            {
                team_id: this.teamID,
                source_kind: r.createdBy?.kind === "automator" ? "automator" : "team",
                source_session_id: r.createdBy?.kind === "session" ? Number(r.createdBy.id) || null : null,
                subject: str(r.subject || r.action).trim(),
                action: str(r.action),
                reason: str(r.reason),
                criteria: str(r.criteria),
                role: str(r.role) || (await this.slotRole("executor")),
                spec,
                status: "in_progress",
                result: "",
                created_at: now(),
                updated_at: now(),
            },
            { id: r.id ?? null, by: r.createdBy },
        );
        await this._attachTask(id, r);
        return id;
    },
    async _attachTask(id, r) {
        const createdBy = r.createdBy;
        await this.linkAssets(id, r.assetIDs ?? [], { createdBy });
        await this.addReferences(
            id,
            [
                ...(r.basisKnowledgeIDs ?? []).map((ref, position) => ({
                    kind: "knowledge",
                    id: ref,
                    role: "basis",
                    position,
                })),
                ...(r.blockedBy ?? []).map((ref, position) => ({
                    kind: "task",
                    id: ref,
                    role: "blocked_by",
                    position,
                })),
            ],
            { createdBy },
        );
        if (createdBy?.kind === "session") {
            const stated = new Set(r.basisKnowledgeIDs ?? []);
            await this.addReferences(
                id,
                (await this.receivedKnowledgeIDs())
                    .filter((knowledgeID) => !stated.has(knowledgeID))
                    .map((knowledgeID, position) => ({
                        kind: "knowledge",
                        id: knowledgeID,
                        role: "context",
                        position,
                    })),
                { createdBy: AUTOMATOR_ACTOR },
            );
        }
        const targets = targetIDs(r);
        for (const hypothesisID of targets.hypotheses)
            if (!(await this.hypothesisByID(hypothesisID))) throw new Error(`Hypothesis ${hypothesisID} not found`);
        await forEachSerial(
            targets.hypotheses,
            async (targetNodeID, position) =>
                await this.relate({
                    sourceNodeID: id,
                    kind: "targets",
                    targetNodeID,
                    createdBy,
                    sourceReasoningBatchID: await this._batchOf(createdBy),
                    position,
                }),
        );
    },
    async taskByID(id) {
        return await this._typedNode("task", id);
    },
    async tasks() {
        return await this._typedNodes("task", "ORDER BY d.created_at,d.rowid");
    },
    async tasksOfGoal(goalID) {
        if (typeof goalID !== "string")
            return (await this.tasks()).filter((task) => specOf(task.spec).goalID === goalID);
        return await this._typedNodes("task", "WHERE (d.spec->>'goalID')=? ORDER BY d.created_at,d.rowid", goalID);
    },
    async dispatchesOfGoal(goalID) {
        if (typeof goalID !== "string") {
            const tasks = new Set((await this.tasksOfGoal(goalID)).map((task) => task.nodeID));
            return (await this.dispatches()).filter((dispatch) => tasks.has(dispatch.taskID));
        }
        return (
            await this._all(
                `SELECT d.* FROM dispatches d JOIN tasks i ON i.workspace_id=$ws AND i.node_id=d.task_id
             WHERE d.workspace_id=$ws AND (i.spec->>'goalID')=? ORDER BY d.created_at,d.rowid`,
                goalID,
            )
        ).map((row) => record("dispatches", row));
    },
    async latestTasks(limit = 400) {
        return await this._typedNodes("task", "ORDER BY d.created_at DESC,d.rowid DESC LIMIT ?", limit);
    },
    async taskDependencies(taskID) {
        return await this.relatedIDs(taskID, "blocked_by");
    },
    async taskBasisKnowledgeIDs(taskID) {
        return await this.relatedIDs(taskID, "basis", "knowledge");
    },
    /** 将回执后补充提交中的 remaining 去重并入任务回执. */
    async _addRemaining(taskID, items) {
        const task = await this.taskByID(taskID);
        if (!task?.receipt) return;
        const remaining = unique([...(task.receipt.remaining ?? []), ...items.map((item) => str(item).trim())]).filter(
            Boolean,
        );
        await this.update(taskID, { receipt: { ...task.receipt, remaining } });
    },
    /** 任务建立者显式声明的 basis 知识库 ID (不含系统补充的 context). */
    async taskStatedBasisIDs(taskID) {
        const creator = (await this.nodeByID(taskID))?.createdByKind;
        return (await this.relations({ source: taskID, kind: "basis" }))
            .filter((relation) => relation.targetNodeType === "knowledge" && relation.createdByKind === creator)
            .sort((a, b) => a.position - b.position)
            .map((relation) => relation.targetNodeID);
    },
    /** 提取 planner 上次派发以来经推理批次收到的知识库 ID (自动记为新任务 context 边). */
    async receivedKnowledgeIDs() {
        const start = (await this.openReasoning())?.createdAt ?? now();
        const since =
            (
                await this._get(
                    `SELECT MAX(i.created_at) at FROM tasks i JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=i.node_id
                 WHERE i.workspace_id=$ws AND n.created_by_kind='session' AND i.created_at<to_timestamp(?)`,
                    start,
                )
            )?.at ?? 0;
        const produced = async (sql, id) => (await this._all(sql, id)).map((row) => row.node_id);
        const ids = (
            await Array.fromAsync(
                await this._all(
                    `SELECT q.trigger_kind,q.trigger_node_id FROM reasoning_queue q
             JOIN reasoning_batches b ON b.workspace_id=$ws AND b.team_id=? AND q.seq>b.from_seq AND q.seq<=b.to_seq
             WHERE q.workspace_id=$ws AND b.created_at>=to_timestamp(?) ORDER BY q.seq`,
                    this.teamID,
                    since,
                ),
                async ({ trigger_kind: kind, trigger_node_id: id }) => {
                    if (["knowledge.created", "knowledge.refuted", "knowledge.superseded"].includes(kind)) return [id];
                    if (kind === "task.completed" || kind === "task.abandoned")
                        return await produced(
                            `SELECT DISTINCT i.node_id,i.created_at,i.rowid FROM relations r
                     JOIN knowledge i ON i.workspace_id=$ws AND i.node_id=r.target_node_id
                     WHERE r.workspace_id=$ws AND r.kind='produces' AND r.source_node_id=? ORDER BY i.created_at,i.rowid`,
                            id,
                        );
                    if (kind === "dispatch.failed") return await this.dispatchKnowledgeIDs(id);
                    return [];
                },
            )
        ).flat();
        return await filterSerial(unique(ids), async (id) => await this.knowledgeByID(id));
    },
    async _createDispatch({ taskID, goalID = null, role, summary, key }) {
        const prompt = str(summary).trim();
        if (!prompt) throw new Error("A dispatch requires a task body (summary)");
        const existing = await this.dispatchOf(taskID);
        if (existing) {
            if (existing.summary !== prompt) throw new Error("A dispatch cannot change the summary of the same task");
            return existing.nodeID;
        }
        if (!(await this.taskByID(taskID))) throw new Error("A dispatch must belong to an existing task");
        return await this._insertDispatch({ taskID, goalID, role, prompt, key, dispatchSeq: 1 });
    },
    async _insertDispatch({ taskID, goalID = null, role, prompt, key, dispatchSeq }) {
        const resolvedGoal = goalID ?? specOf((await this.taskByID(taskID))?.spec).goalID ?? null;
        const label = taskKey(taskID, dispatchSeq);
        const id = randomUUID();
        const at = now();
        await this.put("dispatches", {
            node_id: id,
            key: str(key) || label,
            team_id: this.teamID,
            task_id: taskID,
            dispatch_seq: dispatchSeq,
            label,
            goal_id: resolvedGoal,
            role: str(role),
            slot: slotOf(str(role)),
            summary: prompt,
            status: "ready",
            error: "",
            result: "",
            end_reason: "",
            remark: "",
            created_at: at,
            updated_at: at,
        });
        return id;
    },
    /** 原执行会话已删时静默放弃当前派发并新建下一序号派发. */
    async replaceDispatch(dispatchID, reason, createdBy) {
        return await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            const at = now();
            await this.patch(
                "dispatches",
                { node_id: str(dispatchID) },
                {
                    status: "abandoned",
                    error: str(reason),
                    end_reason: str(reason),
                    ended_at: at,
                    updated_at: at,
                },
            );
            await this.clearDispatchRetry(dispatchID);
            return await this.redispatch(dispatch.taskID, createdBy);
        });
    },
    /** 沿用原任务正文与角色创建 dispatch_seq+1 新派发, 并将任务置回 in_progress. */
    async redispatch(taskID, createdBy) {
        return await this._transaction(async () => {
            const last = await this.dispatchOf(taskID);
            if (!last) throw new Error("This task has never been dispatched");
            const nextSeq =
                ((
                    await this._get(
                        "SELECT MAX(dispatch_seq) n FROM dispatches WHERE workspace_id=$ws AND task_id=?",
                        taskID,
                    )
                ).n ?? 0) + 1;
            const ownerStore = this.forTeam(last.teamID ?? this.teamID);
            const dispatchID = await ownerStore._insertDispatch({
                taskID,
                goalID: last.goalID ?? null,
                role: last.role,
                prompt: last.summary,
                dispatchSeq: nextSeq,
            });
            await this.update(taskID, { status: "in_progress", updated_at: now() });
            return dispatchID;
        });
    },
    async dispatchByID(id) {
        return record(
            "dispatches",
            await this._get("SELECT * FROM dispatches WHERE workspace_id=$ws AND node_id=?", str(id)),
        );
    },
    async dispatchOf(taskID) {
        const row = await this._get(
            "SELECT * FROM dispatches WHERE workspace_id=$ws AND task_id=? ORDER BY dispatch_seq DESC,created_at DESC,rowid DESC LIMIT 1",
            str(taskID),
        );
        return record("dispatches", row);
    },
    async dispatchesOf(taskID) {
        return (
            await this._all(
                "SELECT * FROM dispatches WHERE workspace_id=$ws AND task_id=? ORDER BY dispatch_seq,created_at,rowid",
                str(taskID),
            )
        ).map((row) => record("dispatches", row));
    },
    async dispatches() {
        return (await this._all("SELECT * FROM dispatches WHERE workspace_id=$ws ORDER BY created_at,rowid")).map(
            (row) => record("dispatches", row),
        );
    },
    async teamDispatches() {
        return (
            await this._all(
                "SELECT * FROM dispatches WHERE workspace_id=$ws AND team_id=? ORDER BY created_at,rowid",
                this.teamID,
            )
        ).map((row) => record("dispatches", row));
    },
    /** 本团队此刻需要 planner: 有进行中的目标或未进入终态的外部任务派发 (Automator 据此拉起 planner, 事件清理据此判定谁还在读). */
    async plannerWanted() {
        return (await this.goals(true)).length > 0 || (await this.activeExternalDispatches()).length > 0;
    },
    /** 当前团队尚未进入终态的外部任务派发 (用于无进行中目标时也自动拉起 planner 或推进外部任务). */
    async activeExternalDispatches() {
        return await filterSerial(await this.teamDispatches(), async (dispatch) => {
            if (TASK_TERMINAL.has(dispatch.status)) return false;
            const task = await this.taskByID(dispatch.taskID);
            return Boolean(specOf(task?.spec).external);
        });
    },
    async dispatchView(dispatchID) {
        const dispatch = await this.dispatchByID(dispatchID);
        if (!dispatch) return null;
        return {
            key: dispatch.label,
            label: dispatch.label,
            dispatch: dispatch.dispatchSeq,
            task_id: dispatch.taskID,
            dispatch_id: dispatch.nodeID,
            team_id: dispatch.teamID,
            goal_id: dispatch.goalID ?? null,
            role: dispatch.role,
            status: dispatch.status,
            session_id: this.sessionOfDispatch(dispatch),
            resident_session_id: dispatch.residentSessionID ?? null,
            result: dispatch.result,
            end_reason: dispatch.endReason || dispatch.error,
            error: dispatch.error,
            run: dispatch.run,
            created_at: dispatch.createdAt,
            started_at: dispatch.startedAt,
            ended_at: dispatch.endedAt,
        };
    },
    async taskDispatches(taskID) {
        return await Array.fromAsync(
            await this.dispatchesOf(taskID),
            async (dispatch) => await this.dispatchView(dispatch.nodeID),
        );
    },
    async latestTaskDispatch(taskID) {
        const last = await this.dispatchOf(taskID);
        return last ? await this.dispatchView(last.nodeID) : null;
    },
    /** 启动一轮派发执行: 置为 running, run+1, 重置任务为 in_progress 并清空退避催办. */
    async startRun(dispatchID) {
        await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            const at = now();
            await this.patch(
                "dispatches",
                { node_id: str(dispatchID) },
                {
                    status: "running",
                    run: dispatch.run + 1,
                    started_at: dispatch.startedAt ?? at,
                    error: "",
                    end_reason: "",
                    notified_status: "",
                    ended_at: null,
                    updated_at: at,
                },
            );
            await this.update(dispatch.taskID, { status: "in_progress", updated_at: at });
            await this.clearDispatchRetry(dispatchID);
        });
    },
    async markDispatchNotified(dispatchID, status) {
        await this.patch(
            "dispatches",
            { node_id: str(dispatchID) },
            { notified_status: str(status), updated_at: now() },
        );
    },
    async clearDispatchRemark(dispatchID) {
        await this.patch("dispatches", { node_id: str(dispatchID) }, { remark: "", updated_at: now() });
    },
    /** 暂停派发 (ready/running -> paused) 并清空退避记录. */
    async pauseDispatch(dispatchID) {
        return await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            if (!dispatch) throw Object.assign(new Error(`Dispatch ${dispatchID} not found`), { status: 404 });
            if (!["ready", "running"].includes(dispatch.status))
                throw Object.assign(new Error(`Task is ${dispatch.status} and cannot be paused`), {
                    status: 409,
                });
            await this.patch("dispatches", { node_id: dispatch.nodeID }, { status: "paused", updated_at: now() });
            await this.clearDispatchRetry(dispatch.nodeID);
            return { dispatch: await this.dispatchByID(dispatch.nodeID), sessionID: this.sessionOfDispatch(dispatch) };
        });
    },
    /** 继续派发: paused 置回 ready 等待 Automator 接续; running 且退避中时立即清零退避到期时间. */
    async continueDispatch(dispatchID, reason = "") {
        return await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            if (!dispatch) throw Object.assign(new Error(`Dispatch ${dispatchID} not found`), { status: 404 });
            if (dispatch.goalID && GOAL_TERMINAL.has((await this.goalByID(dispatch.goalID))?.status))
                throw Object.assign(new Error("The goal served by this task is already closed"), { status: 409 });
            if (dispatch.status === "paused") {
                await this.patch(
                    "dispatches",
                    { node_id: dispatch.nodeID },
                    { status: "ready", remark: str(reason).trim() || "Continued by the user", updated_at: now() },
                );
                await this.clearDispatchRetry(dispatch.nodeID);
                return { dispatch: await this.dispatchByID(dispatch.nodeID) };
            }
            if (dispatch.status === "running") {
                const retry = await this.dispatchRetry(dispatch.nodeID);
                if (retry?.attempts > 0 && retry.nextRetryAt !== null && retry.nextRetryAt > now()) {
                    await this.patch("dispatch_retries", { dispatch_id: dispatch.nodeID }, { next_retry_at: null });
                    return { dispatch: await this.dispatchByID(dispatch.nodeID) };
                }
            }
            throw Object.assign(new Error(`Task is ${dispatch.status} and cannot be continued`), {
                status: 409,
            });
        });
    },
    /** 响应 session.input 事件: 将用户直接续跑的 paused/failed 派发同步回 running 并清空退避. */
    async resumeFromInput(dispatchID) {
        return await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            if (!dispatch || !["paused", "failed"].includes(dispatch.status)) return null;
            if (dispatch.goalID && GOAL_TERMINAL.has((await this.goalByID(dispatch.goalID))?.status)) return null;
            const fromFailed = dispatch.status === "failed";
            const at = now();
            await this.patch(
                "dispatches",
                { node_id: dispatch.nodeID },
                {
                    status: "running",
                    ...(fromFailed ? { run: dispatch.run + 1 } : {}),
                    started_at: dispatch.startedAt ?? at,
                    error: "",
                    end_reason: "",
                    notified_status: "",
                    ended_at: null,
                    remark: "",
                    updated_at: at,
                },
            );
            await this.update(dispatch.taskID, { status: "in_progress", updated_at: at });
            await this.clearDispatchRetry(dispatch.nodeID);
            return await this.dispatchByID(dispatch.nodeID);
        });
    },
    /** 结局事件去重键: 首派首轮为 kind:nodeID, 其余附加 dispatchID#run. */
    async _outcomeKey(kind, nodeID, dispatch) {
        const first = dispatch.run <= 1 && (await this.dispatchesOf(dispatch.taskID))[0]?.nodeID === dispatch.nodeID;
        return first ? `${kind}:${nodeID}` : `${kind}:${nodeID}:${dispatch.nodeID}#${dispatch.run}`;
    },
    /** 标记派发失败 (保留任务 in_progress 以供重试) 并通知 planner; 所属目标已终态时直接转 abandonDispatch. */
    async failDispatch(dispatchID, reason, { notify = true } = {}) {
        await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            if (!dispatch) return;
            if (dispatch.goalID && GOAL_TERMINAL.has((await this.goalByID(dispatch.goalID))?.status))
                return await this.abandonDispatch(dispatchID, reason, { notify: false });
            const at = now();
            await this.patch(
                "dispatches",
                { node_id: str(dispatchID) },
                {
                    status: "failed",
                    error: str(reason),
                    end_reason: str(reason),
                    ended_at: at,
                    updated_at: at,
                },
            );
            await this.clearDispatchRetry(dispatchID);
            if (notify)
                await this.forTeam(dispatch.teamID).emit(
                    "dispatch.failed",
                    dispatchID,
                    await this._outcomeKey("dispatch.failed", dispatchID, dispatch),
                );
        });
    },
    async abandonTask(taskID, at = now()) {
        if ((await this.taskByID(taskID))?.status === "in_progress")
            await this.update(str(taskID), { status: "abandoned", updated_at: at });
    },
    /** 放弃派发与对应任务; notify 为真时发送 task.abandoned 唤醒 planner. */
    async abandonDispatch(dispatchID, reason, { notify = true } = {}) {
        await this._transaction(async () => {
            const dispatch = await this.dispatchByID(dispatchID);
            if (!dispatch) return;
            const at = now();
            await this.patch(
                "dispatches",
                { node_id: str(dispatchID) },
                {
                    status: "abandoned",
                    error: str(reason),
                    end_reason: str(reason),
                    ended_at: at,
                    updated_at: at,
                },
            );
            await this.abandonTask(dispatch.taskID, at);
            await this.clearDispatchRetry(dispatchID);
            if (notify)
                await this.forTeam(dispatch.teamID).emit(
                    "task.abandoned",
                    dispatch.taskID,
                    `task.abandoned:${dispatchID}`,
                    {
                        dispatch_id: dispatchID,
                    },
                );
        });
    },
    /** 重试最近派发: failed 原地置回 ready 复用会话 (会话已删时由 Automator 替换), abandoned 则新建下一次派发. */
    async retryTask(taskID, { reason = "", createdBy = USER_ACTOR, servedGoal = null } = {}) {
        return await this._transaction(async () => {
            const task = await this.taskByID(taskID);
            if (!task) throw Object.assign(new Error(await this.missingText(taskID, "task")), { status: 404 });
            const label = await this.labelOf(taskID);
            const dispatch = await this.dispatchOf(taskID);
            if (!dispatch) throw Object.assign(new Error(`${label} has never been dispatched`), { status: 409 });
            const gid = dispatch.goalID ?? specOf(task.spec).goalID ?? null;
            if (gid) {
                if (servedGoal) await servedGoal(gid);
                else if (GOAL_TERMINAL.has((await this.goalByID(gid))?.status))
                    throw Object.assign(new Error(`${label} cannot be retried because its goal is closed`), {
                        status: 409,
                    });
            }
            if (dispatch.status === "succeeded")
                throw Object.assign(new Error(`${label} is complete and does not need a retry`), { status: 409 });
            if (TASK_LIVE.has(dispatch.status))
                throw Object.assign(
                    new Error(`${label} is still active (${dispatch.status}) and does not need a retry`),
                    { status: 409 },
                );
            if (dispatch.status === "failed") {
                const at = now();
                await this.patch(
                    "dispatches",
                    { node_id: dispatch.nodeID },
                    {
                        status: "ready",
                        remark: str(reason).trim(),
                        error: "",
                        end_reason: "",
                        notified_status: "",
                        ended_at: null,
                        updated_at: at,
                    },
                );
                await this.update(taskID, { status: "in_progress", updated_at: at });
                await this.clearDispatchRetry(dispatch.nodeID);
                return {
                    task_id: taskID,
                    dispatch_id: dispatch.nodeID,
                    label: dispatch.label,
                    task_key: dispatch.label,
                    team_id: dispatch.teamID,
                    action: "retry",
                };
            }
            const nextID = await this.redispatch(taskID, createdBy);
            const next = await this.dispatchByID(nextID);
            return {
                task_id: taskID,
                dispatch_id: nextID,
                label: next.label,
                task_key: next.label,
                team_id: next.teamID,
                action: "redispatch",
            };
        });
    },
    /** 撤回或取消任务最近一次派发: 派发与任务均转 abandoned, 返回需要立即停止的运行会话 id (如有). */
    async withdrawTask(taskID, reason = "", { by = "planner" } = {}) {
        return await this._transaction(async () => {
            if (!(await this.taskByID(taskID)))
                throw Object.assign(new Error(await this.missingText(taskID, "task")), { status: 404 });
            const label = await this.labelOf(taskID);
            const dispatch = await this.dispatchOf(taskID);
            if (!dispatch)
                throw Object.assign(new Error(`${label} was never dispatched and is already abandoned`), {
                    status: 409,
                });
            if (TASK_TERMINAL.has(dispatch.status))
                throw Object.assign(
                    new Error(`The dispatch for ${label} has ended (${dispatch.status}) and does not need withdrawal`),
                    { status: 409 },
                );
            const why = str(reason).trim();
            const prefix = by === "user" ? "Cancelled by the user" : "Withdrawn by the planner";
            const text = why ? `${prefix}: ${why}` : prefix;
            const at = now();
            const sessionID = dispatch.status === "running" ? this.sessionOfDispatch(dispatch) : null;
            await this.patch(
                "dispatches",
                { node_id: dispatch.nodeID },
                {
                    status: "abandoned",
                    error: text,
                    end_reason: text,
                    ended_at: at,
                    updated_at: at,
                },
            );
            await this.abandonTask(taskID, at);
            await this.clearDispatchRetry(dispatch.nodeID);
            const goalTerminal = Boolean(
                dispatch.goalID && GOAL_TERMINAL.has((await this.goalByID(dispatch.goalID))?.status),
            );
            if (by === "user" && !goalTerminal) {
                await this.forTeam(dispatch.teamID).emit(
                    "task.abandoned",
                    taskID,
                    `task.abandoned:${dispatch.nodeID}`,
                    {
                        dispatch_id: dispatch.nodeID,
                    },
                );
            }
            return {
                task_id: taskID,
                dispatch_id: dispatch.nodeID,
                label: dispatch.label,
                task_key: dispatch.label,
                session_id: sessionID,
                team_id: dispatch.teamID,
                action: "cancel",
            };
        });
    },
    async cancelTask(taskID, reason = "") {
        return await this.withdrawTask(taskID, reason, { by: "user" });
    },
    async dispatchActive(dispatch) {
        if (!dispatch) return false;
        if (dispatch.goalID && (await this.goalByID(dispatch.goalID))?.status !== "open") return false;
        return TASK_LIVE.has(dispatch.status);
    },
    async dispatchRetry(dispatchID) {
        return camel(
            await this._get("SELECT * FROM dispatch_retries WHERE workspace_id=$ws AND dispatch_id=?", dispatchID),
        );
    },
    async clearDispatchRetry(dispatchID) {
        await this.drop("dispatch_retries", { dispatch_id: dispatchID });
    },
    /** 记录执行会话上游错误并按 RETRY_BACKOFF 排程 (同轮去重); 第 5 次返回 exhausted 由 Automator 判派发失败. */
    async recordDispatchFailure(dispatchID, round, error) {
        return await this._transaction(async () => {
            const retry = await this.dispatchRetry(dispatchID);
            const message = str(error).trim() || "Network or upstream request interrupted";
            if (retry?.attempts && retry.failedRound === round)
                return { attempts: retry.attempts, error: retry.error, exhausted: false };
            const attempts = (retry?.attempts ?? 0) + 1;
            const exhausted = attempts > RETRY_BACKOFF.length;
            await this.put(
                "dispatch_retries",
                {
                    dispatch_id: dispatchID,
                    attempts,
                    failed_round: round,
                    next_retry_at: exhausted ? null : now() + RETRY_BACKOFF[attempts - 1],
                    error: message,
                },
                { conflict: { on: ["dispatch_id"], set: ["attempts", "failed_round", "next_retry_at", "error"] } },
            );
            return { attempts, error: message, exhausted };
        });
    },
    /** 记录无提交停机催办次数 (同轮去重), 提交或失败时清零. */
    async recordNudge(dispatchID, round) {
        return await this._transaction(async () => {
            const retry = await this._get(
                "SELECT nudges,nudged_round FROM dispatch_retries WHERE workspace_id=$ws AND dispatch_id=?",
                dispatchID,
            );
            if (!retry) await this.put("dispatch_retries", { dispatch_id: dispatchID, nudges: 1, nudged_round: round });
            else if (retry.nudged_round === null || retry.nudged_round < round)
                await this.patch(
                    "dispatch_retries",
                    { dispatch_id: dispatchID },
                    { nudges: retry.nudges + 1, nudged_round: round },
                );
            return (await this.dispatchRetry(dispatchID)).nudges;
        });
    },
    async recordSent(dispatchID, round, text, key = null) {
        await this.put(
            "dispatch_retries",
            { dispatch_id: dispatchID, sent_round: round, sent_text: str(text), sent_key: key },
            { conflict: { on: ["dispatch_id"], set: ["sent_round", "sent_text", "sent_key"] } },
        );
    },
    /** 派发阶段性交产物 (未交回执, status=running) 的提交次数. */
    async productSubmissions(dispatchID) {
        return (
            await this._get(
                "SELECT COUNT(*) n FROM execution_submissions WHERE workspace_id=$ws AND dispatch_id=? AND status='running'",
                str(dispatchID),
            )
        ).n;
    },
    async createSubmission(fields) {
        await this.put("execution_submissions", fields);
        return str(fields.submission_id);
    },
    /** options.notes 为宽进过滤说明, 写入回执与提交记录. */
    async reduceSubmission(identity, input, options = {}) {
        return await reduceExecutionSubmission(this, identity, input, options);
    },
    async submissionByID(submissionID) {
        return record(
            "execution_submissions",
            await this._get(
                "SELECT * FROM execution_submissions WHERE workspace_id=$ws AND submission_id=?",
                submissionID,
            ),
        );
    },
    async submissionsForDispatch(dispatchID) {
        return (
            await this._all(
                "SELECT * FROM execution_submissions WHERE workspace_id=$ws AND dispatch_id=? ORDER BY created_at,rowid",
                dispatchID,
            )
        ).map((row) => record("execution_submissions", row));
    },
    /** 返回定格派发结局的最近一笔非补充提交. */
    async submissionForDispatch(dispatchID) {
        return (await this.submissionsForDispatch(dispatchID)).findLast((item) => !item.payload?.supplement) ?? null;
    },
    /**
     * 各派发定格结局的那笔提交 (同 submissionForDispatch) 的状态与概括, 不取 payload; 以派发编号为键,
     * 给出 dispatchID 时只取该派发.
     */
    async submissionOutcomes(dispatchID = null) {
        const rows = await this._all(
            `SELECT DISTINCT ON (dispatch_id) dispatch_id,status,summary FROM execution_submissions
             WHERE workspace_id=$ws AND dispatch_id IS NOT NULL${dispatchID ? " AND dispatch_id=?" : ""}
               AND payload->'supplement' IS DISTINCT FROM 'true'::jsonb
             ORDER BY dispatch_id,created_at DESC,rowid DESC`,
            ...(dispatchID ? [dispatchID] : []),
        );
        return new Map(rows.map((row) => [row.dispatch_id, { status: row.status, summary: row.summary }]));
    },
    async submissionOutcomeOf(dispatchID) {
        return (await this.submissionOutcomes(dispatchID)).get(dispatchID) ?? null;
    },
};
