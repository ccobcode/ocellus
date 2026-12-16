// 记录, 以 Store 的方法混入: 引用 (依据与前置), 主机与资产桩关联, 日志, 知识库 (取代与整合), 假设, 以及漏洞与资源桩读取.
import {
    GRAPH_ACTOR,
    KNOWLEDGE_STATES,
    OCELLUS_ACTOR,
    STANCE_STATE,
    USER_ACTOR,
    claimKey,
    isValid,
    now,
} from "./model.js";
import { forEachSerial } from "./serial.js";
import { HOST_ASSET_TYPES } from "./graph-contract.js";
import { slotOf } from "./templates.js";

const str = (value) => String(value ?? "");
const unique = (values) => [...new Set(values)];
const DEFAULT_PORTS = { "http:": 80, "https:": 443 };
/** 解析主机/资产标识为 {assetID} | {host, port} | {host} (小写去尾点与 IPv6 方括号), 无法识别返回 null. */
export function parseAssetTarget(raw) {
    const value = str(raw).trim();
    const id = /^(?:#|ocellus:asset:)?(\d+)$/i.exec(value);
    if (id) return { assetID: Number(id[1]) };
    if (/^ocellus:/i.test(value)) return null;
    const clean = (host) =>
        host
            .replace(/^\[|\]$/g, "")
            .replace(/\.$/, "")
            .toLowerCase();
    if (value.includes("://")) {
        try {
            const url = new URL(value);
            if (!url.hostname) return null;
            return { host: clean(url.hostname), port: Number(url.port) || DEFAULT_PORTS[url.protocol] || null };
        } catch {
            return null;
        }
    }
    const hostPort = /^(\[[^\]]+\]|[^:\s]+):(\d{1,5})$/.exec(value);
    if (hostPort) return { host: clean(hostPort[1]), port: Number(hostPort[2]) };
    if (/\s|\//.test(value)) return null;
    return { host: clean(value) };
}

export const recordMethods = {
    /** 校验主机与资产桩节点引用 (严格模式: 不是主机或资产节点的报错). */
    async validateAssetRefs(assetIDs = []) {
        const ids = unique(assetIDs.map((id) => str(id).trim()).filter(Boolean));
        for (const id of ids) {
            if (!HOST_ASSET_TYPES.includes((await this.nodeByID(id))?.nodeType)) {
                throw new Error(await this.missingText(id, "host or asset", "asset_refs"));
            }
        }
        return ids;
    },
    /** 主机与资产桩引用宽进: 经 assetNodeOf 解析短编号, 节点 ID, 资产标识与裸主机, 认不出的记进 notes. */
    async knownAssetRefs(refs = [], label = "asset_refs", { by = GRAPH_ACTOR } = {}) {
        if (refs === undefined || refs === null) return { ids: [], notes: [] };
        if (!Array.isArray(refs) || refs.some((id) => typeof id !== "string" || !id.trim())) {
            throw new Error(`${label} must be an array of node IDs`);
        }
        const notes = [];
        const ids = [];
        for (const raw of unique(refs.map((id) => id.trim()))) {
            try {
                const resolved = await this.assetNodeOf(raw, { by });
                if (!ids.includes(resolved)) ids.push(resolved);
            } catch (error) {
                notes.push(`${label}: omitted ${raw} (${error.message})`);
            }
        }
        return { ids, notes };
    },
    /** 目标触达主机或其上的资产时, 幂等补连 goal -has_host-> host. */
    async _linkGoalHosts(goalID, targetNodeIDs = []) {
        if (!goalID || !targetNodeIDs.length) return;
        const goal = await this.nodeByID(goalID);
        if (goal?.nodeType !== "goal") return;
        for (const id of unique(targetNodeIDs)) {
            const node = await this.nodeByID(id);
            if (!node) continue;
            if (node.nodeType === "host") {
                await this.relate({
                    sourceNodeID: goal.nodeID,
                    kind: "has_host",
                    targetNodeID: node.nodeID,
                    createdBy: GRAPH_ACTOR,
                });
            } else if (node.nodeType === "asset") {
                for (const rel of await this.relations({ target: node.nodeID, kind: "has_asset" })) {
                    if (rel.sourceNodeType === "host") {
                        await this.relate({
                            sourceNodeID: goal.nodeID,
                            kind: "has_host",
                            targetNodeID: rel.sourceNodeID,
                            createdBy: GRAPH_ACTOR,
                        });
                    }
                }
            }
        }
    },
    /** 建立主机或资产桩 -> 调查记录的 asset_ref 关系; 若记录归属目标则顺带幂等补连 goal -has_host-> host. */
    async linkAssets(
        nodeID,
        assetIDs = [],
        { createdBy = GRAPH_ACTOR, sourceSubmissionID = null, reason = "", goalID = null } = {},
    ) {
        const ids = unique((assetIDs ?? []).map((id) => str(id).trim()).filter(Boolean));
        const linked = [];
        await forEachSerial(ids, async (assetID, position) => {
            if (!HOST_ASSET_TYPES.includes((await this.nodeByID(assetID))?.nodeType)) return;
            await this.relate({
                sourceNodeID: assetID,
                kind: "asset_ref",
                targetNodeID: nodeID,
                createdBy: createdBy ?? GRAPH_ACTOR,
                sourceSubmissionID,
                reason,
                position,
            });
            linked.push(assetID);
        });
        if (!linked.length) return;
        let ownerGoal = goalID;
        if (!ownerGoal) {
            ownerGoal = await this._goalOfTask(nodeID);
        }
        if (!ownerGoal && sourceSubmissionID) {
            const row = await this._get(
                `SELECT d.goal_id, d.task_id FROM execution_submissions s
                 JOIN dispatches d ON d.workspace_id=$ws AND d.node_id=s.dispatch_id
                 WHERE s.workspace_id=$ws AND s.submission_id=?`,
                str(sourceSubmissionID),
            );
            ownerGoal = row?.goal_id || (row?.task_id ? await this._goalOfTask(row.task_id) : null);
        }
        if (ownerGoal) await this._linkGoalHosts(ownerGoal, linked);
    },
    /**
     * 解析目标为主机或资产桩节点 ID (依次按节点 ID/短编号, 资产 ID, URL/host:port, 裸主机匹配);
     * 命中主机资产列表但尚未成节点时按 Ocellus 投影口径即时创建资产桩并连 has_asset.
     */
    async assetNodeOf(target, { by = GRAPH_ACTOR } = {}) {
        const raw = str(target).trim();
        if (!raw) throw new Error("target cannot be empty");
        const ref = (await this.refOf(raw)) ?? raw;
        const node = await this.nodeByID(ref);
        if (node) {
            if (HOST_ASSET_TYPES.includes(node.nodeType)) return node.nodeID;
            throw new Error(await this.missingText(ref, "host or asset", "target"));
        }
        const parsed = parseAssetTarget(raw);
        const unknown = () =>
            new Error(
                `${raw} is not a host or asset in this workspace's graph. Register the host with ocellus__host_register first.`,
            );
        if (!parsed) throw unknown();
        const hosts = parsed.assetID
            ? await this._all(
                  "SELECT node_id,payload FROM graph_nodes WHERE workspace_id=$ws AND node_type='host' AND payload->'assets' @> ?::jsonb",
                  JSON.stringify([{ id: parsed.assetID }]),
              )
            : await this._all(
                  "SELECT node_id,payload FROM graph_nodes WHERE workspace_id=$ws AND node_type='host' AND payload->>'host'=?",
                  parsed.host,
              );
        const host = hosts[0];
        if (!host) throw unknown();
        if (!parsed.assetID && !parsed.port) return host.node_id;
        const entry = (host.payload?.assets ?? []).find((asset) =>
            parsed.assetID ? asset.id === parsed.assetID : asset.port === parsed.port,
        );
        if (!entry)
            throw new Error(
                `Host ${host.payload?.host ?? host.node_id} has no known asset on port ${parsed.port}. ocellus__asset_upsert records it.`,
            );
        return await this._transaction(async () => {
            const assetID = `ocellus:asset:${entry.id}`;
            if (!(await this.nodeByID(assetID))) {
                await this.create(
                    "asset",
                    {},
                    {
                        by,
                        id: assetID,
                        node: {
                            key: assetID,
                            summary: entry.label,
                            status: "active",
                            detail_ref: { source: "ocellus", type: "asset", id: entry.id, tool: "ocellus__asset_get" },
                            payload: {
                                asset_id: entry.id,
                                kind: entry.kind,
                                host: host.payload?.host ?? "",
                                port: entry.port,
                                transport: entry.transport,
                                protocol: entry.protocol,
                                title: entry.title,
                            },
                            updated_at: now(),
                        },
                    },
                );
            }
            // 与 Ocellus 投影保持同一拥有权口径, 供后续 refresh 覆盖内容.
            await this.put(
                "ocellus_links",
                { owner_node_id: assetID, kind: "has_asset", source_node_id: host.node_id, target_node_id: assetID },
                { conflict: "ignore" },
            );
            await this.relate({
                sourceNodeID: host.node_id,
                kind: "has_asset",
                targetNodeID: assetID,
                createdBy: OCELLUS_ACTOR,
            });
            return assetID;
        });
    },
    /** 写入依据/上下文/前置关系 (basis / context / blocked_by); createdBy 省略时取 owner 自身建立者. */
    async addReferences(ownerID, refs = [], { createdBy = null, sourceSubmissionID = null } = {}) {
        return await this._transaction(async () => {
            const owner = await this.nodeByID(ownerID);
            if (!owner) throw new Error("Reference owner not found");
            const by = createdBy ?? { kind: owner.createdByKind, id: owner.createdByID };
            for (const ref of refs) {
                if (!ref?.kind || !ref?.id) throw new Error("A reference must include kind and id");
                const role = ref.role ?? "basis";
                if (!["basis", "context", "blocked_by"].includes(role)) throw new Error("Invalid reference role");
                const referenced = await this.nodeByID(ref.id);
                if (!referenced) throw new Error(`Referenced node not found: ${ref.kind}:${ref.id}`);
                if (referenced.nodeType !== ref.kind)
                    throw new Error(`Reference type mismatch: ${ref.kind} != ${referenced.nodeType}`);
                await this.relate({
                    sourceNodeID: ownerID,
                    kind: role,
                    targetNodeID: ref.id,
                    createdBy: by,
                    sourceSubmissionID,
                    sourceReasoningBatchID: await this._batchOf(by),
                    position: Number(ref.position ?? 0),
                });
            }
        });
    },
    async createLog({
        kind = "command",
        summary = "",
        body = "",
        mediaType = "text/plain",
        observedAt = null,
        createdBy,
        source = {},
    }) {
        return await this._transaction(async () => {
            const at = now();
            return await this.create(
                "log",
                {
                    kind,
                    summary: str(summary),
                    body: str(body),
                    media_type: mediaType || "text/plain",
                    observed_at: observedAt,
                    created_at: at,
                    updated_at: at,
                    source,
                },
                { by: createdBy },
            );
        });
    },
    async _taskOfSubmission(submissionID) {
        if (!submissionID) return null;
        return (
            (
                await this._get(
                    `SELECT d.task_id FROM execution_submissions s
                 JOIN dispatches d ON d.workspace_id=$ws AND d.node_id=s.dispatch_id
                 WHERE s.workspace_id=$ws AND s.submission_id=?`,
                    str(submissionID),
                )
            )?.task_id ?? null
        );
    },
    /** 创建知识库条目; 来源提交归属任务时连 task -produces-> knowledge 并携带 sourceReason. */
    async createKnowledge({
        claim,
        status = "valid",
        statusReason = "",
        observedAt = null,
        createdBy,
        references = [],
        sourceSubmissionID = null,
        sourceReason = "",
    }) {
        return await this._transaction(async () => {
            if (!createdBy?.id) throw new Error("A knowledge record requires a creator");
            if (createdBy.kind === "session" && slotOf(createdBy.role) === "planner")
                throw new Error("The planner cannot directly create knowledge records");
            if (!str(claim).trim()) throw new Error("A knowledge claim cannot be empty");
            if (!KNOWLEDGE_STATES.has(status) || status === "superseded")
                throw new Error("New knowledge status must be valid or invalid. Only supersession can set superseded.");
            const id = await this.create(
                "knowledge",
                {
                    claim: str(claim).trim(),
                    status,
                    status_reason: str(statusReason),
                    observed_at: observedAt ?? now(),
                    created_at: now(),
                    updated_at: now(),
                    source_reason: str(sourceReason),
                },
                { by: createdBy },
            );
            const producerTaskID = await this._taskOfSubmission(sourceSubmissionID);
            if (producerTaskID)
                await this.relate({
                    sourceNodeID: producerTaskID,
                    kind: "produces",
                    targetNodeID: id,
                    createdBy,
                    sourceSubmissionID,
                    reason: str(sourceReason),
                });
            await this.addReferences(id, references, { createdBy, sourceSubmissionID });
            return id;
        });
    },
    /** 在归并事务内接上知识库版本链 (取代关系 新 -> 旧); 新条目记修订号, 旧条目只改状态. */
    async _supersedeKnowledge({ newID, oldID, reason, by }) {
        const old = await this.knowledgeByID(oldID);
        const newRevision = Number(old.revision) + 1;
        await this.update(newID, { revision: newRevision });
        await this.update(oldID, { status: "superseded" });
        await this.relate({ sourceNodeID: newID, kind: "supersedes", targetNodeID: oldID, ...by, reason });
        await this.emit("knowledge.superseded", oldID, `knowledge.superseded:${oldID}:${newID}`, {
            old_knowledge_id: oldID,
            old_revision: Number(old.revision),
            new_knowledge_id: newID,
            new_revision: newRevision,
            reason,
        });
        return newRevision;
    },
    /** 单事务合并多条有效知识库 (拒绝同假设正反冲突): 新条目承接日志与入出关系, 删除源条目并发出 knowledge.merged. */
    async mergeKnowledge({ knowledgeIDs, claim, reason = "", createdBy }) {
        return await this._transaction(async () => {
            const notes = [];
            const heads = [];
            for (const id of unique(knowledgeIDs.map(str))) {
                const knowledge = await this.knowledgeByID(id);
                if (!knowledge) throw new Error(await this.missingText(id, "knowledge"));
                if (!isValid(knowledge)) {
                    notes.push(`Omitted ${id} (${knowledge.status === "superseded" ? "superseded" : "invalid"})`);
                    continue;
                }
                heads.push(id);
            }
            if (!heads.length) throw new Error("No valid knowledge records to merge");
            if (heads.length === 1) return { knowledgeID: heads[0], merged: [], notes, unchanged: true };
            const text = str(claim).trim();
            if (!text) throw new Error("claim is required and must cover the source records");
            const marks = heads.map(() => "?").join(",");
            const outgoing = await this._all(
                `SELECT * FROM relations WHERE workspace_id=$ws AND source_node_id IN (${marks}) ORDER BY created_at,rowid`,
                ...heads,
            );
            const incoming = await this._all(
                `SELECT * FROM relations WHERE workspace_id=$ws AND target_node_id IN (${marks}) ORDER BY created_at,rowid`,
                ...heads,
            );
            const stances = new Map();
            for (const relation of outgoing.filter((r) => r.kind === "verifies" && r.value)) {
                if (!stances.has(relation.target_node_id)) stances.set(relation.target_node_id, new Map());
                stances.get(relation.target_node_id).set(relation.value, relation.source_node_id);
            }
            for (const [hypothesisID, values] of stances)
                if (values.size > 1)
                    throw new Error(
                        `${values.get("supports")} supports hypothesis ${hypothesisID}, while ${values.get("refutes")} refutes it. These claims cannot be merged.`,
                    );
            const observed = Math.max(
                ...(await Array.fromAsync(
                    heads,
                    async (head) => Number((await this.knowledgeByID(head)).observedAt) || 0,
                )),
            );
            const sources = unique(
                (
                    await Array.fromAsync(heads, async (head) =>
                        str((await this.knowledgeByID(head)).sourceReason).trim(),
                    )
                ).filter(Boolean),
            );
            const id = await this.createKnowledge({
                claim: text,
                sourceReason: sources.join("; ") || str(reason),
                observedAt: observed || null,
                createdBy,
                references: unique(
                    (await Array.fromAsync(heads, async (head) => await this.knowledgeLogIDs(head))).flat(),
                ).map((logID, position) => ({
                    kind: "log",
                    id: logID,
                    role: "basis",
                    position,
                })),
            });
            const ranked = [...outgoing].sort((a, b) => Number(!a.value) - Number(!b.value));
            for (const relation of ranked)
                if (["verifies", "concludes"].includes(relation.kind))
                    await this.relate({
                        sourceNodeID: id,
                        kind: relation.kind,
                        targetNodeID: relation.target_node_id,
                        value: relation.value,
                        createdBy,
                        sourceSubmissionID: relation.source_submission_id,
                        reason: relation.reason,
                        position: relation.position,
                    });
            for (const relation of incoming)
                if (
                    ["basis", "context", "asset_ref", "produces"].includes(relation.kind) &&
                    (await this.nodeByID(relation.source_node_id))
                )
                    await this.relate({
                        sourceNodeID: relation.source_node_id,
                        kind: relation.kind,
                        targetNodeID: id,
                        createdBy,
                        sourceSubmissionID: relation.source_submission_id,
                        reason: relation.reason,
                        position: relation.position,
                    });
            await this.remove(heads, { by: createdBy });
            await this.emit(
                "knowledge.merged",
                id,
                `knowledge.merged:${id}`,
                { merged: heads, claim: text, reason: str(reason) },
                createdBy,
            );
            return { knowledgeID: id, merged: heads, notes, unchanged: false };
        });
    },
    /** 用户登记知识库 (带正文时附建 user 日志), 并写入 knowledge.created (携带可选 goal_id). */
    async recordUserKnowledge({ claim, summary, logIDs = [], withLog = false, body = "", goalID = null }) {
        return await this._transaction(async () => {
            const createdBy = USER_ACTOR;
            const logID = withLog ? await this.createLog({ kind: "user", summary, body, createdBy }) : null;
            const knowledgeID = await this.createKnowledge({
                claim,
                createdBy,
                references: [...logIDs, ...(logID ? [logID] : [])].map((id, position) => ({
                    kind: "log",
                    id,
                    role: "basis",
                    position,
                })),
            });
            await this.emit("knowledge.created", knowledgeID, undefined, goalID ? { goal_id: goalID } : null);
            return { knowledgeID, logID };
        });
    },
    async knowledgeByID(id) {
        return await this._typedNode("knowledge", id);
    },
    async knowledge() {
        return await this._typedNodes("knowledge", "ORDER BY d.created_at,d.rowid");
    },
    async knowledgeBySession(sessionID) {
        if (!sessionID) return [];
        return await Array.fromAsync(
            await this._all(
                `SELECT i.node_id FROM knowledge i JOIN graph_nodes g ON g.workspace_id=$ws AND g.node_id=i.node_id
             WHERE i.workspace_id=$ws AND g.created_by_kind='session' AND g.created_by_id=? ORDER BY i.created_at,i.rowid`,
                String(sessionID),
            ),
            async (row) => await this.knowledgeByID(row.node_id),
        );
    },
    /** 返回单次派发产出的知识库/漏洞/资源 (常驻专家按派发起止时间窗口截取, 单次串行执行不重叠). */
    async productsOfDispatch(dispatch) {
        if (!dispatch) return [];
        if (dispatch.sessionID || !dispatch.residentSessionID) return await this.productsBySession(dispatch.sessionID);
        return (
            await Array.fromAsync(
                await this._all(
                    `SELECT node_id,node_type FROM graph_nodes
             WHERE workspace_id=$ws AND created_by_kind='session' AND created_by_id=? AND node_type IN ('knowledge','finding','resource')
               AND created_at>=to_timestamp(?) AND created_at<=COALESCE(to_timestamp(?),'infinity')
             ORDER BY created_at,rowid`,
                    String(dispatch.residentSessionID),
                    dispatch.startedAt ?? 0,
                    dispatch.endedAt ?? null,
                ),
                async (row) => await this._typedNode(row.node_type, row.node_id),
            )
        ).filter(Boolean);
    },
    /** 返回单会话产出的知识库/漏洞/资源 (资源桩不含明文 password). */
    async productsBySession(sessionID) {
        if (!sessionID) return [];
        return (
            await Array.fromAsync(
                await this._all(
                    `SELECT node_id,node_type FROM graph_nodes
             WHERE workspace_id=$ws AND created_by_kind='session' AND created_by_id=? AND node_type IN ('knowledge','finding','resource')
             ORDER BY created_at,rowid`,
                    String(sessionID),
                ),
                async (row) => await this._typedNode(row.node_type, row.node_id),
            )
        ).filter(Boolean);
    },
    async knowledgeLogIDs(knowledgeID) {
        return await this.relatedIDs(knowledgeID, "basis", "log");
    },
    async dispatchKnowledgeIDs(dispatchID) {
        return (
            await this._all(
                `SELECT DISTINCT i.node_id,i.created_at,i.rowid FROM relations r JOIN knowledge i ON i.workspace_id=$ws AND i.node_id=r.target_node_id
             JOIN execution_submissions s ON s.workspace_id=$ws AND s.submission_id=r.source_submission_id
             WHERE r.workspace_id=$ws AND r.kind='produces' AND s.dispatch_id=? ORDER BY i.created_at,i.rowid`,
                dispatchID,
            )
        ).map((row) => row.node_id);
    },
    async logSupportsKnowledge(logID, knowledgeID) {
        return (await this.knowledgeLogIDs(knowledgeID)).includes(logID);
    },
    async knowledgeOfLog(logID) {
        return (
            await this._all(
                `SELECT DISTINCT r.source_node_id id,i.created_at,i.rowid FROM relations r JOIN knowledge i ON i.workspace_id=$ws AND i.node_id=r.source_node_id
             WHERE r.workspace_id=$ws AND r.kind='basis' AND r.target_node_id=? ORDER BY i.created_at,i.rowid`,
                str(logID),
            )
        ).map((row) => row.id);
    },
    async logByID(id) {
        return await this._typedNode("log", id);
    },
    async logs() {
        return await this._typedNodes("log", "ORDER BY d.created_at,d.rowid");
    },
    /** 创建假设 (仅 planner 可调); 相同 claimKey 幂等复用已有假设并补连资产. */
    async createHypothesis({ claim, reason = "", refuteIf, basisKnowledgeIDs = [], assetIDs = [], createdBy }) {
        return await this._transaction(async () => {
            if (!this._mayPlan(createdBy)) throw new Error("Only the planner can propose a hypothesis");
            if (!str(claim).trim()) throw new Error("A hypothesis claim cannot be empty");
            const existing = await this.hypothesisByClaim(claim);
            if (existing) {
                await this.linkAssets(existing.nodeID, assetIDs, { createdBy });
                return existing.nodeID;
            }
            const at = now();
            const id = await this.create(
                "hypothesis",
                {
                    claim: str(claim).trim(),
                    reason: str(reason).trim(),
                    refute_if: str(refuteIf).trim(),
                    status: "undetermined",
                    created_at: at,
                    updated_at: at,
                },
                { by: createdBy },
            );
            await this.addReferences(
                id,
                basisKnowledgeIDs.map((ref, position) => ({ kind: "knowledge", id: ref, role: "basis", position })),
                { createdBy },
            );
            await this.linkAssets(id, assetIDs, { createdBy });
            return id;
        });
    },
    async validKnowledgeOf(hypothesisID) {
        return await Array.fromAsync(
            await this._all(
                `SELECT i.node_id FROM relations r JOIN knowledge i ON i.workspace_id=$ws AND i.node_id=r.source_node_id
             WHERE r.workspace_id=$ws AND r.target_node_id=? AND r.kind='verifies' AND i.status='valid' ORDER BY i.created_at,i.rowid`,
                str(hypothesisID),
            ),
            async (row) => await this.knowledgeByID(row.node_id),
        );
    },
    async hypothesesOfClaim(claim) {
        const key = claimKey(claim);
        return (await this.hypotheses()).filter((item) => claimKey(item.claim) === key);
    },
    async hypothesisByClaim(claim) {
        return (await this.hypothesesOfClaim(claim)).at(-1) ?? null;
    },
    /** 返回与假设当前状态一致的有效检验知识库 ID (undetermined 返回空数组). */
    async hypothesisBasis(hypothesisID) {
        const hypothesis = await this.hypothesisByID(hypothesisID);
        const want = Object.keys(STANCE_STATE).find((stance) => STANCE_STATE[stance] === hypothesis?.status);
        if (!want) return [];
        return await this._list(
            `SELECT r.source_node_id FROM relations r JOIN knowledge k ON k.workspace_id=$ws AND k.node_id=r.source_node_id
             WHERE r.workspace_id=$ws AND r.kind='verifies' AND r.target_node_id=? AND r.value=? AND k.status='valid' ORDER BY r.created_at,r.rowid`,
            str(hypothesisID),
            want,
        );
    },
    async _setHypothesis(hypothesisID, status, at = null) {
        await this.update(hypothesisID, { status, updated_at: at ?? now() });
    },
    /** 写入知识库 -> 假设的 verifies 边; stance 为 supports/refutes 时同步更新假设状态并发出事件. */
    async _applyStance({ knowledgeID, hypothesisID, stance = null, by, reason = "", at = now() }) {
        const relation = (await this.relations({ source: knowledgeID, target: hypothesisID, kind: "verifies" }))[0];
        if (!relation)
            await this.relate({
                sourceNodeID: knowledgeID,
                kind: "verifies",
                targetNodeID: hypothesisID,
                value: stance,
                ...by,
                reason,
            });
        else if (stance && relation.value !== stance) await this.revalue(relation.relationID, { value: stance });
        if (!stance) return false;
        const status = STANCE_STATE[stance];
        if ((await this.hypothesisByID(hypothesisID)).status === status) return false;
        await this._setHypothesis(hypothesisID, status, at);
        await this._hypothesisChanged(hypothesisID, status, await this.hypothesisBasis(hypothesisID));
        return true;
    },
    async _hypothesisChanged(hypothesisID, status, basis) {
        await this.emit("hypothesis.changed", hypothesisID, null, { status, basis });
    },
    /** 知识库失效后, 将其检验过且失去全部有效依据的假设回退为 undetermined. */
    async _settleHypothesesOf(knowledgeID, at = now()) {
        const changed = [];
        for (const id of await this._list(
            `SELECT DISTINCT r.target_node_id FROM relations r JOIN hypotheses h ON h.workspace_id=$ws AND h.node_id=r.target_node_id
             WHERE r.workspace_id=$ws AND r.kind='verifies' AND r.source_node_id=? AND h.status!='undetermined'`,
            str(knowledgeID),
        )) {
            if ((await this.hypothesisBasis(id)).length) continue;
            await this._setHypothesis(id, "undetermined", at);
            await this._hypothesisChanged(id, "undetermined", []);
            changed.push(id);
        }
        return changed;
    },
    async hypothesisByID(id) {
        return await this._typedNode("hypothesis", id);
    },
    async hypotheses() {
        return await this._typedNodes("hypothesis", "ORDER BY d.created_at,d.rowid");
    },
    async hypothesisBasisIDs(hypothesisID, kind) {
        return await this.relatedIDs(hypothesisID, "basis", kind);
    },
    async findingByID(id) {
        return await this._typedNode("finding", id);
    },
    async findings() {
        return await this._stubNodes("finding");
    },
    async findingKnowledgeIDs(findingID) {
        return await this.relatedIDs(findingID, "basis", "knowledge");
    },
    /**
     * 归属本团队的草稿态漏洞: 有明确团队 (自身 team_id 或所属目标) 的归该团队; 无归属的由首个来对账的团队
     * 认领 (写入桩 payload.team_id, 后续 Ocellus 刷新沿用), 在工作空间写锁内执行, 不会被多个团队重复认领.
     */
    async claimDraftFindings() {
        return await this._transaction(async () => {
            const drafts = (await this.findings()).filter((item) => item.status === "draft");
            const out = [];
            for (const item of drafts) {
                let ownerTeamID = Number(item.teamId ?? item.payload?.team_id ?? 0) || 0;
                if (!ownerTeamID) {
                    const rawGoal = str(item.goalId ?? item.payload?.goal_id ?? "").trim();
                    const goal = rawGoal ? await this.goalByID(rawGoal) : null;
                    ownerTeamID = Number(goal?.teamID) || 0;
                }
                if (!ownerTeamID && this.teamID > 0) {
                    const { payload } = await this._get(
                        "SELECT payload FROM graph_nodes WHERE workspace_id=$ws AND node_id=?",
                        item.nodeID,
                    );
                    await this.patch(
                        "graph_nodes",
                        { node_id: item.nodeID },
                        { payload: { ...payload, team_id: this.teamID } },
                    );
                    ownerTeamID = this.teamID;
                }
                if (ownerTeamID === this.teamID) out.push(item);
            }
            return out;
        });
    },
    async resourceByID(id) {
        return await this._typedNode("resource", id);
    },
    async resources() {
        return await this._stubNodes("resource");
    },
    async hostByID(id) {
        return await this._typedNode("host", id);
    },
    async hosts() {
        return await this._stubNodes("host");
    },
    async assetByID(id) {
        return await this._typedNode("asset", id);
    },
    async assets() {
        return await this._stubNodes("asset");
    },
};
