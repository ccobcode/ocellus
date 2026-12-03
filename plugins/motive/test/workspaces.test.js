import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { scopeProblems } from "../src/store-scope.js";
import { buildGraphData } from "../src/api.js";
import { eventPage } from "../src/events.js";
import { searchRecords } from "../src/record-query.js";
import { forModel } from "../src/codes.js";
import { executionTools } from "../src/tools/execution.js";
import { planningTools } from "../src/tools/planning.js";
import { readTools } from "../src/tools/read.js";
import { createGoal, fixtureResource, fixtureFinding, fixtureHost } from "./fixtures.js";
import { freshStores, writeMark } from "./pg.js";

const SRC = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "src");
const TABLES = new Set(["graph_nodes", "relations", "knowledge"]);

test("scope check: every reference to a workspace table needs its own workspace_id=$ws (left joins in ON), inserts write workspace_id; string literals and other tables do not count", () => {
    const ok = (sql) => assert.deepEqual(scopeProblems(sql, TABLES), [], sql);
    const bad = (sql, pattern) => assert.match(scopeProblems(sql, TABLES).join("; "), pattern, sql);
    ok("SELECT * FROM graph_nodes WHERE workspace_id=$ws AND node_id=?");
    ok("SELECT 1 FROM information_schema.tables WHERE table_name='graph_nodes'");
    ok("SELECT value FROM jsonb_array_elements_text(?::jsonb) value WHERE value='FROM knowledge'");
    ok(
        "SELECT r.* FROM relations r JOIN graph_nodes n ON n.workspace_id=$ws AND n.node_id=r.source_node_id WHERE r.workspace_id=$ws",
    );
    ok(
        'INSERT INTO "knowledge"("workspace_id","node_id") VALUES($ws,?) ON CONFLICT("workspace_id","node_id") DO NOTHING',
    );
    ok(
        "DELETE FROM relations WHERE workspace_id=$ws AND EXISTS (SELECT 1 FROM relations o WHERE o.workspace_id=$ws AND o.source_node_id=relations.source_node_id)",
    );
    ok(
        "UPDATE graph_nodes SET cold=1 WHERE workspace_id=$ws AND node_id IN (SELECT target_node_id FROM relations WHERE workspace_id=$ws)",
    );
    bad("SELECT * FROM graph_nodes WHERE node_id=?", /workspace_id=\$ws is missing for graph_nodes/);
    bad(
        "SELECT r.* FROM relations r LEFT JOIN graph_nodes n ON n.node_id=r.source_node_id WHERE r.workspace_id=$ws",
        /n\.workspace_id=\$ws is missing/,
    );
    bad(
        "SELECT * FROM relations r WHERE r.workspace_id=$ws AND EXISTS (SELECT 1 FROM relations r WHERE r.kind='x')",
        /r\.workspace_id=\$ws is missing/,
    );
    bad("SELECT * FROM knowledge k, graph_nodes n WHERE k.workspace_id=$ws", /knowledge is joined with a comma/);
    bad("INSERT INTO knowledge(node_id) VALUES(?)", /the columns inserted into knowledge lack workspace_id/);
    bad("UPDATE knowledge SET claim=? WHERE node_id=?", /workspace_id=\$ws is missing for knowledge/);
});

test("every SQL text in the source is scoped to the workspace (the Store also refuses to prepare unscoped SQL); only template-edit.js reads across workspaces", async () => {
    const files = (dir) =>
        readdirSync(dir, { withFileTypes: true }).flatMap((entry) =>
            entry.isDirectory() ? files(path.join(dir, entry.name)) : [path.join(dir, entry.name)],
        );
    const stores = await freshStores();
    const tables = stores.for(1).db.tables;
    await stores.close();
    const offenders = files(SRC)
        .filter((file) => file.endsWith(".js") && !file.includes(`${path.sep}migrations${path.sep}`))
        .filter((file) => path.basename(file) !== "template-edit.js")
        .flatMap((file) => {
            const source = readFileSync(file, "utf8");
            return [...source.matchAll(/"((?:[^"\\\n]|\\.)*)"|`((?:[^`\\]|\\.)*)`/gs)]
                .map((match) => ({ match, sql: (match[1] ?? match[2]).replace(/\$\{[^}]*\}/g, "") }))
                .filter(({ sql }) => /\b(SELECT|INSERT|UPDATE|DELETE)\b/.test(sql))
                .filter(({ sql }) => scopeProblems(sql, tables).length)
                .map(({ match }) => `${path.relative(SRC, file)}:${source.slice(0, match.index).split("\n").length}`);
        });
    assert.deepEqual(offenders, []);
    const store = (await freshStores()).for(1);
    await assert.rejects(
        async () => await store._get("SELECT * FROM graph_nodes"),
        /SQL is not scoped to the workspace/,
    );
    await store.close();
});

