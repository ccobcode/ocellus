// POST /workspaces/{id}/ocellus-batch: Ocellus 的投影 (upsert, refresh, delete, merge 与桩拥有的声明关系) 与信号 (按键去重).
import test from "node:test";
import assert from "node:assert/strict";
import { routeHandlers } from "../src/api.js";
import { decide, wakesPlanner } from "../src/automator.js";
import { toModel } from "../src/codes.js";
import { batchText, decisionEvent } from "../src/messages.js";
import { freshStore } from "./pg.js";

const SESSION = { kind: "session", id: "88", session_id: 88, team_id: 2, task_label: "" };

async function harness(t) {
    const store = await freshStore();
    t.after(async () => await store.close());
    const wakes = [];
    const ctx = {
        call: async (name, args) => {
            if (name === "automator.wake") wakes.push(args);
            return { ok: true };
        },
    };
    const routes = routeHandlers({ for: () => store, existing: () => store });
    const batch = async (body) => {
        const res = await routes["ocellus-batch"](ctx, { path_values: { id: "1" }, body });
        assert.equal(res.status, 200, JSON.stringify(res.body));
        return res.body.data;
    };
    const edges = async () =>
        (
            await store._all(
                "SELECT source_node_id s,kind k,target_node_id t,created_by_id b FROM relations WHERE workspace_id=$ws ORDER BY kind,source_node_id,target_node_id",
            )
        ).map((row) => `${row.s} -${row.k}-> ${row.t} (${row.b})`);
    const nodes = async () =>
        (await store._all("SELECT node_id FROM graph_nodes WHERE workspace_id=$ws ORDER BY node_id")).map(
            (row) => row.node_id,
        );
    return { store, wakes, routes, ctx, batch, edges, nodes };
}

const ref = (type, id) => ({ source: "ocellus", type, id, tool: `ocellus__${type}_get` });
const host = (id, { links = [], origin, assets = [] } = {}) => ({
    op: "upsert",
    node_id: `ocellus:host:${id}`,
    node_type: "host",
    key: `ocellus:host:${id}`,
    summary: `10.0.0.${id}`,
    status: "active",
    detail_ref: ref("host", id),
    payload: {
        host: `10.0.0.${id}`,
        kind: "ip",
        source: "registered",
        sources: [],
        asset_count: assets.length,
        assets,
    },
    links,
    ...(origin ? { origin } : {}),
});
const asset = (id, hostID, op = "upsert", port = 22) => ({
    op,
    node_id: `ocellus:asset:${id}`,
    node_type: "asset",
    key: `ocellus:asset:${id}`,
    summary: `10.0.0.${hostID}:${port}`,
    status: "active",
    detail_ref: ref("asset", id),
    payload: {
        asset_id: id,
        kind: "endpoint",
        host: `10.0.0.${hostID}`,
        port,
        transport: "tcp",
        protocol: "ssh",
        title: "",
    },
    links: [{ kind: "has_asset", source: `ocellus:host:${hostID}`, target: `ocellus:asset:${id}` }],
});
const resource = (id, { hostID, sourceID, origin, status = "valid" } = {}) => ({
    op: "upsert",
    node_id: `ocellus:resource:${id}`,
    node_type: "resource",
    key: `ocellus:resource:${id}`,
    summary: `ssh root@10.0.0.${hostID ?? 0}`,
    status,
    detail_ref: ref("resource", id),
    payload: { kind: "ssh", title: "", address: `10.0.0.${hostID ?? 0}:22`, username: "root", has_secret: true },
    links: [
        ...(hostID ? [{ kind: "asset_ref", source: `ocellus:host:${hostID}`, target: `ocellus:resource:${id}` }] : []),
        ...(sourceID
            ? [{ kind: "basis", source: `ocellus:resource:${id}`, target: `ocellus:resource:${sourceID}` }]
            : []),
    ],
    ...(origin ? { origin } : {}),
});
const finding = (id, { assetIDs = [], status = "draft", origin } = {}) => ({
    op: "upsert",
    node_id: `ocellus:finding:${id}`,
    node_type: "finding",
    key: `ocellus:finding:${id}`,
    summary: `Finding ${id}`,
    status,
    detail_ref: ref("finding", id),
    payload: { ocellus_id: id, title: `Finding ${id}`, severity: "high", category: "sqli", summary: "" },
    links: assetIDs.map((a) => ({ kind: "asset_ref", source: `ocellus:asset:${a}`, target: `ocellus:finding:${id}` })),
    ...(origin ? { origin } : {}),
});

