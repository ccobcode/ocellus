// 读路径 (批量读, 按目标走索引, 只为列出来的生成事件, 库的版本, 没变的镜像不重写, 规范化缓存) 与逐个读的参照读法得到同样的结果:
// 参照读法写在这里作对照.
import test from "node:test";
import assert from "node:assert/strict";
import { REFERENCE_DIRECTIONS } from "../src/graph-contract.js";
import { dependentEnd, dependedEnd } from "../src/store-read.js";
import { eventPage } from "../src/events.js";
import { ROUTES, buildGraphData, refNode, refNodes, routeHandlers, taskLookup, taskView } from "../src/api.js";
import { refMention } from "../src/mentions.js";
import { specOf } from "../src/model.js";
import { createGoal, fixtureAsset, fixtureResource, fixtureFinding, fixtureHost, updateGoal } from "./fixtures.js";
import { freshStore, freshStores, writeMark } from "./pg.js";

const PLANNER = { kind: "session", id: 10, role: "planner" };

/**
 * 一个有点规模的工作空间: 三个目标, 六个假设, tasks 个任务各派发一次并交一笔 (知识库与日志, 一部分检验假设, 每五个同步一条发现桩,
 * 每七个同步一条资源桩, 每四个写一项还剩什么). 一半知识库与假设的时间改成同一刻, 让先后只能靠建立先后分.
 */
async function populate(t, tasks = 70) {
    const store = await freshStore();
    t.after(async () => await store.close());
    for (const id of [1, 2, 3]) await createGoal(store, { title: `目标 ${id}`, remark: "- 第一条\n- 第二条" });
    await store.addPlanner([]);
    const goalIDs = (await store.goals()).map((goal) => goal.nodeID);
    const host = await fixtureHost(store, goalIDs[0], "10.0.0.10", {
        assets: [{ id: 80, kind: "endpoint", label: "10.0.0.10:80", port: 80, protocol: "http" }],
    });
    await fixtureAsset(store, host, { asset_id: 80, kind: "endpoint", host: "10.0.0.10", port: 80, protocol: "http" });
    const hypotheses = await Array.fromAsync(
        Array.from({ length: 6 }, (_, h) => h),
        async (h) =>
            await store.createHypothesis({
                claim: `假设 ${h}: 组件 ${h} 符合说明`,
                reason: "r",
                refuteIf: "",
                createdBy: PLANNER,
            }),
    );
    const knowledgeItems = [];
    for (let i = 0; i < tasks; i++) {
        const { dispatchID } = await store.createTaskWithDispatch({
            subject: `第 ${i} 项: 核对组件 ${i % 9}`,
            action: "核对",
            reason: "需要",
            role: "assignee",
            spec: { action: "核对", target: "x", role: "assignee" },
            goalID: goalIDs[i % 3],
            basisKnowledgeIDs: knowledgeItems.slice(-2),
            blockedBy: [],
            hypothesisIDs: [hypotheses[i % 6]],
            summary: `请核对第 ${i} 项`,
            createdBy: PLANNER,
        });
        const sessionID = 1000 + i;
        await store._attachSession(dispatchID, sessionID);
        await store.startRun(dispatchID);
        const label = (await store.dispatchByID(dispatchID)).label;
        const submission = {
            submission_id: `${dispatchID}:s${i}`,
            status: "succeeded",
            summary: `第 ${i} 项完成`,
            remaining: i % 4 ? [] : [`还剩第 ${i} 项的边角`],
            logs: [
                {
                    kind: "command",
                    command: `grep -n x${i} src/a.js`,
                    body: `src/a.js:${i}: x${i}`,
                    summary: `输出 ${i}`,
                },
            ],
            knowledge: [
                {
                    claim: `组件 ${i % 9} 的细节 ${i}`,
                    quote_log: 0,
                    ...(i % 2 ? { hypothesis_ref: hypotheses[i % 6], stance: i % 3 ? "supports" : "refutes" } : {}),
                },
            ],
        };
        const receipt = await store.reduceSubmission(
            { dispatchID, sessionID, run: 1, submissionID: submission.submission_id },
            submission,
        );
        const createdKnowledge = receipt.ids.knowledge;
        const createdLogs = receipt.ids.logs;
        if (i % 5 === 0) {
            await fixtureFinding(store, {
                title: `发现 ${i}`,
                basisKnowledgeIDs: createdKnowledge,
                taskLabel: label,
                sessionID,
                createdBy: { kind: "session", id: String(sessionID) },
            });
        }
        if (i % 7 === 0) {
            await fixtureResource(store, {
                resourceKind: "ssh",
                title: `资源 ${i}`,
                logIDs: createdLogs,
                taskLabel: label,
                sessionID,
                createdBy: { kind: "session", id: String(sessionID) },
            });
        }
        knowledgeItems.push(...(await store.dispatchKnowledgeIDs(dispatchID)));
    }
    await store._run(
        "UPDATE knowledge SET updated_at=to_timestamp(1700000000) WHERE workspace_id=$ws AND rowid % 2 = 0",
    );
    await store._run(
        "UPDATE hypotheses SET updated_at=to_timestamp(1700000000) WHERE workspace_id=$ws AND rowid % 2 = 0",
    );
    return { store, goalIDs, hypotheses };
}

