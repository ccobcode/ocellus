import { openDatabase } from "../src/db.js";

/** 库里一个工作空间在各表的行数之和 (用一个单独的连接池, 读完即关). */
export async function rowsOf(url, workspaceID) {
    const db = await openDatabase(url);
    try {
        let sum = 0;
        for (const table of db.tables)
            sum += (await db.query(`SELECT COUNT(*) n FROM "${table}" WHERE workspace_id=$1`, [workspaceID])).rows[0].n;
        return sum;
    } finally {
        await db.close();
    }
}

export const AT = "2026-11-10T00:00:00.000Z";
let clock = Date.parse(AT);
export const tick = () => new Date((clock += 1000)).toISOString();
let nextEntitySeq = 0;

/** 在 Motive 原生 goals 表创建进行中的目标, 返回它的目标 id. */
export async function createGoal(store, title, fields = {}) {
    const opts = typeof title === "object" && title !== null ? title : { title, ...fields };
    const created = await store.createGoal({
        title: String(opts.title ?? opts.text ?? "").trim(),
        remark: String(opts.remark ?? ""),
        teamID: opts.team_id ?? store.teamID ?? 0,
        sourceTeamID: opts.source_team_id ?? 0,
        parentGoalID: opts.parent_goal_id ?? null,
        createdBy: opts.createdBy ?? { kind: "user", id: "user" },
        id: opts.node_id ?? null,
        silent: Boolean(opts.silent),
    });
    if (opts.status && opts.status !== "open") {
        if (opts.status === "met" && (opts.finished || opts.finish_summary)) {
            await store.finishGoal(created.goalID, {
                summary: opts.finish_summary || opts.closed_reason || "met",
                createdBy: opts.createdBy ?? { kind: "user", id: "user" },
                silent: Boolean(opts.silent),
            });
        } else {
            await store.updateGoal(created.goalID, {
                status: opts.status,
                reason: opts.closed_reason ?? "",
                createdBy: opts.createdBy ?? { kind: "user", id: "user" },
                silent: Boolean(opts.silent),
            });
        }
    }
    return created.goalID;
}

/** 创建目标并返回目标 id. */
export const adoptGoal = async (store, title, fields = {}) => await createGoal(store, title, fields);

/** 更新或转换原生 Motive 目标状态. */
export async function updateGoal(store, goalID, patch = {}) {
    const resolved = (await store.refOf(goalID)) ?? goalID;
    if (patch.kind === "goal.finished" || (patch.status === "met" && (patch.finished || patch.knowledgeIDs?.length))) {
        const res = await store.finishGoal(resolved, {
            summary: patch.finish_summary ?? patch.reason ?? patch.closed_reason ?? "met",
            knowledgeIDs: patch.knowledgeIDs ?? [],
            createdBy: patch.createdBy ?? { kind: "user", id: "user" },
            silent: Boolean(patch.silent),
        });
        return res.goal;
    }
    const res = await store.updateGoal(resolved, {
        ...(patch.title !== undefined ? { title: patch.title } : {}),
        ...(patch.remark !== undefined ? { remark: patch.remark } : {}),
        ...(patch.status !== undefined ? { status: patch.status } : {}),
        reason: patch.reason ?? patch.closed_reason ?? "",
        createdBy: patch.createdBy ?? { kind: "user", id: "user" },
        silent: Boolean(patch.silent),
    });
    return res.goal;
}

/** 将目标标记为 planner 收尾达成并连上 concludes 依据. */
export async function finishGoal(
    store,
    { goalID, summary = "", knowledgeIDs = [], createdBy = { kind: "session", id: "10" } },
) {
    const res = await store.finishGoal(goalID, {
        summary: summary || "met",
        knowledgeIDs,
        createdBy,
    });
    return res.goal;
}

