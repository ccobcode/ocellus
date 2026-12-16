// 目标与 Ocellus 投影 (Store 混入): 目标作为 Motive 原生节点存在 goals 表; Ocellus 主机/资产/资源/漏洞经 syncOcellus (ocellus-batch) 投影为 graph_nodes 桩节点; 整合, 审查与删节点也在这里.
import { fromModel } from "./codes.js";
import {
    ACTOR_KINDS,
    GOAL_STATUSES,
    GOAL_TERMINAL,
    GRAPH_ACTOR,
    OCELLUS_ACTOR,
    ROUND_TIMEOUT,
    USER_ACTOR,
    VALIDITY,
    camel,
    clipText,
    isValid,
    now,
    roundsEnded,
    workable,
} from "./model.js";
import { RELATION_RULES } from "./graph-contract.js";
import { resourceLabel } from "./content.js";

const str = (value) => String(value ?? "");
const unique = (values) => [...new Set(values)];
const STUB_NODE_TYPES = new Set(["host", "asset", "resource", "finding"]);
const HOST_KINDS = new Set(["ip", "domain"]);
const CDN_KINDS = new Set(["cdn", "waf", "cloud"]);
const ASSET_KINDS = new Set(["endpoint", "site"]);
const port = (value) => {
    const n = Number(value);
    return Number.isInteger(n) && n > 0 && n <= 65535 ? n : null;
};
function hostAssetEntry(raw) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
    const id = Number(raw.id);
    const label = str(raw.label).trim();
    if (!Number.isInteger(id) || id <= 0 || !label) return null;
    return {
        id,
        kind: ASSET_KINDS.has(raw.kind) ? raw.kind : "endpoint",
        label,
        port: port(raw.port),
        transport: str(raw.transport || "tcp"),
        protocol: str(raw.protocol),
        title: str(raw.title),
    };
}
const REMOVABLE = new Set(["hypothesis", "task"]);
/** 整合会话启动宽限秒数: 超时仍未出现在快照或未跑满一轮即停时释放占用. */
const CONSOLIDATION_START_GRACE = 600;
export const consolidationLabel = (goalID, round = 1) =>
    round === 1 ? `consolidate:${goalID}` : `consolidate:${goalID}:${round}`;
export const writingLabel = (findingID, round = 1) =>
    round === 1 ? `write:${findingID}` : `write:${findingID}:${round}`;
const goalInput = (title, remark) => [str(title).trim(), str(remark).trim()].filter(Boolean).join("\n\n");

async function sanitizeOcellusPayload(
    store,
    nodeType,
    rawPayload,
    { ev, prevPayload = null, ownerGoalID = null } = {},
) {
    const payload = rawPayload && typeof rawPayload === "object" && !Array.isArray(rawPayload) ? { ...rawPayload } : {};
    if (nodeType === "resource") {
        delete payload.password;
        if (payload.extra && typeof payload.extra === "object" && !Array.isArray(payload.extra)) {
            payload.extra = { ...payload.extra };
            delete payload.extra.password;
        }
        return payload;
    }
    if (nodeType === "host") {
        return {
            ...payload,
            host: str(payload.host || ev?.node?.summary).trim(),
            kind: HOST_KINDS.has(payload.kind) ? payload.kind : "domain",
            source: payload.source === "derived" ? "derived" : "registered",
            sources: Array.isArray(payload.sources) ? payload.sources.map(str).filter(Boolean) : [],
            cdn: payload.cdn ? str(payload.cdn) : null,
            cdn_kind: CDN_KINDS.has(payload.cdn_kind) ? payload.cdn_kind : null,
            asset_count: Number(payload.asset_count) || 0,
            assets: (Array.isArray(payload.assets) ? payload.assets : []).map(hostAssetEntry).filter(Boolean),
        };
    }
    if (nodeType === "asset") {
        return {
            ...payload,
            asset_id: Number(payload.asset_id) || null,
            kind: ASSET_KINDS.has(payload.kind) ? payload.kind : "endpoint",
            host: str(payload.host).trim(),
            port: port(payload.port),
            transport: str(payload.transport || "tcp"),
            protocol: str(payload.protocol),
            title: str(payload.title),
        };
    }
    if (nodeType === "finding") {
        const rawGoal = str(ownerGoalID || payload.goal_id || prevPayload?.goalId || prevPayload?.goal_id || "").trim();
        const goalID = rawGoal ? ((await store.refOf(rawGoal)) ?? rawGoal) : null;
        const teamID =
            Number(payload.team_id || ev?.actor?.team_id || prevPayload?.teamId || prevPayload?.team_id || 0) || null;
        return {
            ...payload,
            ocellus_id: payload.ocellus_id ?? prevPayload?.ocellusId ?? null,
            goal_id: goalID,
            team_id: teamID,
            title: str(payload.title || ev?.node?.summary).trim(),
            category: str(payload.category),
            severity: payload.severity ?? null,
            summary: str(payload.summary),
        };
    }
    return payload;
}

function defaultStubStatus(nodeType, given) {
    const s = str(given).trim();
    if (nodeType === "host" || nodeType === "asset") return s || "active";
    if (nodeType === "finding") return s || "draft";
    if (s && VALIDITY.has(s)) return s;
    return "valid";
}