/** 节点详情里的一条连线 (同 store-read.js 的 dependency). */
function dependency(connection, reverse) {
    const otherIsSrc = reverse;
    return {
        id: connection.id,
        rel: connection.kind,
        nodeID: otherIsSrc ? connection.sourceNodeID : connection.targetNodeID,
        nodeType: otherIsSrc ? connection.sourceNodeType : connection.targetNodeType,
        value: connection.value,
        createdByKind: connection.createdByKind,
        createdByID: connection.createdByID,
        sourceSubmissionID: connection.sourceSubmissionID,
        sourceReasoningBatchID: connection.sourceReasoningBatchID,
        reason: connection.reason,
        createdAt: connection.createdAt,
    };
}
/** 参照读法的节点详情: 逐个读, 连线逐条过滤. */
async function oldNodeDetails(store, id, connections) {
    const node = await store.nodeByID(id);
    if (!node) return null;
    const detail = (await store._typedNode(node.nodeType, id)) ?? node;
    if (node.nodeType === "goal") detail.finished = Boolean(detail.finished || detail.finishedAt);
    const all = connections ?? (await store.connections());
    detail.incoming = all.filter((r) => r.targetNodeID === id);
    detail.outgoing = all.filter((r) => r.sourceNodeID === id);
    detail.refs = [
        ...detail.outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
        ...detail.incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
    ];
    detail.referencedBy = [
        ...detail.incoming.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "outgoing"),
        ...detail.outgoing.filter((r) => REFERENCE_DIRECTIONS[r.kind] === "incoming"),
    ];
    detail.dependsOn = all.filter((item) => dependentEnd(item) === id).map((item) => dependency(item, false));
    detail.dependedBy = all.filter((item) => dependedEnd(item) === id).map((item) => dependency(item, true));
    if (node.nodeType === "goal")
        detail.reviewRefs = (
            await store._all(
                "SELECT node_id id FROM goal_reviews WHERE workspace_id=$ws AND goal_id=? ORDER BY created_at,rowid",
                id,
            )
        ).map((row) => row.id);
    return detail;
}
const ids = async (store) =>
    (await store._all("SELECT node_id FROM graph_nodes WHERE workspace_id=$ws ORDER BY created_at,rowid")).map(
        (row) => row.node_id,
    );

test("node details read in a batch match those read one by one exactly (all, a subset, without links)", async (t) => {
    const { store } = await populate(t);
    const all = await ids(store);
    const connections = await store.connections();
    assert.equal(
        JSON.stringify(await store.nodes()),
        JSON.stringify(await Array.fromAsync(all, async (id) => await oldNodeDetails(store, id, connections))),
    );
    const some = all.filter((_, i) => i % 3 === 0);
    assert.equal(
        JSON.stringify(await store.nodes(some)),
        JSON.stringify(await Array.fromAsync(some, async (id) => await oldNodeDetails(store, id, connections))),
    );
    assert.equal(
        JSON.stringify(await store.nodes(null, [])),
        JSON.stringify(await Array.fromAsync(all, async (id) => await oldNodeDetails(store, id, []))),
    );
    for (const id of all.slice(0, 40))
        assert.equal(JSON.stringify(await store.nodeDetails(id)), JSON.stringify(await oldNodeDetails(store, id)));
});

