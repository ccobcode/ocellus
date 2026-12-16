import test from "node:test";
import assert from "node:assert/strict";
import { adoptGoal, fixtureHost } from "./fixtures.js";
import { forModel } from "../src/codes.js";
import { readTools } from "../src/tools/read.js";
import { RECORD_TYPES } from "../src/record-query.js";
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

test("the five reasoning search kinds share any-keyword search ranked by hits, empty keywords, and stable paging", async (t) => {
    const { store, seed, call, tools } = await fixture(t);
    assert.deepEqual(RECORD_TYPES, ["goal", "knowledge", "log", "hypothesis", "task"]);
    for (const type of RECORD_TYPES) {
        const id = await seed(type, "ÄLPHA 标题", "正文 Beta %_keyword");
        await seed(type, "另一个标题", "Beta");
        await seed(type, "第三条", "其他内容");
        const match = await call(`${type}_search`, { keywords: " älpha   Beta\t%_keyword " });
        assert.equal(match.total, 2, type);
        assert.equal(match.items[0].node_id, id, type);
        assert.equal(match.items[0].code, await store.codeOf(id));
        const upper = await call(`${type}_search`, { keywords: "ÄLPHA BETA %_KEYWORD" });
        assert.deepEqual(
            upper.items.map((item) => item.node_id),
            match.items.map((item) => item.node_id),
            type,
        );
        assert.deepEqual(
            (await call(`${type}_search`, { keywords: "älpha missing" })).items.map((item) => item.node_id),
            [id],
        );
        assert.equal((await call(`${type}_search`, { keywords: "missing absent" })).total, 0);
        const all = await call(`${type}_search`, { keywords: "  " });
        assert.equal(all.total, 3);
        const page = await call(`${type}_search`, { offset: 1, limit: 1 });
        assert.deepEqual(page.items, [all.items[1]]);
        assert.equal(page.next_offset, 2);
        assert.equal((await call(`${type}_search`, { offset: 2, limit: 1 })).next_offset, null);
        assert.deepEqual((await call(`${type}_search`, { offset: 99 })).items, []);
        for (const input of [{ offset: -1 }, { offset: 1.5 }, { limit: 0 }, { limit: 201 }, { keywords: [] }])
            await assert.rejects(async () => await call(`${type}_search`, input));
        assert.deepEqual(Object.keys(tools[`${type}_search`].schema.properties), [
            "keywords",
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

test("task dispatch bodies are also full-text searchable", async (t) => {
    const { store, seed, call } = await fixture(t);
    const task = await seed("task", "调查方向", "");
    await store._createDispatch({ taskID: task, role: "assignee", summary: "只出现在派工正文的关键词", createdBy: by });
    assert.equal((await call("task_search", { keywords: "派工 正文" })).items[0].node_id, task);
});
