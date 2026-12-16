import { REF_PATTERN, CODE_LETTERS } from "../src/codes.js";
import test from "node:test";
import assert from "node:assert/strict";
import { open } from "../src/db.js";
import { startPlugin } from "./host.js";
import { adoptGoal, fixtureAsset, fixtureResource, fixtureFinding, fixtureHost, rowsOf } from "./fixtures.js";
import { NODE_TYPES } from "../src/graph-contract.js";

const USER = { kind: "user", id: "user" };
const LONG = `${"很长的说法".repeat(10)}结尾`;

/** 工作空间 7 里三条知识库 (按写入先后): 有效已核对, 无效 (带一条日志), 有效未核对 (说法很长); 在插件读它之前写好. */
async function seed(file) {
    const store = await open(file, 7);
    try {
        const verified = await store.createKnowledge({ claim: "端口 8080 对外开放", createdBy: USER });
        const log = await store.createLog({
            kind: "note",
            summary: "扫描",
            body: "日志正文 nginx/1.18",
            createdBy: USER,
        });
        const refuted = await store.createKnowledge({
            claim: "服务用的是\n  Nginx 1.18",
            status: "invalid",
            createdBy: USER,
            references: [{ kind: "log", id: log, role: "basis" }],
        });
        const declared = await store.createKnowledge({ claim: LONG, createdBy: USER });
        return { verified, refuted, declared, log };
    } finally {
        await store.close();
    }
}

test("knowledge entry @ references: the manifest declares knowledge, clicking opens node details; search matches the statement, newest first, honoring limit; resolve reads a list of keys, giving only statement and status and leaving out the unreadable", async (t) => {
    const plugin = await startPlugin(t);
    const ids = await seed(plugin.db);
    const manifest = await plugin.request("plugin.manifest");
    assert.deepEqual(manifest.agent.mentions[0], {
        kind: "goal",
        label: { en: "Goal", "zh-CN": "目标" },
        view: "node",
    });
    assert.deepEqual(manifest.agent.mentions[1], {
        kind: "knowledge",
        label: { en: "Knowledge", "zh-CN": "知识库" },
        view: "node",
    });
    assert.ok(manifest.window.views.some((view) => view.key === "node"));

    const search = (params) =>
        plugin.request("mention.search", { kind: "knowledge", query: "", limit: 8, workspace_id: 7, ...params });
    const resolveAll = (keys, workspaceID = 7) =>
        plugin.request("mention.resolve", { kind: "knowledge", keys, workspace_id: workspaceID });
    const resolve = async (key, workspaceID = 7) => (await resolveAll([key], workspaceID)).entries[key];

    assert.deepEqual((await search()).items, [
        { key: ids.declared, label: `${[...LONG].slice(0, 40).join("")}…`, hint: "有效" },
        { key: ids.refuted, label: "服务用的是 Nginx 1.18", hint: "无效" },
        { key: ids.verified, label: "端口 8080 对外开放", hint: "有效" },
    ]);
    const keys = async (params) => (await search(params)).items.map((item) => item.key);
    assert.deepEqual(await keys({ limit: 2 }), [ids.declared, ids.refuted]);
    assert.deepEqual(await keys({ query: "NGINX" }), [ids.refuted]);
    assert.deepEqual(await keys({ query: "8080" }), [ids.verified]);
    assert.deepEqual(await keys({ query: "没有这句" }), []);
    assert.deepEqual(await keys({ query: "nginx 1.18" }), [ids.refuted], "every word is a substring match");
    assert.deepEqual(await keys({ query: "nginx 8080" }), [], "a mention narrows as words are typed, no word may miss");

    const refuted = await resolve(ids.refuted);
    assert.deepEqual(refuted, {
        label: "服务用的是 Nginx 1.18",
        hint: "无效",
        meta: { status: "invalid" },
        content: "Claim: 服务用的是\n  Nginx 1.18\nStatus: Invalid",
    });
    assert.equal((await resolve(ids.verified)).meta.status, "valid");

    const graph = await plugin.request("http.handle", {
        route: "graph",
        method: "GET",
        path_values: { id: "7" },
        query: { limit: "2000" },
    });
    const node = graph.body.data.nodes.find((item) => item.id === ids.refuted);
    assert.equal(node?.kind, "knowledge");

    assert.deepEqual(Object.keys((await resolveAll([ids.verified, "nope", ids.log, ids.refuted])).entries), [
        ids.verified,
        ids.refuted,
    ]);
    assert.deepEqual(await resolveAll([ids.verified], 8), { entries: {} });
    assert.deepEqual(await search({ workspace_id: 8 }), { items: [] });
    assert.equal(await rowsOf(plugin.db, 8), 0);
    await assert.rejects(search({ kind: "unknown" }), /Unknown reference kind unknown/);
});

