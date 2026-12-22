// 数据迁移对已有数据的效果: 迁移文件的 Up 段直接在有旧数据的库上执行.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { freshDatabase, query } from "./pg.js";

const sections = (name) =>
    readFileSync(new URL(`../migrations/${name}`, import.meta.url), "utf8")
        .split(/^-- \+goose Down\b.*$/m)
        .map((sql) => sql.replace(/^-- .*$/gm, ""));
const up = (name) => sections(name)[0];
const down = (name) => sections(name)[1];

test("00010 gives resource stubs the Ocellus resource ID taken from the stub ID, and touches nothing else", async () => {
    const url = await freshDatabase();
    const stub = async (id, type, payload) =>
        await query(
            url,
            "INSERT INTO graph_nodes(workspace_id,node_id,node_type,created_by_kind,created_by_id,payload) VALUES(1,$1,$2,'user','user',$3)",
            [id, type, JSON.stringify(payload)],
        );
    await stub("ocellus:resource:7", "resource", { kind: "ssh", address: "10.0.0.1" });
    await stub("ocellus:resource:12", "resource", { kind: "mysql", ocellus_id: 12 });
    await stub("ocellus:finding:3", "finding", { title: "弱口令" });
    await stub("res-legacy", "resource", { kind: "ssh" });
    const payloads = async () =>
        Object.fromEntries(
            (await query(url, "SELECT node_id,payload FROM graph_nodes ORDER BY node_id")).map((row) => [
                row.node_id,
                row.payload,
            ]),
        );
    const migrate = async () => await query(url, up("00010_resource_stub_ocellus_id.sql"));
    await migrate();
    const expected = {
        "ocellus:resource:7": { kind: "ssh", address: "10.0.0.1", ocellus_id: 7 },
        "ocellus:resource:12": { kind: "mysql", ocellus_id: 12 },
        "ocellus:finding:3": { title: "弱口令" },
        "res-legacy": { kind: "ssh" },
    };
    assert.deepEqual(await payloads(), expected);
    await migrate();
    assert.deepEqual(await payloads(), expected, "再执行一次结果不变");
});

test("00011 leaves remark only on dispatches and goals, which write it, and deleted_at on no table", async () => {
    const url = await freshDatabase();
    const rows = await query(
        url,
        `SELECT table_name,column_name FROM information_schema.columns
         WHERE table_schema=current_schema() AND column_name IN ('remark','deleted_at') ORDER BY table_name,column_name`,
    );
    assert.deepEqual(
        rows.map((row) => `${row.table_name}.${row.column_name}`),
        ["dispatches.remark", "goals.remark"],
    );
});

