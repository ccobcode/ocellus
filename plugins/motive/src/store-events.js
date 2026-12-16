// 事件列表 (Store 混入): 只追加按序号排列; emit 写入当刻事实并经 event_keys 去重, 渲染只读 payload.
import { randomUUID } from "node:crypto";
import { AUTOMATOR_ACTOR, USER_ACTOR, camel, claimKey, now, specOf } from "./model.js";
import { oneLine, truncate } from "./tools/scope.js";
import { resourceLabel } from "./content.js";
import { slotOf } from "./templates.js";

const str = (value) => String(value ?? "");
const unique = (values) => [...new Set(values)];
const triggerRecord = (row) => camel(row);
/** 目标收尾期间照记但跳过唤醒 planner 的结局事件 (见 lateOutcome). */
const OUTCOMES = new Set(["task.completed", "task.abandoned", "dispatch.failed"]);
/** 控制台用户触发的事件 (写入者记 USER_ACTOR). */
const USER_EVENTS = new Set(["goal.created", "goal.decided", "resource.changed", "task.submitted"]);
/** 仅投递给当前团队 planner 的私有事件; 其余黑板事实对工作空间全部团队共享. */
const TEAM_SCOPED_EVENTS = new Set([
    "task.submitted",
    "task.completed",
    "task.abandoned",
    "dispatch.failed",
    "artifacts.recorded",
    "goal.created",
    "goal.decided",
]);
/** 单批推送给 planner 的事件数上限. */
export const EVENT_PUSH_MAX = 50;
// 事件 payload 各字段的截断上限 (字节与条目数).
const LINE_BYTES = 480;
const EVENT_PRODUCTS = 20;
const PRODUCT_BYTES = 180;
const SUMMARY_BYTES = 900;
const ITEM_BYTES = 300;
const EVENT_NOTES = 5;
const clip = (value, bytes) => truncate(oneLine(value), bytes);
const compact = (facts) =>
    Object.fromEntries(
        Object.entries(facts).filter(
            ([, value]) =>
                value !== undefined && value !== null && value !== "" && !(Array.isArray(value) && !value.length),
        ),
    );
const positive = (value) => (Number.isInteger(Number(value)) && Number(value) > 0 ? Number(value) : null);
const objects = (value) => (Array.isArray(value) ? value.filter((item) => item && typeof item === "object") : []);
/** 截取前 EVENT_PRODUCTS 项并统计剩余条数 (叠加 Ocellus 已略去的 omitted 计数). */
const capped = (items, fn, omitted = 0) => {
    const more = Math.max(items.length - EVENT_PRODUCTS, 0) + (Number.isInteger(omitted) && omitted > 0 ? omitted : 0);
    return [items.slice(0, EVENT_PRODUCTS).map(fn), more || null];
};
const assetText = (item) => clip([item.label, item.protocol].map(str).filter(Boolean).join(" "), PRODUCT_BYTES);
const hostFacts = (item) =>
    compact({
        id: str(item.node_id).trim(),
        host: clip(item.host, PRODUCT_BYTES),
        method: clip(item.method, PRODUCT_BYTES),
        survey_id: positive(item.survey_id),
    });
const progressText = (value) =>
    value && typeof value === "object" && !Array.isArray(value)
        ? clip(
              Object.entries(value)
                  .map(([key, item]) => `${key}=${item && typeof item === "object" ? JSON.stringify(item) : item}`)
                  .join(", "),
              LINE_BYTES,
          )
        : null;
const PROBE_OUTCOMES = new Set(["valid", "invalid", "failed"]);