test("code @ references (D8): the manifest declares ref and pattern; knowledge entries and logs read by short code, node details open by short code; unrecognized ones error", async (t) => {
    const plugin = await startPlugin(t);
    const ids = await seed(plugin.db);
    const manifest = await plugin.request("plugin.manifest");
    const ref = manifest.agent.mentions.find((item) => item.kind === "ref");
    assert.deepEqual(ref, {
        kind: "ref",
        label: { en: "Code", "zh-CN": "编号" },
        view: "node",
        pattern: REF_PATTERN,
    });
    const pattern = new RegExp(ref.pattern);
    const kinds = [...NODE_TYPES, "item"];
    for (const [kind, letter] of Object.entries(CODE_LETTERS))
        assert.equal(pattern.test(`${letter}37`), kinds.includes(kind), `${kind} 的 ${letter}37`);
    for (const word of ["n0", "n01", "n", "N3", "k3a", "z1"]) assert.equal(pattern.test(word), false, word);

    const call = (method, params) => plugin.request(method, { kind: "ref", workspace_id: 7, ...params });
    const byCode = async (key, workspaceID = 7) =>
        (await call("mention.resolve", { keys: [key], workspace_id: workspaceID })).entries[key];
    assert.deepEqual(await byCode("n2"), {
        label: "n2 服务用的是 Nginx 1.18",
        hint: "知识库 · 无效",
        meta: { status: "invalid", kind: "knowledge", id: ids.refuted },
        content: "Knowledge n2: 服务用的是 Nginx 1.18\nStatus: Invalid",
    });
    assert.deepEqual((await byCode("l1")).meta, { status: null, kind: "log", id: ids.log });
    assert.deepEqual(
        (await call("mention.search", { query: "n", limit: 8 })).items.map((item) => item.key),
        ["n3", "n2", "n1"],
    );
    assert.deepEqual(
        (await call("mention.search", { query: "n2 nginx", limit: 8 })).items.map((item) => item.key),
        ["n2"],
        "the short code and the title are matched together, word by word",
    );
    assert.deepEqual((await call("mention.search", { query: "n2 8080", limit: 8 })).items, []);
    assert.equal(await byCode("n9"), undefined, "no node or criterion has this code");
    assert.equal(await byCode("n2", 8), undefined, "the code belongs to another workspace");

    const node = await plugin.request("http.handle", {
        route: "node",
        method: "GET",
        path_values: { id: "7", node_id: "n2" },
        query: {},
    });
    assert.deepEqual([node.status, node.body.data.id, node.body.data.short_id], [200, ids.refuted, "n2"]);
});

test("plugin callbacks to host capabilities (capability.call) carry the id of the owning call (parent), from which the host identifies the call's capabilities and workspace", async (t) => {
    const plugin = await startPlugin(t);
    const woken = [];
    const caps = async (name, args) => {
        if (name === "automator.wake") woken.push(args);
        return null;
    };
    const created = await plugin.request(
        "http.handle",
        { route: "knowledge-create", method: "POST", path_values: { id: "7" }, body: { claim: "库在 10.0.0.5 上" } },
        caps,
    );
    assert.equal(created.status, 200);
    assert.deepEqual(woken, [{ automator: "automator" }]);
    const wake = plugin.callbacks.find((item) => item.capability === "automator.wake");
    assert.ok(wake?.parent, "回调带了 parent");
    assert.equal(wake.parent, wake.current, "parent 是正在进行的那一次调用");
});

test("a host call that commits writes reports data.changed before answering, so the console refetches this plugin's reads; a read does not", async (t) => {
    const plugin = await startPlugin(t);
    const caps = async () => null;
    const created = await plugin.request(
        "http.handle",
        { route: "knowledge-create", method: "POST", path_values: { id: "7" }, body: { claim: "库在 10.0.0.6 上" } },
        caps,
    );
    assert.equal(created.status, 200);
    const changed = plugin.callbacks.filter((item) => item.capability === "data.changed");
    assert.equal(changed.length, 1, "写了库的调用报一次");
    assert.equal(changed[0].parent, changed[0].current, "在这次调用还在途时报 (回答之前)");
    const before = plugin.callbacks.length;
    const read = await plugin.request(
        "http.handle",
        { route: "graph", method: "GET", path_values: { id: "7" }, query: {} },
        caps,
    );
    assert.equal(read.status, 200);
    assert.equal(
        plugin.callbacks.slice(before).some((item) => item.capability === "data.changed"),
        false,
        "只读的调用不报",
    );
});