test("00012 renames knowledge to library in the schema and in stored kinds, keys and payloads, leaves prose alone, and its Down restores every row", async () => {
    const url = await freshDatabase();
    const name = "00012_library.sql";
    await query(url, down(name));
    const node = async (id, type, summary, payload = {}) =>
        await query(
            url,
            `INSERT INTO graph_nodes(workspace_id,node_id,node_type,created_by_kind,created_by_id,summary,detail_ref,payload)
             VALUES(1,$1,$2,'user','user',$3,$4,$5)`,
            [id, type, summary, JSON.stringify({ type, id }), JSON.stringify(payload)],
        );
    await node("k1", "knowledge", "");
    await query(url, "INSERT INTO knowledge(workspace_id,node_id,claim,status) VALUES(1,'k1','knowledge 1','valid')");
    await node("d1", "digest", 'Process records for closed goal "knowledge 2": task 2, knowledge 3, log 1');
    await node("d2", "digest", "Process records for closed goal \u201cg\u201d: knowledge 4");
    const prose = 'the "type": "knowledge" of "knowledge_ids": [1]';
    const events = [
        ["knowledge.created", { claim: prose }],
        ["knowledge.superseded", { old_knowledge_id: "k0", new_knowledge_id: "k1", reason: prose }],
        ["artifacts.recorded", { knowledge_ids: ["k1"], record_type: "knowledge" }],
        ["task.completed", { products: [{ type: "knowledge", id: "k1", text: prose }] }],
        ["node.removed", { removed: [{ id: "t1", type: "task" }], types: { k1: "knowledge", g1: "goal" } }],
        ["node.removed", { removed: [], types: {} }],
    ];
    for (const [index, [kind, payload]] of events.entries()) {
        await query(
            url,
            `INSERT INTO reasoning_queue(workspace_id,queue_id,seq,trigger_kind,payload,created_by_kind,created_by_id)
             VALUES(1,$1,$2,$3,$4,'user','user')`,
            [`q${index}`, index + 1, kind, JSON.stringify(payload)],
        );
        await query(url, "INSERT INTO event_keys(workspace_id,key,seq) VALUES(1,$1,$2)", [
            `${kind}:${index}`,
            index + 1,
        ]);
    }
    await query(
        url,
        "INSERT INTO execution_submissions(workspace_id,submission_id,payload,payload_hash,status) VALUES(1,'s1',$1,'h','succeeded')",
        [
            JSON.stringify({
                knowledge: [{ claim: prose }],
                knowledge_updates: [],
                findings: [{ knowledge_refs: ["k1"] }],
                receipt: { ids: { logs: [], knowledge: ["k1"] }, merged: [{ claim: prose, knowledge_id: "k1" }] },
            }),
        ],
    );
    const rows = async (table) => ({
        nodes: await query(url, "SELECT * FROM graph_nodes ORDER BY node_id"),
        entries: await query(url, `SELECT * FROM ${table}`),
        events: await query(url, "SELECT * FROM reasoning_queue ORDER BY seq"),
        keys: await query(url, "SELECT * FROM event_keys ORDER BY seq"),
        submissions: await query(url, "SELECT * FROM execution_submissions"),
    });
    const before = await rows("knowledge");

    await query(url, up(name));
    const after = await rows("library");
    assert.deepEqual(after.entries, before.entries);
    assert.deepEqual(
        after.nodes.map((row) => [row.node_type, row.detail_ref.type, row.summary, row.version]),
        [
            ["digest", "digest", 'Process records for closed goal "knowledge 2": task 2, library 3, log 1', 1],
            ["digest", "digest", "Process records for closed goal \u201cg\u201d: library 4", 1],
            ["library", "library", "knowledge 1", before.nodes[2].version],
        ],
    );
    assert.deepEqual(
        after.events.map((row) => [row.trigger_kind, row.payload]),
        [
            ["library.created", { claim: prose }],
            ["library.superseded", { old_library_id: "k0", new_library_id: "k1", reason: prose }],
            ["artifacts.recorded", { library_ids: ["k1"], record_type: "library" }],
            ["task.completed", { products: [{ type: "library", id: "k1", text: prose }] }],
            ["node.removed", { removed: [{ id: "t1", type: "task" }], types: { k1: "library", g1: "goal" } }],
            ["node.removed", { removed: [], types: {} }],
        ],
    );
    assert.deepEqual(
        after.keys.map((row) => row.key),
        after.events.map((row, index) => `${row.trigger_kind}:${index}`),
    );
    assert.deepEqual(after.submissions[0].payload, {
        library: [{ claim: prose }],
        library_updates: [],
        findings: [{ library_refs: ["k1"] }],
        receipt: { ids: { logs: [], library: ["k1"] }, merged: [{ claim: prose, library_id: "k1" }] },
    });
    const named = await query(
        url,
        // Definitions are read only for this schema's constraints: other tests drop theirs meanwhile
        `WITH own AS MATERIALIZED (SELECT oid,conname FROM pg_constraint WHERE connamespace=current_schema()::regnamespace)
         SELECT conname AS name FROM own WHERE conname LIKE '%knowledge%' OR pg_get_constraintdef(oid) LIKE '%knowledge%'
         UNION ALL SELECT relname FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND relname LIKE '%knowledge%'
         UNION ALL SELECT tgname FROM pg_trigger JOIN pg_class c ON c.oid=tgrelid WHERE c.relnamespace=current_schema()::regnamespace AND tgname LIKE '%knowledge%'
         UNION ALL SELECT proname FROM pg_proc WHERE pronamespace=current_schema()::regnamespace AND prosrc LIKE '%knowledge%'`,
    );
    assert.deepEqual(named, [], "no table, sequence, constraint, trigger or function keeps the old name");

    await query(url, down(name));
    assert.deepEqual(await rows("knowledge"), before);
});
