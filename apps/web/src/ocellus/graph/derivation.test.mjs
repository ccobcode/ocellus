// 主机派生图的视图模型 (derivation.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import test from "node:test";
import {
    buildForest,
    CHILD_LIMIT,
    derivationScene,
    lineage,
    litOf,
    matchesOf,
    ringKey,
    ringsHiding,
} from "./derivation.ts";

const host = (id, key, extra = {}) => ({ id, key, kind: /^\d/.test(key) ? "ip" : "domain", assets: 0, ...extra });
let clock = 0;
const entry = (org, hostID, source, relations = []) => ({
    organization_id: org,
    host_id: hostID,
    source_host_id: source || undefined,
    relations,
    created_at: new Date(Date.UTC(2026, 0, 1, 0, 0, clock++)).toISOString(),
});
const orgs = [
    { id: 7, name: "Acme" },
    { id: 8, name: "Beta" },
];
const ring = (owner, hidden) => `+${hidden} ${owner.title}`;
const h = (id) => `h:7:${id}`;

test("a derived host hangs under its earliest source; its other sources are dashed", () => {
    const data = {
        hosts: [
            host(1, "mall.acme.cn"),
            host(2, "cdn.acme.cn"),
            host(3, "1.1.1.1", { assets: 5 }),
            host(4, "idle.acme.cn"),
        ],
        entries: [
            entry(7, 1, 0),
            entry(7, 2, 0),
            entry(7, 4, 0),
            entry(7, 3, 1, ["a"]),
            entry(7, 3, 2, ["a", "origin"]),
        ],
    };
    const forest = buildForest(data, orgs, "All");
    assert.equal(forest.root, "o:7", "one organization is the root");
    const ip = forest.nodes.get(h(3));
    assert.equal(ip.parent, h(1));
    assert.deepEqual(ip.relations, ["a"]);
    assert.deepEqual(ip.alsoFrom, [h(2)]);
    assert.deepEqual(forest.nodes.get(h(2)).alsoTo, [h(3)]);
    assert.deepEqual(
        lineage(forest, h(3)).map((n) => n.key),
        ["o:7", h(1), h(3)],
    );
    const scene = derivationScene(forest, new Set(), ring);
    const at = new Map(scene.nodes.map((n) => [n.key, n]));
    // 种子在第二列, 派生出的在第三列; 有派生的种子在前, 没有派生的两台收进圆环
    assert.ok(at.get(h(3)).x > at.get(h(1)).x && at.get(h(1)).x > at.get("o:7").x);
    assert.deepEqual(scene.childrenOf.get("o:7"), [h(1), ringKey("o:7")]);
    assert.equal(scene.rings.get(ringKey("o:7")), 2);
    assert.equal(at.get(h(3)).badge, "5", "the label counts the host's assets");
    const link = scene.links.find((l) => l.target === h(3));
    assert.deepEqual([link.source, link.label], [h(1), "A"]);
    assert.equal(scene.links.find((l) => l.target === h(1)).label, undefined, "a seed's link says nothing");
});

test("a host both registered and derived sits under its source", () => {
    const data = {
        hosts: [host(1, "a.acme.cn"), host(2, "2.2.2.2")],
        entries: [entry(7, 2, 0), entry(7, 1, 0), entry(7, 2, 1, ["a"])],
    };
    const ip = buildForest(data, orgs, "All").nodes.get(h(2));
    assert.deepEqual([ip.parent, ip.registered, ip.derived], [h(1), true, true]);
});

test("a cycle of sources is cut at a registered host", () => {
    const data = {
        hosts: [host(1, "a.acme.cn"), host(2, "3.3.3.3")],
        entries: [entry(7, 1, 2, ["a"]), entry(7, 2, 1, ["a"]), entry(7, 2, 0)],
    };
    const forest = buildForest(data, orgs, "All");
    assert.equal(forest.nodes.get(h(2)).parent, "o:7");
    assert.deepEqual(forest.nodes.get(h(2)).alsoFrom, [h(1)]);
    assert.equal(forest.nodes.get(h(1)).parent, h(2));
});

