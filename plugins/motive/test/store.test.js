import test from "node:test";
import assert from "node:assert/strict";
import { CHAIN_BUDGET } from "../src/graph-query.js";
import { EVENT_PUSH_MAX } from "../src/store-events.js";
import { changedFiles } from "../src/tool-records.js";
import { executionTools, normalizeRecords } from "../src/tools/execution.js";
import { planningTools } from "../src/tools/planning.js";
import { claimKey } from "../src/model.js";
import { readTools } from "../src/tools/read.js";
import {
    AT,
    adoptGoal,
    createGoal,
    eventIn,
    eventsIn,
    finishGoal,
    fixtureHost,
    fixtureResource,
    fixtureFinding,
    updateGoal,
} from "./fixtures.js";
import { decisionEvent, eventsBlock, dispatchInput } from "../src/messages.js";
import { eventPage } from "../src/events.js";
import { ROUTES, routeHandlers } from "../src/api.js";
import { forModel, fromModel } from "../src/codes.js";
import { freshStore } from "./pg.js";
import { someSerial } from "../src/serial.js";
import { NODE_TYPES } from "../src/graph-contract.js";

const PLANNER = 10;
const PLANNER_ACTOR = { kind: "session", id: PLANNER, role: "planner" };
/** Automator 名下会话调工具时宿主给的 env. */
const envOf = (sessionID, label) => ({
    workspace_id: 1,
    session_id: sessionID,
    automator: "motive:automator",
    switch_id: 1,
    label,
});

/** 一组会话工具, 按名字取. */
const toolTable = (factory, store) =>
    Object.fromEntries(factory({ for: () => store }).map((tool) => [tool.name, tool]));
/** planner 调 hypothesis_create (理由与推翻条件固定), 返回工具的回执文字. */
const hypothesisCreator = (store) => async (claim) =>
    await toolTable(planningTools, store).hypothesis_create.call(
        {},
        { claim, reason: "清单里点名的说法", refute_if: "源码与说法不一致", knowledge_refs: [] },
        envOf(PLANNER, "planner"),
    );
/**
 * 一个工作空间: planner 会话 10, 用户在宿主建的目标 (宿主目标 1, 镜像登记为目标节点, 那条触发项已处理),
 * 以及按需派出的任务: 宿主建成 running, Automator 开了第一轮, 执行会话从 40 起.
 */
async function fixture(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    await store.addPlanner();
    await store.reconcileSessions([{ label: "planner", session_id: PLANNER }]);
    const goalID = await createGoal(store, { title: "确认 X", remark: "- X 有直接输出\n- 记下取值" });
    await store.completeReasoning((await store.deliverReasoning({ plannerLabel: "planner", kind: "send" })).batchID); // 已有的事件推给 planner 并送达
    await fixtureHost(store, goalID);
    let session = 40;
    const dispatch = async ({
        subject = "验证 X",
        role = "assignee",
        hypothesisID,
        hypothesisIDs,
        blockedBy = [],
        goal = goalID,
        spec = {},
        inventoryRefs = [],
    } = {}) => {
        const receipt = await store.createTaskWithDispatch({
            subject,
            action: subject,
            reason: "需要事实",
            role,
            spec,
            hypothesisID,
            hypothesisIDs,
            inventoryRefs,
            blockedBy,
            goalID: goal,
            assetIDs: [await fixtureHost(store, goal)],
            createdBy: PLANNER_ACTOR,
            costScore: 1,
            summary: `去${subject}`,
        });
        const sessionID = session++;
        const key = (await store.dispatchByID(receipt.dispatchID)).label;
        await store.startRun(receipt.dispatchID);
        await store.reconcileSessions([{ label: key, session_id: sessionID }]);
        return { ...receipt, key, sessionID, identity: { dispatchID: receipt.dispatchID, sessionID } };
    };
    const hypothesis = async (claim = "X 成立") =>
        await store.createHypothesis({
            claim,
            reason: "待验证",
            refuteIf: "输出显示 X 不成立",
            createdBy: PLANNER_ACTOR,
        });
    return { store, goalID, dispatch, hypothesis };
}
/** 宿主的工具调用记录: 执行会话里的一次调用 (默认 Bash) 与它的输出. */
const callOf = (session, output, extra = {}) => ({
    tool_use_id: `tu-${session}-${output.length}`,
    provider_id: `call_${session}_${output.length}`,
    session_id: session,
    seq: 1,
    tool: "Bash",
    input: { command: "show" },
    output,
    truncated: false,
    outcome: "ok",
    at: AT,
    cursor: "1",
    ...extra,
});
/** 工具调用期间的宿主能力: 执行会话的工具调用记录 (tool_call.list, 按会话与 cursor 过滤). */
const hostCtx = (records = []) => {
    return {
        call: async (name, args) => {
            if (name === "tool_call.list")
                return records.filter(
                    (record) =>
                        record.session_id === args.session_id && Number(record.cursor) > Number(args.after || 0),
                );
            throw new Error(`本次调用不提供宿主能力 ${name}`);
        },
    };
};
/** 归并一笔提交. */
const submit = async (store, work, submission) =>
    await store.reduceSubmission({ ...work.identity, submissionID: submission.submission_id }, submission);
const count = async (store, table) => (await store._get(`SELECT COUNT(*) n FROM ${table} WHERE workspace_id=$ws`)).n;
const kinds = async (store) => (await store.pendingTriggers()).map((item) => item.triggerKind);

test("schema: the node kind CHECK constraint matches model.js; unknown triggers and producers are rejected", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const by = { kind: "user", id: "user" };
    for (const type of NODE_TYPES) await store._createNode(type, by);
    await assert.rejects(async () => await store._createNode("bogus", by), /violates check constraint/);
    await assert.rejects(async () => await store.emit("bogus.kind", "x"), /violates check constraint/);
    await assert.rejects(
        async () => await store._createNode("goal", { kind: "bogus", id: "x" }),
        /requires an explicit producer/,
    );
});

test("relations: only registered kinds and endpoints are accepted; a relation is recorded once and left unchanged if it exists; node details split only into what it depends on and what depends on it", async (t) => {
    const { store, goalID, hypothesis } = await fixture(t);
    const h = await hypothesis();
    const by = { kind: "session", id: 41 };
    await assert.rejects(
        async () => await store.relate({ sourceNodeID: h, kind: "verifies", targetNodeID: goalID, createdBy: by }),
        /Invalid relation hypothesis -verifies-> goal/,
    );
    await assert.rejects(
        async () => await store.relate({ sourceNodeID: h, kind: "supports", targetNodeID: goalID, createdBy: by }),
        /Unregistered relation supports/,
    );
    await assert.rejects(
        async () => await store.addReferences(h, [{ kind: "knowledge", id: goalID }]),
        /Reference type mismatch/,
    );
    const knowledgeEntry = await store.createKnowledge({ claim: "旁证", createdBy: { kind: "user", id: "user" } });
    await store.addReferences(h, [{ kind: "knowledge", id: knowledgeEntry }]);
    assert.deepEqual(await store.hypothesisBasisIDs(h, "knowledge"), [knowledgeEntry]);
    await store.relate({
        sourceNodeID: knowledgeEntry,
        kind: "verifies",
        targetNodeID: h,
        createdBy: by,
        reason: "第一次",
    });
    await store.relate({
        sourceNodeID: knowledgeEntry,
        kind: "verifies",
        targetNodeID: h,
        createdBy: by,
        reason: "再写一次",
    });
    assert.equal((await store.relations({ kind: "verifies" })).length, 1);
    // 节点详情只分两块: 它依赖 (或针对) 的与依赖 (或针对) 它的; 依据的建立者省略时是引用者自己的产生者
    const detail = async (id) => await store.nodeDetails(id);
    assert.deepEqual(
        (await detail(knowledgeEntry)).dependsOn.map((entry) => [
            entry.rel,
            entry.nodeID,
            entry.nodeType,
            entry.reason,
        ]),
        [["verifies", h, "hypothesis", "第一次"]],
    );
    assert.deepEqual(
        (await detail(h)).dependsOn.map((entry) => [entry.rel, entry.nodeID, entry.createdByKind, entry.createdByID]),
        [["basis", knowledgeEntry, "session", String(PLANNER)]],
    );
    assert.deepEqual(
        await Array.fromAsync([h, knowledgeEntry], async (id) =>
            (await detail(id)).dependedBy
                .filter((entry) => entry.rel !== "creates")
                .map((entry) => [entry.rel, entry.nodeID]),
        ),
        [[["verifies", knowledgeEntry]], [["basis", h]]],
    );
    for (const key of ["incoming", "outgoing", "refs", "referencedBy"])
        assert.ok(Array.isArray((await detail(knowledgeEntry))[key]), key);
    await assert.rejects(
        async () => await store.createKnowledge({ claim: "x", createdBy: PLANNER_ACTOR }),
        /planner cannot directly create knowledge/,
    );
});

test("the graph read summary carries no body; node details and relation directions are separate", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch();
    await store.createSubmission({
        submission_id: "summary-sub",
        dispatch_id: work.dispatchID,
        status: "running",
        payload: {},
        payload_hash: "summary-hash",
        created_at: 0,
    });
    const knowledgeID = await store.createKnowledge({
        claim: "核对完成",
        createdBy: { kind: "session", id: 20 },
        sourceSubmissionID: "summary-sub",
    });
    const tools = forModel({ for: () => store }, readTools({ for: () => store }));
    const output = await tools
        .find((t) => t.name === "graph_chain")
        .call({}, { overview: true }, envOf(PLANNER, "planner"));
    const graph = JSON.parse(output);
    assert.equal(output, JSON.stringify(graph));
    assert(graph.nodes.every((n) => !["session", "dispatch", "submission"].includes(n.node_type)));
    assert(graph.nodes.every((n) => n.summary !== undefined && n.detail_ref && !("body" in n) && !("action" in n)));
    assert(
        await someSerial(
            graph.relations,
            async (r) =>
                r.type === "produces" &&
                r.from === (await store.codeOf(work.taskID)) &&
                r.to === (await store.codeOf(knowledgeID)),
        ),
    );
});