const STUB_ID = /^ocellus:(host|asset|resource|finding):[1-9]\d*$/;
const stubType = (nodeID) => STUB_ID.exec(str(nodeID))?.[1] ?? null;
const PROJECTION_LINKS = new Set(["has_asset", "asset_ref", "basis", "resolves"]);
const OCELLUS_SIGNALS = new Set([
    "resource.created",
    "resource.changed",
    "finding.created",
    "finding.refuted",
    "host.surveyed",
    "survey.batch",
    "probe.finished",
]);
function projectionProblem(item) {
    if (!item || typeof item !== "object" || Array.isArray(item)) return "An item must be an object";
    const type = stubType(item.node_id);
    if (!type) return `Invalid node_id ${str(item.node_id)}`;
    switch (item.op) {
        case "delete":
            return null;
        case "merge":
            return stubType(item.into) === type && item.into !== item.node_id
                ? null
                : `Invalid merge target ${str(item.into)}`;
        case "upsert":
        case "refresh":
            break;
        default:
            return `Unknown op ${str(item.op)}`;
    }
    if (item.node_type !== type) return `node_type ${str(item.node_type)} does not match ${item.node_id}`;
    if (item.links !== undefined && !Array.isArray(item.links)) return "links must be an array";
    for (const link of item.links ?? []) {
        if (!PROJECTION_LINKS.has(link?.kind) || !stubType(link?.source) || !stubType(link?.target))
            return `Invalid link ${JSON.stringify(link)}`;
        if (link.source !== item.node_id && link.target !== item.node_id)
            return `Link ${link.kind} does not touch ${item.node_id}`;
    }
    return null;
}
/** 将 Ocellus 发起人归一化为 Motive actor, 缺失时回退为 OCELLUS_ACTOR. */
function ocellusActor(raw) {
    const kind = ACTOR_KINDS.includes(raw?.kind) ? raw.kind : null;
    const id = str(raw?.id || (Number(raw?.session_id) > 0 ? raw.session_id : "")).trim();
    return kind && id ? { kind, id } : OCELLUS_ACTOR;
}

function defaultStubSummary(nodeType, rawNode, payload) {
    const direct = str(rawNode?.summary).trim();
    if (direct) return direct;
    if (nodeType === "host") return str(payload.host).trim();
    if (nodeType === "asset") return payload.host && payload.port ? `${payload.host}:${payload.port}` : "";
    if (nodeType === "resource") return resourceLabel(payload);
    if (nodeType === "finding") return str(payload.title || payload.summary).trim();
    return "";
}

