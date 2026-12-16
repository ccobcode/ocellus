import test from "node:test";
import assert from "node:assert/strict";
import { adoptGoal, fixtureFinding, fixtureHost, fixtureResource } from "./fixtures.js";
import { forModel } from "../src/codes.js";
import { readTools } from "../src/tools/read.js";
import { RECORD_TYPES, searchRecords } from "../src/record-query.js";
import { freshStore } from "./pg.js";
import { slot } from "../src/store-write.js";

const by = { kind: "user", id: "user" };
async function fixture(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    let taskGoalID = null;
    const ensureGoal = async () => (taskGoalID ??= await adoptGoal(store, "检索"));
    const seed = async (type, title, body) => {
        const id = await store._createNode(type, by);
        const columns = {
            goal: ["goals", { title, remark: body, status: "open", created_at: 1, updated_at: 1 }],
            knowledge: [
                "knowledge",
                { claim: title, source_reason: body, status: "valid", created_at: 1, updated_at: 1 },
            ],
            log: ["logs", { summary: title, body, created_at: 1 }],
            hypothesis: ["hypotheses", { claim: title, reason: body, status: "undetermined", created_at: 1 }],
            task: [
                "tasks",
                {
                    subject: title,
                    reason: "概要",
                    action: body,
                    spec: JSON.stringify({ goalID: type === "task" ? await ensureGoal() : "" }),
                    status: "in_progress",
                    created_at: 1,
                    updated_at: 1,
                },
            ],
        };
        const [table, fields] = columns[type];
        await store._run(
            `INSERT INTO ${table}(workspace_id,node_id,${Object.keys(fields).join(",")}) VALUES($ws,?,${Object.keys(
                fields,
            )
                .map(slot)
                .join(",")})`,
            id,
            ...Object.values(fields),
        );
        return id;
    };
    const tools = Object.fromEntries(
        forModel({ for: () => store }, readTools({ for: () => store })).map((tool) => [tool.name, tool]),
    );
    const call = async (name, input = {}) => JSON.parse(await tools[name].call({}, input, { workspace_id: 1 }));
    return { store, seed, call, tools };
}

test("the five reasoning search kinds share any-keyword search ranked by hits, empty query, and stable paging", async (t) => {
    const { store, seed, call, tools } = await fixture(t);
    assert.deepEqual(RECORD_TYPES, ["goal", "knowledge", "log", "hypothesis", "task"]);
    for (const type of RECORD_TYPES) {
        const id = await seed(type, "ÄLPHA 标题", "正文 Beta %_keyword");
        await seed(type, "另一个标题", "Beta");
        await seed(type, "第三条", "其他内容");
        const match = await call(`${type}_search`, { query: " älpha   Beta\t%_keyword " });
        assert.equal(match.total, 2, type);
        assert.equal(match.items[0].node_id, id, type);
        assert.equal(match.items[0].code, await store.codeOf(id));
        const upper = await call(`${type}_search`, { query: "ÄLPHA BETA %_KEYWORD" });
        assert.deepEqual(
            upper.items.map((item) => item.node_id),
            match.items.map((item) => item.node_id),
            type,
        );
        assert.deepEqual(
            (await call(`${type}_search`, { query: "älpha missing" })).items.map((item) => item.node_id),
            [id],
        );
        assert.equal((await call(`${type}_search`, { query: "missing absent" })).total, 0);
        const all = await call(`${type}_search`, { query: "  " });
        assert.equal(all.total, 3);
        const page = await call(`${type}_search`, { offset: 1, limit: 1 });
        assert.deepEqual(page.items, [all.items[1]]);
        assert.equal(page.next_offset, 2);
        assert.equal((await call(`${type}_search`, { offset: 2, limit: 1 })).next_offset, null);
        assert.deepEqual((await call(`${type}_search`, { offset: 99 })).items, []);
        for (const input of [{ offset: -1 }, { offset: 1.5 }, { limit: 0 }, { limit: 201 }, { query: [] }])
            await assert.rejects(async () => await call(`${type}_search`, input));
        assert.deepEqual(Object.keys(tools[`${type}_search`].schema.properties), [
            "query",
            "offset",
            "limit",
            "include_cold",
        ]);
    }
});