/**
 * 一个大的工作空间: 任务 (针对一个假设) 与它的派发产出的三条知识库先写, 之后又写了 150 条长知识库. 返回读图工具 (检查输出不超过
 * 上限) 与这些节点.
 */
async function largeChain(t) {
    const { store, goalID, dispatch, hypothesis } = await fixture(t);
    const by = { kind: "session", id: 41 };
    const h = await hypothesis();
    const work = await dispatch({ hypothesisID: h });
    await store.createSubmission({
        submission_id: "own",
        dispatch_id: work.dispatchID,
        status: "running",
        payload: {},
        payload_hash: "h",
        created_at: 0,
    });
    const own = await Array.fromAsync(
        [1, 2, 3],
        async (n) =>
            await store.createKnowledge({
                claim: `第 ${n} 条自己的观察`,
                createdBy: by,
                sourceSubmissionID: "own",
            }),
    );
    const filler = "源码里这一处的配置与说法一致, 默认值也与文档写的相同; ".repeat(4);
    const others = await Array.fromAsync(
        Array.from({ length: 150 }, (_, n) => n),
        async (n) => await store.createKnowledge({ claim: `第 ${n} 条别的观察: ${filler}`, createdBy: by }),
    );
    const tools = toolTable(readTools, store);
    // 读图写的是短编号, 换回内部 id 再和库里的比
    const read = async (input) => {
        const text = await tools.graph_chain.call({}, input, envOf(PLANNER, "planner"));
        assert.ok(text.length <= CHAIN_BUDGET, `输出 ${text.length} 字, 超过上限 ${CHAIN_BUDGET}`);
        const out = JSON.parse(text);
        return {
            text,
            ...out,
            ids: await Array.fromAsync(out.chain.nodes, async (node) => await store.refOf(node.id)),
        };
    };
    return { store, goalID, work, h, own, others, read };
}

test("large graphs page as complete JSON, with separate continuation pages for nodes and relations", async (t) => {
    const { store } = await largeChain(t);
    const tool = readTools({ for: () => store }).find((t) => t.name === "graph_chain");
    const text = await tool.call({}, { overview: true }, envOf(PLANNER, "planner"));
    assert(text.length <= CHAIN_BUDGET);
    const view = JSON.parse(text);
    assert(view.total_nodes > view.nodes.length);
    assert(view.next_offset > 0);
    assert(view.graph_version);
    assert(view.page_note);
});

test("goals expand in the explicit direction without doubling back for siblings", async (t) => {
    const { store, goalID, work } = await largeChain(t);
    const tool = readTools({ for: () => store }).find((t) => t.name === "graph_chain");
    const view = JSON.parse(
        await tool.call({}, { node_id: goalID, in_depth: 0, out_depth: 2, limit: 200 }, envOf(PLANNER, "planner")),
    );
    assert(view.nodes.some((n) => n.id === work.taskID));
    assert(!view.nodes.some((n) => n.id === work.dispatchID));
});