function toolsOf(stores) {
    const tools = Object.fromEntries(
        forModel(stores, [...executionTools(stores), ...planningTools(stores), ...readTools(stores)]).map((tool) => [
            tool.name,
            tool,
        ]),
    );
    return async (env, name, input) => {
        const output = await tools[name].call(
            {},
            input,
            typeof env === "number" ? { workspace_id: env, session_id: 99 } : env,
        );
        const text = typeof output === "string" ? output : output.output;
        return text.startsWith("{") ? JSON.parse(text) : text;
    };
}

async function sessionsOf(store, workspaceID, goalID) {
    await store.addPlanner();
    await store.reconcileSessions([{ label: "planner", session_id: 10 }]);
    const { dispatchID } = await store.createTaskWithDispatch({
        goalID,
        subject: "核对",
        action: "核对",
        reason: "核对",
        role: "assignee",
        spec: { role: "assignee" },
        summary: "核对",
        createdBy: { kind: "session", id: 10, role: "planner" },
    });
    const key = (await store.dispatchByID(dispatchID)).label;
    await store.startRun(dispatchID);
    await store.reconcileSessions([{ label: key, session_id: 40 }]);
    const env = (label, sessionID) => ({
        workspace_id: workspaceID,
        session_id: sessionID,
        automator: "motive:automator",
        label,
    });
    return { planner: env("planner", 10), executor: env(key, 40), dispatchLabel: key };
}

test("two workspaces in one database: the same short codes, session ids, Ocellus stub ids and dedupe keys coexist; each reads only its own rows; a write in one leaves the other's version alone", async (t) => {
    const stores = await freshStores();
    t.after(async () => await stores.close());
    const call = toolsOf(stores);
    const [a, b] = [stores.for(1), stores.for(2)];
    const fill = async (store, workspaceID, word) => {
        const goalID = await createGoal(store, {
            node_id: "ocellus:goal:1",
            event_key: "goal.created:1",
            title: `${word}的目标`,
            remark: "- 甲",
        });
        const { planner, executor, dispatchLabel } = await sessionsOf(store, workspaceID, goalID);
        const log = await call(executor, "log_create", { quote: `${word} 的原文` });
        const knowledge = await call(executor, "knowledge_create", {
            claim: `${word} 在线`,
            log_refs: log.ids.logs,
        });
        await fixtureFinding(store, {
            node_id: "ocellus:finding:1",
            title: `${word} 对外开放`,
            basisKnowledgeIDs: knowledge.ids.knowledge,
            sessionID: 40,
            taskLabel: dispatchLabel,
        });
        await call(planner, "hypothesis_create", {
            claim: `${word} 是测试环境`,
            knowledge_refs: knowledge.ids.knowledge,
        });
        await fixtureResource(store, {
            node_id: "ocellus:resource:1",
            type: "ssh",
            title: `${word} 账号`,
            sessionID: 40,
            taskLabel: dispatchLabel,
        });
        await fixtureHost(store, goalID, "shared.test", { node_id: "ocellus:host:1" });
        return { goalID, knowledgeID: await store.refOf(knowledge.ids.knowledge[0]) };
    };
    const { goalID: ga, knowledgeID: ka } = await fill(a, 1, "甲方");
    const { goalID: gb, knowledgeID: kb } = await fill(b, 2, "乙方");

    assert.deepEqual([await a.codeOf(ka), await b.codeOf(kb)], ["n1", "n1"]);
    assert.deepEqual([await a.refOf("n1"), await b.refOf("n1")], [ka, kb]);
    assert.equal(ga, gb);
    assert.deepEqual(await Array.fromAsync([a, b], async (store) => (await store.hosts()).map((host) => host.host)), [
        ["shared.test"],
        ["shared.test"],
    ]);
    assert.deepEqual(
        await Array.fromAsync([a, b], async (store) => (await store.knowledge()).map((item) => item.claim)),
        [["甲方 在线"], ["乙方 在线"]],
    );
    assert.deepEqual(await Array.fromAsync([a, b], async (store) => (await store.goals()).map((goal) => goal.text)), [
        ["甲方的目标"],
        ["乙方的目标"],
    ]);
    assert.equal(await a.nodeByID(kb), null);
    assert.equal(await b.knowledgeByID(ka), null);
    await assert.rejects(call(1, "knowledge_get", { node_id: kb }), /knowledge \S+ not found/);
    assert.deepEqual(
        (await call(2, "knowledge_search", { keywords: "" })).items.map((item) => item.title),
        ["乙方 在线"],
    );
    for (const [store, own] of [
        [a, "甲方"],
        [b, "乙方"],
    ]) {
        const graph = await buildGraphData(store, store.workspaceID, 1000);
        assert.ok(graph.nodes.length > 0);
        assert.ok(
            graph.nodes.every((node) => !String(node.title ?? "").includes(own === "甲方" ? "乙方" : "甲方")),
            "图里只有本工作空间的节点",
        );
        for (const type of ["knowledge", "finding", "hypothesis", "resource", "log"])
            assert.equal((await searchRecords(store, type, { include_cold: true })).total, 1, type);
    }
    assert.deepEqual(
        (await eventPage(a, { limit: 100 })).events.map((event) => event.seq),
        (await eventPage(b, { limit: 100 })).events.map((event) => event.seq),
        "事件序号各自从 1 起",
    );
    assert.deepEqual(
        await Array.fromAsync(
            [a, b],
            async (store) =>
                (await store.events({ after: 0 })).filter((item) => item.triggerKind === "goal.created").length,
        ),
        [1, 1],
    );
    await a.createSubmission({
        submission_id: "sub-shared",
        session_id: 41,
        status: "running",
        payload: {},
        payload_hash: "h41",
        created_at: 1,
    });
    await b.createSubmission({
        submission_id: "sub-shared",
        session_id: 41,
        status: "running",
        payload: {},
        payload_hash: "h41",
        created_at: 1,
    });
    assert.equal(await a.forgetSession(41), 1);
    assert.equal(await a.submissionByID("sub-shared"), null);
    assert.ok(await b.submissionByID("sub-shared"));

    const version = await b.version();
    await a.createKnowledge({ claim: "只在甲方", createdBy: { kind: "user", id: "user" } });
    assert.equal(await b.version(), version);
    assert.equal((await b.knowledge()).length, 1);
    await a.removeNodes({
        nodeIDs: [(await a.hypotheses())[0].nodeID],
        reason: "清理",
        createdBy: { kind: "user", id: "user" },
    });
    assert.deepEqual(
        await Array.fromAsync([a, b], async (store) => (await store.hypotheses()).map((item) => item.claim)),
        [[], ["乙方 是测试环境"]],
    );
});