test("ocellus-batch: a repeated batch changes nothing; a projection-only batch neither signals nor wakes", async (t) => {
    const { store, wakes, batch, edges } = await harness(t);
    const body = {
        items: [host(5), asset(40, 5), resource(12, { hostID: 5 }), finding(7, { assetIDs: [40] })],
        signals: [],
    };
    const first = await batch(body);
    assert.equal(first.applied, 4);
    assert.deepEqual(first.rejected, []);
    assert.equal(first.woke, false);
    assert.deepEqual(wakes, []);
    const graph = await edges();
    assert.deepEqual(graph, [
        "ocellus:asset:40 -asset_ref-> ocellus:finding:7 (ocellus)",
        "ocellus:host:5 -asset_ref-> ocellus:resource:12 (ocellus)",
        "ocellus:host:5 -has_asset-> ocellus:asset:40 (ocellus)",
    ]);
    const version = await store.version();
    const again = await batch(body);
    assert.equal(again.applied, 4);
    assert.deepEqual(await edges(), graph);
    assert.equal(await store.version(), version, "a repeated batch writes nothing");
    assert.deepEqual(wakes, []);
});

test("ocellus-batch: a link declared before its other end exists is made when that end arrives, in either order", async (t) => {
    const { batch, edges, nodes } = await harness(t);
    await batch({ items: [resource(12, { hostID: 5, sourceID: 9 })] });
    assert.deepEqual(await edges(), [], "neither the host nor the source resource is there yet");
    await batch({ items: [host(5)] });
    await batch({ items: [resource(9, { hostID: 5 })] });
    assert.deepEqual(await edges(), [
        "ocellus:host:5 -asset_ref-> ocellus:resource:12 (ocellus)",
        "ocellus:host:5 -asset_ref-> ocellus:resource:9 (ocellus)",
        "ocellus:resource:12 -basis-> ocellus:resource:9 (ocellus)",
    ]);

    const other = await harness(t);
    await other.batch({ items: [host(5)] });
    await other.batch({ items: [resource(9, { hostID: 5 })] });
    await other.batch({ items: [resource(12, { hostID: 5, sourceID: 9 })] });
    assert.deepEqual(await other.edges(), await edges(), "the reverse order ends in the same graph");
    assert.deepEqual(await other.nodes(), await nodes());
});

test("ocellus-batch: a changed declaration drops the old projected edge but keeps the same edge made by a session; a deleted stub takes its loose assets and its own declarations", async (t) => {
    const { store, batch, edges, nodes } = await harness(t);
    await batch({ items: [host(5), asset(40, 5), asset(41, 5, "upsert", 80), finding(7, { assetIDs: [40, 41] })] });
    const log = await store.createLog({ kind: "note", summary: "probe", createdBy: SESSION });
    // 会话自己把资产 41 连到发现与日志 (Motive 自己的关系)
    await store.relate({ sourceNodeID: "ocellus:asset:41", kind: "asset_ref", targetNodeID: log, createdBy: SESSION });
    await batch({ items: [finding(7, { assetIDs: [41] })] });
    assert.deepEqual(await edges(), [
        `ocellus:asset:41 -asset_ref-> ${log} (88)`,
        "ocellus:asset:41 -asset_ref-> ocellus:finding:7 (ocellus)",
        "ocellus:host:5 -has_asset-> ocellus:asset:41 (ocellus)",
    ]);
    assert.ok(!(await nodes()).includes("ocellus:asset:40"), "the asset no longer referenced is collected");

    await batch({ items: [{ op: "delete", node_id: "ocellus:finding:7" }] });
    assert.ok((await nodes()).includes("ocellus:asset:41"), "the asset still referenced by the session's log stays");
    const declared = await store._all(
        "SELECT owner_node_id FROM ocellus_links WHERE workspace_id=$ws ORDER BY owner_node_id",
    );
    assert.deepEqual(
        declared.map((row) => row.owner_node_id),
        ["ocellus:asset:41"],
        "the deleted finding's declarations are gone",
    );

    // 主机移出组织又回来: 别的拥有者 (资源) 指向它的声明留着, 边跟着回来
    await batch({ items: [resource(12, { hostID: 5 })] });
    await batch({ items: [{ op: "delete", node_id: "ocellus:host:5" }] });
    assert.ok(!(await nodes()).includes("ocellus:host:5"));
    await batch({ items: [host(5)] });
    assert.ok((await edges()).includes("ocellus:host:5 -asset_ref-> ocellus:resource:12 (ocellus)"));
});