test("a list read in one query equals one read by fetching ids first and then each item", async (t) => {
    const { store } = await populate(t);
    const each = async (table, read) =>
        await Array.fromAsync(
            await store._all(`SELECT node_id FROM ${table} WHERE workspace_id=$ws ORDER BY created_at,rowid`),
            (row) => read(row.node_id),
        );
    const eachStub = async (type, read) =>
        await Array.fromAsync(
            await store._all(
                "SELECT node_id FROM graph_nodes WHERE workspace_id=$ws AND node_type=? ORDER BY created_at,rowid",
                type,
            ),
            (row) => read(row.node_id),
        );
    assert.deepEqual(await store.knowledge(), await each("knowledge", async (id) => await store.knowledgeByID(id)));
    assert.deepEqual(await store.tasks(), await each("tasks", async (id) => await store.taskByID(id)));
    assert.deepEqual(await store.dispatches(), await each("dispatches", async (id) => await store.dispatchByID(id)));
    assert.deepEqual(await store.logs(), await each("logs", async (id) => await store.logByID(id)));
    assert.deepEqual(await store.hypotheses(), await each("hypotheses", async (id) => await store.hypothesisByID(id)));
    assert.deepEqual(await store.goals(), await eachStub("goal", async (id) => await store.goalByID(id)));
    assert.deepEqual(await store.findings(), await eachStub("finding", async (id) => await store.findingByID(id)));
    assert.deepEqual(await store.resources(), await eachStub("resource", async (id) => await store.resourceByID(id)));
    assert.deepEqual(
        await store.goalReviews(),
        await each("goal_reviews", async (id) => await store.goalReviewByID(id)),
    );
    assert.deepEqual(
        await store.latestTasks(5),
        await Array.fromAsync(
            await store._all(
                "SELECT node_id FROM tasks WHERE workspace_id=$ws ORDER BY created_at DESC,rowid DESC LIMIT 5",
            ),
            async (row) => await store.taskByID(row.node_id),
        ),
    );
    const task = (await store.tasks())[3].nodeID;
    assert.deepEqual(
        await store.dispatchesOf(task),
        (await store.dispatches()).filter((dispatch) => dispatch.taskID === task),
    );
});

test("reading tasks and dispatches by goal: same result as comparing spec.goalID one by one (strict equality), also when goalID is not a string", async (t) => {
    const { store, goalIDs } = await populate(t, 30);
    for (const goalID of [...goalIDs, undefined, null, 123, "没有这个目标"]) {
        const tasks = (await store.tasks()).filter((task) => specOf(task.spec).goalID === goalID);
        assert.deepEqual(await store.tasksOfGoal(goalID), tasks);
        const of = new Set(tasks.map((task) => task.nodeID));
        assert.deepEqual(
            await store.dispatchesOfGoal(goalID),
            (await store.dispatches()).filter((dispatch) => of.has(dispatch.taskID)),
        );
    }
});

test("the event list pages by sequence number to every event: at most limit per page, next_after continues, null when done; kinds selects only those kinds", async (t) => {
    const { store } = await populate(t, 50);
    const all = await store.events();
    assert.ok(all.filter((item) => item.triggerKind === "knowledge.created").length > 45);
    const read = [];
    let after = 0;
    for (;;) {
        const page = await eventPage(store, { after, limit: 40 });
        assert.ok(page.events.length <= 40);
        read.push(...page.events.map((item) => item.seq));
        if (page.next_after === null) break;
        after = page.next_after;
    }
    assert.deepEqual(
        read,
        all.map((item) => item.seq),
    );
    assert.equal(
        (await eventPage(store, { kinds: ["knowledge.created"], limit: 100 })).events.length,
        all.filter((item) => item.triggerKind === "knowledge.created").length,
    );
});

test("reference search: each item's summary equals one read alone by id (the first few dozen read one by one, the rest in one go)", async (t) => {
    const { store } = await populate(t);
    const entries = await refNodes(store);
    assert.ok(entries.length > 100);
    for (const entry of entries) assert.deepEqual(await entry.read(), await refNode(store, entry.short_id));
});