test("finding and resource stubs carry display metadata on graph_nodes without storing secret values", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch({ subject: "查 Y" });
    const withBodyID = await fixtureFinding(store, {
        title: "有正文",
        summary: "一句话",
        detail: "## 经过\n\n先看 A, 再看 B.",
        taskLabel: work.key,
        sessionID: work.sessionID,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    const withoutID = await fixtureFinding(store, {
        title: "没有正文",
        taskLabel: work.key,
        sessionID: work.sessionID,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    const withBody = await store.findingByID(withBodyID);
    const without = await store.findingByID(withoutID);
    assert.deepEqual([withBody.summary, withBody.detail], ["一句话", "## 经过\n\n先看 A, 再看 B."]);
    assert.equal(without.detail, "");
});

test("hypothesis: no duplicates for the same statement — when statements match (differing in whitespace, full/half width, or trailing punctuation) the existing one is returned and the tool says it was reused; only a different statement creates a new one", async (t) => {
    const { store } = await fixture(t);
    const create = hypothesisCreator(store);
    const first = (await create("第 5 条说法属实")).match(/[0-9a-f-]{36}/)[0];
    assert.equal(
        await create("第5条说法属实\u3002"),
        `Hypothesis ${first} already records the same claim, "第 5 条说法属实" (status: undetermined). No new record was created. Its ID can be referenced in task_create.hypothesis_id for further testing.`,
    );
    assert.equal(
        await store.createHypothesis({
            claim: "第\uff15条 说法属实",
            reason: "r",
            refuteIf: "x",
            createdBy: PLANNER_ACTOR,
        }),
        first,
        "库层同样按说法查重",
    );
    assert.notEqual((await create("第 5 条说法不属实")).match(/[0-9a-f-]{36}/)[0], first, "说法不同就是另一个假设");
    assert.equal((await store.hypotheses()).length, 2);
    const loose = await toolTable(planningTools, store).hypothesis_create.call(
        {},
        { claim: "第 6 条说法属实", asset_refs: ["missing-asset"] },
        envOf(PLANNER, "planner"),
    );
    assert.match(loose, /^Hypothesis \S+ created/);
    assert.match(loose, /\nasset_refs: omitted missing-asset/, "认不出的资产去掉, 写进说明");
});

test("hypothesis dedup: prose punctuation mid-sentence (commas, quotes, brackets, ellipses) is ignored too; punctuation between Latin letters or digits and != are part of the text and count", () => {
    const same = [
        [
            "第 14 条说法属实",
            "第14条\uff0c说法属实",
            "\u300c第14条\u300d说法属实",
            "第 14 条说法\uff08属实\uff09\u2026",
            "第14条\uff1a说法属实!",
        ],
        ["`Limit` 为 3", "Limit 为 3", "\u201climit\u201d为 3\u3002"],
        ["Hello, world", "hello world"],
    ];
    for (const group of same)
        for (const claim of group) assert.equal(claimKey(claim), claimKey(group[0]), `${claim} 与 ${group[0]}`);
    const different = [
        ["config.yaml 里 timeout 为 30", "configyaml 里 timeout 为 30"],
        ["版本 1.5", "版本 15"],
        ["返回 -1", "返回 1"],
        ["a != b", "a = b"],
        ["x::y 存在", "xy 存在"],
        ["50% 的请求", "50 的请求"],
        ["第 1 到 13 条说法属实", "第 1 至 13 条说法均属实"],
    ];
    for (const [a, b] of different) assert.notEqual(claimKey(a), claimKey(b), `${a} 与 ${b}`);
});

test("hypothesis: in exam 3 the planner created several for the same statement after assignee confirmed it — all return the existing one, nothing new; dispatching a recheck does not change its status", async (t) => {
    const { store, dispatch, hypothesis } = await fixture(t);
    const create = hypothesisCreator(store);
    const h = await hypothesis("第 14 条说法属实");
    await submit(store, await dispatch({ subject: "核对第 14 条", hypothesisID: h }), {
        submission_id: "s",
        status: "succeeded",
        logs: [{ body: 'mount := r.Group("/mcp")' }],
        knowledge: [{ claim: "第 14 条: MCP 挂在 /mcp 上", quote_log: 0, stance: "supports" }],
    });
    for (const claim of ["第 14 条说法属实", "第14条说法属实\u3002", "第 14 条\uff1a说法属实"])
        assert.equal(
            await create(claim),
            `Hypothesis ${h} already records the same claim, "第 14 条说法属实" (status: valid). No new record was created. Its ID can be referenced in task_create.hypothesis_id for further testing.`,
        );
    assert.equal(
        await store.createHypothesis({
            claim: "第 14 条说法属实",
            reason: "再建",
            refuteIf: "x",
            createdBy: PLANNER_ACTOR,
        }),
        h,
    );
    assert.deepEqual(
        (await store.hypotheses()).map((item) => [item.nodeID, item.status]),
        [[h, "valid"]],
        "没有新建假设",
    );
    // planner 拿返回的假设派复核: 派发不改它的状态
    await dispatch({ subject: "复核第 14 条", hypothesisID: h });
    assert.equal((await store.hypothesisByID(h)).status, "valid");
    assert.equal((await store.hypothesisBasis(h)).length, 1);
});

test("task input carries content (in exam 3, 58% of single nodes assignee read were already named in the task input): hypotheses with their statement (even when only one), basis knowledge entries with statement only (knowledge entries are trusted, no status), beyond the limit only count and ids; no logs", async (t) => {
    const { store, goalID, hypothesis } = await fixture(t);
    const by = { kind: "session", id: 41 };
    const log = await store.createLog({ kind: "file", body: "Limit = 3", createdBy: by });
    const knowledgeEntry = async (claim) =>
        await store.createKnowledge({
            claim,
            createdBy: by,
            references: [{ kind: "log", id: log, role: "basis" }],
        });
    const verified = await knowledgeEntry("配置里 Limit 的默认值是 3");
    const declared = await knowledgeEntry("文档说 Limit 默认是 5", false);
    const h = await hypothesis("第 4 条说法属实");
    const dispatchWith = async (subject, basisKnowledgeIDs, extra = {}) => {
        const receipt = await store.createTaskWithDispatch({
            subject,
            action: subject,
            reason: "需要事实",
            role: "assignee",
            goalID,
            basisKnowledgeIDs,
            createdBy: PLANNER_ACTOR,
            costScore: 1,
            summary: `去${subject}`,
            ...extra,
        });
        return await dispatchInput(store, await store.dispatchByID(receipt.dispatchID));
    };
    const input = await dispatchWith("核对第 4 条", [verified, declared], { hypothesisID: h });
    const assigned = eventIn(input, "task.assigned");
    assert.deepEqual(assigned.basis, [
        { knowledge: `@{knowledge:${verified}}`, claim: "配置里 Limit 的默认值是 3" },
        { knowledge: `@{knowledge:${declared}}`, claim: "文档说 Limit 默认是 5" },
    ]);
    assert.deepEqual(assigned.hypotheses, [
        {
            hypothesis: `@{hypothesis:${h}}`,
            claim: "第 4 条说法属实",
            status: "undetermined",
            refute_if: "输出显示 X 不成立",
        },
    ]);
    assert.doesNotMatch(
        input,
        new RegExp(`相关日志|${log}|\uff08verified\uff09|\uff08declared\uff09`),
        "不列日志, 不带状态",
    );
    // 超出上限: 前 15 条带说法, 其余只列条数与 id
    const many = await Array.fromAsync(
        Array.from({ length: 17 }, (_, n) => n),
        async (n) => await knowledgeEntry(`第 ${n} 条观察`),
    );
    const long = await dispatchWith("核对一批", many);
    assert.deepEqual(
        eventIn(long, "task.assigned").basis,
        many.map((id, n) =>
            n < 15 ? { knowledge: `@{knowledge:${id}}`, claim: `第 ${n} 条观察` } : `@{knowledge:${id}}`,
        ),
    );
    assert.doesNotMatch(long, /第 15 条观察|第 16 条观察/);
});

test("task_create's role may be omitted or empty, defaulting to the current team's executor", async (t) => {
    const { store, goalID } = await fixture(t);
    const planning = toolTable(planningTools, store);
    const env = envOf(PLANNER, "planner");
    assert.ok(!planning.task_create.schema.required.includes("role"));
    assert.ok(planning.task_create.schema.properties.role.enum.includes(""));
    for (const [subject, role] of [
        ["缺省角色", undefined],
        ["空角色", ""],
        ["空白角色", "  "],
    ]) {
        const input = { subject, goal_id: goalID, summary: subject };
        if (role !== undefined) input.role = role;
        const receipt = JSON.parse((await planning.task_create.call({}, input, env)).output);
        assert.equal((await store.taskByID(receipt.task_id)).role, "cp-assignee");
        assert.equal(receipt.dispatch_status, "ready");
        assert.equal(receipt.label, `task:${receipt.task_id}:1`);
    }
});

test("knowledge_refs with codes of other kinds (exam 3 filled in log codes as knowledge entries): those items are dropped and the rest accepted; the receipt says they are logs (listing the knowledge entries citing them) or another kind, without auto-replacing", async (t) => {
    const { store, goalID, hypothesis } = await fixture(t);
    const by = { kind: "user", id: "user" };
    const log = await store.createLog({ kind: "note", body: "X=true", createdBy: by });
    const reference = [{ kind: "log", id: log, role: "basis" }];
    const first = await store.createKnowledge({ claim: "X 为真", createdBy: by, references: reference });
    const second = await store.createKnowledge({ claim: "X 的取值是 true", createdBy: by, references: reference });
    const lonely = await store.createLog({ kind: "note", body: "没人引用", createdBy: by });
    const planning = toolTable(planningTools, store);
    const env = envOf(PLANNER, "planner");
    const dispatch = async (subject, knowledge_refs) =>
        JSON.parse(
            (await planning.task_create.call({}, { subject, goal_id: goalID, summary: subject, knowledge_refs }, env))
                .output,
        );
    const mixed = await dispatch("核对 X", [first, log]);
    assert.deepEqual(mixed.notes, [
        `knowledge_refs: omitted ${log} (log, expected knowledge. Referencing knowledge records: ${first}, ${second})`,
    ]);
    assert.deepEqual(await store.taskStatedBasisIDs(mixed.task_id), [first], "不自动换成引用它的知识库");
    assert.match(
        (await dispatch("核对 Y", [lonely])).notes[0],
        /log, expected knowledge\. No knowledge record references this log yet/,
    );
    assert.match(
        (await dispatch("核对 Z", [goalID])).notes[0],
        /^knowledge_refs: omitted \S+ \(type goal, expected knowledge\)$/,
    );
    const h = await hypothesis();
    assert.deepEqual((await dispatch("核对 W", [h])).notes, [
        `knowledge_refs: omitted ${h} (type hypothesis, expected knowledge)`,
    ]);
    assert.deepEqual((await dispatch("核对 V", ["nope"])).notes, ["knowledge_refs: omitted nope (not found)"]);
    assert.equal((await dispatch("核对 U", [first, second])).notes, undefined);
    assert.equal((await store.tasks()).length, 6, "去掉的只是那几项, 派发照收");
    const created = await planning.hypothesis_create.call(
        {},
        { claim: "Y 成立", refute_if: "Y 不成立", knowledge_refs: [log, first] },
        env,
    );
    assert.match(created, /created[^\n]*\nknowledge_refs: omitted \S+ \(log, expected knowledge\./);
});

test("lenient intake: an entry marked as both refuting and superseding is recorded as refuting; a goal review without a basis for its judgment is accepted; both are noted in the receipt, the whole submission is not returned", async (t) => {
    const { submission, notes } = normalizeRecords({
        knowledge: [{ claim: "X 为 2", refutes: ["n1"], supersedes: ["n1", "n2"] }],
    });
    assert.deepEqual([submission.knowledge[0].refutes, submission.knowledge[0].supersedes], [["n1"], ["n2"]]);
    assert.deepEqual(notes, [
        "knowledge[0].supersedes: omitted n1 because it also appears in refutes and was recorded as refuted",
    ]);
    const { store, goalID, dispatch } = await fixture(t);
    const work = await dispatch({ subject: "审查", role: "reviewer" });
    const receipt = await submit(store, work, {
        submission_id: "review",
        status: "succeeded",
        goal_reviews: [{ goal_id: goalID, recommendation: "continue", suggestions: [] }],
    });
    const review = (await store.goalReviews(goalID)).at(-1);
    assert.deepEqual(
        [review.nodeID, review.recommendation, review.reason],
        [receipt.ids.goalReviews[0], "continue", "The review has no supporting rationale"],
    );
    assert.ok(receipt.notes.includes("reason: no supporting rationale supplied. Review accepted."));
});

test("lenient intake: a goal review recommendation outside the allowed values is accepted and recorded as uncertain, with the original value noted in the receipt", async (t) => {
    const { store, goalID, dispatch } = await fixture(t);
    for (const written of ["proceed", "met"]) {
        const work = await dispatch({ subject: `审查 ${written}`, role: "reviewer" });
        const receipt = await submit(store, work, {
            submission_id: `review-${written}`,
            status: "succeeded",
            goal_reviews: [{ goal_id: goalID, recommendation: written, reason: "还有路线没试", suggestions: [] }],
        });
        const review = (await store.goalReviews(goalID)).at(-1);
        assert.deepEqual([review.nodeID, review.recommendation], [receipt.ids.goalReviews[0], "uncertain"]);
        assert.ok(
            receipt.notes.includes(
                `recommendation: unrecognized value "${written}". Recorded as uncertain. Accepted values are continue, abandon and uncertain.`,
            ),
        );
        const goal = await store.goalByID(goalID);
        assert.equal(goal.status, "open");
        assert.ok(
            (await store.goals(true)).some((item) => item.nodeID === goalID),
            "目标照常推进",
        );
    }
});

test("goal review: a submitted review is recorded with a reviews edge; abandon and continue alike leave the goal's status to the host and the planner", async (t) => {
    const { store, goalID, dispatch } = await fixture(t);
    const review = async (work, recommendation, goal = goalID) =>
        (
            await submit(store, work, {
                submission_id: `review-${work.dispatchID}`,
                status: "succeeded",
                goal_reviews: [
                    {
                        goal_id: goal,
                        recommendation,
                        reason: `${recommendation} 的理由`,
                        suggestions: [],
                    },
                ],
            })
        ).ids.goalReviews[0];
    const keep = await review(await dispatch({ subject: "审查一", role: "reviewer" }), "continue");
    const stop = await review(await dispatch({ subject: "审查二", role: "reviewer" }), "abandon");
    const goal = await store.goalByID(goalID);
    assert.equal(goal.status, "open");
    assert.deepEqual(
        (await store.goals(true)).map((item) => item.nodeID),
        [goalID],
        "目标照常推进",
    );
    assert.deepEqual(
        (await store.connections())
            .filter((edge) => edge.targetNodeID === goalID)
            .map((edge) => [edge.kind, edge.sourceNodeID]),
        [
            ["reviews", keep],
            ["reviews", stop],
        ],
    );
    assert.deepEqual(
        await Array.fromAsync([keep, stop], async (id) => [
            (await store.goalReviewByID(id)).goalID,
            (await store.goalReviewByID(id)).recommendation,
        ]),
        [
            [goalID, "continue"],
            [goalID, "abandon"],
        ],
    );
});

test("session registration: planner labels renew in sequence; planner and dispatches are identified by the top-level session's label; snapshot reconciliation registers session ids", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    assert.equal(
        (await store.addPlanner([{ label: "planner" }, { label: "planner:3" }])).label,
        "planner:4",
        "不撞快照里的标签",
    );
    const { store: ws, dispatch } = await fixture(t);
    assert.deepEqual(await ws.identityOfLabel("planner"), { role: "cp-planner", dispatchID: null, taskID: null });
    const work = await dispatch();
    assert.equal(work.key, `task:${work.taskID}:1`, "宿主任务 key: 任务的第几次派发");
    assert.deepEqual(await ws.identityOfLabel(work.key), {
        role: "assignee",
        dispatchID: work.dispatchID,
        taskID: work.taskID,
    });
    for (const label of ["", "planner:2", "task:missing", "assignment:x", "planner@run3", `task:${work.taskID}`])
        assert.equal(await ws.identityOfLabel(label), null, label || "空标签");
    assert.equal((await ws.dispatchByID(work.dispatchID)).sessionID, work.sessionID, "快照对账记下会话 id");
    await ws.reconcileSessions([{ label: "planner", session_id: work.sessionID }]);
    assert.equal((await ws.currentPlanner()).sessionID, work.sessionID);
    assert.equal((await ws.dispatchByID(work.dispatchID)).sessionID, null, "一个会话 id 只登记给一处");
    assert.equal((await ws.addPlanner()).label, "planner:2");
    assert.equal(await ws.identityOfLabel("planner"), null, "换下的 planner 不再有规划身份");
    assert.equal((await ws.identityOfLabel("planner:2")).role, "cp-planner");
});

test("planner continuation backoff: recorded once per round; first immediately, then 60 / 300 / 900 s, exhausted from the 5th in a row (records the reason and the first exhaustion time, schedules a continuation every 30 minutes); reset after a normal round", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const { label } = await store.addPlanner();
    const delay = async () => (await store.currentPlanner()).nextRetryAt - Math.floor(Date.now() / 1000);
    const delays = [];
    for (let round = 1; round <= 4; round++) {
        await store.recordPlannerFailure(label, round, round === 1 ? "404 Not Found" : "");
        await store.recordPlannerFailure(label, round, "同一轮重投");
        delays.push(await delay());
        assert.equal((await store.currentPlanner()).exhaustedAt, null);
    }
    assert.ok(
        delays.every((value, i) => Math.abs(value - [0, 60, 300, 900][i]) <= 1),
        `退避 ${delays.join(" / ")} 秒`,
    );
    const exhausted = await store.recordPlannerFailure(label, 5, "404 Not Found");
    assert.deepEqual([exhausted.retries, exhausted.error], [5, "404 Not Found"]);
    assert.ok(exhausted.exhaustedAt > 0, "用尽: 记下时间");
    assert.ok(Math.abs((await delay()) - 1800) <= 1, "用尽之后每 30 分钟接续一次 (D14)");
    await store.db.query("UPDATE planners SET exhausted_at=exhausted_at-interval '60 seconds'");
    const slower = await store.recordPlannerFailure(label, 6, "502 Bad Gateway");
    assert.deepEqual([slower.retries, slower.exhaustedAt], [6, exhausted.exhaustedAt - 60], "用尽的时间留第一次的");
    assert.ok(Math.abs((await delay()) - 1800) <= 1);
    await store.resetPlannerRetries(label);
    const fresh = await store.currentPlanner();
    assert.deepEqual([fresh.retries, fresh.nextRetryAt, fresh.error, fresh.exhaustedAt], [0, null, "", null]);
});

test("dispatch retry and nudge: recorded once per round; first retry immediately, then 60/300/900 s backoff, exhausted on the 5th failure; cleared on submission or failure", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch();
    const before = Math.floor(Date.now() / 1000);
    assert.deepEqual(await store.recordDispatchFailure(work.dispatchID, 1, "超时"), {
        attempts: 1,
        error: "超时",
        exhausted: false,
    });
    assert.deepEqual(await store.recordDispatchFailure(work.dispatchID, 1, "超时"), {
        attempts: 1,
        error: "超时",
        exhausted: false,
    });
    const retry = await store.dispatchRetry(work.dispatchID);
    assert.equal(retry.failedRound, 1);
    assert.ok(retry.nextRetryAt >= before && retry.nextRetryAt <= before + 1, "第一次立即重试");
    for (const [round, wait] of [
        [2, 60],
        [3, 300],
        [4, 900],
    ]) {
        await store.recordDispatchFailure(work.dispatchID, round, "超时");
        const next = (await store.dispatchRetry(work.dispatchID)).nextRetryAt;
        assert.ok(next >= before + wait && next <= before + wait + 1, `第 ${round} 次失败后等 ${wait} 秒`);
    }
    assert.deepEqual(await store.recordDispatchFailure(work.dispatchID, 5, "还是超时"), {
        attempts: 5,
        error: "还是超时",
        exhausted: true,
    });
    assert.equal(await store.recordNudge(work.dispatchID, 6), 1);
    assert.equal(await store.recordNudge(work.dispatchID, 6), 1, "同一次停下只算一次");
    assert.equal(await store.recordNudge(work.dispatchID, 7), 2);
    await store.failDispatch(work.dispatchID, "放弃");
    assert.equal(await store.dispatchRetry(work.dispatchID), null);
    assert.deepEqual(await kinds(store), ["dispatch.failed"]);
});

test("reasoning batch: pending items are packed into a batch (start / send), returned to the queue when the planner is replaced, no longer delivered after completion", async (t) => {
    const { store } = await fixture(t);
    await store.emit("task.completed", null, "task.completed:a");
    const first = await store.deliverReasoning({ plannerLabel: "planner", kind: "start" });
    assert.deepEqual([first.kind, first.sentRounds, first.triggers.length], ["start", 0, 1]);
    await store.emit("task.completed", null, "task.completed:b");
    assert.equal(await store.deliverReasoning({ plannerLabel: "planner", kind: "send" }), null, "已有未完成批次");
    await store.cancelReasoning(first.batchID);
    assert.equal((await store.pendingTriggers()).length, 2, "作废的批次退回待处理");
    const next = await store.deliverReasoning({ plannerLabel: "planner:2", kind: "send", sentRounds: 3 });
    assert.deepEqual([next.plannerLabel, next.sentRounds, next.triggers.length], ["planner:2", 3, 2]);
    await store.completeReasoning(next.batchID);
    assert.equal(await store.openReasoning(), null);
    assert.equal((await store.pendingTriggers()).length, 0);
});

test("goals: syncing goal creation, editing, closing, reopening, and abandoning — title/note edits, reopening and abandoning tell the own planner through goal.decided, the planner closing a goal does not, and reopening clears the finish mark", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const createdID = await createGoal(store, {
        title: "确认 Y",
        remark: "只看生产环境",
        createdBy: { kind: "user", id: "user" },
    });
    const goal = await store.goalByID(createdID);
    assert.deepEqual([goal.text, goal.remark, goal.status], ["确认 Y", "只看生产环境", "open"]);
    assert.equal(goal.createdByKind, "user");

    await updateGoal(store, createdID, { title: "确认 Y 与 Z" });
    await updateGoal(store, createdID, { title: "确认 Y 与 Z" });
    await finishGoal(store, { goalID: createdID, summary: "Y 与 Z 都查明了", createdBy: PLANNER_ACTOR });
    assert.deepEqual(
        [(await store.goalByID(createdID)).status, (await store.goalByID(createdID)).finished],
        ["met", true],
    );
    await updateGoal(store, createdID, { status: "open" });
    assert.deepEqual(
        [(await store.goalByID(createdID)).finished, (await store.goals(true)).map((g) => g.nodeID)],
        [false, [createdID]],
        "用户重开: 收尾标记清掉, 目标回到推进",
    );
    await updateGoal(store, createdID, { status: "abandoned", reason: "不做了" });
    assert.deepEqual(
        (await store.pendingTriggers()).map((item) => [item.triggerKind, item.payload.content ?? null]),
        [
            ["goal.created", "确认 Y\n\n只看生产环境"],
            ["goal.decided", "The user updated the goal:\n确认 Y 与 Z\n\n只看生产环境"],
            ["goal.decided", "The user reopened the goal:\n确认 Y 与 Z\n\n只看生产环境"],
            ["goal.decided", "The user abandoned the goal: 不做了"],
        ],
        "改标题或说明, 重开与放弃经 goal.decided 告诉本团队 planner; planner 自己达成的不通知",
    );
    assert.deepEqual(
        [(await store.goalByID(createdID)).status, (await store.goalByID(createdID)).closedReason],
        ["abandoned", "不做了"],
    );
});

