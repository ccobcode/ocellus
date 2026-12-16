// 数据迁移对已有数据的效果: 迁移文件的 Up 段直接在有旧数据的库上执行.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { freshDatabase, query } from "./pg.js";

const up = (name) =>
    readFileSync(new URL(`../migrations/${name}`, import.meta.url), "utf8")
        .split(/^-- \+goose Down\b.*$/m)[0]
        .replace(/^-- .*$/gm, "");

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