test("ocellus-batch: merge moves every relation to the surviving stub, session-made ones included, and renames when the survivor is not there yet", async (t) => {
    const { store, batch, edges, nodes } = await harness(t);
    const { goalID } = await store.createGoal({ title: "Check gateway" });
    await batch({
        items: [host(30), host(31), asset(50, 31), finding(7, { assetIDs: [50] }), resource(12, { hostID: 31 })],
    });
    await store.relate({ sourceNodeID: goalID, kind: "has_host", targetNodeID: "ocellus:host:31", createdBy: SESSION });
    await store.relate({ sourceNodeID: goalID, kind: "has_host", targetNodeID: "ocellus:host:30", createdBy: SESSION });
    const log = await store.createLog({ kind: "note", summary: "banner", createdBy: SESSION });
    await store.relate({ sourceNodeID: "ocellus:host:31", kind: "asset_ref", targetNodeID: log, createdBy: SESSION });
    const assetCode = await store.codeOf("ocellus:asset:50");

    // Ocellus 把 31 并进 30, 资产 50 改名 60 (30 上还没有 60 的桩); 资源随之改绑 30
    await batch({
        items: [
            { op: "merge", node_id: "ocellus:host:31", into: "ocellus:host:30" },
            { op: "merge", node_id: "ocellus:asset:50", into: "ocellus:asset:60" },
            host(30),
            asset(60, 30, "refresh"),
            resource(12, { hostID: 30 }),
            finding(7, { assetIDs: [60] }),
        ],
    });
    const after = await nodes();
    assert.ok(!after.includes("ocellus:host:31") && !after.includes("ocellus:asset:50"));
    assert.ok(after.includes("ocellus:asset:60"));
    assert.equal(await store.codeOf("ocellus:asset:60"), assetCode, "the renamed stub keeps its short id");
    assert.deepEqual(
        await edges(),
        [
            `ocellus:host:30 -asset_ref-> ${log} (88)`,
            "ocellus:asset:60 -asset_ref-> ocellus:finding:7 (ocellus)",
            "ocellus:host:30 -asset_ref-> ocellus:resource:12 (ocellus)",
            `${goalID} -has_host-> ocellus:host:30 (88)`,
            "ocellus:host:30 -has_asset-> ocellus:asset:60 (ocellus)",
        ].sort((a, b) => kindOf(a).localeCompare(kindOf(b)) || a.localeCompare(b)),
    );
    assert.equal(
        (await store._get("SELECT payload FROM graph_nodes WHERE workspace_id=$ws AND node_id='ocellus:asset:60'"))
            .payload.asset_id,
        60,
        "the refresh after the rename rewrites the content",
    );
    const repeat = await batch({ items: [{ op: "merge", node_id: "ocellus:host:31", into: "ocellus:host:30" }] });
    assert.equal(repeat.applied, 1, "merging a stub that is gone is a no-op");
});

const kindOf = (edge) => edge.split(" ")[1];