/** 文字里 events 代码块中的事件 (一行一个 JSON 对象, 见 src/messages.js 的 eventsBlock), 按出现的次序. */
export const eventsIn = (text) =>
    [...String(text ?? "").matchAll(/^(`{3,})events\n([\s\S]*?)\n\1$/gm)].flatMap((block) =>
        block[2].split("\n").map((line) => JSON.parse(line)),
    );

export const eventIn = (text, kind) => eventsIn(text).find((item) => item.event === kind);

/** 一个 Ocellus 桩连同它的信号经 store.syncOcellus 投影 (同 ocellus-batch 的请求体); 有被拒的条目时抛错. */
async function project(store, item, signal = null) {
    const res = await store.syncOcellus({ items: [item], signals: signal ? [signal] : [] });
    if (res.rejected.length) throw new Error(`projection rejected: ${JSON.stringify(res.rejected)}`);
}

/** Ocellus 写入的发起人在批次里的样子: 会话带会话编号与任务派发标签. */
function originActor(actor, opts) {
    return {
        kind: actor.kind ?? "user",
        id: String(actor.id ?? "user"),
        session_id: Number(opts.sessionID ?? actor.id) || 0,
        task_label: String(opts.taskLabel ?? ""),
    };
}

/** 派工场景里任务引用的 Ocellus 主机图桩 (组织名下的主机): opts.assets 是主机上的资产 ({id, label, port, ...}); 给了 goalID 时连上 goal -has_host->. */
export async function fixtureHost(store, goalID, host = "fixture.test", opts = {}) {
    const seq = ++nextEntitySeq;
    const ocellusID = opts.ocellus_id ?? seq;
    const nodeID = opts.node_id ?? `ocellus:host:${ocellusID}`;
    const actor = { ...originActor(opts.createdBy ?? { kind: "user", id: "fixture" }, opts), ...(opts.actor ?? {}) };
    const assets = opts.assets ?? [];
    await project(store, {
        op: "upsert",
        node_id: nodeID,
        node_type: "host",
        key: nodeID,
        summary: host,
        status: "active",
        detail_ref: { source: "ocellus", type: "host", id: ocellusID, tool: "ocellus__host_get" },
        payload: {
            host,
            kind: /^[\d.]+$|:/.test(host) ? "ip" : "domain",
            source: opts.source ?? "registered",
            sources: opts.sources ?? [],
            cdn: opts.cdn ?? null,
            cdn_kind: opts.cdn_kind ?? null,
            asset_count: assets.length,
            assets,
        },
        links: (opts.resolved_from ?? []).map((from) => ({ kind: "resolves", source: from, target: nodeID })),
        origin: { actor },
    });
    if (goalID) {
        const goal = (await store.refOf(goalID)) ?? goalID;
        await store._transaction(async () => await store._linkGoalHosts(goal, [nodeID]));
    }
    return nodeID;
}

/** 被引用的 Ocellus 资产图桩: 连到它的主机 (hostID). */
export async function fixtureAsset(store, hostID, opts = {}) {
    const seq = ++nextEntitySeq;
    const assetID = opts.asset_id ?? seq;
    const nodeID = `ocellus:asset:${assetID}`;
    const host = opts.host ?? "fixture.test";
    const port = opts.port ?? 443;
    await project(store, {
        op: "upsert",
        node_id: nodeID,
        node_type: "asset",
        key: nodeID,
        summary: `${host}:${port}`,
        status: "active",
        detail_ref: { source: "ocellus", type: "asset", id: assetID, tool: "ocellus__asset_get" },
        payload: {
            asset_id: assetID,
            kind: opts.kind ?? "site",
            host,
            port,
            transport: "tcp",
            protocol: opts.protocol ?? "https",
        },
        links: hostID ? [{ kind: "has_asset", source: hostID, target: nodeID }] : [],
        origin: { actor: { kind: "user", id: "fixture" } },
    });
    return nodeID;
}

/** 测试辅助: 经 syncOcellus 投影 Ocellus 发现图桩 (opts.silent 为假时连同 finding.created 信号). */
export async function fixtureFinding(store, opts = {}) {
    const seq = ++nextEntitySeq;
    const ocellusID = opts.ocellus_id ?? seq;
    const nodeID = opts.node_id ?? `ocellus:finding:${ocellusID}`;
    const actor = originActor(opts.createdBy ?? { kind: "user", id: "user" }, opts);
    await project(
        store,
        {
            op: "upsert",
            node_id: nodeID,
            node_type: "finding",
            key: nodeID,
            summary: String(opts.title ?? opts.summary ?? ""),
            status: opts.status ?? "valid",
            detail_ref: { source: "ocellus", type: "finding", id: ocellusID, tool: "ocellus__finding_get" },
            payload: {
                ocellus_id: ocellusID,
                title: String(opts.title ?? ""),
                summary: String(opts.summary ?? ""),
                detail: String(opts.detail ?? ""),
                category: String(opts.category ?? ""),
                severity: String(opts.severity ?? ""),
                derivation_reason: String(opts.derivationReason ?? ""),
                ...(opts.importance != null ? { importance: opts.importance } : {}),
            },
            links: (opts.assetIDs ?? []).map((id) => ({ kind: "asset_ref", source: id, target: nodeID })),
            origin: { actor, refs: { basis: opts.basisKnowledgeIDs ?? opts.knowledge_refs ?? [], concludes: [] } },
        },
        opts.silent
            ? null
            : { key: `ocellus:journal:finding-${seq}`, kind: "finding.created", node_id: nodeID, actor, content: "" },
    );
    return nodeID;
}

/** 测试辅助: 经 syncOcellus 投影 Ocellus 资源图桩 (payload 不保存 password; opts.silent 为假时连同 resource.created 信号). */
export async function fixtureResource(store, opts = {}) {
    const seq = ++nextEntitySeq;
    const ocellusID = opts.ocellus_id ?? seq;
    const nodeID = opts.node_id ?? `ocellus:resource:${ocellusID}`;
    const actor = originActor(opts.createdBy ?? { kind: "user", id: "user" }, opts);
    const title = String(opts.title ?? "");
    const summary = String(opts.summary ?? "");
    await project(
        store,
        {
            op: "upsert",
            node_id: nodeID,
            node_type: "resource",
            key: nodeID,
            summary: summary || title || String(opts.address ?? opts.username ?? opts.resourceKind ?? "ssh"),
            status: opts.status ?? "valid",
            detail_ref: { source: "ocellus", type: "resource", id: ocellusID, tool: "ocellus__resource_get" },
            payload: {
                ocellus_id: ocellusID,
                kind: String(opts.resourceKind ?? "ssh"),
                title,
                summary,
                address: String(opts.address ?? ""),
                username: String(opts.username ?? ""),
                source: String(opts.source ?? ""),
                ...(opts.extra ? { extra: opts.extra } : {}),
            },
            links: (opts.assetIDs ?? []).map((id) => ({ kind: "asset_ref", source: id, target: nodeID })),
            origin: { actor, refs: { basis: opts.logIDs ?? opts.log_refs ?? [] } },
        },
        opts.silent
            ? null
            : {
                  key: `ocellus:journal:resource-${seq}`,
                  kind: "resource.created",
                  node_id: nodeID,
                  actor,
                  content: "",
              },
    );
    return nodeID;
}