test("read methods: all dispatches of a task, latestTaskDispatch, and goalRecord reflect Motive state directly", async (t) => {
    const { store, goalID, dispatch } = await fixture(t);
    const work = await dispatch({ subject: "全量扫描" });
    assert.equal((await store.latestTaskDispatch(work.taskID)).status, "running");
    await store.abandonDispatch(work.dispatchID, "Cancelled by the user: 太贵");

    const again = await store.redispatch(work.taskID, PLANNER_ACTOR);
    const dispatches = await store.taskDispatches(work.taskID);
    assert.deepEqual(
        dispatches.map((item) => [item.key, item.dispatch, item.dispatch_id, item.status, item.goal_id]),
        [
            [work.key, 1, work.dispatchID, "abandoned", goalID],
            [`task:${work.taskID}:2`, 2, again, "ready", goalID],
        ],
    );
    assert.equal((await store.latestTaskDispatch(work.taskID)).dispatch_id, again);
    assert.equal(await store.latestTaskDispatch("missing"), null);

    const record = await store.goalRecord(goalID);
    assert.deepEqual([record.id, record.status, record.title], [goalID, "open", "确认 X"]);
    await updateGoal(store, goalID, { status: "abandoned", reason: "等不到预算" });
    assert.deepEqual(
        [(await store.goalRecord(goalID)).status, (await store.goalRecord(goalID)).closed_reason],
        ["abandoned", "等不到预算"],
    );
    assert.equal(await store.goalRecord("missing"), null);
});