test("ocellus-batch: signals are queued once per key, wake the planner, and a resource may rest on the resource it was derived from", async (t) => {
    const { store, wakes, batch, edges } = await harness(t);
    const signal = {
        key: "ocellus:journal:5521",
        kind: "resource.created",
        node_id: "ocellus:resource:12",
        actor: SESSION,
        content: "",
    };
    const first = await batch({
        items: [resource(9), resource(12, { sourceID: 9, origin: { actor: SESSION } })],
        signals: [signal],
    });
    assert.equal(first.signaled, 1);
    assert.equal(first.woke, true);
    assert.equal(wakes.length, 1);
    const again = await batch({ items: [], signals: [signal] });
    assert.equal(again.signaled, 0);
    assert.equal(again.woke, false);
    assert.equal(wakes.length, 1);
    const queued = await store._all(
        "SELECT trigger_kind,trigger_node_id,created_by_kind,created_by_id FROM reasoning_queue WHERE workspace_id=$ws AND trigger_kind='resource.created'",
    );
    assert.deepEqual(
        queued.map((row) => ({ ...row })),
        [
            {
                trigger_kind: "resource.created",
                trigger_node_id: "ocellus:resource:12",
                created_by_kind: "session",
                created_by_id: "88",
            },
        ],
    );
    assert.deepEqual(await edges(), ["ocellus:resource:12 -basis-> ocellus:resource:9 (ocellus)"]);
    const node = await store._get(
        "SELECT created_by_kind,created_by_id FROM graph_nodes WHERE workspace_id=$ws AND node_id='ocellus:resource:12'",
    );
    assert.deepEqual({ ...node }, { created_by_kind: "session", created_by_id: "88" }, "origin.actor creates the stub");
});

test("ocellus-batch: origin links the record to the task its session was doing and carries the session's basis references", async (t) => {
    const { store, batch, edges } = await harness(t);
    const { goalID } = await store.createGoal({ title: "Audit" });
    const team = store.forTeam(2);
    const { taskID, dispatchID } = await team.createTaskWithDispatch({
        subject: "Probe SSH",
        action: "Probe",
        reason: "Follow-up",
        role: "assignee",
        goalID,
        summary: "Probe SSH",
        createdBy: { kind: "session", id: "10", role: "planner" },
    });
    await team._attachSession(dispatchID, 88);
    await team.startRun(dispatchID);
    const log = await store.createLog({ kind: "note", summary: "found key", createdBy: SESSION });
    const code = await store.codeOf(log);
    await batch({
        items: [
            host(5, { origin: { actor: SESSION } }),
            resource(12, { hostID: 5, origin: { actor: SESSION, refs: { basis: [code] } } }),
        ],
    });
    const graph = await edges();
    for (const want of [
        `${taskID} -produces-> ocellus:resource:12 (88)`,
        `ocellus:resource:12 -basis-> ${log} (88)`,
        `${goalID} -has_host-> ocellus:host:5 (motive:graph)`,
    ])
        assert.ok(graph.includes(want), `${want} in ${JSON.stringify(graph)}`);
});