test("the graph endpoint selects before reading: the cut nodes are the first limit in graph order, and kept edges have both ends in the graph", async (t) => {
    const { store } = await populate(t);
    const whole = await buildGraphData(store, 1, 2000);
    assert.equal(whole.truncated, false);
    for (const limit of [1, 7, 40, 150]) {
        const part = await buildGraphData(store, 1, limit);
        assert.equal(part.truncated, true);
        assert.equal(part.nodes.length, limit);
        const kept = new Set(part.nodes.map((node) => node.id));
        for (const node of part.nodes)
            assert.deepEqual(
                node,
                whole.nodes.find((other) => other.id === node.id),
            );
        assert.deepEqual(
            part.edges,
            whole.edges.filter((edge) => kept.has(edge.source_node_id) && kept.has(edge.target_node_id)),
        );
    }
});

test("panel read routes carry the database version: sending back the same version returns only unchanged; after a write the full payload returns", async (t) => {
    const { store, goalIDs } = await populate(t, 10);
    const routes = routeHandlers({ for: () => store, existing: () => store });
    const ask = (name, query = {}, values = {}) =>
        routes[name]({ call: async () => null }, { path_values: { id: "1", ...values }, query });
    const first = await ask("workbench");
    assert.ok(first.body.data.version);
    const second = await ask("workbench", { v: [first.body.data.version] });
    assert.equal(second.body.data.unchanged, true);
    second.body.data = first.body.data;
    assert.deepEqual(Object.keys(second.body.data).sort(), ["graph", "tasks", "version", "workspace_id"]);
    const goalNodes = second.body.data.graph.nodes.filter((item) => item.kind === "goal");
    assert.equal(goalNodes.length, 3);
    assert.ok(goalNodes.every((goal) => /^g\d+$/.test(goal.short_id)));
    const version = second.body.data.version;
    assert.deepEqual((await ask("workbench", { v: [version] })).body.data, { unchanged: true, version });
    assert.ok((await ask("graph", { v: [version], limit: ["50"] })).body.data.unchanged);
    await store.createHypothesis({ claim: "新的假设", reason: "", refuteIf: "", createdBy: PLANNER });
    const after = await ask("workbench", { v: [version] });
    assert.notEqual(after.body.data.version, version);
    assert.equal(after.body.data.unchanged, undefined);
    assert.ok(after.body.data.graph.nodes.some((item) => item.kind === "hypothesis" && item.title === "新的假设"));
    const node = await ask("node", {}, { node_id: goalIDs[0] });
    assert.equal(node.status, 200);
    assert.ok((await ask("node", { v: [node.body.data.version] }, { node_id: goalIDs[0] })).body.data.unchanged);
    assert.equal((await ask("node", {}, { node_id: "没有这个节点" })).status, 404);
    // 目标全部达成后, 黑板 (workbench) 不折叠冷记录, 任务与日志等原件继续全部展示
    for (const id of goalIDs) await updateGoal(store, id, { status: "met" });
    const closed = (await ask("workbench")).body.data;
    assert.equal(closed.graph.nodes.filter((item) => item.kind === "task").length, 10);
    assert.equal(closed.graph.nodes.filter((item) => item.kind === "digest").length, 0);
});

/** 一个有点规模的工作空间之上再补三种提交结局: 无提交的待启动派发, 只交了产出的进行中派发, 交卷后又补交的材料. */
async function addSubmissionOutcomes(store, goalID) {
    const dispatches = await store.dispatches();
    const finished = dispatches[0];
    await store.reduceSubmission(
        { dispatchID: finished.nodeID, sessionID: 1000, run: 1, submissionID: "late" },
        { submission_id: "late", status: "running", summary: "交卷后补交的材料" },
    );
    const open = async (subject) =>
        await store.createTaskWithDispatch({
            subject,
            action: "核对",
            reason: "需要",
            role: "assignee",
            spec: { action: "核对", target: "x", role: "assignee" },
            goalID,
            basisKnowledgeIDs: [],
            blockedBy: [],
            hypothesisIDs: [],
            summary: subject,
            createdBy: PLANNER,
        });
    await open("还没启动");
    const { dispatchID } = await open("只交了产出");
    await store._attachSession(dispatchID, 2000);
    await store.startRun(dispatchID);
    await store.reduceSubmission(
        { dispatchID, sessionID: 2000, run: 1, submissionID: "partial" },
        { submission_id: "partial", status: "running", summary: "还在做" },
    );
    return finished.nodeID;
}

