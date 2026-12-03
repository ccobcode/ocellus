import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { RELATION_RULES } from "../src/graph-contract.js";
import { createGoal } from "./fixtures.js";
import { freshStore } from "./pg.js";

const SRC = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "src");
const WRITE = /\b(INSERT\s+(OR\s+\w+\s+)?INTO|UPDATE\s+["\w${}()]+\s+SET|DELETE\s+FROM|REPLACE\s+INTO)\b|\._run\(/;

const files = (dir) =>
    readdirSync(dir, { withFileTypes: true }).flatMap((entry) =>
        entry.isDirectory() ? files(path.join(dir, entry.name)) : [path.join(dir, entry.name)],
    );

test("database writes happen only in the write layer (store-write.js) and migrations", () => {
    const offenders = files(SRC)
        .filter((file) => file.endsWith(".js") && !file.includes(`${path.sep}migrations${path.sep}`))
        .filter((file) => path.basename(file) !== "store-write.js")
        .flatMap((file) =>
            readFileSync(file, "utf8")
                .split("\n")
                .map((line, index) => ({ line, at: `${path.relative(SRC, file)}:${index + 1}` }))
                .filter(({ line }) => WRITE.test(line))
                .map(({ at, line }) => `${at}  ${line.trim()}`),
        );
    assert.deepEqual(offenders, []);
});

test("graph tables change only through create / relate / unrelate / remove", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    await assert.rejects(
        async () => await store.put("relations", { relation_id: "x" }),
        /created with create or relate/,
    );
    await assert.rejects(
        async () => await store.drop("knowledge", { node_id: "x" }),
        /deleted with unrelate or remove/,
    );
    await assert.rejects(
        async () => await store.drop("graph_nodes", { node_id: "x" }),
        /deleted with unrelate or remove/,
    );
});

test("where object: equality, null as IS NULL, arrays as IN, comparisons", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    for (const [label, sequence] of [
        ["a", 1],
        ["b", 2],
        ["c", 3],
    ])
        await store.put("planners", { label, sequence });
    assert.equal(await store.patch("planners", { label: ["a", "b"] }, { last_error: "x" }), 2);
    assert.equal(await store.patch("planners", { session_id: null, sequence: { gte: 3 } }, { last_error: "y" }), 1);
    assert.equal(await store.patch("planners", { label: [] }, { last_error: "z" }), 0);
    assert.equal(await store.drop("planners", { last_error: { not: "x" } }), 1);
    assert.deepEqual(
        (await store._all("SELECT label,last_error FROM planners WHERE workspace_id=$ws ORDER BY label")).map(
            (row) => ({ ...row }),
        ),
        [
            { label: "a", last_error: "x" },
            { label: "b", last_error: "x" },
        ],
    );
    assert.equal(await store.put("planners", { label: "a", sequence: 9 }, { conflict: "ignore" }), 0);
    await store.put(
        "planners",
        { label: "a", sequence: 9 },
        { conflict: { on: ["team_id", "label"], set: ["sequence"] } },
    );
    assert.equal((await store._get("SELECT sequence FROM planners WHERE workspace_id=$ws AND label='a'")).sequence, 9);
});

test("no-op writes keep version and skip cold refresh: a patch matching no row, a same-value update or upsert, a deduplicated emit and an existing relation change nothing", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    await store.put("planners", { label: "a", sequence: 1 });
    const by = { kind: "user", id: "user" };
    const goal = await createGoal(store, "goal");
    const knowledge = await store.createKnowledge({ claim: "claim", createdBy: by });
    const hypothesis = await store.createHypothesis({
        claim: "h",
        createdBy: { kind: "session", id: 1, role: "planner" },
    });
    await store.relate({ sourceNodeID: knowledge, kind: "verifies", targetNodeID: hypothesis, createdBy: by });
    await store.emit("resource.changed", null, "resource.changed:x", { content: "x" });
    const node = (await store.nodeByID(knowledge)).version;
    const version = await store.version();
    const writes = store.writes;
    assert.equal(await store.patch("planners", { label: "missing" }, { last_error: "x" }), 0);
    assert.equal(await store.patch("planners", { label: "a" }, { sequence: 1 }), 0);
    assert.equal(await store.update(knowledge, { claim: "claim", updated_at: 99 }), 0);
    assert.equal(
        await store.put(
            "planners",
            { label: "a", sequence: 1 },
            { conflict: { on: ["team_id", "label"], set: ["sequence"] } },
        ),
        0,
    );
    assert.equal(await store.emit("resource.changed", null, "resource.changed:x", { content: "x" }), false);
    assert.equal(
        await store.relate({ sourceNodeID: knowledge, kind: "verifies", targetNodeID: hypothesis, createdBy: by }),
        false,
    );
    assert.equal(await store.update(goal, { title: "goal" }), 0);
    assert.equal(store.writes, writes);
    assert.equal(await store.version(), version);
    assert.equal((await store.nodeByID(knowledge)).version, node);
    assert.equal(await store.patch("planners", { label: "a" }, { sequence: 2 }), 1);
    assert.equal(store.writes, writes + 1, "a real change counts once");
});

