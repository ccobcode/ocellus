import assert from "node:assert/strict";
import { test } from "node:test";
import {
    GRAPH_KINDS,
    highlightTopology,
    isRingKey,
    lookOf,
    READABLE_SCALE,
    ROW,
    labelWidth,
    lightKind,
    readableBox,
    ringKeyOf,
    topologyScene,
    unlocatedResource,
} from "./model.ts";

const LABELS = {
    defaultBridge: "default",
    pinned: "pinned",
    unlocated: "unlocated",
    unreachable: "unreachable",
    ringTitle: (kind, hidden) => `${kind} +${hidden}`,
};

function sampleTopology() {
    return {
        organization_id: 1,
        effective_bridge_id: 10,
        organization: { id: 1, key: "acme", name: "Acme Lab" },
        unlocated_resources: 1,
        nodes: [
            {
                id: 2,
                name: "pub-node",
                network_id: 1,
                status: "active",
                online: true,
            },
            {
                id: 3,
                name: "office-node",
                network_id: 4,
                status: "active",
                online: true,
            },
        ],
        bridges: [
            {
                id: 10,
                organization_id: 1,
                name: "acme-bastion",
                enabled: true,
                is_default: true,
                effective_default: true,
                tun: false,
                ready: true,
                hops: [
                    { kind: "node", node_id: 2, label: "pub-node" },
                    { kind: "resource", resource_id: 101, label: "root@bastion" },
                ],
                reach: [1, 2, 3],
            },
        ],
        networks: [
            {
                id: 1,
                key: "public",
                kind: "public",
                name: "Public",
                hosts: 12,
                resources: 2,
                plan: {
                    reachable: true,
                    mode: "direct",
                    target_network_id: 1,
                    target_network: "public",
                    entry_node_id: 2,
                    entry_network_id: 1,
                    entry_network: "public",
                    route: [{ kind: "node", node_id: 2 }],
                    summary: "direct",
                },
            },
            {
                id: 2,
                key: "vpc:prod",
                kind: "private",
                name: "Prod VPC",
                cidr: "10.10.0.0/16",
                organization_id: 1,
                hosts: 2,
                resources: 2,
                plan: {
                    reachable: true,
                    mode: "bridge",
                    bridge_id: 10,
                    bridge_name: "acme-bastion",
                    target_network_id: 2,
                    target_network: "vpc:prod",
                    entry_node_id: 2,
                    entry_network_id: 1,
                    entry_network: "public",
                    route: [
                        { kind: "node", node_id: 2 },
                        { kind: "resource", resource_id: 101 },
                    ],
                    summary: "Bridge acme-bastion",
                },
            },
            {
                id: 3,
                key: "local:host:21",
                kind: "local",
                name: "Local (10.10.1.15)",
                owner_host_id: 21,
                hosts: 1,
                resources: 1,
                plan: {
                    reachable: true,
                    mode: "computed",
                    target_network_id: 3,
                    target_network: "local:host:21",
                    entry_node_id: 2,
                    entry_network_id: 1,
                    entry_network: "public",
                    route: [
                        { kind: "node", node_id: 2 },
                        { kind: "resource", resource_id: 101 },
                        { kind: "resource", resource_id: 102 },
                    ],
                    summary: "2-hop SSH",
                },
            },
            {
                id: 4,
                key: "private:office",
                kind: "private",
                name: "Office",
                organization_id: 1,
                hosts: 1,
                resources: 0,
                plan: {
                    reachable: true,
                    mode: "computed",
                    target_network_id: 4,
                    target_network: "private:office",
                    entry_node_id: 3,
                    entry_network_id: 4,
                    entry_network: "private:office",
                    route: [{ kind: "node", node_id: 3 }],
                    summary: "resident office-node",
                },
            },
            {
                id: 5,
                key: "private:isolated-dmz",
                kind: "private",
                name: "Isolated DMZ",
                organization_id: 1,
                hosts: 1,
                resources: 0,
                plan: {
                    reachable: false,
                    mode: "unreachable",
                    target_network_id: 5,
                    target_network: "private:isolated-dmz",
                    entry_network_id: 0,
                    entry_network: "",
                    route: [],
                    summary: "",
                    reason: "no route",
                },
            },
        ],
        hosts: [
            {
                id: 20,
                key: "203.0.113.20",
                kind: "ip",
                network_id: 1,
                attached_network_ids: [2],
                assets: 2,
            },
            {
                id: 21,
                key: "vpc:prod/10.10.1.15",
                kind: "ip",
                network_id: 2,
                local_network_id: 3,
                assets: 1,
            },
            {
                id: 22,
                key: "private:isolated-dmz/10.50.0.5",
                kind: "ip",
                network_id: 5,
                assets: 0,
            },
        ],
        resources: [
            {
                id: 101,
                organization_id: 1,
                kind: "ssh",
                label: "root@bastion",
                address: "203.0.113.20:22",
                status: "valid",
                network_id: 1,
                host_id: 20,
                foothold: true,
            },
            {
                id: 102,
                organization_id: 1,
                kind: "ssh",
                label: "ops@app",
                address: "10.10.1.15:22",
                status: "valid",
                network_id: 2,
                host_id: 21,
                foothold: true,
            },
            {
                id: 103,
                organization_id: 1,
                kind: "mysql",
                label: "local-mysql",
                address: "127.0.0.1:3306",
                status: "valid",
                network_id: 3,
                host_id: 21,
                source_resource_id: 102,
            },
            {
                id: 104,
                organization_id: 1,
                kind: "aws",
                label: "aws-prod-key",
                status: "valid",
                network_id: 1,
                source_resource_id: 101,
            },
            {
                id: 105,
                organization_id: 1,
                kind: "mysql",
                label: "unknown-db",
                address: "10.88.0.9:3306",
                status: "valid",
                network_id: null,
                source_resource_id: 102,
            },
            {
                id: 106,
                organization_id: 1,
                kind: "redis",
                label: "pinned-redis",
                address: "10.10.1.60:6379",
                status: "valid",
                network_id: 2,
                route: [
                    { kind: "node", node_id: 2 },
                    { kind: "resource", resource_id: 101 },
                ],
            },
            {
                id: 107,
                organization_id: 1,
                kind: "other",
                label: "api-token",
                status: "valid",
                network_id: null,
                source_host_id: 21,
            },
        ],
        assets: [],
        findings: [],
    };
}

