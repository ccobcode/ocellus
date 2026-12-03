import assert from "node:assert/strict";
import test from "node:test";
import { open } from "../src/db.js";
import { adoptGoal, fixtureAsset, fixtureResource, fixtureFinding, fixtureHost } from "./fixtures.js";
import { nodeGetTool } from "../src/tools/nodes.js";
import { startPlugin } from "./host.js";
import { freshStore } from "./pg.js";

test("node_get keeps the raw row, the matching table's detail or stub payload, and related relations; short codes do not rewrite the returned original", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    await store.addPlanner();
    await store.reconcileSessions([{ label: "planner", session_id: 10 }]);
    const by = { kind: "session", id: 10, role: "planner" };
    const goal = await adoptGoal(store, "原始目标");
    const task = await store._createTask({
        subject: "原始任务",
        action: "读取原文",
        reason: "核对数据",
        goalID: goal,
        createdBy: by,
    });
    const knowledge = await store.createKnowledge({
        claim: `${goal}\n${"原文".repeat(6000)}`,
        createdBy: { kind: "user", id: "user" },
    });
    const hypothesis = await store.createHypothesis({ claim: "待验证的判断", refuteIf: "反例", createdBy: by });
    const resource = await fixtureResource(store, {
        resourceKind: "ssh",
        title: "test resource",
        username: "root",
        address: "10.0.0.1:22",
    });
    const finding = await fixtureFinding(store, {
        title: "test finding",
        summary: "finding summary",
        basisKnowledgeIDs: [knowledge],
    });
    const host = await fixtureHost(store, goal, "api.example.test", {
        assets: [{ id: 7, kind: "site", label: "api.example.test:443", port: 443, protocol: "https" }],
    });
    const asset = await fixtureAsset(store, host, { asset_id: 7, host: "api.example.test", port: 443 });
    const dispatch = await store._createDispatch({
        taskID: task,
        role: "assignee",
        summary: "任务原文",
        createdBy: by,
    });
    const submission = await store.createSubmission({
        submission_id: "submission-original",
        dispatch_id: dispatch,
        status: "running",
        payload: {},
        payload_hash: "hash",
        created_at: 1,
    });
    const tool = nodeGetTool({ for: () => store });
    const before = await store.version();
    for (const [id, table, key = "node_id"] of [
        [goal, "goals"],
        [task, "tasks"],
        [knowledge, "knowledge"],
        [hypothesis, "hypotheses"],
    ]) {
        const expected = JSON.parse(
            JSON.stringify({
                ...(await store._get("SELECT * FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", id)),
                detail: await store._get(`SELECT * FROM ${table} WHERE workspace_id=$ws AND ${key}=?`, id),
            }),
        );
        const byID = JSON.parse(await tool.call({}, { node_id: id }, { workspace_id: 1 }));
        const byCode = JSON.parse(
            await tool.call({}, { node_id: `${expected.node_type}:${await store.codeOf(id)}` }, { workspace_id: 1 }),
        );
        const { incoming, outgoing, refs, referenced_by, ...raw } = byID;
        assert.deepEqual(raw, expected);
        for (const rows of [incoming, outgoing, refs, referenced_by]) assert(Array.isArray(rows));
        assert.deepEqual(byCode, byID);
        assert.equal("incoming" in byID, true);
        assert.equal("nodeID" in byID, false);
    }
    for (const stubID of [resource, finding, host, asset]) {
        const row = await store._get("SELECT * FROM graph_nodes WHERE workspace_id=$ws AND node_id=?", stubID);
        const byID = JSON.parse(await tool.call({}, { node_id: stubID }, { workspace_id: 1 }));
        const byCode = JSON.parse(
            await tool.call({}, { node_id: `${row.node_type}:${await store.codeOf(stubID)}` }, { workspace_id: 1 }),
        );
        assert.deepEqual(byCode, byID);
        assert.equal(byID.node_id, stubID);
        assert.deepEqual(byID.detail, row.payload);
    }
    assert.equal((await store.nodeRecord(resource)).detail.password, undefined);
    assert.equal(typeof (await store.nodeRecord(task)).detail.spec, "object");
    assert.equal((await store.nodeRecord(knowledge)).detail.checked, undefined);
    assert.equal(await store.nodeRecord(dispatch), null);
    assert.equal(await store.nodeRecord(submission), null);
    await assert.rejects(tool.call({}, { node_id: dispatch }, { workspace_id: 1 }), /not found/);
    await assert.rejects(tool.call({}, { node_id: submission }, { workspace_id: 1 }), /not found/);
    assert.equal(await store.version(), before);
    await assert.rejects(tool.call({}, { node_id: "n999" }, { workspace_id: 1 }), /Node n999 not found/);
});

test("node_get rejects operational session ids without calling the host or mutating the database", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const tool = nodeGetTool({ for: () => store });
    const before = await store.version();
    const calls = [];
    await assert.rejects(
        tool.call(
            {
                call: async (name, input) => {
                    calls.push([name, input]);
                    return null;
                },
            },
            { node_id: "session:71" },
            { workspace_id: 1 },
        ),
        /Node session:71 not found/,
    );
    assert.deepEqual(calls, []);
    assert.equal(await store.nodeRecord("session:71"), null);
    assert.equal(await store.version(), before);
});

test("node_get is registered as a read-only tool for all roles; the runtime does not turn stored IDs into short codes", async (t) => {
    let id;
    const plugin = await startPlugin(t, {
        async setup(_dir, db) {
            const store = await open(db, 1);
            id = await adoptGoal(store, "原始读取");
            await store.close();
        },
    });
    const manifest = await plugin.request("plugin.manifest");
    const tool = manifest.agent.tools.find((item) => item.name === "node_get");
    assert.equal(tool.readOnly, true);
    assert.deepEqual(tool.schema.required, ["node_id"]);
    assert.ok(manifest.agent.roles.every((role) => role.tools.includes("motive__node_get")));
    const result = await plugin.request("tool.call", {
        name: "node_get",
        input: { node_id: "goal:g1" },
        env: { workspace_id: 1 },
    });
    const value = JSON.parse(result.output);
    assert.equal(value.node_id, id);
    assert.equal(value.summary, "原始读取");
    assert.equal(value.node_type, "goal");
});