test("triggers only update derived graph columns: no trigger inserts rows or writes relations; each trigger function writes only UPDATE graph_nodes", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const { rows: triggers } = await store.db.query(
        `SELECT t.tgname AS name,p.proname AS fn,p.prosrc AS body FROM pg_trigger t
         JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace JOIN pg_proc p ON p.oid=t.tgfoid
         WHERE n.nspname=current_schema() AND NOT t.tgisinternal`,
    );
    assert(triggers.length >= 8);
    for (const { name, body } of triggers) {
        assert.equal(body.match(/\bUPDATE graph_nodes\s+SET\b/g)?.length, 1, name);
        assert.doesNotMatch(body, /\bINSERT\s+INTO\b|\bDELETE\s+FROM\b|\bUPDATE\s+(?!graph_nodes\b)\w+/i, name);
    }
});

test("serves is gone from the relation contract, the schema and the panel", async (t) => {
    assert.equal(RELATION_RULES.serves, undefined);
    const store = await freshStore();
    t.after(async () => await store.close());
    const { rows } = await store.db.query(
        "SELECT string_agg(pg_get_constraintdef(oid), ' ') AS sql FROM pg_constraint WHERE conrelid='relations'::regclass",
    );
    assert.doesNotMatch(rows[0].sql, /serves/);
    const WEB = path.join(SRC, "..", "web", "motive");
    const offenders = [...files(SRC), ...files(WEB)]
        .filter((file) => /\.(js|jsx)$/.test(file) && !file.includes(`${path.sep}migrations${path.sep}`))
        .filter((file) => /["'.]serves["']/.test(readFileSync(file, "utf8")));
    assert.deepEqual(offenders, []);
});

test("store mixins do not collide; store-read calls no write primitive", async () => {
    const mixins = {
        "store-write": (await import("../src/store-write.js")).writeMethods,
        "store-read": (await import("../src/store-read.js")).readMethods,
        "store-events": (await import("../src/store-events.js")).eventMethods,
        "store-goals": (await import("../src/store-goals.js")).goalMethods,
        "store-tasks": (await import("../src/store-tasks.js")).taskMethods,
        "store-records": (await import("../src/store-records.js")).recordMethods,
    };
    const { Store } = await import("../src/store.js");
    const owner = new Map();
    const collisions = [];
    const core = readFileSync(path.join(SRC, "store.js"), "utf8").match(/^ {4}([A-Za-z_$][\w$]*)\(.*\{$/gm) ?? [];
    for (const name of core.map((line) => line.trim().split("(")[0])) owner.set(name, "store");
    for (const [file, methods] of Object.entries(mixins))
        for (const name of Object.keys(methods)) {
            if (owner.has(name)) collisions.push(`${name}: ${owner.get(name)} and ${file}`);
            owner.set(name, file);
            assert.equal(Store.prototype[name], methods[name], `${name} is mixed into Store`);
        }
    assert.deepEqual(collisions, []);
    const read = readFileSync(path.join(SRC, "store-read.js"), "utf8");
    assert.deepEqual(
        read.match(
            /this\.(put|patch|drop|create|update|relate|unrelate|revalue|remove|emit|_appendEvent|_run|_createNode|_assignCode|_transaction)\(/g,
        ) ?? [],
        [],
    );
});