const byKey = (scene) => new Map(scene.nodes.map((n) => [n.key, n]));

test("the topology is a reach tree: each plane hangs where its route comes in, every point once, left to right", () => {
    const topo = sampleTopology();
    const scene = topologyScene(topo, LABELS);
    const chain = [
        "node:2",
        "network:1",
        "host:20",
        "resource:101",
        "bridge:10",
        "network:2",
        "host:21",
        "resource:102",
        "network:3",
        "resource:103",
    ];
    const nodes = byKey(scene);
    for (let i = 1; i < chain.length; i++) {
        assert.equal(scene.parentOf.get(chain[i]), chain[i - 1], `${chain[i]} hangs under ${chain[i - 1]}`);
        assert.ok(nodes.get(chain[i - 1]).x < nodes.get(chain[i]).x, `${chain[i]} sits right of ${chain[i - 1]}`);
    }
    assert.equal(
        scene.parentOf.get("resource:104"),
        "network:1",
        "a plane's resource without a host hangs on the plane",
    );
    assert.equal(scene.parentOf.get("resource:106"), "network:2");
    assert.equal(scene.parentOf.has("resource:107"), false, "a token on no plane and no host stands alone");
    assert.notEqual(scene.items.get("resource:107").isolated, true, "and is no warning");
    assert.equal(scene.parentOf.get("network:4"), "node:3", "a resident node's plane hangs under it");

    // Every point is drawn once, every link is a tree edge without words on it
    assert.equal(new Set(scene.nodes.map((n) => n.key)).size, scene.nodes.length);
    assert.equal(scene.links.length, scene.parentOf.size);
    for (const l of scene.links) {
        assert.equal(scene.parentOf.get(l.target), l.source);
        assert.equal(l.label, undefined);
        assert.ok(l.elbow > nodes.get(l.source).x && l.elbow < nodes.get(l.target).x);
    }

    // A host under its plane shows its address in the plane, the card keeps the full key
    assert.equal(nodes.get("host:21").title, "10.10.1.15");
    assert.equal(scene.items.get("host:21").title, "vpc:prod/10.10.1.15");

    // The unreachable plane and the resource awaiting a plane sit in a lower section
    const reachableMinY = Math.min(...scene.nodes.filter((n) => !scene.items.get(n.key)?.isolated).map((n) => n.y));
    for (const key of ["network:5", "host:22", "resource:105"]) {
        assert.ok(nodes.get(key).y < reachableMinY - ROW, `${key} sits below the reachable tree`);
        assert.equal(scene.items.get(key).isolated, true);
    }
    assert.equal(scene.stats.unreachableNetworks, 1);
    assert.equal(nodes.get("resource:105").badge, "unlocated");
    assert.equal(nodes.get("resource:105").tone, "danger");
    assert.equal(unlocatedResource(topo.resources.find((r) => r.id === 107)), false);
    assert.equal(nodes.get("resource:107").badge, undefined, "an addressless token carries no unlocated badge");

    // Public has 12 hosts and draws 1: a ring with the rest
    const ring = ringKeyOf({ owner: "network:1", rel: "member", kind: "host" });
    assert.equal(isRingKey(ring), true);
    assert.equal(scene.rings.get(ring)?.total, 12);
    assert.equal(nodes.get(ring).title, "host +11");
    assert.equal(scene.parentOf.get(ring), "network:1");
});