test("retry and withdraw: failed dispatches reset directly to ready with resumeNote; abandoned ones redispatch; withdrawal abandons dispatch and task", async (t) => {
    const { store, goalID, dispatch } = await fixture(t);
    const work = await dispatch();
    const served = async () => await store.goalByID(goalID);
    await assert.rejects(
        async () => await store.retryTask(work.taskID, { reason: "再来", servedGoal: served }),
        new RegExp(
            `^Error: task "验证 X" \\(${work.taskID}\\) is still active \\(running\\) and does not need a retry$`,
        ),
    );
    await store.failDispatch(work.dispatchID, "缺少资源", { notify: false });
    const retried = await store.retryTask(work.taskID, { reason: "资源到了", servedGoal: served });
    assert.deepEqual(
        {
            task_id: retried.task_id,
            dispatch_id: retried.dispatch_id,
            task_key: retried.task_key,
            action: retried.action,
        },
        {
            task_id: work.taskID,
            dispatch_id: work.dispatchID,
            task_key: work.key,
            action: "retry",
        },
    );
    assert.deepEqual(
        [(await store.dispatchByID(work.dispatchID)).status, (await store.dispatchByID(work.dispatchID)).remark],
        ["ready", "资源到了"],
    );
    await store.abandonDispatch(work.dispatchID, "Cancelled by the user: 换个做法", { notify: false });
    const redo = await store.retryTask(work.taskID, { reason: "重新做", createdBy: PLANNER_ACTOR, servedGoal: served });
    assert.deepEqual([redo.action, redo.task_key], ["redispatch", `task:${work.taskID}:2`]);
    assert.equal((await store.taskByID(work.taskID)).status, "in_progress");
    assert.equal((await store.dispatchOf(work.taskID)).nodeID, redo.dispatch_id, "最近一次派发是新的派发");
    assert.equal((await store.dispatchByID(work.dispatchID)).nodeID, work.dispatchID, "旧的派发保留");

    const withdrawn = await store.withdrawTask(work.taskID, "方向不对");
    assert.equal(withdrawn.action, "cancel");
    assert.equal((await store.dispatchByID(redo.dispatch_id)).error, "Withdrawn by the planner: 方向不对");
    assert.equal((await store.taskByID(work.taskID)).status, "abandoned");
    await assert.rejects(async () => await store.withdrawTask(work.taskID, "再撤"), /dispatch for .* has ended/);
});

test("redispatching the same subject: the receipt states the existing task's title and the latest dispatch's status; abandoned without result redispatches with original content; completed/failed/active return duplicate; changed content errors while open or creates a new task once finished", async (t) => {
    const { store, goalID } = await fixture(t);
    const { task_create: tool } = Object.fromEntries(
        planningTools({ for: () => store }).map((item) => [item.name, item]),
    );
    const send = async (subject, prompt = `去${subject}`) => {
        const res = await tool.call(
            {},
            {
                subject,
                goal_id: goalID,
                summary: prompt,
                knowledge_refs: [],
            },
            envOf(PLANNER, "planner"),
        );
        return JSON.parse(typeof res === "string" ? res : res.output);
    };
    const subjects = ["已完成的", "已取消的", "失败的"];
    const first = {};
    for (const subject of subjects) first[subject] = await send(subject);
    const label = (receipt) => `task "${receipt.title}" (${receipt.task_id})`;
    const pending = await send("已完成的");
    assert.deepEqual(
        [pending.duplicate, pending.dispatch_id, pending.note],
        [
            true,
            first.已完成的.dispatch_id,
            `${label(pending)} already uses this subject. Latest dispatch: ready. No new dispatch was created.`,
        ],
        "还在进行: 等它的结局",
    );

    await store.startRun(first.已完成的.dispatch_id);
    await store.reduceSubmission(
        { dispatchID: first.已完成的.dispatch_id, sessionID: 91, submissionID: "done-sub" },
        { submission_id: "done-sub", status: "succeeded", summary: "做完了" },
    );
    await store.abandonDispatch(first.已取消的.dispatch_id, "取消", { notify: false });
    await store.failDispatch(first.失败的.dispatch_id, "失败", { notify: false });

    for (const [subject, next] of [
        [
            "已完成的",
            "succeeded. No new dispatch was created. Repeating the work requires a revised task body or a new subject",
        ],
        ["失败的", "failed. No new dispatch was created. The existing task can resume through motive__task_retry"],
    ]) {
        const receipt = await send(subject);
        assert.deepEqual(
            [receipt.duplicate, receipt.dispatch_id, receipt.note],
            [true, first[subject].dispatch_id, `${label(receipt)} already uses this subject. Latest dispatch: ${next}`],
            subject,
        );
    }
    const redone = await send("已取消的");
    assert.deepEqual(
        [redone.duplicate, redone.task_id, redone.task_key, redone.status, redone.note],
        [
            false,
            first.已取消的.task_id,
            `task:${first.已取消的.task_id}:2`,
            "in_progress",
            `The previous dispatch of ${label(redone)} ended (abandoned) without a result and cannot resume. A new dispatch was created with the original task body.`,
        ],
    );
    assert.notEqual(redone.dispatch_id, first.已取消的.dispatch_id, "新的派发是另一次, 旧的保留");
    assert.deepEqual(
        [(await send("已取消的")).duplicate, (await store.dispatchesOf(redone.task_id)).length],
        [true, 2],
        "再派之后也幂等",
    );

    // 改了内容再派: 上一次还没结束 (在跑, 失败可重试) 时不改写, 报错写明先撤回
    for (const [subject, state] of [
        ["失败的", "failed"],
        ["已取消的", "ready"],
    ])
        await assert.rejects(
            async () => await send(subject, "换一种做法"),
            new RegExp(
                `^Error: task "${subject}" \\([^)]+\\) already uses this subject and is still open \\(${state}\\)\\. Changing its content requires withdrawal with motive__task_withdraw and creation of a new task\\.$`,
            ),
            subject,
        );
    // 上一次已有结局 (做成了): 是新的工作, 登记为新的任务, 标题相同; 之后同样的内容再派幂等, 认最近的那个
    const again = await send("已完成的", "换一种做法");
    assert.deepEqual([again.duplicate, again.title, again.task_key], [false, "已完成的", `task:${again.task_id}:1`]);
    assert.notEqual(again.task_id, first.已完成的.task_id, "新的任务");
    assert.equal((await store.dispatchOf(again.task_id)).summary, "换一种做法");
    assert.equal((await store.dispatchOf(first.已完成的.task_id)).summary, "去已完成的", "旧的不改写");
    const repeat = await send("已完成的", "换一种做法");
    assert.deepEqual([repeat.duplicate, repeat.task_id], [true, again.task_id], "同样的内容再派幂等");
});

test("knowledge_get accepts short codes, returns the full raw row and relations, and errors clearly on a wrong code", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch();
    const [x, y] = (
        await submit(store, work, {
            submission_id: "s",
            status: "succeeded",
            logs: [{ body: "X=1 Y=2" }],
            knowledge: [
                { claim: "X 是 1", quote_log: 0 },
                { claim: "Y 是 2", quote_log: 0 },
            ],
        })
    ).ids.knowledge;
    const [tool] = forModel({ for: () => store }, readTools({ for: () => store })).filter(
        (entry) => entry.name === "knowledge_get",
    );
    const get = async (input) => JSON.parse(await tool.call({}, input, envOf(PLANNER, "planner")));
    const result = await get({ node_id: "n1" });
    assert.equal(result.node_id, x);
    assert.equal(result.detail.claim, "X 是 1");
    assert.equal(result.refs[0].kind, "basis");
    assert.equal(result.refs[0].source_node_id, x);
    assert.equal((await get({ node_id: "n2" })).detail.claim, "Y 是 2");
    await assert.rejects(async () => await get({ node_id: "n9" }), /knowledge n9 not found/);
    assert.deepEqual([await store.codeOf(x), await store.codeOf(y)], ["n1", "n2"]);
});

test("codes written as 'kind:code' (task:t2, knowledge:n20) are recognized too; unrecognized kinds pass to the tool unchanged", async (t) => {
    const { store } = await fixture(t);
    const knowledgeEntry = await store.createKnowledge({ claim: "X 为 1", createdBy: { kind: "user", id: "user" } });
    const code = await store.codeOf(knowledgeEntry);
    assert.equal(await fromModel(store, `knowledge:${code}`), knowledgeEntry);
    assert.equal(await fromModel(store, `@{knowledge:${code}}`), knowledgeEntry);
    assert.equal(await fromModel(store, `bogus:${code}`), `bogus:${code}`);
});

test("closing a goal directly: open hypotheses do not block; basis knowledge entries link to the goal via concludes, and the goal is marked finished", async (t) => {
    const { store, goalID, dispatch, hypothesis } = await fixture(t);
    await hypothesis("一直开着的说法");
    const work = await dispatch({ subject: "查 X" });
    const [knowledgeEntry] = (
        await submit(store, work, {
            submission_id: "s1",
            status: "succeeded",
            logs: [{ body: "X = 1 in settings" }],
            knowledge: [{ claim: "X 为 1", quote_log: 0 }],
        })
    ).ids.knowledge;
    await finishGoal(store, {
        goalID,
        summary: "X 已查明为 1",
        knowledgeIDs: [knowledgeEntry],
        createdBy: PLANNER_ACTOR,
    });
    assert.deepEqual(
        (await store.relations({ kind: "concludes" })).map((relation) => [
            relation.sourceNodeID,
            relation.targetNodeID,
            relation.value,
            relation.reason,
        ]),
        [[knowledgeEntry, goalID, "holds", "X 已查明为 1"]],
    );
    assert.equal((await store.goalByID(goalID)).finished, true);
    assert.equal((await store.goalFinish(goalID)).by, "planner");
});