test("ocellus-batch: origin counts only when it creates the stub; an existing stub keeps its builder and gains no task or goal links", async (t) => {
    const { store, batch, edges } = await harness(t);
    const { goalID } = await store.createGoal({ title: "Audit" });
    const team = store.forTeam(2);
    const { dispatchID } = await team.createTaskWithDispatch({
        subject: "Probe SSH",
        action: "Probe",
        reason: "Follow-up",
        role: "assignee",
        goalID,
        summary: "Probe SSH",
        createdBy: { kind: "session", id: "10", role: "planner" },
    });
    await team._attachSession(dispatchID, 88);
    await team.startRun(dispatchID);
    await batch({ items: [host(5), resource(12, { hostID: 5 }), finding(7)] });
    await batch({
        items: [
            host(5, { origin: { actor: SESSION } }),
            resource(12, { hostID: 5, origin: { actor: SESSION } }),
            finding(7, { origin: { actor: SESSION } }),
        ],
    });
    const graph = await edges();
    assert.ok(
        !graph.some((edge) => kindOf(edge) === "-produces->" || kindOf(edge) === "-has_host->"),
        `no attribution edges in ${JSON.stringify(graph)}`,
    );
    const builders = await store._all(
        "SELECT node_id,created_by_id FROM graph_nodes WHERE workspace_id=$ws AND node_id LIKE 'ocellus:%' ORDER BY node_id",
    );
    assert.deepEqual(
        builders.map((row) => `${row.node_id} ${row.created_by_id}`),
        ["ocellus:finding:7 ocellus", "ocellus:host:5 ocellus", "ocellus:resource:12 ocellus"],
    );
    const stub = await store._get(
        "SELECT payload FROM graph_nodes WHERE workspace_id=$ws AND node_id='ocellus:finding:7'",
    );
    assert.equal(stub.payload.team_id ?? null, null);

    // 幂等重登记补齐 basis_refs: 已有资源桩仅追加 basis 边, 建桩者与 produces/has_host 仍不动.
    const log = await store.createLog({ kind: "note", summary: "DB_PASS=secret", createdBy: SESSION });
    const logCode = await store.codeOf(log);
    await batch({
        items: [resource(12, { hostID: 5, origin: { actor: SESSION, refs: { basis: [logCode] } } })],
    });
    const afterBasis = await edges();
    assert.ok(
        afterBasis.includes(`ocellus:resource:12 -basis-> ${log} (88)`),
        `additive basis edge in ${JSON.stringify(afterBasis)}`,
    );
    assert.ok(
        !afterBasis.some((edge) => kindOf(edge) === "-produces->" || kindOf(edge) === "-has_host->"),
        `still no attribution edges in ${JSON.stringify(afterBasis)}`,
    );
});

test("ocellus-batch: deleting a draft finding wakes the team and stops its writing session; other deletes stay quiet", async (t) => {
    const { store, wakes, batch } = await harness(t);
    await batch({ items: [finding(99, { status: "draft" }), finding(98, { status: "confirmed" })] });
    const quiet = await batch({ items: [{ op: "delete", node_id: "ocellus:finding:98" }] });
    assert.equal(quiet.woke, false);
    const res = await batch({ items: [{ op: "delete", node_id: "ocellus:finding:99" }] });
    assert.equal(res.woke, true);
    assert.equal(res.signaled, 0, "an operator's delete is no refutation");
    assert.equal(wakes.length, 1);
    const actions = await decide(store.forTeam(2, "cyber-proactive"), {
        team: { id: 2, workspace_id: 1, template: "cyber-proactive" },
        sessions: [
            { label: "write:ocellus:finding:99", status: "running", session_id: 301 },
            { label: "write:ocellus:finding:98:2", status: "stopped", session_id: 302 },
        ],
    });
    assert.ok(actions.some((a) => a.type === "stop_session" && a.label === "write:ocellus:finding:99"));
    assert.ok(!actions.some((a) => a.type === "stop_session" && a.label === "write:ocellus:finding:98:2"));
});

test("ocellus-batch: keep removes the stubs that should not be there; a malformed item is rejected without aborting the batch", async (t) => {
    const { batch, nodes } = await harness(t);
    await batch({ items: [host(5), host(6), asset(40, 6), resource(12), finding(7)] });
    const res = await batch({
        items: [
            { op: "upsert", node_id: "ocellus:goal:1", node_type: "goal" },
            { ...host(5), node_type: "asset" },
            host(5),
        ],
        signals: [{ key: "", kind: "resource.created" }],
        keep: {
            types: ["host", "asset", "resource", "finding"],
            node_ids: ["ocellus:host:5", "ocellus:resource:12"],
        },
    });
    assert.deepEqual(
        res.rejected.map((r) => [r.index, Boolean(r.signal)]),
        [
            [0, false],
            [1, false],
            [0, true],
        ],
    );
    assert.equal(res.applied, 1);
    assert.deepEqual(await nodes(), ["ocellus:host:5", "ocellus:resource:12"]);
});