test("a source outside the organization is drawn under it, muted", () => {
    const data = { hosts: [host(1, "x.other.cn"), host(2, "4.4.4.4")], entries: [entry(7, 2, 1, ["a"])] };
    const forest = buildForest(data, orgs, "All");
    assert.equal(forest.nodes.get(h(1)).outside, true);
    const scene = derivationScene(forest, new Set(), ring);
    assert.equal(scene.nodes.find((n) => n.key === h(1)).tone, "muted");
});

test("idle seeds and the derived past the limit fold into rings that open in place", () => {
    const many = Array.from({ length: CHILD_LIMIT + 3 }, (_, i) => host(100 + i, `10.0.0.${i + 1}`));
    const data = {
        hosts: [host(1, "big.acme.cn"), host(2, "x.acme.cn"), host(3, "y.acme.cn"), ...many],
        entries: [entry(7, 1, 0), entry(7, 2, 0), entry(7, 3, 0), ...many.map((m) => entry(7, m.id, 1, ["a"]))],
    };
    const forest = buildForest(data, orgs, "All");
    const closed = derivationScene(forest, new Set(), ring);
    assert.deepEqual(closed.childrenOf.get("o:7"), [h(1), ringKey("o:7")]);
    assert.equal(closed.rings.get(ringKey("o:7")), 2);
    assert.equal(closed.childrenOf.get(h(1)).length, CHILD_LIMIT + 1);
    assert.equal(closed.rings.get(ringKey(h(1))), 3);
    const last = h(100 + CHILD_LIMIT + 2);
    assert.deepEqual([...ringsHiding(forest, [last, h(3)])].sort(), [ringKey("o:7"), ringKey(h(1))].sort());
    const open = derivationScene(forest, ringsHiding(forest, [last]), ring);
    assert.ok(open.childrenOf.get(h(1)).includes(last));
    assert.equal(open.rings.has(ringKey(h(1))), false);
});

test("rows never cross: every parent sits between its first and last child, siblings keep their order", () => {
    const data = {
        hosts: [host(1, "a.acme.cn"), host(2, "b.acme.cn"), host(3, "1.0.0.1"), host(4, "1.0.0.2"), host(5, "1.0.0.3")],
        entries: [entry(7, 1, 0), entry(7, 2, 0), entry(7, 3, 1), entry(7, 4, 1), entry(7, 5, 2)],
    };
    const forest = buildForest(data, orgs, "All");
    const scene = derivationScene(forest, new Set(), ring);
    const y = new Map(scene.nodes.map((n) => [n.key, n.y]));
    for (const [parent, kids] of scene.childrenOf) {
        if (!kids.length) continue;
        const ys = kids.map((k) => y.get(k));
        assert.deepEqual(
            ys,
            [...ys].sort((a, b) => b - a),
            `children of ${parent} run top to bottom`,
        );
        assert.ok(y.get(parent) <= ys[0] && y.get(parent) >= ys[ys.length - 1]);
    }
    assert.ok(y.get(h(5)) < y.get(h(4)), "the second family sits below the first");
});

test("several organizations hang under one root; selection lights the lineage and the branch", () => {
    const data = {
        hosts: [host(1, "a.acme.cn"), host(2, "5.5.5.5"), host(3, "b.beta.cn")],
        entries: [entry(7, 1, 0), entry(7, 2, 1, ["a"]), entry(8, 3, 0)],
    };
    const forest = buildForest(data, orgs, "All");
    assert.equal(forest.root, "all");
    assert.deepEqual(forest.nodes.get("all").children, ["o:7", "o:8"]);
    const scene = derivationScene(forest, new Set(), ring);
    assert.deepEqual([...litOf(forest, scene, h(1))].sort(), ["all", "o:7", h(1), h(2)].sort());
    assert.deepEqual(
        matchesOf(forest, "BETA").map((n) => n.key),
        ["h:8:3"],
    );
});