export const goalMethods = {
    async goalByID(id) {
        return await this._typedNode("goal", id);
    },
    /** onlyOpen: Automator 与 planner 要推进的本团队目标: 进行中且尚未收尾. */
    async goals(onlyOpen = false) {
        return (await this._typedNodes("goal", "ORDER BY d.created_at,d.rowid")).filter(
            (goal) => !onlyOpen || (workable(goal) && (!this.teamID || !goal.teamID || goal.teamID === this.teamID)),
        );
    },
    async _goalRecordView(goal) {
        return {
            id: goal.nodeID,
            code: await this.codeOf(goal.nodeID),
            team_id: goal.teamID,
            source_team_id: goal.sourceTeamID,
            parent_goal_id: goal.parentGoalID ?? null,
            title: goal.title,
            remark: goal.remark,
            status: goal.status,
            closed_reason: str(goal.closedReason),
            finished: Boolean(goal.finished),
            finish_summary: str(goal.finishSummary),
            created_at: goal.createdAt,
            updated_at: goal.updatedAt,
            closed_at: goal.closedAt ?? null,
            finished_at: goal.finishedAt ?? null,
            created_by: { kind: goal.createdByKind, id: goal.createdByID },
        };
    },
    async goalRecord(goalID) {
        const goal = await this.goalByID(goalID);
        return goal ? await this._goalRecordView(goal) : null;
    },
    /** 创建 Motive 原生目标并写入 goals 表, 非静默时投递 goal.created 唤醒对应团队. */
    async createGoal({
        title,
        remark = "",
        teamID = undefined,
        sourceTeamID = 0,
        parentGoalID = null,
        createdBy = USER_ACTOR,
        id = null,
        silent = false,
    } = {}) {
        const cleanTitle = str(title).trim();
        if (!cleanTitle) throw Object.assign(new Error("title cannot be empty"), { status: 400 });
        const cleanRemark = str(remark).trim();
        const ownerTeam = Number(teamID ?? this.teamID ?? 0) || 0;
        const fromTeam = Number(sourceTeamID ?? 0) || 0;
        const by =
            createdBy && ACTOR_KINDS.includes(createdBy.kind) && str(createdBy.id)
                ? { kind: createdBy.kind, id: str(createdBy.id) }
                : USER_ACTOR;
        return await this._transaction(async () => {
            let resolvedParent = null;
            if (parentGoalID) {
                const raw = str(parentGoalID).trim();
                const ref = (await this.refOf(raw)) ?? raw;
                const parent = await this.goalByID(ref);
                if (!parent) throw Object.assign(new Error(await this.missingText(raw, "goal")), { status: 404 });
                if (parent.status !== "open")
                    throw Object.assign(new Error("Parent goal is already closed"), { status: 409 });
                resolvedParent = parent.nodeID;
            }
            const at = now();
            const nodeID = await this.create(
                "goal",
                {
                    team_id: ownerTeam,
                    source_team_id: fromTeam,
                    parent_goal_id: resolvedParent,
                    title: cleanTitle,
                    remark: cleanRemark,
                    status: "open",
                    closed_reason: "",
                    closed_at: null,
                    finished: false,
                    finish_summary: "",
                    finished_at: null,
                    created_at: at,
                    updated_at: at,
                },
                { by, id },
            );
            let woke = false;
            if (!silent) {
                const targetStore = ownerTeam > 0 ? this.forTeam(ownerTeam) : this;
                woke = await targetStore.emit(
                    "goal.created",
                    nodeID,
                    `goal.created:${nodeID}`,
                    {
                        content: goalInput(cleanTitle, cleanRemark) || cleanTitle,
                        created_by: by.kind,
                    },
                    by,
                );
            }
            return {
                goalID: nodeID,
                shortID: await this.codeOf(nodeID),
                teamID: ownerTeam,
                wakeTeams: woke && ownerTeam > 0 ? [ownerTeam] : [],
                wakeAll: woke && ownerTeam === 0,
            };
        });
    },
    /** 更新目标标题, 备注或状态; 终态级联收口派发并通知跨团队源团队, 改动/放弃/重开经 goal.decided 通知本团队 planner. */
    async updateGoal(goalID, { title, remark, status, reason = "", createdBy = USER_ACTOR, silent = false } = {}) {
        const by =
            createdBy && ACTOR_KINDS.includes(createdBy.kind) && str(createdBy.id)
                ? { kind: createdBy.kind, id: str(createdBy.id) }
                : USER_ACTOR;
        return await this._transaction(async () => {
            const raw = str(goalID).trim();
            const nodeID = (await this.refOf(raw)) ?? raw;
            const cur = await this.goalByID(nodeID);
            if (!cur) throw Object.assign(new Error(await this.missingText(raw, "goal")), { status: 404 });

            const nextTitle = title !== undefined ? str(title).trim() : cur.title;
            if (!nextTitle) throw Object.assign(new Error("title cannot be empty"), { status: 400 });
            const nextRemark = remark !== undefined ? str(remark).trim() : cur.remark;
            let nextStatus = cur.status;
            if (status !== undefined && str(status).trim() !== "") {
                nextStatus = str(status).trim();
                if (!GOAL_STATUSES.includes(nextStatus))
                    throw Object.assign(new Error(`Unsupported goal status: ${nextStatus}`), { status: 400 });
            }
            const edited = nextTitle !== cur.title || nextRemark !== cur.remark;
            if (edited && (cur.status !== "open" || nextStatus !== "open"))
                throw Object.assign(new Error("Only open goals can be edited"), { status: 409 });

            const at = now();
            const why = str(reason).trim();
            const patch = {
                title: nextTitle,
                remark: nextRemark,
                status: nextStatus,
                updated_at: at,
            };
            if (nextStatus !== cur.status) {
                if (nextStatus === "open") {
                    patch.closed_reason = "";
                    patch.closed_at = null;
                    patch.finished = false;
                    patch.finish_summary = "";
                    patch.finished_at = null;
                } else {
                    patch.closed_reason = why;
                    patch.closed_at = at;
                }
            }
            const changed = (await this.update(nodeID, patch)) > 0;
            const goalNow = await this.goalByID(nodeID);
            let stoppedSessions = [];
            const wakeTeams = new Set();
            let wakeAll = false;
            const tellTeam = async (content) => {
                const targetStore = goalNow.teamID > 0 ? this.forTeam(goalNow.teamID) : this;
                if (await targetStore.emit("goal.decided", nodeID, null, { content }, by)) {
                    if (goalNow.teamID > 0) wakeTeams.add(goalNow.teamID);
                    else wakeAll = true;
                }
            };

            if (GOAL_TERMINAL.has(nextStatus) && cur.status !== nextStatus) {
                const closeWhy = why || goalNow.finishSummary || goalNow.closedReason;
                stoppedSessions = await this._cascadeGoalClosed(nodeID, nextStatus, closeWhy);
                if (goalNow.teamID > 0) wakeTeams.add(goalNow.teamID);
                else wakeAll = true;
                if (!silent) {
                    if (nextStatus === "abandoned")
                        await tellTeam(why ? `The user abandoned the goal: ${why}` : "The user abandoned the goal.");
                    await this._notifyDelegatedGoalTransition(goalNow, goalNow.title, nextStatus, closeWhy, at);
                    if (goalNow.sourceTeamID > 0) wakeTeams.add(goalNow.sourceTeamID);
                }
            } else if (cur.status !== nextStatus && nextStatus === "open" && !silent) {
                await tellTeam(
                    `The user reopened the goal:\n${goalInput(nextTitle, nextRemark)}${why ? `\n\nReason: ${why}` : ""}`,
                );
                await this._notifyDelegatedGoalTransition(goalNow, goalNow.title, nextStatus, why, at);
                if (goalNow.sourceTeamID > 0) wakeTeams.add(goalNow.sourceTeamID);
            } else if (edited && !silent) {
                await tellTeam(why || `The user updated the goal:\n${goalInput(nextTitle, nextRemark)}`);
            }

            return {
                goal: await this._goalRecordView(goalNow),
                changed,
                stoppedSessions,
                wakeTeams: [...wakeTeams],
                wakeAll,
            };
        });
    },
    /** 提交目标收尾结论并标为 met, 建立 knowledge -concludes(holds)-> goal 边并级联收口未完成派发. */
    async finishGoal(goalID, { summary, knowledgeIDs = [], createdBy = USER_ACTOR, silent = false } = {}) {
        const cleanSummary = str(summary).trim();
        if (!cleanSummary) throw Object.assign(new Error("summary cannot be empty"), { status: 400 });
        const by =
            createdBy && ACTOR_KINDS.includes(createdBy.kind) && str(createdBy.id)
                ? { kind: createdBy.kind, id: str(createdBy.id) }
                : USER_ACTOR;
        return await this._transaction(async () => {
            const raw = str(goalID).trim();
            const nodeID = (await this.refOf(raw)) ?? raw;
            const cur = await this.goalByID(nodeID);
            if (!cur) throw Object.assign(new Error(await this.missingText(raw, "goal")), { status: 404 });
            if (cur.status === "abandoned")
                throw Object.assign(new Error("Abandoned goal cannot be finished"), { status: 409 });

            const at = now();
            await this.update(nodeID, {
                status: "met",
                finished: true,
                finish_summary: cleanSummary,
                closed_reason: cleanSummary,
                closed_at: cur.closedAt ?? at,
                finished_at: at,
                updated_at: at,
            });

            const why = await this.withTitles(cleanSummary);
            const concludeIDs = [];
            const notes = [];
            for (const [position, rawRef] of (Array.isArray(knowledgeIDs) ? knowledgeIDs : []).entries()) {
                const ref = str(rawRef).trim();
                if (!ref) continue;
                const resolved = await fromModel(this, ref);
                const node = await this.nodeByID(resolved);
                if (!node) {
                    notes.push(`knowledge_refs: omitted ${ref} (not found)`);
                    continue;
                }
                if (node.nodeType !== "knowledge") {
                    notes.push(`knowledge_refs: omitted ${ref} (type ${node.nodeType}, expected knowledge)`);
                    continue;
                }
                const k = await this.knowledgeByID(node.nodeID);
                if (!isValid(k)) {
                    notes.push(`knowledge_refs: omitted ${ref} (status ${k?.status ?? "invalid"}, expected valid)`);
                    continue;
                }
                await this.relate({
                    sourceNodeID: node.nodeID,
                    kind: "concludes",
                    targetNodeID: nodeID,
                    value: "holds",
                    createdBy: by,
                    reason: why,
                    position,
                });
                concludeIDs.push(node.nodeID);
            }

            const goalNow = await this.goalByID(nodeID);
            let stoppedSessions = [];
            const wakeTeams = new Set();
            let wakeAll = false;
            if (cur.status !== "met") {
                stoppedSessions = await this._cascadeGoalClosed(nodeID, "met", cleanSummary);
                if (goalNow.teamID > 0) wakeTeams.add(goalNow.teamID);
                else wakeAll = true;
                if (!silent) {
                    await this._notifyDelegatedGoalTransition(goalNow, goalNow.title, "met", cleanSummary, at);
                    if (goalNow.sourceTeamID > 0) wakeTeams.add(goalNow.sourceTeamID);
                }
            }
            return {
                goal: await this._goalRecordView(goalNow),
                concludeIDs,
                notes,
                stoppedSessions,
                wakeTeams: [...wakeTeams],
                wakeAll,
            };
        });
    },
    /**
     * 执行 Ocellus 投影与信号批次 (单事务, 非法条目入 rejected): 依次 merge, upsert/refresh, delete, 补齐声明边,
     * 回收孤立资产桩, 按 keep 裁剪并入队信号; wake 在有新信号或删除漏洞草稿时为真.
     */
    async syncOcellus(batch = {}) {
        const items = batch?.items ?? [];
        const signals = batch?.signals ?? [];
        const keep = batch?.keep ?? null;
        if (
            !Array.isArray(items) ||
            !Array.isArray(signals) ||
            (keep !== null && (typeof keep !== "object" || Array.isArray(keep)))
        )
            throw Object.assign(new Error("items and signals must be arrays, keep an object or null"), { status: 400 });
        const rejected = [];
        const reject = (index, nodeID, error) => rejected.push({ index, node_id: str(nodeID), error });
        const shaped = [];
        for (const [index, item] of items.entries()) {
            const problem = projectionProblem(item);
            if (problem) reject(index, item?.node_id, problem);
            else shaped.push({ index, item });
        }
        const queued = [];
        for (const [index, signal] of signals.entries()) {
            if (!OCELLUS_SIGNALS.has(signal?.kind) || !str(signal?.key).trim())
                rejected.push({
                    index,
                    signal: true,
                    node_id: str(signal?.node_id),
                    error: `Invalid signal ${str(signal?.kind)}`,
                });
            else queued.push(signal);
        }
        return await this._transaction(async () => {
            const created = [];
            const affected = new Set();
            let applied = 0;
            let wake = false;
            const typeOf = async (id) =>
                (await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", id))
                    ?.node_type;
            for (const { index, item } of shaped.filter(({ item }) => item.op === "merge")) {
                const [from, into] = [await typeOf(item.node_id), await typeOf(item.into)];
                if ((from && into && from !== into) || (from && from !== stubType(item.into))) {
                    reject(index, item.node_id, `Cannot merge ${item.node_id} into ${item.into}`);
                    continue;
                }
                if ((await this.mergeNode(item.node_id, item.into, { by: OCELLUS_ACTOR })) && !into)
                    created.push(item.into);
                applied++;
            }
            for (const { index, item } of shaped.filter(({ item }) => item.op === "upsert" || item.op === "refresh")) {
                const existing = await typeOf(item.node_id);
                if (existing && existing !== item.node_type) {
                    reject(index, item.node_id, `Node ${item.node_id} already exists with type ${existing}`);
                    continue;
                }
                if (await this._projectStub(item, affected)) {
                    if (!existing) created.push(item.node_id);
                }
                applied++;
            }
            for (const { item } of shaped.filter(({ item }) => item.op === "delete")) {
                if (await this._dropStub(item.node_id, affected)) wake = true;
                applied++;
            }
            for (const id of created) {
                for (const link of await this._all(
                    "SELECT kind,source_node_id source,target_node_id target FROM ocellus_links WHERE workspace_id=$ws AND (source_node_id=? OR target_node_id=?)",
                    id,
                    id,
                ))
                    await this._materialize(link);
            }
            await this._dropLooseAssets(affected);
            if (keep) {
                const types = (Array.isArray(keep.types) ? keep.types : []).filter((type) => STUB_NODE_TYPES.has(type));
                const wanted = new Set((Array.isArray(keep.node_ids) ? keep.node_ids : []).map(str));
                const stale = (
                    await this._all(
                        "SELECT node_id,node_type,status FROM graph_nodes WHERE workspace_id=$ws AND node_type=ANY(?::text[])",
                        types,
                    )
                ).filter((row) => !wanted.has(row.node_id));
                if (stale.some((row) => row.node_type === "finding" && row.status === "draft")) wake = true;
                if (stale.length)
                    await this.remove(
                        stale.map((row) => row.node_id),
                        { by: OCELLUS_ACTOR },
                    );
            }
            let signaled = 0;
            for (const signal of queued) {
                if (await this._ocellusSignal(signal)) signaled++;
            }
            return { applied, rejected, signaled, wake: wake || signaled > 0 };
        });
    },
    /**
     * 投影单条 upsert/refresh: 缺失桩在 refresh 时跳过; origin 的建桩者, produces, has_host 与 finding concludes 仅建桩时生效,
     * 已有桩仅幂等追加 origin.refs.basis.
     */
    async _projectStub(item, affected) {
        const nodeID = item.node_id;
        const nodeType = item.node_type;
        const existing = await this._get("SELECT * FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", nodeID);
        if (!existing && item.op === "refresh") return false;
        const origin =
            !existing && item.origin && typeof item.origin === "object" && !Array.isArray(item.origin)
                ? item.origin
                : null;
        const by = origin ? ocellusActor(origin.actor) : OCELLUS_ACTOR;
        const dispatch = origin && nodeType !== "asset" ? await this._actorDispatch(origin.actor) : null;
        const dispatchGoalID = dispatch?.goalID || (dispatch?.taskID ? await this._goalOfTask(dispatch.taskID) : null);
        const payload = await sanitizeOcellusPayload(this, nodeType, item.payload, {
            ev: { node: item, actor: origin?.actor ?? null },
            prevPayload: existing ? camel(existing.payload ?? {}) : null,
            ownerGoalID: dispatchGoalID,
        });
        const columns = {
            key: str(item.key || existing?.key || nodeID),
            summary: defaultStubSummary(nodeType, item, payload) || existing?.summary || nodeID,
            status: defaultStubStatus(nodeType, item.status ?? existing?.status),
            detail_ref: item.detail_ref ??
                existing?.detail_ref ?? {
                    source: "ocellus",
                    type: nodeType,
                    id: nodeID,
                    tool: `ocellus__${nodeType}_get`,
                },
            payload,
        };
        if (!existing) await this.create(nodeType, {}, { by, id: nodeID, node: { ...columns, updated_at: now() } });
        else await this.update(nodeID, columns);
        const links = item.links ?? [];
        await this._reconcileLinks(nodeID, links, affected);
        const rawOrigin =
            item.origin && typeof item.origin === "object" && !Array.isArray(item.origin) ? item.origin : null;
        const rawRefs = rawOrigin?.refs && typeof rawOrigin.refs === "object" ? rawOrigin.refs : {};
        const basisList = [
            ...(Array.isArray(rawRefs.basis) ? rawRefs.basis : []),
            ...(origin && nodeType === "finding" && Array.isArray(rawRefs.concludes) ? rawRefs.concludes : []),
        ];
        if (basisList.length > 0) {
            const refBy = origin ? by : ocellusActor(rawOrigin.actor);
            // 会话依据: 资源仅可引用日志 (资源间依据走投影); 已有桩幂等补齐 basis 边, 保持原归因与 produces/has_host.
            const rules = nodeType === "resource" ? [["resource", "log"]] : RELATION_RULES.basis;
            for (const [position, ref] of basisList.entries()) {
                const s = str(ref).trim();
                const dst = s ? await this.nodeByID(await fromModel(this, s)) : null;
                if (dst && rules.some(([src, type]) => src === nodeType && type === dst.nodeType))
                    await this.relate({
                        sourceNodeID: nodeID,
                        kind: "basis",
                        targetNodeID: dst.nodeID,
                        createdBy: refBy,
                        position,
                    });
            }
        }
        if (!origin) return true;
        if ((nodeType === "finding" || nodeType === "resource") && dispatch?.taskID) {
            if ((await this.nodeByID(dispatch.taskID))?.nodeType === "task")
                await this.relate({
                    sourceNodeID: dispatch.taskID,
                    kind: "produces",
                    targetNodeID: nodeID,
                    createdBy: by,
                });
        }
        if (dispatchGoalID && nodeType === "host" && (await this.nodeByID(dispatchGoalID))?.nodeType === "goal")
            await this.relate({
                sourceNodeID: dispatchGoalID,
                kind: "has_host",
                targetNodeID: nodeID,
                createdBy: GRAPH_ACTOR,
            });
        if (dispatchGoalID && nodeType !== "host")
            await this._linkGoalHosts(
                dispatchGoalID,
                links.filter((link) => link.kind === "asset_ref" && link.target === nodeID).map((link) => link.source),
            );
        return true;
    },
    /** 同步 owner 声明的投影边集合: 新增边两端就绪时以 OCELLUS_ACTOR 落边, 移除无任何 owner 声明的 OCELLUS_ACTOR 边并记录受影响端点. */
    async _reconcileLinks(owner, links, affected) {
        const key = (link) => `${link.kind} ${link.source} ${link.target}`;
        const next = new Map(links.map((link) => [key(link), link]));
        const prev = await this._all(
            "SELECT kind,source_node_id source,target_node_id target FROM ocellus_links WHERE workspace_id=$ws AND owner_node_id=?",
            owner,
        );
        for (const old of prev) {
            if (next.has(key(old))) continue;
            await this.drop("ocellus_links", {
                owner_node_id: owner,
                kind: old.kind,
                source_node_id: old.source,
                target_node_id: old.target,
            });
            const declared = await this._get(
                "SELECT 1 FROM ocellus_links WHERE workspace_id=$ws AND kind=? AND source_node_id=? AND target_node_id=?",
                old.kind,
                old.source,
                old.target,
            );
            if (
                !declared &&
                (await this.unrelate({
                    source_node_id: old.source,
                    kind: old.kind,
                    target_node_id: old.target,
                    created_by_kind: OCELLUS_ACTOR.kind,
                    created_by_id: OCELLUS_ACTOR.id,
                }))
            )
                affected.add(old.source).add(old.target);
        }
        for (const link of next.values()) {
            await this.put(
                "ocellus_links",
                { owner_node_id: owner, kind: link.kind, source_node_id: link.source, target_node_id: link.target },
                { conflict: "ignore" },
            );
            await this._materialize(link);
        }
    },
    /** 声明投影边两端节点存在且符合 RELATION_RULES 时以 OCELLUS_ACTOR 落边. */
    async _materialize({ kind, source, target }) {
        if (source === target) return false;
        const types = new Map(
            (
                await this._all(
                    "SELECT node_id,node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=ANY(?::text[])",
                    [source, target],
                )
            ).map((row) => [row.node_id, row.node_type]),
        );
        if (!RELATION_RULES[kind]?.some(([s, d]) => s === types.get(source) && d === types.get(target))) return false;
        return await this.relate({ sourceNodeID: source, kind, targetNodeID: target, createdBy: OCELLUS_ACTOR });
    },
    /** 删除桩节点 (主机连带无其他引用的资产桩) 并记录邻居至 affected; 删除漏洞草稿时返回 true. */
    async _dropStub(nodeID, affected) {
        const existing = await this._get(
            "SELECT node_type,status FROM graph_nodes WHERE workspace_id=$ws AND node_id=?",
            nodeID,
        );
        if (!existing) return false;
        for (const id of await this._list(
            `SELECT CASE WHEN source_node_id=:id THEN target_node_id ELSE source_node_id END FROM relations
             WHERE workspace_id=$ws AND (source_node_id=:id OR target_node_id=:id)`,
            { id: nodeID },
        ))
            affected.add(id);
        await this.remove(existing.node_type === "host" ? [nodeID, ...(await this._looseAssetsOf(nodeID))] : [nodeID], {
            by: OCELLUS_ACTOR,
        });
        return existing.node_type === "finding" && existing.status === "draft";
    },
    /** 回收 affected 中除 has_asset 外无任何关系的资产桩 (资产仅在被引用时成节点). */
    async _dropLooseAssets(affected) {
        if (!affected.size) return;
        const loose = await this._list(
            `SELECT a.node_id FROM graph_nodes a WHERE a.workspace_id=$ws AND a.node_type='asset' AND a.node_id=ANY(?::text[])
             AND NOT EXISTS (SELECT 1 FROM relations o WHERE o.workspace_id=$ws AND o.kind<>'has_asset'
                 AND (o.source_node_id=a.node_id OR o.target_node_id=a.node_id))`,
            [...affected],
        );
        if (loose.length) await this.remove(loose, { by: OCELLUS_ACTOR });
    },
    /** 按去重键入队 Ocellus 信号; survey.batch 与 probe.finished 经 ocellusReportFacts 提取回报事实. */
    async _ocellusSignal(signal) {
        const nodeID = str(signal.node_id).trim() || null;
        const content = str(signal.content).trim();
        let payload = content ? { content } : null;
        if (signal.kind === "survey.batch" || signal.kind === "probe.finished") {
            const stub = nodeID
                ? await this._get("SELECT summary FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", nodeID)
                : null;
            payload = await this.ocellusReportFacts(signal.kind, signal.report, stub?.summary);
        } else if (signal.kind === "host.surveyed") {
            const host = nodeID
                ? await this._get(
                      "SELECT summary,payload FROM graph_nodes WHERE workspace_id=$ws AND node_id=?",
                      nodeID,
                  )
                : null;
            payload = {
                host_id: nodeID,
                host: str(host?.payload?.host || host?.summary),
                content,
                asset_count: host?.payload?.asset_count,
            };
        } else if (signal.kind === "resource.changed") {
            payload = { ...(nodeID ? { resource_id: nodeID } : {}), content: content || "Resource changed" };
        }
        return await this.emit(signal.kind, nodeID, str(signal.key).trim(), payload, ocellusActor(signal.actor));
    },
    /** 解析 Ocellus 写操作 actor 关联的派发 (先匹配 task_label, 再按 session_id 优先取 running). */
    async _actorDispatch(actor) {
        const taskLabel = str(actor?.task_label).trim();
        if (taskLabel) {
            const normalized = await fromModel(this, taskLabel);
            const dispatch =
                (await this.dispatchForSessionLabel(normalized)) ?? (await this.dispatchForSessionLabel(taskLabel));
            if (dispatch) return dispatch;
        }
        const sid = Number(actor?.session_id);
        if (!(sid > 0)) return null;
        const row = await this._get(
            `SELECT node_id FROM dispatches
             WHERE workspace_id=$ws AND (session_id=? OR resident_session_id=?)
             ORDER BY CASE WHEN status='running' THEN 0 ELSE 1 END, created_at DESC, rowid DESC LIMIT 1`,
            sid,
            sid,
        );
        return row ? await this.dispatchByID(row.node_id) : null;
    },
    /** 主机名下只连着这台主机的资产节点 (has_asset 之外没有别的关系): 主机移出组织时一并删去. */
    async _looseAssetsOf(hostID) {
        return await this._list(
            `SELECT a.node_id FROM relations h JOIN graph_nodes a ON a.workspace_id=$ws AND a.node_id=h.target_node_id AND a.node_type='asset'
             WHERE h.workspace_id=$ws AND h.kind='has_asset' AND h.source_node_id=?
             AND NOT EXISTS (SELECT 1 FROM relations o WHERE o.workspace_id=$ws AND (o.source_node_id=a.node_id OR o.target_node_id=a.node_id)
                 AND o.relation_id<>h.relation_id)`,
            str(hostID),
        );
    },
    /** 目标状态级联: 达成时放弃 ready/paused/failed 的派发 (进行中的由 Automator 催其收尾), 放弃时放弃全部未结束派发并返回需停止的运行会话. */
    async _cascadeGoalClosed(goalID, nextState, reason) {
        const stoppedSessions = [];
        const targets =
            nextState === "met"
                ? new Set(["ready", "paused", "failed"])
                : new Set(["ready", "running", "paused", "failed"]);
        const text = str(reason).trim() || (nextState === "met" ? "The goal has been met" : "The goal was abandoned");
        for (const dispatch of await this.dispatchesOfGoal(goalID)) {
            if (!targets.has(dispatch.status)) continue;
            if (dispatch.status === "running") {
                const sid = this.sessionOfDispatch(dispatch);
                if (sid) stoppedSessions.push(sid);
            }
            await this.abandonDispatch(dispatch.nodeID, text, { notify: false });
        }
        return unique(stoppedSessions);
    },
    /** 跨团队委派目标状态流转时, 向发起团队的 planner 发出目标级通知. */
    async _notifyDelegatedGoalTransition(goal, nextTitle, nextState, reason, at) {
        if (!goal || !(goal.sourceTeamID > 0) || goal.sourceTeamID === goal.teamID) return;
        const why = str(reason).trim();
        const code = (await this.codeOf(goal.nodeID)) ?? goal.nodeID;
        await this.forTeam(goal.sourceTeamID).emit(
            "goal.decided",
            goal.parentGoalID ?? null,
            `delegated.goal:${goal.sourceTeamID}:${goal.nodeID}:${at}:${nextState}`,
            {
                content: `Delegated goal "${nextTitle}" (${code}) transitioned to ${nextState}${why ? `: ${why}` : ""}`,
                delegated_goal_id: goal.nodeID,
                status: nextState,
            },
        );
    },
    async consolidationOf(goalID) {
        return camel(
            await this._get("SELECT * FROM goal_consolidations WHERE workspace_id=$ws AND goal_id=?", str(goalID)),
        );
    },
    async pendingConsolidation() {
        return camel(
            await this._get(
                "SELECT * FROM goal_consolidations WHERE workspace_id=$ws AND (requested_at IS NOT NULL OR active_label IS NOT NULL) ORDER BY COALESCE(started_at,requested_at) LIMIT 1",
            ),
        );
    },
    /** 返回阻碍发起整合的原因 (工作空间同一时间仅运行一次整合, 且团队须配置 curator); 可发起时返回空串. */
    async consolidationBlocker(goalID) {
        const pending = await this.pendingConsolidation();
        if (pending) {
            const state = pending.activeLabel ? "in progress" : "waiting for a session";
            return pending.goalID === str(goalID)
                ? `Consolidation for this goal is ${state}`
                : `Consolidation for goal "${clipText((await this.goalByID(pending.goalID))?.text, 40)}" is ${state}. Only one consolidation can run at a time.`;
        }
        if (!(await this.slotRole("curator"))) return "The workspace team has no curator";
        return "";
    },
    async requestConsolidation(goalID) {
        if (!(await this.goalByID(goalID))) throw new Error(await this.missingText(goalID, "goal"));
        const blocker = await this.consolidationBlocker(goalID);
        if (blocker) throw new Error(blocker);
        await this.put(
            "goal_consolidations",
            { goal_id: str(goalID), requested_at: now() },
            { conflict: { on: ["goal_id"], set: ["requested_at"] } },
        );
        return await this.consolidationOf(goalID);
    },
    /**
     * Automator 整合调度: 活跃整合会话结束后释放占用, 空闲时取最早请求并分配未冲突的轮次标签, 返回 {goalID, label} 或 null.
     * 整合按目标归属团队执行: 只有目标所属团队 (无归属目标任一团队) 能判定并释放占用或认领请求, 工作空间同时仅一项整合;
     * 占用超过 curator 单轮超时仍未被所属团队释放 (团队不再对账) 时, 任一团队都可释放.
     */
    async nextConsolidation(sessions = new Map()) {
        const ours = (goal) => !this.teamID || !goal?.teamID || goal.teamID === this.teamID;
        return await this._transaction(async () => {
            const active = await this._get(
                "SELECT * FROM goal_consolidations WHERE workspace_id=$ws AND active_label IS NOT NULL LIMIT 1",
            );
            if (active) {
                // 其他团队的整合会话不在本团队会话快照里, 由其所属团队判定结束.
                const abandoned = now() - Number(active.started_at ?? 0) > ROUND_TIMEOUT.curator;
                if (!abandoned && !ours(await this.goalByID(active.goal_id))) return null;
                const session = sessions.get(active.active_label);
                const late = now() - Number(active.started_at ?? 0) > CONSOLIDATION_START_GRACE;
                const over = session
                    ? session.status === "deleted" ||
                      (session.status === "stopped" && (roundsEnded(session) > 0 || late))
                    : late;
                if (!over) return null;
                await this.patch("goal_consolidations", { goal_id: active.goal_id }, { active_label: null });
            }
            if (!(await this.slotRole("curator"))) return null;
            const requests = await this._all(
                "SELECT * FROM goal_consolidations WHERE workspace_id=$ws AND requested_at IS NOT NULL ORDER BY requested_at,rowid",
            );
            for (const next of requests) {
                const goal = await this.goalByID(next.goal_id);
                if (goal && !ours(goal)) continue;
                await this.patch("goal_consolidations", { goal_id: next.goal_id }, { requested_at: null });
                if (!goal) continue;
                let round = next.sessions + 1;
                while (sessions.has(consolidationLabel(next.goal_id, round))) round++;
                const label = consolidationLabel(next.goal_id, round);
                await this.patch(
                    "goal_consolidations",
                    { goal_id: next.goal_id },
                    { sessions: round, active_label: label, started_at: now() },
                );
                return { goalID: next.goal_id, label };
            }
            return null;
        });
    },
    /** 删除假设或任务节点 (node_remove), 产出链折叠至目标并写入 node.removed 事件. */
    async removeNodes({ nodeIDs, reason = "", createdBy }) {
        return await this._transaction(async () => {
            const ids = unique(nodeIDs.map(str));
            for (const id of ids) {
                const type = (
                    await this._get("SELECT node_type FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", id)
                )?.node_type;
                if (type && !REMOVABLE.has(type))
                    throw new Error(
                        `${(await this.codeOf(id)) ?? id} has type ${type}. Only hypotheses and tasks can be removed.`,
                    );
            }
            const result = await this.remove(ids, { by: createdBy });
            if (result.removed.length)
                await this.emit(
                    "node.removed",
                    null,
                    null,
                    {
                        removed: result.removed,
                        folded: result.folded,
                        dropped: result.dropped,
                        types: Object.fromEntries(
                            await Array.fromAsync(
                                unique([
                                    ...result.folded.map((edge) => edge.nodeID),
                                    ...result.dropped.flatMap((edge) => [edge.sourceNodeID, edge.targetNodeID]),
                                ]).filter((id) => !result.removed.some((node) => node.id === id)),
                                async (id) => [id, (await this.nodeByID(id))?.nodeType ?? "node"],
                            ),
                        ),
                        reason: str(reason).trim(),
                    },
                    createdBy,
                );
            return result;
        });
    },
    /** 返回目标及其名下任务产出的全部有效知识库 (按创建时间倒序). */
    async goalKnowledge(goalID) {
        return await Array.fromAsync(
            await this._all(
                `SELECT DISTINCT k.node_id,k.created_at,k.rowid FROM relations r JOIN knowledge k ON k.workspace_id=$ws AND k.node_id=r.target_node_id
             WHERE r.workspace_id=$ws AND r.kind='produces' AND k.status='valid' AND (r.source_node_id=:goal OR r.source_node_id IN (
                 SELECT n.node_id FROM tasks n
                 WHERE n.workspace_id=$ws AND (n.spec->>'goalID')=:goal))
             ORDER BY k.created_at DESC,k.rowid DESC`,
                { goal: str(goalID) },
            ),
            async (row) => await this.knowledgeByID(row.node_id),
        );
    },
    /** 目标已进入收尾或终态: 阻断新派发启动并催促进行中派发提交结果. */
    async goalWrappingUp(goalID) {
        const goal = await this.goalByID(goalID);
        if (!goal) return false;
        return Boolean(goal.finished) || GOAL_TERMINAL.has(goal.status);
    },
    async goalFinish(goalID) {
        const goal = await this.goalByID(goalID);
        if (!goal?.finished) return null;
        return { by: "planner", summary: str(goal.finishSummary || goal.closedReason || goal.remark) };
    },
    async goalConclusionIDs(goalID) {
        return (await this.relations({ target: goalID, kind: "concludes" }))
            .filter((relation) => relation.targetNodeType === "goal")
            .sort((a, b) => a.position - b.position)
            .map((relation) => relation.sourceNodeID);
    },
    /** 记录目标审查节点 (仅留档, 保持目标原状态). */
    async _createGoalReview({
        goalID,
        dispatchID,
        recommendation,
        reason,
        suggestions = [],
        logIDs,
        sessionID,
        sourceSubmissionID,
        notes = [],
    }) {
        const goal = await this.goalByID(goalID);
        if (!goal) throw new Error("Goal under review not found");
        recommendation = str(recommendation).trim() || (suggestions.length ? "continue" : "abandon");
        if (!["abandon", "continue", "uncertain"].includes(recommendation)) {
            notes.push(
                `recommendation: unrecognized value "${recommendation}". Recorded as uncertain. Accepted values are continue, abandon and uncertain.`,
            );
            recommendation = "uncertain";
        }
        if (!str(reason).trim()) notes.push("reason: no supporting rationale supplied. Review accepted.");
        const text = await this.withTitles(str(reason).trim() || "The review has no supporting rationale");
        const at = now();
        const id = await this.create(
            "goal_review",
            {
                goal_id: goalID,
                dispatch_id: dispatchID,
                recommendation,
                reason: text,
                suggestions,
                created_at: at,
                updated_at: at,
            },
            { by: { kind: "session", id: sessionID } },
        );
        await this.relate({
            sourceNodeID: id,
            kind: "reviews",
            targetNodeID: goalID,
            createdBy: GRAPH_ACTOR,
            reason: text,
        });
        const createdBy = { kind: "session", id: sessionID, role: (await this.dispatchByID(dispatchID))?.role ?? null };
        await this.addReferences(
            id,
            (logIDs ?? []).map((logID, position) => ({ kind: "log", id: logID, role: "basis", position })),
            { createdBy, sourceSubmissionID },
        );
        return id;
    },
    async goalReviewByID(id) {
        return await this._typedNode("goal_review", id);
    },
    async reviewOfDispatch(dispatchID) {
        const row = await this._get(
            "SELECT node_id FROM goal_reviews WHERE workspace_id=$ws AND dispatch_id=? ORDER BY created_at,rowid LIMIT 1",
            dispatchID,
        );
        return row ? await this.goalReviewByID(row.node_id) : null;
    },
    async goalReviews(goalID = null) {
        return goalID
            ? await this._typedNodes("goal_review", "WHERE d.goal_id=? ORDER BY d.created_at,d.rowid", goalID)
            : await this._typedNodes("goal_review", "ORDER BY d.created_at,d.rowid");
    },
};