test("nothing overlaps at the readable scale: one row per leaf, columns past the widest name", () => {
    const scene = topologyScene(sampleTopology(), LABELS);
    const nodes = [...scene.nodes];
    for (const a of nodes) {
        for (const b of nodes) {
            if (a === b || a.x !== b.x) continue;
            assert.ok(Math.abs(a.y - b.y) >= ROW, `${a.key} and ${b.key} share a column ${Math.abs(a.y - b.y)} apart`);
        }
    }
    const columns = [...new Set(nodes.map((n) => n.x))].sort((a, b) => a - b);
    for (let i = 1; i < columns.length; i++) {
        const left = nodes.filter((n) => n.x === columns[i - 1]);
        const widest = Math.max(...left.map(labelEnd));
        assert.ok(widest < columns[i], `column ${i - 1}'s names end before column ${i}`);
    }
});

test("a lens lights one kind, its rings and the way to each, and moves nothing", () => {
    const scene = topologyScene(sampleTopology(), LABELS);
    const at = byKey(scene);
    for (const kind of GRAPH_KINDS) {
        const { focus, lit } = lightKind(scene, kind);
        assert.equal(focus, null);
        for (const n of scene.nodes)
            if ((scene.rings.get(n.key)?.kind ?? n.kind) === kind) assert.ok(lit.has(n.key), `${n.key} is lit`);
        for (const key of lit) {
            const above = scene.parentOf.get(key);
            assert.ok(at.has(key) && (!above || lit.has(above)), `${key} is drawn and its way in is lit`);
        }
    }
    const bridges = lightKind(scene, "bridge").lit;
    assert.ok(bridges.has("bridge:10") && bridges.has("resource:101"), "the bridge and the login it hops through");
    assert.equal(bridges.has("network:2"), false, "what lies past the bridge stays dim");
    assert.equal(lightKind(scene, "organization").lit.size, 0, "a kind the graph does not draw lights nothing");
});

test("a route that loops back into its own plane still draws every point once", () => {
    const topo = sampleTopology();
    const vpc = topo.networks.find((n) => n.id === 2);
    vpc.plan = {
        ...vpc.plan,
        mode: "computed",
        bridge_id: undefined,
        route: [
            { kind: "node", node_id: 2 },
            { kind: "resource", resource_id: 102 },
        ],
    };
    const scene = topologyScene(topo, LABELS);
    assert.equal(new Set(scene.nodes.map((n) => n.key)).size, scene.nodes.length);
    assert.ok(scene.items.has("network:2") && scene.items.has("resource:102"));
});