export const eventMethods = {
    /** 写入事件并合并当刻事实快照 (调用方 payload 优先); key 非空时经 event_keys 去重. */
    async emit(kind, nodeID = null, key = `${kind}:${nodeID}`, payload = null, actor = null) {
        if (key !== null && (await this._get("SELECT 1 FROM event_keys WHERE workspace_id=$ws AND key=?", str(key))))
            return false;
        return await this._appendEvent({
            kind,
            nodeID,
            key,
            teamID: TEAM_SCOPED_EVENTS.has(kind) && this.teamID > 0 ? this.teamID : null,
            payload: { ...(await this._eventFacts(kind, nodeID, payload ?? {})), ...(payload ?? {}) },
            actor: actor ?? (await this._eventActor(kind, nodeID)),
        });
    },
    /** 提取 Ocellus 回报 (survey.batch / probe.finished) 写入事件 payload; 列表截断至 EVENT_PRODUCTS 并累加 omitted. */
    async ocellusReportFacts(kind, report, label) {
        const raw = report && typeof report === "object" && !Array.isArray(report) ? report : {};
        const omitted = raw.omitted && typeof raw.omitted === "object" ? raw.omitted : {};
        const assets = objects(raw.assets);
        const [assetsNew, assetsNewMore] = capped(
            assets.filter((item) => item.created),
            assetText,
            omitted.assets_new,
        );
        const [assetsMerged, assetsMergedMore] = capped(
            assets.filter((item) => !item.created),
            assetText,
            omitted.assets_merged,
        );
        const [hosts, hostsMore] = capped(
            objects(raw.hosts).filter((item) => str(item.node_id).trim()),
            hostFacts,
            omitted.hosts,
        );
        const shared = {
            assets_new: assetsNew,
            assets_new_more: assetsNewMore,
            assets_merged: assetsMerged,
            assets_merged_more: assetsMergedMore,
            hosts,
            hosts_more: hostsMore,
        };
        if (kind === "survey.batch")
            return compact({
                host: clip(label, PRODUCT_BYTES),
                task_id: positive(raw.task_id),
                surveys: (Array.isArray(raw.surveys) ? raw.surveys : []).map(positive).filter(Boolean),
                observations: Number.isInteger(raw.observations) && raw.observations >= 0 ? raw.observations : 0,
                derived: positive(raw.derived),
                ...shared,
                progress: progressText(raw.progress),
            });
        const created = (Array.isArray(raw.resources) ? raw.resources : []).map((id) => str(id).trim()).filter(Boolean);
        const [resources, resourcesMore] = capped(created, (id) => id, omitted.resources);
        const networks = (Array.isArray(raw.networks) ? raw.networks : []).map((key) => clip(key, PRODUCT_BYTES));
        const [networkList, networksMore] = capped(networks.filter(Boolean), (key) => key, omitted.networks);
        return compact({
            probe_id: positive(raw.probe_id),
            outcome: PROBE_OUTCOMES.has(raw.outcome) ? raw.outcome : null,
            resource: clip(label, PRODUCT_BYTES),
            summary: clip(raw.summary, SUMMARY_BYTES),
            error: clip(raw.error, SUMMARY_BYTES),
            resources: await Array.fromAsync(resources, async (id) => {
                const stub = await this.resourceByID(id);
                return compact({ id, text: stub ? clip(resourceLabel(stub), PRODUCT_BYTES) : null });
            }),
            resources_more: resourcesMore,
            resources_known: positive(raw.known_resources),
            ...shared,
            networks: networkList,
            networks_more: networksMore,
        });
    },
    /** 采集事件写入当刻的事实快照. */
    async _eventFacts(kind, nodeID, payload) {
        const createdBy = async (id) => {
            const node = await this._get(
                "SELECT created_by_kind kind,created_by_id id FROM graph_nodes WHERE workspace_id=$ws AND node_id=?",
                id,
            );
            return node?.kind === "session" ? node.id : null;
        };
        switch (kind) {
            case "knowledge.created": {
                const knowledge = await this.knowledgeByID(nodeID);
                return compact({
                    claim: clip(knowledge?.claim, LINE_BYTES),
                    session_id: await createdBy(nodeID),
                    goal_title: payload.goal_id ? (await this.goalByID(payload.goal_id))?.text : null,
                });
            }
            case "knowledge.refuted": {
                const knowledge = await this.knowledgeByID(nodeID);
                const by = async (relation) =>
                    (await this.relations({ target: nodeID, kind: relation })).map((row) => row.sourceNodeID);
                return compact({
                    claim: knowledge?.claim,
                    reason: knowledge?.statusReason,
                    refuted_by: await by("refutes"),
                    superseded_by: await by("supersedes"),
                });
            }
            case "hypothesis.changed":
                return compact({ claim: (await this.hypothesisByID(nodeID))?.claim });
            case "finding.created": {
                const finding = await this.findingByID(nodeID);
                return compact({
                    title: clip(finding?.title, PRODUCT_BYTES),
                    summary: clip(finding?.summary, SUMMARY_BYTES),
                    session_id: await createdBy(nodeID),
                });
            }
            case "finding.refuted":
                return compact({ title: clip((await this.findingByID(nodeID))?.title, PRODUCT_BYTES) });
            case "resource.created": {
                const resource = await this.resourceByID(nodeID);
                return compact({
                    title: oneLine(resourceLabel(resource)),
                    kind: oneLine(resource?.kind),
                    summary: oneLine(resource?.summary),
                    session_id: await createdBy(nodeID),
                });
            }
            case "resource.changed":
                return compact({ resource_id: nodeID && (await this.resourceByID(nodeID)) ? nodeID : null });
            case "task.completed":
            case "task.abandoned":
                return await this._outcomeFacts(
                    (await this.dispatchByID(payload.dispatch_id)) ?? (await this.dispatchOf(nodeID)),
                    payload,
                );
            case "dispatch.failed":
                return await this._outcomeFacts(await this.dispatchByID(nodeID), payload);
            default:
                return {};
        }
    },
    /** 采集派发结局当刻快照 (审查类含审查结论, 执行类含耗时, 用量, 回执, 产物与已测假设). */
    async _outcomeFacts(dispatch, extra = {}) {
        if (!dispatch) return {};
        const task = await this.taskByID(dispatch.taskID);
        const spec = specOf(task?.spec);
        const submission = await this.submissionForDispatch(dispatch.nodeID);
        const base = {
            task_id: dispatch.taskID,
            subject: task?.subject,
            task_by: task?.createdByKind,
            dispatch_id: dispatch.nodeID,
            run: dispatch.run,
            submission_id: submission?.submissionID,
            session_id: this.sessionOfDispatch(dispatch),
            reason: ["failed", "abandoned"].includes(dispatch.status) ? dispatch.error : null,
        };
        if (slotOf(task?.role) === "reviewer") {
            const review = await this.reviewOfDispatch(dispatch.nodeID);
            return compact({
                ...base,
                review_kind: "goal",
                goal_id: spec.goalID,
                review_id: review?.nodeID,
                recommendation: review?.recommendation,
                reason: review?.reason,
                suggestions: (review?.suggestions ?? []).map((item) => item.action),
            });
        }
        const own = task?.receipt?.dispatch_id === dispatch.nodeID ? task.receipt : null;
        const usage = extra?.usage ?? null;
        const tokens = usage
            ? ["input_tokens", "cached_input_tokens", "cache_creation_input_tokens", "output_tokens"].reduce(
                  (sum, field) => sum + (Number(usage[field]) || 0),
                  0,
              )
            : 0;
        const products = await this.productsOfDispatch(dispatch);
        const submissions = await this.submissionsForDispatch(dispatch.nodeID);
        const files = unique(submissions.flatMap((item) => item.payload?.files ?? []));
        const notes = submissions.flatMap((item) => item.payload?.notes ?? []);
        const knowledge = products.filter((node) => node.nodeType === "knowledge");
        // 过滤后续重交已记录的知识库
        const recorded = new Set(knowledge.map((item) => claimKey(item.claim)));
        const returned = submissions
            .flatMap((item) => item.payload?.returned ?? [])
            .filter((item) => !recorded.has(claimKey(item.claim)));
        const tested = (
            await Array.fromAsync(
                unique(
                    (
                        await Array.fromAsync(knowledge, async (item) =>
                            (await this.relations({ source: item.nodeID, kind: "verifies" }))
                                .filter((relation) => relation.value)
                                .map((relation) => relation.targetNodeID),
                        )
                    ).flat(),
                ),
                async (id) => await this.hypothesisByID(id),
            )
        ).filter(Boolean);
        const text = (node) =>
            node.nodeType === "knowledge"
                ? clip(node.claim, PRODUCT_BYTES)
                : node.nodeType === "resource"
                  ? oneLine(resourceLabel(node))
                  : clip(node.title, PRODUCT_BYTES);
        return compact({
            ...base,
            spent_seconds:
                dispatch.startedAt && dispatch.endedAt ? Math.max(0, dispatch.endedAt - dispatch.startedAt) : null,
            tokens: tokens || null,
            summary: clip(own?.summary || submission?.summary, SUMMARY_BYTES),
            products: products
                .slice(0, EVENT_PRODUCTS)
                .map((node) => ({ type: node.nodeType, id: node.nodeID, text: text(node) })),
            products_more: products.length > EVENT_PRODUCTS ? products.length - EVENT_PRODUCTS : null,
            files: files.slice(0, EVENT_PRODUCTS),
            files_more: files.length > EVENT_PRODUCTS ? files.length - EVENT_PRODUCTS : null,
            hypotheses: tested.map((item) => ({
                id: item.nodeID,
                status: item.status,
                claim: clip(item.claim, PRODUCT_BYTES),
            })),
            remaining: (own?.remaining ?? []).map((item) => clip(item, ITEM_BYTES)),
            returned: returned.slice(0, EVENT_NOTES).map((item) => clip(`"${item.claim}": ${item.reason}`, ITEM_BYTES)),
            notes: notes.slice(0, EVENT_NOTES).map((note) => clip(note, ITEM_BYTES)),
            notes_more: notes.length > EVENT_NOTES ? notes.length - EVENT_NOTES : null,
        });
    },
    /** 推导事件默认写入者: 用户操作记用户, task.completed 记执行会话, *.created 记节点建立者, 其余记 Automator. */
    async _eventActor(kind, nodeID) {
        if (USER_EVENTS.has(kind)) return USER_ACTOR;
        if (kind === "task.completed") {
            const session = this.sessionOfDispatch(await this.dispatchOf(nodeID));
            if (session) return { kind: "session", id: session };
        }
        const node =
            /\.created$/.test(kind) && nodeID
                ? await this._get(
                      "SELECT created_by_kind kind,created_by_id id FROM graph_nodes WHERE workspace_id=$ws AND node_id=?",
                      nodeID,
                  )
                : null;
        return node ? { kind: node.kind, id: node.id } : AUTOMATOR_ACTOR;
    },
    /** 目标已进入收尾态后的 planner 任务结局: 照常入队, 跳过唤醒 planner. */
    async lateOutcome(trigger) {
        if (!OUTCOMES.has(trigger.triggerKind) || trigger.payload?.task_by === "automator") return false;
        const goalID = trigger.payload?.goal_id || specOf((await this.taskByID(trigger.payload?.task_id))?.spec).goalID;
        return Boolean(goalID && (await this.goalWrappingUp(goalID)));
    },
    async eventHead() {
        return this.teamID > 0
            ? (
                  await this._get(
                      "SELECT COALESCE(MAX(seq),0) n FROM reasoning_queue WHERE workspace_id=$ws AND (team_id IS NULL OR team_id=?)",
                      this.teamID,
                  )
              ).n
            : (await this._get("SELECT COALESCE(MAX(seq),0) n FROM reasoning_queue WHERE workspace_id=$ws")).n;
    },
    /** 读者游标 (最近已送达或已读序号); 由 completeReasoning 与 readEvents 单调推进. */
    async eventCursor(reader = this.plannerReader()) {
        return (await this._get("SELECT seq FROM event_cursors WHERE workspace_id=$ws AND reader=?", reader))?.seq ?? 0;
    },
    /** planner 经 motive__event_list 连续读到 (after, lastSeq] 时推进游标. */
    async readEvents(after, lastSeq) {
        if (lastSeq > after && after <= (await this.eventCursor())) await this._moveCursor(lastSeq);
    },
    async _moveCursor(seq, reader = this.plannerReader()) {
        const at = (await this._get("SELECT seq FROM event_cursors WHERE workspace_id=$ws AND reader=?", reader))?.seq;
        if (at === undefined) await this.put("event_cursors", { reader, seq });
        else if (seq > at) await this.patch("event_cursors", { reader }, { seq });
    },
    async events({ after = 0, to = null, kinds = [], limit = null } = {}) {
        const where = ["seq>?"];
        const args = [after];
        if (this.teamID > 0) {
            where.push("(team_id IS NULL OR team_id=?)");
            args.push(this.teamID);
        }
        if (to !== null) {
            where.push("seq<=?");
            args.push(to);
        }
        if (kinds.length) {
            where.push(`trigger_kind IN (${kinds.map(() => "?").join(",")})`);
            args.push(...kinds);
        }
        return (
            await this._all(
                `SELECT * FROM reasoning_queue WHERE workspace_id=$ws AND ${where.join(" AND ")} ORDER BY seq LIMIT ?`,
                ...args,
                limit,
            )
        ).map(triggerRecord);
    },
    async pendingTriggers() {
        return await this.events({
            after: Math.max((await this.openReasoning())?.toSeq ?? 0, await this.eventCursor()),
        });
    },
    async batchTriggers(batchID) {
        const batch = await this._get(
            "SELECT from_seq,to_seq FROM reasoning_batches WHERE workspace_id=$ws AND batch_id=?",
            batchID,
        );
        return batch ? await this.events({ after: batch.from_seq, to: batch.to_seq }) : [];
    },
    async openReasoning() {
        return camel(
            await this._get(
                "SELECT * FROM reasoning_batches WHERE workspace_id=$ws AND team_id=? AND status='open' ORDER BY created_at DESC,rowid DESC LIMIT 1",
                this.teamID,
            ),
        );
    },
    /**
     * 开启推理批次: kind=send 推送至多 EVENT_PUSH_MAX 条事件, 送达后游标推至 to_seq; kind=start 仅传递起点, 由 planner 自行补读推进游标.
     * sentRounds 记录送出时 planner 已完成轮数, 后续再完成一轮即视作送达; 已有开启批次或无新事件时返回 null.
     */
    async deliverReasoning({ plannerLabel, kind, sentRounds = 0, viaSend = kind === "send" }) {
        return await this._transaction(async () => {
            if (await this.openReasoning()) return null;
            const from = await this.eventCursor();
            const to =
                kind === "send"
                    ? ((await this.events({ after: from, limit: EVENT_PUSH_MAX })).at(-1)?.seq ?? from)
                    : await this.eventHead();
            if (to <= from) return null;
            const batchID = randomUUID();
            await this.put("reasoning_batches", {
                batch_id: batchID,
                team_id: this.teamID,
                planner_label: plannerLabel,
                kind,
                sent_rounds: sentRounds,
                status: "open",
                created_at: now(),
                from_seq: from,
                to_seq: to,
            });
            if (viaSend) await this._recordSend(`batch:${batchID}`, batchID, from, to);
            return { ...(await this.openReasoning()), triggers: await this.batchTriggers(batchID) };
        });
    },
    async _recordSend(key, batchID, from, to) {
        await this.put("reasoning_sends", {
            send_key: key,
            batch_id: batchID,
            from_seq: from,
            to_seq: to,
            created_at: now(),
        });
    },
    /** 向运行中的 send 批次追加至多 EVENT_PUSH_MAX 条新事件并延伸 to_seq (sendKey 为 batch:<batchID>:<首个 queueID>). */
    async appendReasoning(batchID) {
        return await this._transaction(async () => {
            const batch = await this._get(
                "SELECT to_seq FROM reasoning_batches WHERE workspace_id=$ws AND batch_id=? AND status='open' AND kind='send'",
                batchID,
            );
            if (!batch) return [];
            const from = Math.max(batch.to_seq, await this.eventCursor());
            const added = await this.events({ after: from, limit: EVENT_PUSH_MAX });
            if (!added.length) return [];
            const to = added.at(-1).seq;
            const key = `batch:${batchID}:${added[0].queueID}`;
            await this._recordSend(key, batchID, from, to);
            await this.patch("reasoning_batches", { batch_id: batchID }, { to_seq: to });
            return added.map((item) => ({ ...item, sendKey: key }));
        });
    },
    /** 返回批次经 send 动作投递的记录列表; 批次未完成时 Automator 按原 key 幂等重发 (宿主按 key 去重). */
    async batchSends(batchID) {
        return (
            await this._all(
                "SELECT send_key,from_seq,to_seq FROM reasoning_sends WHERE workspace_id=$ws AND batch_id=? ORDER BY from_seq,created_at,rowid",
                batchID,
            )
        ).map((row) => ({ key: row.send_key, fromSeq: row.from_seq, toSeq: row.to_seq }));
    },
    /** 作废开启中的批次并保持游标不变, 留待新 planner 重新消费; 批次内已写的关系保留, 批次血缘由外键 ON DELETE SET NULL 解除. */
    async cancelReasoning(batchID) {
        await this._transaction(async () => {
            const open = await this._get(
                "SELECT 1 FROM reasoning_batches WHERE workspace_id=$ws AND batch_id=? AND status='open'",
                batchID,
            );
            if (!open) return;
            await this.drop("reasoning_sends", { batch_id: batchID });
            await this.drop("reasoning_batches", { batch_id: batchID });
        });
    },
    /** 标记批次完成; send 批次同步推进游标至 to_seq, start 批次保留 planner 自主读到的游标位置. */
    async completeReasoning(batchID) {
        await this._transaction(async () => {
            const batch = await this._get(
                "SELECT kind,to_seq FROM reasoning_batches WHERE workspace_id=$ws AND batch_id=? AND status='open'",
                batchID,
            );
            if (!batch) return;
            await this.patch("reasoning_batches", { batch_id: batchID }, { status: "completed", completed_at: now() });
            if (batch.kind === "send") await this._moveCursor(batch.to_seq);
        });
    },
    /**
     * 清理 planner 已消费事件正文 (events_clear): 先写入 events.cleared 再删除 seq<=through 的正文以保持序号单调递增,
     * event_keys 保留用于长期去重. 本团队私有事件按本团队游标清理; 共享事件须仍需要 planner 的团队 (plannerWanted)
     * 均已读过 (这些团队的游标与开启批次起点的最小值), 已闲置团队的旧游标不钉住共享事件, 其他团队的私有事件不动.
     */
    async clearEvents({ createdBy }) {
        return await this._transaction(async () => {
            const open = await this.openReasoning();
            // 开启批次覆盖 (fromSeq, toSeq], 故 fromSeq 本身已消费.
            const through = Math.min(await this.eventCursor(), open ? Number(open.fromSeq ?? 0) : Infinity);
            if (!(through > 0)) return { cleared: 0, through: 0 };
            const batch = (
                await this._get(
                    "SELECT MIN(from_seq) seq FROM reasoning_batches WHERE workspace_id=$ws AND status='open'",
                )
            ).seq;
            const cursors = [];
            for (const { reader, seq } of await this._all(
                "SELECT reader,seq FROM event_cursors WHERE workspace_id=$ws AND reader LIKE 'planner%'",
            )) {
                const team = reader === "planner" ? 0 : Number(reader.slice("planner:".length));
                if (await this.forTeam(team).plannerWanted()) cursors.push(Number(seq));
            }
            const shared = Math.min(through, ...cursors, Number(batch ?? through));
            const cleared = Number(
                (
                    await this._get(
                        "SELECT COUNT(*) n FROM reasoning_queue WHERE workspace_id=$ws AND ((team_id IS NULL AND seq<=?) OR (team_id=? AND seq<=?))",
                        shared,
                        this.teamID,
                        through,
                    )
                ).n,
            );
            if (!cleared) return { cleared: 0, through };
            await this.emit("events.cleared", null, null, { cleared, through }, createdBy);
            await this.drop("reasoning_queue", { team_id: null, seq: { lte: shared } });
            if (this.teamID > 0) await this.drop("reasoning_queue", { team_id: this.teamID, seq: { lte: through } });
            return { cleared, through };
        });
    },
};