test("ocellus-batch: a resource stub never keeps a secret, a derived IP resolves from its domain, and a survey signal carries the host and its asset count", async (t) => {
    const { store, batch, edges } = await harness(t);
    const leaky = resource(12);
    leaky.payload = { ...leaky.payload, password: "s3cret", extra: { password: "x", region: "cn" } };
    const domain = {
        ...host(30),
        summary: "app.example.test",
        payload: { ...host(30).payload, host: "app.example.test", kind: "domain" },
    };
    const ip = host(31, {
        links: [{ kind: "resolves", source: "ocellus:host:30", target: "ocellus:host:31" }],
        assets: [{ id: 40, kind: "endpoint", label: "10.0.0.31:22", port: 22, protocol: "ssh" }],
    });
    ip.payload.source = "derived";
    const res = await batch({
        items: [leaky, ip, domain],
        signals: [
            {
                key: "ocellus:journal:9001",
                kind: "host.surveyed",
                node_id: "ocellus:host:31",
                actor: SESSION,
                content: "Survey finished: 1 asset",
            },
        ],
    });
    assert.deepEqual(res.rejected, []);
    const stored = await store._get(
        "SELECT payload FROM graph_nodes WHERE workspace_id=$ws AND node_id='ocellus:resource:12'",
    );
    assert.equal(JSON.stringify(stored.payload).includes("s3cret"), false);
    assert.deepEqual(stored.payload.extra, { region: "cn" });
    assert.deepEqual(await edges(), ["ocellus:host:30 -resolves-> ocellus:host:31 (ocellus)"]);
    const [surveyed] = await store._all(
        "SELECT trigger_node_id,payload FROM reasoning_queue WHERE workspace_id=$ws AND trigger_kind='host.surveyed'",
    );
    assert.equal(surveyed.trigger_node_id, "ocellus:host:31");
    assert.deepEqual(
        [surveyed.payload.host, surveyed.payload.asset_count, surveyed.payload.content],
        ["10.0.0.31", 1, "Survey finished: 1 asset"],
    );
});