test("a plane's member ring counts hosts attached to it and disappears once its group is read to the end", () => {
    const topo = sampleTopology();
    topo.networks[1].hosts = 3;
    const ring = ringKeyOf({ owner: "network:2", rel: "member", kind: "host" });
    // prod VPC: app host (primary) and the bastion (attached) are drawn, one more is hidden
    assert.equal(topologyScene(topo, LABELS).rings.get(ring)?.shown, 2);
    const pages = new Map([
        [
            ring,
            [
                {
                    key: "host:23",
                    kind: "host",
                    id: 23,
                    type: "ip",
                    label: "vpc:prod/10.10.1.16",
                    status: "active",
                    children: 0,
                },
            ],
        ],
    ]);
    const expanded = topologyScene(topo, LABELS, { pages, done: new Set() });
    assert.equal(expanded.parentOf.get("host:23"), "network:2", "a page read through the ring hangs on its plane");
    assert.equal(byKey(expanded).get("host:23").title, "10.10.1.16");
    assert.equal(expanded.rings.has(ring), false, "all three are drawn");
    topo.networks[1].hosts = 9;
    const finished = topologyScene(topo, LABELS, { pages, done: new Set([ring]) });
    assert.equal(finished.rings.has(ring), false, "a group read to the end draws no ring");
});

test("selecting a point lights the way to it and the layer under it, provenance in dashed refs", () => {
    const topo = sampleTopology();
    const scene = topologyScene(topo, LABELS);

    // The local plane: its whole route through both footholds, and the MySQL on it
    const local = highlightTopology(scene, "network:3", null);
    for (const key of [
        "node:2",
        "network:1",
        "host:20",
        "resource:101",
        "bridge:10",
        "network:2",
        "host:21",
        "resource:102",
        "resource:103",
    ])
        assert.ok(local.lit.has(key), `${key} is lit`);
    assert.equal(local.lit.has("resource:104"), false);
    assert.ok(local.edges.has("resource:102>network:3"));
    assert.ok(local.edges.has("network:3>resource:103"));
    assert.equal(local.edges.has("network:1>resource:104"), false);

    // The AWS key is reached directly; it was found through the bastion login (dashed)
    const awsPlan = {
        reachable: true,
        mode: "direct",
        target_network_id: 1,
        entry_node_id: 2,
        route: [{ kind: "node", node_id: 2 }],
    };
    const aws = highlightTopology(scene, "resource:104", awsPlan);
    assert.ok(aws.lit.has("node:2") && aws.lit.has("network:1"));
    assert.equal(aws.lit.has("host:20"), false, "the bastion host is not on the direct way");
    assert.deepEqual(aws.refs, [["resource:101", "resource:104"]]);

    // A pinned route lights its points with their way in
    const redis = highlightTopology(scene, "resource:106", null);
    assert.ok(redis.lit.has("resource:101") && redis.lit.has("host:20"));

    // The unlocated DB shows where it was found
    assert.deepEqual(highlightTopology(scene, "resource:105", null).refs, [["resource:102", "resource:105"]]);
    assert.deepEqual(highlightTopology(scene, null, null), { focus: null, lit: null, edges: null, refs: [] });
});

test("readableBox frames the whole graph when it fits at the readable scale, else its top-left", () => {
    const visible = { w: 1000, h: 500 };
    const small = readableBox({ minX: 0, minY: -200, maxX: 600, maxY: 0 }, visible);
    assert.equal(small.maxX - small.minX, visible.w / READABLE_SCALE);
    assert.equal((small.minX + small.maxX) / 2, 300, "a small graph sits in the middle");
    const big = readableBox({ minX: 0, minY: -5000, maxX: 9000, maxY: 0 }, visible);
    assert.deepEqual(big, { minX: 0, maxX: visible.w / READABLE_SCALE, minY: -visible.h / READABLE_SCALE, maxY: 0 });
});

test("lookOf encodes status cleanly for nodes, bridges, networks, and unlocated resources", () => {
    assert.deepEqual(lookOf({ kind: "node", online: true }), { tone: "success", solid: true });
    assert.deepEqual(lookOf({ kind: "node", online: false }), { tone: "muted", solid: false });
    assert.deepEqual(lookOf({ kind: "bridge", ready: false }), { tone: "danger", solid: false });
    assert.deepEqual(lookOf({ kind: "network", type: "private", reachable: false }), { tone: "danger", solid: false });
    assert.deepEqual(lookOf({ kind: "resource", status: "valid", unlocated: true }), { tone: "danger", solid: false });
});

function labelEnd(n) {
    return n.x + labelWidth(n.title, n.badge);
}