test("a workspace that never used Motive reads empty everywhere and gets no rows; deleting a workspace removes only its rows in one transaction and later requests in this process are refused", async (t) => {
    const stores = await freshStores();
    t.after(async () => await stores.close());
    const used = stores.for(1);
    await createGoal(used, { title: "用过的", remark: "- 甲" });
    await used.createKnowledge({ claim: "已有的知识库", createdBy: { kind: "user", id: "user" } });
    const { db } = used;
    const rows = async (workspaceID) => {
        let sum = 0;
        for (const table of db.tables)
            sum += (await db.query(`SELECT COUNT(*) n FROM "${table}" WHERE workspace_id=$1`, [workspaceID])).rows[0].n;
        return sum;
    };
    const changes = async () => await writeMark(db);

    const before = await changes();
    const unused = stores.for(3);
    assert.deepEqual(
        [
            await unused.goals(),
            await unused.knowledge(),
            await unused.tasks(),
            await unused.events({ after: 0 }),
            await unused.nodeIdentities(),
        ],
        [[], [], [], [], []],
    );
    assert.equal(await unused.templateID(), "cyber-proactive");
    assert.equal(await unused.chosenTemplateID(), null);
    assert.equal((await buildGraphData(unused, 3, 100)).nodes.length, 0);
    assert.equal((await eventPage(unused, { limit: 10 })).events.length, 0);
    assert.deepEqual([await changes(), await rows(3)], [before, 0], "读不写库");

    const kept = await rows(1);
    const other = stores.for(2);
    await createGoal(other, { title: "要删的" });
    assert.ok((await rows(2)) > 0);
    assert.ok((await stores.drop(2)) > 0);
    assert.deepEqual([await rows(2), await rows(1)], [0, kept]);
    assert.throws(() => stores.for(2), /Workspace 2 has been deleted/);
    await assert.rejects(
        async () => await other.goals(),
        /Workspace 2 has been deleted/,
        "在途的调用手里的 Store 不再读写",
    );
    assert.equal(stores.existing(2), null);
    assert.equal(await stores.drop(3), 0, "没用过的工作空间删了什么都没有");
});