test("per-kind @ references: one each for finding, hypothesis, task, log, resource, host and asset, keyed by node id, clicking opens node details; stub nodes work seamlessly and exclude secrets", async (t) => {
    const plugin = await startPlugin(t);
    const store = await open(plugin.db, 7);
    let ids;
    try {
        const goal = await adoptGoal(store, "测试目标");
        const knowledgeEntry = await store.createKnowledge({ claim: "端口 8080 对外开放", createdBy: USER });
        const log = await store.createLog({ kind: "note", summary: "扫描 8080", body: "nginx/1.18", createdBy: USER });
        const resource = await fixtureResource(store, {
            resourceKind: "ssh",
            title: "后台账号",
            summary: "登录后台",
            createdBy: USER,
        });
        const finding = await fixtureFinding(store, {
            title: "后台未授权访问",
            summary: "8080 后台不用登录就能进",
            basisKnowledgeIDs: [knowledgeEntry],
            createdBy: USER,
        });
        const host = await fixtureHost(store, goal, "admin.example.test", {
            cdn: "cloudflare",
            assets: [{ id: 21, kind: "site", label: "admin.example.test:8080", port: 8080, protocol: "http" }],
        });
        const asset = await fixtureAsset(store, host, {
            asset_id: 21,
            host: "admin.example.test",
            port: 8080,
            protocol: "http",
        });
        ids = { log, resource, finding, host, asset };
    } finally {
        await store.close();
    }
    const manifest = await plugin.request("plugin.manifest");
    assert.deepEqual(
        manifest.agent.mentions.map((item) => item.kind),
        ["goal", "knowledge", "finding", "hypothesis", "task", "log", "resource", "host", "asset", "ref"],
    );
    assert.ok(manifest.agent.mentions.every((item) => item.view === "node"));
    const search = (kind, query = "") => plugin.request("mention.search", { kind, query, limit: 8, workspace_id: 7 });
    const resolve = async (kind, key) =>
        (await plugin.request("mention.resolve", { kind, keys: [key], workspace_id: 7 })).entries[key];

    const [found] = (await search("finding", "后台")).items;
    assert.equal(found.key, ids.finding);
    assert.equal(found.label, "后台未授权访问");
    assert.match(found.hint, /^f\d+ · 有效$/);
    assert.deepEqual((await search("finding", "没有这句")).items, []);
    assert.deepEqual(
        (await search("finding", "后台 未授权")).items.map((item) => item.key),
        [ids.finding],
    );
    assert.deepEqual((await search("finding", "后台 没有这句")).items, [], "every word must match");
    assert.deepEqual((await search("finding", "title")).items, [], "a JSON key name of the stub is not searched");
    const finding = await resolve("finding", ids.finding);
    assert.match(finding.content, /^Finding f\d+: 后台未授权访问\nSummary: 8080 后台不用登录就能进\nStatus: Valid$/);
    assert.equal(finding.meta.kind, "finding");

    const resource = await resolve("resource", ids.resource);
    assert.ok(resource.content.includes("后台账号"));
    assert.equal((await search("log", "8080")).items[0].key, ids.log);
    assert.equal(await resolve("finding", ids.log), undefined, "a log is not a finding");
    const [hostHit] = (await search("host", "admin")).items;
    assert.equal(hostHit.key, ids.host);
    assert.match(hostHit.hint, /^s\d+ · CDN cloudflare · 1 asset$/);
    assert.match(
        (await resolve("host", ids.host)).content,
        /^Host s\d+: admin\.example\.test\nCDN cloudflare · 1 asset$/,
    );
    const [assetHit] = (await search("asset", "8080")).items;
    assert.equal(assetHit.key, ids.asset);
    const resolvedAsset = await resolve("asset", ids.asset);
    assert.match(resolvedAsset.content, /^Asset u\d+: admin\.example\.test:8080\nhttp$/);
    assert.equal(await resolve("asset", ids.host), undefined, "a host is not an asset");
});