test("the five get kinds keep the raw row, full body, original code, and four relation kinds", async (t) => {
    const { store, seed, call } = await fixture(t);
    const goal = await adoptGoal(store, "资产");
    const assetID = await fixtureHost(store, goal, "example.com");
    const original = `正文 ${goal} ` + "原文".repeat(5000);
    for (const type of RECORD_TYPES) {
        const id = await seed(type, "标题", original);
        if (type === "goal") {
            await store.relate({ sourceNodeID: id, kind: "has_host", targetNodeID: assetID, createdBy: by });
        } else {
            await store.linkAssets(id, [assetID], { createdBy: by });
        }
        const before = await store.version();
        const result = await call(`${type}_get`, { node_id: await store.codeOf(id) });
        assert.equal(result.node_id, id);
        assert.deepEqual(result, JSON.parse(JSON.stringify(await store.nodeRecord(id))));
        assert(JSON.stringify(result.detail).includes(original));
        if (type === "goal") {
            assert.equal(result.outgoing[0].target_node_id, assetID);
            assert.equal(result.referenced_by[0].relation_id, result.outgoing[0].relation_id);
        } else {
            assert.equal(result.refs[0].source_node_id, assetID);
            assert.equal(result.incoming[0].relation_id, result.refs[0].relation_id);
        }
        for (const name of ["incoming", "outgoing", "refs", "referenced_by"]) assert(Array.isArray(result[name]));
        assert.equal(await store.version(), before);
        await assert.rejects(
            async () => await call(`${type}_get`, { node_id: type === "goal" ? assetID : goal }),
            /has type|not found/,
        );
    }
});

test("finding and resource stubs are searched by the values in their payload, never by its key names", async (t) => {
    const { store } = await fixture(t);
    const weak = await fixtureFinding(store, { title: "弱口令", summary: "后台使用默认密码", severity: "high" });
    await fixtureFinding(store, { title: "目录遍历", summary: "download 接口读取任意文件", severity: "medium" });
    const jump = await fixtureResource(store, {
        resourceKind: "ssh",
        title: "跳板机",
        address: "10.0.0.5:22",
        username: "root",
        extra: { note: "运维账号" },
    });
    await fixtureResource(store, { resourceKind: "mysql", title: "业务库", address: "10.0.0.9:3306" });
    const found = async (type, query, options) =>
        (await searchRecords(store, type, { query }, options)).items.map((item) => item.node_id);
    for (const key of ["title", "summary", "severity", "category", "ocellus_id", "derivation_reason", "detail"])
        assert.deepEqual(await found("finding", key), [], `finding key ${key}`);
    for (const key of ["address", "username", "kind", "extra", "note", "source"])
        assert.deepEqual(await found("resource", key), [], `resource key ${key}`);
    assert.deepEqual(await found("finding", "默认密码"), [weak]);
    assert.deepEqual(await found("finding", "HIGH"), [weak], "values are matched ignoring case");
    assert.deepEqual(await found("resource", "10.0.0.5"), [jump]);
    assert.deepEqual(await found("resource", "运维账号"), [jump], "values nested in the payload are searched too");
    assert.deepEqual(await found("resource", "root 10.0.0.9", { all: true }), []);
    assert.deepEqual((await found("resource", "root 10.0.0.9")).length, 2, "any word, like the search tools");
});

test("all makes every word a substring hit, where the default lists a record matching any word, most hits first", async (t) => {
    const { store, seed } = await fixture(t);
    const both = await seed("knowledge", "端口 8080 开放", "");
    const one = await seed("knowledge", "端口 22 关闭", "");
    const found = async (query, options) =>
        (await searchRecords(store, "knowledge", { query }, options)).items.map((item) => item.node_id);
    assert.deepEqual(await found("端口 开放"), [both, one]);
    assert.deepEqual(await found("端口 开放", { all: true }), [both]);
    assert.deepEqual(await found("端 8080 放", { all: true }), [both], "each word may be part of a longer word");
    assert.deepEqual(await found("端口 没有", { all: true }), []);
});

test("task dispatch bodies are also full-text searchable", async (t) => {
    const { store, seed, call } = await fixture(t);
    const task = await seed("task", "调查方向", "");
    await store._createDispatch({ taskID: task, role: "assignee", summary: "只出现在派工正文的关键词", createdBy: by });
    assert.equal((await call("task_search", { query: "派工 正文" })).items[0].node_id, task);
});