/** 数库里实际执行了几条语句. */
async function queriesOf(store, run) {
    let count = 0;
    const call = store._call;
    store._call = function (...args) {
        count++;
        return call.apply(this, args);
    };
    try {
        await run();
    } finally {
        delete store._call;
    }
    return count;
}

test("task views from the lookup equal those read one task at a time, and the lookup's queries do not grow with the task count", async (t) => {
    const small = await populate(t, 6);
    const large = await populate(t, 24);
    const finished = await addSubmissionOutcomes(small.store, small.goalIDs[0]);
    await addSubmissionOutcomes(large.store, large.goalIDs[0]);
    const { store } = small;
    const tasks = await store.latestTasks();
    const lookup = await taskLookup(store);
    const views = await Array.fromAsync(tasks, async (task) => await taskView(store, task, lookup));
    assert.deepEqual(views, await Array.fromAsync(tasks, async (task) => await taskView(store, task)));
    const byDispatch = new Map(views.map((view) => [view.dispatch_id, view]));
    const late = byDispatch.get(finished);
    assert.equal(late.execution_status, "succeeded", "交卷后补交的材料不改定格的结局");
    assert.equal(late.summary, "第 0 项完成");
    assert.deepEqual(
        views
            .filter((view) => view.execution_status !== "succeeded")
            .map((view) => [view.subject, view.execution_status, view.summary]),
        [
            ["只交了产出", "running", "还在做"],
            ["还没启动", "ready", ""],
        ],
    );
    const queries = async (target) =>
        await queriesOf(target, async () => {
            const index = await taskLookup(target);
            for (const task of await target.latestTasks()) await taskView(target, task, index);
        });
    assert.equal(await queries(small.store), await queries(large.store));
    assert.ok((await large.store.latestTasks()).length > tasks.length);
});

test("the goals list answers a picker's search: q matches the title or short code (any case), limit cuts, ids picks the chosen goals; a bad limit is 400", async (t) => {
    const { store, goalIDs } = await populate(t, 3);
    const routes = routeHandlers({ for: () => store, existing: () => store });
    const ask = (query) => routes["goals-list"]({ call: async () => null }, { path_values: { id: "1" }, query });
    const titles = async (query) => (await ask(query)).body.data.items.map((goal) => goal.title).sort();
    assert.deepEqual(await titles({ q: ["目标 2"] }), ["目标 2"]);
    assert.deepEqual(await titles({}), ["目标 1", "目标 2", "目标 3"]);
    assert.equal((await ask({ q: ["目标"], limit: ["2"] })).body.data.items.length, 2);
    const [first] = (await ask({ ids: [goalIDs[0]] })).body.data.items;
    assert.equal(first.title, "目标 1");
    assert.deepEqual(await titles({ q: [first.code.toUpperCase()] }), ["目标 1"]);
    assert.deepEqual(await titles({ ids: [`${first.code},${goalIDs[2]}`] }), ["目标 1", "目标 3"]);
    for (const limit of ["201", "-1", "x"]) assert.equal((await ask({ limit: [limit] })).status, 400);
});

test("updating a goal with unchanged fields writes nothing and preserves store and goal node versions", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const goalID = await createGoal(store, { title: "目标", remark: "- 第一条" });
    const version = await store.version();
    const node = (await store.nodeByID(goalID)).version;
    const res = await store.updateGoal(goalID, { title: "目标", remark: "- 第一条", status: "open" });
    assert.equal(res.changed, false);
    assert.equal(await store.version(), version);
    assert.equal((await store.nodeByID(goalID)).version, node);
});

test("code search: reuses read summaries while the database is unchanged, with the same results as rereading each time; new nodes are searchable right after a write", async (t) => {
    const { store } = await populate(t, 30);
    const cached = refMention({ existing: () => store }, { refNode, refNodes });
    const fresh = () => refMention({ existing: () => store }, { refNode, refNodes });
    const queries = ["", "h", "i1", "细节", "组件 3", "没有这样的标题", "i"];
    for (const round of [1, 2])
        for (const query of queries)
            for (const limit of [3, 20, 500])
                assert.deepEqual(
                    await cached.search({}, { query, limit, workspace_id: 1 }),
                    await fresh().search({}, { query, limit, workspace_id: 1 }),
                    `第 ${round} 遍 ${query} ${limit}`,
                );
    await store.createHypothesis({ claim: "刚登记的假设 zz-new", reason: "", refuteIf: "", createdBy: PLANNER });
    const found = (await cached.search({}, { query: "zz-new", limit: 5, workspace_id: 1 })).items;
    assert.equal(found.length, 1);
    assert.deepEqual(found, (await fresh().search({}, { query: "zz-new", limit: 5, workspace_id: 1 })).items);
});