test("receipt: a dispatch submitting only artifacts keeps going; the submission with summary is the receipt, the task completes, and the receipt (summary and what remains) is recorded on the task; submissions after the receipt are recorded as additions, with their remaining items merged into that receipt rather than recorded as tasks", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch({ subject: "摸底" });
    const products = await submit(store, work, {
        submission_id: "p",
        status: "running",
        knowledge: [{ claim: "A 模块在 src/a" }],
    });
    assert.equal(products.outcome, "In progress: outputs recorded. Completion receipt pending.");
    assert.equal((await store.taskByID(work.taskID)).status, "in_progress");
    const receipt = await submit(store, work, {
        submission_id: "r",
        status: "succeeded",
        summary: "摸清了 A 与 B",
        remaining: ["核对 A 模块", "核对 B 模块"],
    });
    assert.equal(receipt.outcome, "Complete: receipt received");
    const task = await store.taskByID(work.taskID);
    assert.equal(task.status, "completed");
    assert.deepEqual(
        [task.receipt.summary, task.receipt.remaining, task.receipt.dispatch_id],
        ["摸清了 A 与 B", ["核对 A 模块", "核对 B 模块"], work.dispatchID],
    );
    const later = await submit(store, work, {
        submission_id: "later",
        status: "succeeded",
        summary: "补一句",
        remaining: ["核对 B 模块", "核对 C 模块"],
    });
    assert.deepEqual(
        [later.supplement, later.outcome],
        [true, "Already complete: receipt received earlier. This submission was recorded as supplementary material."],
    );
    assert.deepEqual((await store.taskByID(work.taskID)).receipt.remaining, [
        "核对 A 模块",
        "核对 B 模块",
        "核对 C 模块",
    ]);
    assert.equal((await store.taskByID(work.taskID)).receipt.summary, "摸清了 A 与 B", "回执以第一笔为准");
    assert.deepEqual(
        (await store.tasks()).map((item) => item.subject),
        ["摸底"],
        "还剩什么不记成任务",
    );
});

test("when a task verifies several hypotheses, a knowledge entry taking a stance must name which one (one rule kept beyond lenient intake): the one without it is returned and the rest accepted; resubmitted with it, it is accepted", async (t) => {
    const { store, dispatch, hypothesis } = await fixture(t);
    const [a, b] = [await hypothesis("A 成立"), await hypothesis("B 成立")];
    const work = await dispatch({ subject: "核对 A 与 B", hypothesisIDs: [a, b] });
    const first = await submit(store, work, {
        submission_id: "no",
        status: "running",
        logs: [{ body: "A = on, B = off" }],
        knowledge: [
            { claim: "A 打开, B 关着", quote_log: 0, stance: "supports" },
            { claim: "B 关着", quote_log: 0, hypothesis_ref: b, stance: "refutes" },
        ],
    });
    assert.deepEqual(
        first.returned.map((item) => [item.claim, item.reason]),
        [["A 打开, B 关着", "hypothesis_id is required because this task tests multiple hypotheses"]],
    );
    assert.deepEqual(
        [(await store.hypothesisByID(a)).status, (await store.hypothesisByID(b)).status],
        ["undetermined", "invalid"],
    );
    await submit(store, work, {
        submission_id: "ok",
        status: "succeeded",
        summary: "A 打开, B 关着",
        knowledge: [{ claim: "A 打开", hypothesis_ref: a, stance: "supports" }],
    });
    assert.deepEqual(
        [(await store.hypothesisByID(a)).status, (await store.hypothesisByID(b)).status],
        ["valid", "invalid"],
    );
});

test("hypotheses follow knowledge entries: agreeing or undetermined ones update directly; a contrary one is returned listing the current basis; resubmitted after reviewing and citing that basis, it flips, latest wins; when all basis becomes invalid it reverts to undetermined; the refutation reason is written on the relation", async (t) => {
    const { store, dispatch, hypothesis } = await fixture(t);
    const h = await hypothesis("X 成立");
    const work = await dispatch({ subject: "核对 X", hypothesisID: h });
    const state = async () => [(await store.hypothesisByID(h)).status, await store.hypothesisBasis(h)];
    const send = async (id, knowledge) =>
        await submit(store, work, { submission_id: id, status: "running", knowledge });
    const [n1] = (await send("s1", [{ claim: "X 为 1", stance: "supports" }])).ids.knowledge;
    assert.deepEqual(await state(), ["valid", [n1]], "无法确定时直接改");
    const [n2] = (await send("s2", [{ claim: "配置里 X 也是 1", stance: "supports" }])).ids.knowledge;
    assert.deepEqual(await state(), ["valid", [n1, n2]], "一致的并进依据");
    const back = await send("s3", [{ claim: "X 在新版本里是 0", stance: "refutes" }]);
    assert.deepEqual(
        back.returned.map((item) => [item.claim, item.hypothesis_id, item.basis.map((entry) => entry.id)]),
        [["X 在新版本里是 0", h, [n1, n2]]],
    );
    assert.deepEqual(back.ids.knowledge, [], "退回的没有记下");
    assert.deepEqual(await state(), ["valid", [n1, n2]]);
    assert.equal(
        (await send("s4", [{ claim: "X 在新版本里是 0", stance: "refutes", cites: [n1] }])).returned.length,
        1,
        "引用不全的照样退回",
    );
    const [n3] = (await send("s5", [{ claim: "X 在新版本里是 0", stance: "refutes", cites: [n1, n2] }])).ids.knowledge;
    assert.deepEqual(await state(), ["invalid", [n3]], "看过依据之后改判, 以最新的为准");
    assert.deepEqual(
        (await store.relations({ target: h, kind: "verifies" })).map((relation) => relation.value).sort(),
        ["refutes", "supports", "supports"],
        "检验关系的值是支持或反驳, 旧的照样留着",
    );
    const [n4] = (
        await send("s6", [{ claim: "新版本还没发布, 0 是草稿分支里的值", refutes: [n3], reason: "看错了分支" }])
    ).ids.knowledge;
    assert.deepEqual(await state(), ["undetermined", []], "依据全部无效时回到无法确定");
    assert.deepEqual(
        (await store.relations({ source: n4, kind: "refutes" })).map((relation) => [
            relation.targetNodeID,
            relation.reason,
        ]),
        [[n3, "看错了分支"]],
    );
    const [n5] = (await send("s7", [{ claim: "发布版里 X 为 1", stance: "supports" }])).ids.knowledge;
    // 现在的依据由检验关系推出: 有效且表态和状态一致的都算, 先前支持它的 n1, n2 仍有效
    assert.deepEqual(await state(), ["valid", [n1, n2, n5]]);
    // 每次状态变化记一条事件 (不叫醒 planner, 跟着下一次送达), 带上变成的状态; 事件对象写那一刻的状态与现在的依据
    const changes = (await store.pendingTriggers())
        .filter((trigger) => trigger.triggerKind === "hypothesis.changed")
        .map((trigger) => [trigger.triggerNodeID, trigger.payload.status]);
    assert.deepEqual(changes, [
        [h, "valid"],
        [h, "invalid"],
        [h, "undetermined"],
        [h, "valid"],
    ]);
    const flipped = (await store.pendingTriggers()).filter(
        (trigger) => trigger.triggerKind === "hypothesis.changed",
    )[1];
    assert.deepEqual(decisionEvent(flipped), {
        event: "hypothesis.changed",
        status: "invalid",
        title: "Hypothesis invalid",
        hypothesis: `@{hypothesis:${h}}`,
        claim: "X 成立",
        basis: [`@{knowledge:${n3}}`],
    });
});

test("pause, continue, and resumeFromInput transitions on dispatches", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch({ subject: "可暂停任务" });
    await store.recordDispatchFailure(work.dispatchID, 1, "502");
    await store.recordDispatchFailure(work.dispatchID, 2, "502");
    assert.ok((await store.dispatchRetry(work.dispatchID)).nextRetryAt > 0);
    // Running in backoff: continueDispatch clears backoff timer
    await store.continueDispatch(work.dispatchID);
    assert.equal((await store.dispatchRetry(work.dispatchID)).nextRetryAt, null);
    // Pause: clears retry and transitions to paused
    const paused = await store.pauseDispatch(work.dispatchID);
    assert.equal(paused.dispatch.status, "paused");
    assert.equal(paused.sessionID, work.sessionID);
    assert.equal(await store.dispatchRetry(work.dispatchID), null);
    // Continue from paused: ready with remark
    await store.continueDispatch(work.dispatchID, "继续核对");
    assert.deepEqual(
        [(await store.dispatchByID(work.dispatchID)).status, (await store.dispatchByID(work.dispatchID)).remark],
        ["ready", "继续核对"],
    );
    // Resume from input: paused -> running (same run); failed -> running (run + 1)
    await store.pauseDispatch(work.dispatchID);
    const beforeRun = (await store.dispatchByID(work.dispatchID)).run;
    await store.resumeFromInput(work.dispatchID);
    assert.deepEqual(
        [(await store.dispatchByID(work.dispatchID)).status, (await store.dispatchByID(work.dispatchID)).run],
        ["running", beforeRun],
    );
    await store.failDispatch(work.dispatchID, "出错", { notify: false });
    await store.resumeFromInput(work.dispatchID);
    assert.deepEqual(
        [
            (await store.dispatchByID(work.dispatchID)).status,
            (await store.dispatchByID(work.dispatchID)).run,
            (await store.dispatchByID(work.dispatchID)).error,
        ],
        ["running", beforeRun + 1, ""],
    );
});