test("ocellus-batch: a survey report (survey.batch) and a probe outcome (probe.finished) are one event each that wakes the planner once per key, with capped lists, and render with short codes", async (t) => {
    const { store, wakes, batch } = await harness(t);
    const domain = {
        ...host(30),
        summary: "example.com",
        payload: { ...host(30).payload, host: "example.com", kind: "domain" },
    };
    const ip = host(31, { links: [{ kind: "resolves", source: "ocellus:host:30", target: "ocellus:host:31" }] });
    await batch({ items: [domain, ip], signals: [] });

    // 一次回报: 新建的资产 (超过上限的与 Ocellus 略去的只记条数) 与改动了的已有资产分开, 新加入组织的派生主机带测绘作业, 进度写成一行
    const created = Array.from({ length: 23 }, (_, i) => ({
        label: `example.com:${8000 + i}`,
        kind: "site",
        protocol: "http",
        created: true,
    }));
    const report = {
        key: "ocellus:journal:812",
        kind: "survey.batch",
        node_id: "ocellus:host:30",
        actor: SESSION,
        content: "",
        report: {
            task_id: 812,
            surveys: [17],
            observations: 25,
            derived: 2,
            assets: [...created, { label: "example.com:443", kind: "site", protocol: "https", created: false }],
            hosts: [{ node_id: "ocellus:host:31", host: "93.184.216.34", method: "DNS", survey_id: 18 }],
            progress: { ports_done: 30000, ports_total: 65535 },
            omitted: { assets_new: 2 },
        },
    };
    const first = await batch({ items: [], signals: [report] });
    assert.equal(first.woke, true);
    assert.equal(wakes.length, 1);
    const [reported] = await store.events({ kinds: ["survey.batch"] });
    assert.equal(reported.triggerNodeID, "ocellus:host:30");
    assert.equal(await wakesPlanner(store, reported), true);
    assert.deepEqual(decisionEvent(reported), {
        event: "survey.batch",
        title: "Survey results reported: example.com",
        host: "@{host:ocellus:host:30}",
        surveys: [17],
        observations: 25,
        new_assets: [...created.slice(0, 20).map((a) => `${a.label} http`), "Additional new assets: 5"],
        merged_assets: ["example.com:443 https"],
        new_hosts: ["@{host:ocellus:host:31} 93.184.216.34 (DNS), survey 18"],
        derived: 2,
        progress: "ports_done=30000, ports_total=65535",
    });
    const again = await batch({ items: [], signals: [report] });
    assert.equal(again.woke, false, "a redelivered entry is the same event");
    assert.equal(wakes.length, 1);
    assert.equal((await store.events({ kinds: ["survey.batch"] })).length, 1);

    // 探针的结局: 新抽取的资源带名称; 失败的只带原因
    const sshResource = { ...resource(19, { hostID: 10 }), summary: "root@10.0.0.10:22" };
    const pgResource = {
        ...resource(77),
        summary: "Local PG from .env",
        payload: {
            kind: "postgresql",
            title: "Local PG from .env",
            address: "127.0.0.1:5432",
            username: "app",
            has_secret: true,
        },
    };
    await batch({ items: [sshResource, pgResource], signals: [] });
    const probed = {
        key: "ocellus:journal:900",
        kind: "probe.finished",
        node_id: "ocellus:resource:19",
        actor: SESSION,
        content: "",
        report: {
            probe_id: 41,
            status: "succeeded",
            outcome: "valid",
            summary: "SSH root@10.0.0.10",
            resources: ["ocellus:resource:77"],
            known_resources: 2,
            assets: [{ label: "local:host:3/127.0.0.1:5432", protocol: "postgresql", created: true }],
            hosts: [{ node_id: "ocellus:host:31", host: "93.184.216.34", survey_id: 21 }],
            networks: ["local:host:3", "lan:host:3"],
        },
    };
    assert.equal((await batch({ items: [], signals: [probed] })).woke, true);
    assert.equal((await batch({ items: [], signals: [probed] })).woke, false);
    const failed = {
        key: "ocellus:journal:901",
        kind: "probe.finished",
        node_id: "ocellus:resource:19",
        actor: SESSION,
        content: "",
        report: {
            probe_id: 42,
            status: "failed",
            outcome: "failed",
            error: "probe #42 failed on all 3 attempts: timeout",
        },
    };
    assert.equal((await batch({ items: [], signals: [failed] })).woke, true);
    const [valid, broken] = await store.events({ kinds: ["probe.finished"] });
    assert.equal(await wakesPlanner(store, valid), true);
    assert.deepEqual(decisionEvent(valid), {
        event: "probe.finished",
        status: "valid",
        title: "Resource probed: root@10.0.0.10:22",
        resource: "@{resource:ocellus:resource:19}",
        probe: 41,
        summary: "SSH root@10.0.0.10",
        new_resources: ["@{resource:ocellus:resource:77} Local PG from .env"],
        known_resources: 2,
        new_assets: ["local:host:3/127.0.0.1:5432 postgresql"],
        new_hosts: ["@{host:ocellus:host:31} 93.184.216.34, survey 21"],
        networks: ["local:host:3", "lan:host:3"],
    });
    assert.deepEqual(decisionEvent(broken), {
        event: "probe.finished",
        status: "failed",
        title: "Resource probe failed: root@10.0.0.10:22",
        resource: "@{resource:ocellus:resource:19}",
        probe: 42,
        reason: "probe #42 failed on all 3 attempts: timeout",
    });

    // 推给 planner 的正文里, 节点写成短编号
    const text = await toModel(store, await batchText(store, { fromSeq: 0, toSeq: await store.eventHead() }));
    for (const code of ["@{host:s1}", "@{host:s2}", "@{resource:c1}", "@{resource:c2}"])
        assert.ok(text.includes(code), code);
    assert.equal(text.includes("ocellus:"), false, text);
});