test("GET routes write no row and leave the version unchanged; a workspace without Motive reads empty and gets no rows", async (t) => {
    const { store, goalIDs } = await populate(t, 6);
    const goal = goalIDs[0];
    const ctx = { call: async () => assert.fail("reads call no host capability") };
    const reads = ROUTES.filter((route) => route.method === "GET");
    const values = { id: "1", goal_id: goal, node_id: goal };
    const run = async (stores) => {
        const routes = routeHandlers(stores);
        for (const route of reads) {
            const response = await routes[route.name](ctx, {
                path_values: { ...values },
                query: {},
            });
            assert([200, 404].includes(response.status), `${route.name} ${response.status}`);
        }
    };
    const changes = async () => await writeMark(store.db);
    const before = [await changes(), await store.version()];
    await run({ for: () => store, existing: () => store });
    assert.deepEqual([await changes(), await store.version()], before);

    const stores = await freshStores();
    t.after(async () => await stores.close());
    const { db } = stores.for(7);
    const untouched = await writeMark(db);
    values.id = "7";
    await run(stores);
    assert.equal(await writeMark(db), untouched);
    for (const table of db.tables)
        assert.equal((await db.query(`SELECT COUNT(*) n FROM "${table}" WHERE workspace_id=7`)).rows[0].n, 0, table);
});

test("one projection per kind: the store's node title, the graph and @ reference titles, and search results all come from nodeLabel", async (t) => {
    const { store } = await populate(t, 12);
    const { knowledgeMention } = await import("../src/mentions.js");
    const { readTools } = await import("../src/tools/read.js");
    const { nodeLabel } = await import("../src/content.js");
    const { searchRecords } = await import("../src/record-query.js");
    const line = (value) =>
        String(value ?? "")
            .replace(/\s+/g, " ")
            .trim();
    const graph = new Map((await buildGraphData(store, 1, 100000)).nodes.map((node) => [node.id, node]));
    const kinds = new Set();
    for (const node of await store.nodeIdentities()) {
        if (node.nodeType === "item") continue;
        kinds.add(node.nodeType);
        const title = await store.nodeTitle(node.nodeID);
        const typed = { ...node, ...(await store._typedNode(node.nodeType, node.nodeID)), nodeType: node.nodeType };
        assert.equal(title, nodeLabel(typed), node.nodeType);
        if (graph.has(node.nodeID))
            assert.equal(graph.get(node.nodeID).title, line(title) || graph.get(node.nodeID).title);
        const code = await store.codeOf(node.nodeID);
        if (code)
            assert.equal(
                (await refNode(store, code)).modelTitle,
                line(title) || `${node.nodeType} ${code}`,
                node.nodeType,
            );
    }
    for (const kind of ["goal", "knowledge", "hypothesis", "task", "log", "finding", "resource", "host", "asset"])
        assert(kinds.has(kind), kind);
    for (const type of ["knowledge", "log", "hypothesis", "task"])
        for (const item of (await searchRecords(store, type, { limit: 200, include_cold: true })).items)
            assert.equal(
                item.title,
                (await store.nodeTitle(item.node_id)).slice(0, 300) +
                    ((await store.nodeTitle(item.node_id)).length > 300 ? "…" : ""),
            );

    // 知识库只有一条检索: 会话的 knowledge_search 与 @ 引用列出同样的条目
    const query = "组件 细节";
    const session = JSON.parse(
        await readTools({ for: () => store })
            .find((tool) => tool.name === "knowledge_search")
            .call({}, { keywords: query, include_cold: true, limit: 50 }, { workspace_id: 1, session_id: 99 }),
    ).items.map((item) => item.node_id);
    const mentions = (
        await knowledgeMention({ existing: () => store }).search({}, { query, limit: 50, workspace_id: 1 })
    ).items.map((item) => item.key);
    assert(session.length > 1);
    assert.deepEqual(mentions, session);
});