test("task end events record the time spent and the tokens at that moment (M7): tokens come from the optional usage snapshot passed to reduceSubmission; omitted without usage", async (t) => {
    const { store, dispatch } = await fixture(t);
    const ended = async (taskID) => {
        const trigger = (await store.events({ kinds: ["task.completed"] })).find(
            (item) => item.triggerNodeID === taskID,
        );
        const { title, spent, tokens } = decisionEvent(trigger);
        return { title, spent, tokens };
    };
    const usage = {
        input_tokens: 12000,
        cached_input_tokens: 30000,
        cache_creation_input_tokens: 0,
        output_tokens: 3000,
    };
    const finish = async (subject, used) => {
        const work = await dispatch({ subject });
        await store._run(
            "UPDATE dispatches SET started_at=to_timestamp(?) WHERE workspace_id=$ws AND node_id=?",
            Math.floor(Date.now() / 1000) - 250,
            work.dispatchID,
        );
        await store.reduceSubmission(
            { ...work.identity, submissionID: `s-${subject}` },
            { submission_id: `s-${subject}`, status: "succeeded", summary: "扫完了" },
            used ? { usage } : {},
        );
        return work;
    };
    const scan = await finish("穷举端口", false);
    assert.deepEqual(await ended(scan.taskID), { title: "穷举端口", spent: "4 min", tokens: undefined });
    const probe = await finish("探测服务", true);
    assert.deepEqual(await ended(probe.taskID), { title: "探测服务", spent: "4 min", tokens: "45.0k" });
});

test("event content (what the planner reads with event_list, one JSON object per line in an events code block): keys start with event, from, status, title, empty keys omitted; task completion carries the receipt: summary, one line per artifact (knowledge entries, findings, resources by name without value), what remains; the fence lengthens when the content has backticks", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch({ subject: "摸底" });
    const finding = await fixtureFinding(store, {
        title: "A 与 B 不一致",
        derivationReason: "对照",
        taskLabel: work.key,
        sessionID: work.sessionID,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    const resource = await fixtureResource(store, {
        resourceKind: "ssh",
        title: "测试库账号",
        summary: "读 B",
        taskLabel: work.key,
        sessionID: work.sessionID,
        createdBy: { kind: "session", id: String(work.sessionID) },
    });
    await submit(store, work, {
        submission_id: "r",
        status: "succeeded",
        summary: "摸清了 A",
        knowledge: [{ claim: "A 为 1" }, { claim: "B 的配置写在 ```b.yaml``` 里" }],
        remaining: ["核对 B 模块"],
        files: ["docs/a.md", "src/b.js"],
    });
    const [knowledgeEntry, quoted] = (await store.knowledgeBySession(work.sessionID)).map((item) => item.nodeID);
    const triggers = (await store.pendingTriggers()).filter((item) => item.triggerKind === "task.completed");
    const render = (items) => `# New events\n\n${eventsBlock(items.map((trigger) => decisionEvent(trigger)))}`;
    const text = render(triggers);
    assert.match(text, /^# New events\n\n````events\n\{"event":"task\.completed",/, "内容里有三个反引号: 围栏用四个");
    assert.match(text, /\n````$/);
    const [event] = eventsIn(text);
    assert.deepEqual(Object.keys(event), [
        "event",
        "from",
        "status",
        "title",
        "task",
        "spent",
        "summary",
        "products",
        "remaining",
    ]);
    assert.deepEqual(event, {
        event: "task.completed",
        from: `@{session:${work.sessionID}}`,
        status: "completed",
        title: "摸底",
        task: `@{task:${work.taskID}}`,
        spent: "under 1 min",
        summary: "摸清了 A",
        products: [
            `@{finding:${finding}} A 与 B 不一致`,
            `@{resource:${resource}} 测试库账号`,
            `@{knowledge:${knowledgeEntry}} A 为 1`,
            `@{knowledge:${quoted}} B 的配置写在 \`\`\`b.yaml\`\`\` 里`,
            "file docs/a.md",
            "file src/b.js",
        ],
        remaining: ["核对 B 模块"],
    });
    // event_list 读到的是同样的内容, 前面多序号, 时间与写入者 (任务完成记交回执的执行会话)
    const listed = (await eventPage(store)).events.find((item) => item.event === "task.completed");
    assert.deepEqual(listed, {
        seq: triggers[0].seq,
        at: listed.at,
        actor: `@{session:${work.sessionID}}`,
        ...event,
    });
    // 产物事件与任务结束事件各自投递.
    assert.deepEqual((await kinds(store)).filter((kind) => kind !== "task.completed").sort(), [
        "artifacts.recorded",
        "finding.created",
        "knowledge.created",
        "knowledge.created",
        "resource.created",
    ]);
    assert.deepEqual(
        (await eventPage(store, { after: (await store.pendingTriggers())[0].seq - 1 })).events.map(
            (item) => item.event,
        ),
        await kinds(store),
    );
    const single = async (kind, id) =>
        decisionEvent((await store.events({ kinds: [kind] })).find((item) => item.triggerNodeID === id));
    assert.deepEqual(await single("finding.created", finding), {
        event: "finding.created",
        from: `@{session:${work.sessionID}}`,
        title: "A 与 B 不一致",
        finding: `@{finding:${finding}}`,
    });
    assert.deepEqual(await single("resource.created", resource), {
        event: "resource.created",
        from: `@{session:${work.sessionID}}`,
        title: "测试库账号",
        resource: `@{resource:${resource}}`,
        kind: "ssh",
        summary: "读 B",
    });
    // 漏洞状态同步为误报 (false_positive) 时记一条 finding.refuted 事件
    await store.syncOcellus({
        items: [
            {
                op: "upsert",
                node_id: finding,
                node_type: "finding",
                summary: "A 与 B 不一致",
                status: "false_positive",
                payload: { title: "A 与 B 不一致" },
            },
        ],
        signals: [
            {
                key: "ocellus:journal:refuted",
                kind: "finding.refuted",
                node_id: finding,
                actor: { kind: "user", id: "user" },
            },
        ],
    });
    const refuted = (await store.pendingTriggers()).find((item) => item.triggerKind === "finding.refuted");
    assert.deepEqual(decisionEvent(refuted), {
        event: "finding.refuted",
        status: "false_positive",
        title: "A 与 B 不一致",
        finding: `@{finding:${finding}}`,
    });
    assert.equal(eventsBlock([{ event: "goal.decided" }]), '```events\n{"event":"goal.decided"}\n```');
});

test("changed files are artifacts: the program takes file_path of successful file tool edits (Write, Edit) from the executing session's tool call records, deduped in order of first edit; command-line edits are invisible and not listed", async () => {
    const call = (tool, input, outcome = "ok") => ({ tool, input, outcome });
    assert.deepEqual(
        changedFiles([
            await call("Read", { file_path: "a.md" }),
            await call("Edit", { file_path: "src/a.js", old_string: "x", new_string: "y" }),
            await call("Write", { file_path: "docs/new.md", content: "…" }),
            await call("Edit", { file_path: "src/denied.js" }, "denied"),
            await call("Bash", { command: "sed -i '' s/a/b/ src/c.js" }),
        ]),
        ["src/a.js", "docs/new.md"],
    );
    assert.deepEqual(changedFiles(null), []);
});

/** 执行工具 (按名字取) 与它们在任务执行会话里的 env. */
const toolsOf = (store) => toolTable(executionTools, store);
const dispatchEnv = (work) => ({
    workspace_id: 1,
    session_id: work.sessionID,
    automator: "motive:automator",
    label: work.key,
});
/** 记下每次宿主能力调用 (名字) 的 hostCtx. */
const countingCtx = (records, extra = {}) => {
    const base = hostCtx(records);
    const seen = [];
    return {
        seen,
        call: async (name, args) => {
            seen.push(name);
            if (extra[name]) return extra[name](args);
            return await base.call(name, args);
        },
    };
};

test("typed writes return stable codes, logs are referenced across calls, unknown references are dropped, resends keep the original relations", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch();
    const tools = toolsOf(store);
    const ctx = countingCtx([callOf(work.sessionID, "Observed configured value")]);
    const env = dispatchEnv(work);
    const read = async (name, input) => {
        const result = await tools[name].call(ctx, input, env);
        return { wake: result.wake, reply: JSON.parse(result.output ?? result) };
    };

    const log = await read("log_create", { quote: "Observed configured value" });
    assert.equal(log.wake, "automator");
    const [logID] = log.reply.ids.logs;
    const input = { claim: "Configured value observed", log_refs: [logID] };
    // 认不出的引用去掉, 写进 notes, 条目照记
    const loose = await read("knowledge_create", {
        claim: "Another value observed",
        log_refs: ["missing"],
        asset_refs: ["missing-asset"],
    });
    assert.match(loose.reply.notes.join("\n"), /log_refs: omitted missing/);
    assert.match(loose.reply.notes.join("\n"), /asset_refs: omitted missing-asset/);
    assert.deepEqual(await store.knowledgeLogIDs(loose.reply.ids.knowledge[0]), []);
    const knowledgeEntry = await read("knowledge_create", input);
    assert.equal(knowledgeEntry.wake, "automator");
    const [knowledgeID] = knowledgeEntry.reply.ids.knowledge;
    assert.equal((await store.knowledgeByID(knowledgeID)).checked, undefined);
    assert.deepEqual(await store.knowledgeLogIDs(knowledgeID), [logID]);
    assert.equal(ctx.seen.includes("tool_call.list"), false, "过程写回不再读取工具历史核对原文");
    assert.equal((await store.logByID(logID)).body, "Observed configured value");

    const pending = await store.pendingTriggers();
    const retry = await read("knowledge_create", input);
    assert.equal(retry.reply.duplicate, true);
    assert.equal(retry.reply.submissionID, knowledgeEntry.reply.submissionID);
    assert.deepEqual(retry.reply.ids, knowledgeEntry.reply.ids);
    assert.deepEqual(await store.pendingTriggers(), pending);
    assert.deepEqual(
        (await store.nodeDetails(knowledgeID)).refs.map((edge) => edge.targetNodeID),
        [logID],
    );
    assert.doesNotMatch(JSON.stringify((await eventPage(store)).events), /Handle these events|task.completed/);

    const invalid = await read("knowledge_invalidate", {
        knowledge_id: knowledgeID,
        reason: "Replaced configuration",
        log_refs: [logID],
    });
    assert.equal(invalid.wake, "automator");
    assert.equal((await store.knowledgeByID(knowledgeID)).status, "invalid");
    assert.deepEqual(await store.knowledgeLogIDs(knowledgeID), [logID]);
    assert.equal(ctx.seen.includes("tool_call.list"), false, "过程写回不再读取工具历史核对原文");
    assert.equal((await store.logByID(logID)).body, "Observed configured value");
    assert.equal((await store.dispatchByID(work.dispatchID)).status, "running");
});

test("knowledge entry supersession forms a two-way version chain, notifying the planner per version; failures roll back, resends add no version", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch();
    const tools = toolsOf(store);
    const env = dispatchEnv(work);
    const call = async (input) => {
        const result = await tools.knowledge_supersede.call({}, input, env);
        return { wake: result.wake, reply: JSON.parse(result.output ?? result) };
    };
    const first = await store.createKnowledge({
        claim: "X = 1",
        statusReason: "原始说明",
        observedAt: 1,
        createdBy: { kind: "user", id: "user" },
    });
    const original = await store.knowledgeByID(first);
    assert.equal(original.revision, 1);
    // 版本链只在图上: 取代关系 新 → 旧
    const supersedes = async (id) =>
        (await store.relations({ source: id, kind: "supersedes" })).map((edge) => edge.targetNodeID);
    const supersededBy = async (id) =>
        (await store.relations({ target: id, kind: "supersedes" })).map((edge) => edge.sourceNodeID);
    assert.deepEqual([await supersedes(first), await supersededBy(first)], [[], []]);

    const secondInput = { knowledge_id: first, claim: "X = 2", reason: "新输出更准" };
    const second = await call(secondInput);
    const secondID = second.reply.new_knowledge_id;
    assert.equal(second.wake, "automator");
    assert.deepEqual(
        {
            old_knowledge_id: second.reply.old_knowledge_id,
            new_knowledge_id: secondID,
            new_revision: second.reply.new_revision,
        },
        { old_knowledge_id: first, new_knowledge_id: secondID, new_revision: 2 },
    );
    const old = await store.knowledgeByID(first);
    for (const key of ["claim", "statusReason", "observedAt", "createdAt", "updatedAt"])
        assert.equal(old[key], original[key], key);
    assert.equal(old.status, "superseded");
    assert.deepEqual(await supersededBy(first), [secondID]);
    assert.deepEqual((({ revision, status }) => ({ revision, status }))(await store.knowledgeByID(secondID)), {
        revision: 2,
        status: "valid",
    });
    assert.deepEqual([await supersedes(secondID), await supersededBy(secondID)], [[first], []]);
    const notice = (await store.pendingTriggers()).find((item) => item.triggerKind === "knowledge.superseded");
    assert.deepEqual(decisionEvent(notice), {
        event: "knowledge.superseded",
        old_knowledge_id: first,
        old_revision: 1,
        new_knowledge_id: secondID,
        new_revision: 2,
        reason: "新输出更准",
    });

    const thirdInput = { knowledge_id: secondID, claim: "X = 3", reason: "再次修正" };
    const third = await call(thirdInput);
    const thirdID = third.reply.new_knowledge_id;
    assert.equal(third.reply.new_revision, 3);
    assert.deepEqual(await supersededBy(secondID), [thirdID]);
    assert.deepEqual(await supersedes(thirdID), [secondID]);

    const beforeRetry = await store.pendingTriggers();
    const retry = await call(thirdInput);
    assert.equal(retry.reply.duplicate, true);
    assert.equal(retry.reply.new_knowledge_id, thirdID);
    assert.equal(retry.reply.new_revision, 3);
    assert.equal((await store.knowledge()).length, 3);
    assert.deepEqual(await store.pendingTriggers(), beforeRetry);

    await assert.rejects(
        call({ knowledge_id: first, claim: "X = 4", reason: "重复取代" }),
        /invalid or already superseded/,
    );
    await assert.rejects(call({ knowledge_id: "missing", claim: "X = 4", reason: "没有旧知识库" }), /does not exist/);
    assert.equal((await store.knowledge()).length, 3);
    assert.deepEqual(await store.pendingTriggers(), beforeRetry);
});

test("write-back tools resending the same write (model retry after timeout): the resend creates nothing and returns the original write; the log keeps its full body", async (t) => {
    const { store, dispatch } = await fixture(t);
    const work = await dispatch();
    const tools = toolsOf(store);
    const ctx = countingCtx([callOf(work.sessionID, "配置里 X 的取值是 1\n")]);
    const input = { claim: "X 是 1", quote: "X 的取值是 1" };
    const result = await tools.knowledge_create.call(ctx, input, dispatchEnv(work));
    const first = JSON.parse(result.output ?? result);
    assert.equal(first.persisted, true);
    const logs = await store.logs();
    assert.ok(logs.length >= 1 && logs.every((log) => log.body), "第一次建了带正文的日志");
    const again = JSON.parse(await tools.knowledge_create.call(ctx, input, dispatchEnv(work)));
    assert.equal(again.duplicate, true);
    assert.equal(again.submissionID, first.submissionID);
    assert.equal((await store.logs()).length, logs.length, "重发的没有再建日志");
    const stored = await store.submissionByID(first.submissionID);
    assert.deepEqual(Object.keys(stored.payload).sort(), ["files", "receipt"], "提交只落读取方用到的键, 正文不重复存");
    assert.ok(stored.payloadHash, "幂等校验仍按完整提交的哈希");
});

test("the event list is append-only: sequence numbers increase, each thing recorded once; a batch is a sequence range, the cursor advances on completion and stays on void, and cutting into a running round only extends the range", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    // 收进宿主目标时记下 goal.created, 是第 1 个事件
    const goal = await adoptGoal(store, "游标");
    assert.equal(await store.emit("goal.decided", goal, "a"), true);
    assert.equal(await store.emit("goal.decided", goal, "a"), false, "同一件事只记一次");
    await store.emit("goal.decided", goal, "b");
    assert.deepEqual(
        (await store.events()).map((item) => [item.seq, item.triggerKind, item.createdByKind]),
        [
            [1, "goal.created", "user"],
            [2, "goal.decided", "user"],
            [3, "goal.decided", "user"],
        ],
    );
    assert.deepEqual(
        (await store._all("SELECT key,seq FROM event_keys WHERE workspace_id=$ws ORDER BY seq")).map((row) => [
            row.key,
            row.seq,
        ]),
        [
            [`goal.created:${goal}`, 1],
            ["a", 2],
            ["b", 3],
        ],
    );
    const first = await store.deliverReasoning({ plannerLabel: "planner", kind: "send" });
    assert.deepEqual([first.fromSeq, first.toSeq], [0, 3]);
    assert.equal(await store.deliverReasoning({ plannerLabel: "planner", kind: "send" }), null, "开着一批时不另开");
    await store.cancelReasoning(first.batchID);
    assert.equal(await store.eventCursor(), 0, "作废: 游标不动");
    const second = await store.deliverReasoning({ plannerLabel: "planner", kind: "send" });
    await store.emit("goal.decided", goal, "c");
    const added = await store.appendReasoning(second.batchID);
    assert.deepEqual(
        added.map((item) => item.seq),
        [4],
    );
    assert.deepEqual(
        (await store.batchSends(second.batchID)).map((send) => [send.key, send.fromSeq, send.toSeq]),
        [
            [`batch:${second.batchID}`, 0, 3],
            [added[0].sendKey, 3, 4],
        ],
    );
    await store.completeReasoning(second.batchID);
    assert.equal(await store.eventCursor(), 4, "完成: 游标前移到这一批的最后一个");
    assert.deepEqual(await store.pendingTriggers(), []);
    assert.equal((await eventPage(store, { after: 1 })).events.length, 3);
});

test("event push: at most EVENT_PUSH_MAX per batch, the rest go with the next; a cursor-only batch (start) merges no new events and leaves the cursor on completion; what the planner reads from the cursor advances it", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    // 收进宿主目标时记下的 goal.created 连同用户决定事件, 一共 EVENT_PUSH_MAX + 15 个事件
    const goal = await adoptGoal(store, "推送");
    for (let i = 0; i < EVENT_PUSH_MAX + 14; i++) await store.emit("goal.decided", goal, `s${i}`);
    const notice = await store.deliverReasoning({ plannerLabel: "planner", kind: "start" });
    assert.deepEqual([notice.fromSeq, notice.toSeq], [0, EVENT_PUSH_MAX + 15], "游标通知到最新的事件");
    await store.emit("goal.decided", goal, "late");
    assert.deepEqual(await store.appendReasoning(notice.batchID), [], "只给游标的批次不并新事件");
    await store.readEvents(3, 10);
    assert.equal(await store.eventCursor(), 0, "没接着游标读: 不前移");
    await store.readEvents(0, 10);
    assert.equal(await store.eventCursor(), 10);
    await store.completeReasoning(notice.batchID);
    assert.equal(await store.eventCursor(), 10, "游标通知完成时游标停在读到的地方");
    const push = await store.deliverReasoning({ plannerLabel: "planner", kind: "send" });
    assert.deepEqual([push.fromSeq, push.toSeq], [10, 10 + EVENT_PUSH_MAX], "一批至多 EVENT_PUSH_MAX 个");
    await store.completeReasoning(push.batchID);
    assert.equal(await store.eventCursor(), 10 + EVENT_PUSH_MAX);
    assert.equal((await store.pendingTriggers()).length, 6, "其余随下一批");
});
