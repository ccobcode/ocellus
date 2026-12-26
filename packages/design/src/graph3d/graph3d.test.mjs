// 关系图引擎的纯计算部分（physics.ts、labels.ts）：node --test 直接跑（Node 去掉类型）。
import assert from "node:assert/strict";
import test from "node:test";
import {
    BoxGeometry,
    Mesh,
    MeshBasicMaterial,
    PerspectiveCamera,
    PlaneGeometry,
    Raycaster,
    Vector2,
    Vector3,
} from "three";
import { LABEL_MARGIN, LABEL_ROW_MIN, labelShrink, placeLabel } from "./labels.ts";
import { GraphPhysics, linkDistance } from "./physics.ts";

/** 一份配置：目标大，知识库中等，其余默认；三种引用关系各有长短松紧；目标是车道锚点。 */
const CONFIG = {
    radius: { goal: 36, library: 26 },
    defaultRadius: 24,
    links: { basis: [100, 0.6], blocked_by: [140, 0.35], targets: [120, 0.5] },
    defaultLink: [160, 0.15],
    laneKind: "goal",
};

test("fixed layout: new nodes start where they are laid out, old ones ease over, a dropped node stays put", () => {
    const p = new GraphPhysics({ radius: {}, defaultRadius: 20, planar: true, fixed: true });
    const settle = () => {
        let ticks = 0;
        while (p.active() && ticks++ < 200) p.tick();
        return ticks;
    };
    p.update(
        [
            { key: "a", kind: "host", x: 0, y: 0, z: 9 },
            { key: "b", kind: "host", x: 100, y: 0, z: 0 },
        ],
        [],
    );
    assert.deepEqual(
        [p.nodes.get("b").x, p.nodes.get("b").z],
        [100, 0],
        "a new node is where it was laid out, on the plane",
    );
    p.update(
        [
            { key: "a", kind: "host", x: 0, y: 0, z: 0 },
            { key: "b", kind: "host", x: 300, y: 200, z: 0 },
        ],
        [{ source: "a", target: "b", rel: "" }],
    );
    p.tick();
    const mid = p.nodes.get("b");
    assert.ok(mid.x > 100 && mid.x < 300, "an existing node eases toward its new place");
    assert.ok(settle() < 200);
    assert.deepEqual([p.nodes.get("b").x, p.nodes.get("b").y], [300, 200]);
    p.drag("b", { x: -50, y: 40, z: 0 });
    p.release("b");
    settle();
    assert.deepEqual([p.nodes.get("b").x, p.nodes.get("b").y], [-50, 40], "no springs pull a dropped node back");
    assert.ok(p.togglePin("b"));
    p.update(
        [
            { key: "a", kind: "host", x: 0, y: 0, z: 0 },
            { key: "b", kind: "host", x: 500, y: 500, z: 0 },
        ],
        [],
    );
    settle();
    assert.deepEqual(
        [p.nodes.get("b").x, p.nodes.get("b").y],
        [-50, 40],
        "a pinned node keeps its place across layouts",
    );
});

test("drag moves neighbors, release settles, pins and positions survive updates", () => {
    const p = new GraphPhysics(CONFIG);
    const nodes = [
        { key: "a", id: "a", kind: "goal", lane: "a", x: 0, y: 0, z: 0 },
        { key: "b", id: "b", kind: "library", lane: "a", x: 100, y: 20, z: 20 },
    ];
    const links = [{ source: "a", target: "b", rel: "basis" }];
    p.update(nodes, links);
    p.drag("a", { x: 400, y: 300, z: 200 });
    const before = { ...p.nodes.get("b") };
    for (let i = 0; i < 30; i++) p.tick();
    assert.ok(p.nodes.get("b").x > before.x);
    assert.equal(p.nodes.get("a").x, 400);
    p.release("a");
    assert.equal(p.nodes.get("a").fx, null);
    p.togglePin("b");
    const pinned = { ...p.nodes.get("b") };
    p.update(nodes, [...links, ...links]);
    assert.equal(p.sim.force("link").links().length, 1);
    for (let i = 0; i < 400; i++) p.tick();
    assert.equal(p.tick(), false);
    for (const axis of ["x", "y", "z"]) {
        assert.equal(p.nodes.get("b")[axis], pinned[axis]);
        assert.ok(Number.isFinite(p.nodes.get("a")[axis]));
    }
    p.togglePin("b");
    assert.equal(p.nodes.get("b").fx, null);
    p.update([nodes[0]], links);
    assert.equal(p.sim.force("link").links().length, 0);
    p.sim.stop();
});

test("spacing grows with node size and connectivity", () => {
    const a = { key: "a", kind: "item" };
    const b = { key: "b", kind: "item" };
    const edge = { source: a, target: b, distance: 60 };
    const sparse = linkDistance(
        CONFIG,
        edge,
        new Map([
            ["a", 1],
            ["b", 1],
        ]),
    );
    const dense = linkDistance(
        CONFIG,
        edge,
        new Map([
            ["a", 16],
            ["b", 1],
        ]),
    );
    assert.ok(dense > sparse);
    a.kind = "goal";
    b.kind = "goal";
    assert.ok(
        linkDistance(
            CONFIG,
            edge,
            new Map([
                ["a", 1],
                ["b", 1],
            ]),
        ) > sparse,
    );
});

test("nodes drift toward their lane anchor's height, nodes without a lane toward zero", () => {
    // 彼此隔得比斥力的作用距离远，只看车道的那一点拉力
    const p = new GraphPhysics(CONFIG);
    p.update(
        [
            { key: "goal:g", id: "g", kind: "goal", x: 0, y: -900, z: 0 },
            { key: "k:1", id: "1", kind: "library", lane: "g", x: 2000, y: 0, z: 0 },
            { key: "k:2", id: "2", kind: "library", x: -2000, y: -900, z: 0 },
        ],
        [],
    );
    p.togglePin("goal:g");
    while (p.tick()) {
        // 等仿真降温.
    }
    assert.ok(p.nodes.get("k:1").y < -10, `the laned node moves toward its goal (${p.nodes.get("k:1").y})`);
    assert.ok(p.nodes.get("k:2").y > -890, `the unlaned node moves toward zero (${p.nodes.get("k:2").y})`);
});

test("all dashed relations attract their endpoints with semantic distances", () => {
    for (const rel of ["basis", "blocked_by", "targets"]) {
        const p = new GraphPhysics(CONFIG);
        p.update(
            [
                { key: "a", id: "a", kind: "goal", x: 0, y: 0, z: 0 },
                { key: "b", id: "b", kind: "library", x: 1200, y: 0, z: 0 },
            ],
            [{ source: "a", target: "b", rel }],
        );
        p.togglePin("a");
        for (let i = 0; i < 60; i++) p.tick();
        assert.ok(p.nodes.get("b").x < 900, rel);
        assert.ok(p.nodes.get("b").x > 50, rel);
        assert.equal(p.sim.force("link").links().length, 1);
        p.sim.stop();
    }
});

test("appearance-only updates keep the settled simulation and all effective relationships", () => {
    const physics = new GraphPhysics(CONFIG);
    const nodes = [
        { key: "a", id: "a", kind: "goal", x: 0, y: 0, z: 0 },
        { key: "b", id: "b", kind: "library", x: 180, y: 30, z: 0 },
    ];
    const links = [{ source: "a", target: "b", rel: "basis" }];
    physics.update(nodes, links);
    while (physics.tick()) {
        // 等仿真降温.
    }
    const settled = physics.nodes;
    assert.equal(
        physics.update(
            nodes.map((node) => ({ ...node, title: "Updated" })),
            links,
        ),
        false,
    );
    assert.equal(physics.nodes, settled);
    assert.equal(physics.active(), false);
    assert.equal(physics.update(nodes, [{ ...links[0], rel: "targets" }]), true);
    assert.equal(physics.sim.force("link").links().length, 1);
    assert.equal(physics.active(), true);
});

test("3D node tags sit at their node's depth so foreground nodes occlude background tags", () => {
    const camera = new PerspectiveCamera(36, 1200 / 800, 1, 60000);
    camera.position.set(0, 0, 1200);
    camera.lookAt(0, 0, 0);
    camera.updateMatrixWorld();
    camera.updateProjectionMatrix();

    const mat = new MeshBasicMaterial();
    const bgAnchor = new Vector3(-60, 0, -400);
    const bgLabel = new Mesh(new PlaneGeometry(1, 1), mat);
    bgLabel.userData = { key: "bg", isLabel: true };
    assert.equal(placeLabel(bgLabel, bgAnchor, 21, { w: 140, h: 20 }, camera, 1200, 800, 1), true);

    // 前景节点正挡在背景节点标签的屏幕位置前面：光线投射与深度缓冲均先命中前景节点而非后方标签
    const fgNode = new Mesh(new BoxGeometry(60, 60, 60), mat);
    fgNode.userData = { key: "fg", isNode: true };
    fgNode.position.set(bgLabel.position.x, bgLabel.position.y, 200);
    fgNode.updateMatrixWorld();

    const ndc = bgLabel.position.clone().project(camera);
    const ray = new Raycaster();
    ray.setFromCamera(new Vector2(ndc.x, ndc.y), camera);
    const hits = ray.intersectObjects([fgNode, bgLabel], false);
    assert.equal(hits.length, 2);
    assert.equal(hits[0].object, fgNode);
    assert.ok(hits[0].distance < hits[1].distance);

    // 贴近放大时标签左缘始终在自身节点半径外侧，不会被自身几何体切穿
    camera.position.set(0, 0, 220);
    camera.updateMatrixWorld();
    assert.equal(placeLabel(bgLabel, new Vector3(0, 0, 0), 30, { w: 120, h: 20 }, camera, 1200, 800, 1), true);
    const leftEdgeX = bgLabel.position.x - bgLabel.scale.x / 2;
    assert.ok(leftEdgeX > 30);
});

test("labels shrink with the row pitch and still fit one per row at the farthest zoom", () => {
    assert.equal(labelShrink(60), 1, "a roomy row keeps the label's size");
    for (const row of [30, 22, 19, LABEL_ROW_MIN]) {
        const k = labelShrink(row);
        assert.ok((20 + LABEL_MARGIN) * k <= row + 1e-9, `a ${row}px row holds its label`);
    }
    assert.equal(labelShrink(4), labelShrink(LABEL_ROW_MIN), "never smaller than the readable floor");
});

test("a planar simulation keeps every node on z = 0", () => {
    const p = new GraphPhysics({ ...CONFIG, laneKind: undefined, planar: true });
    const nodes = [
        { key: "a", kind: "goal", x: 0, y: 0, z: 0 },
        { key: "b", kind: "library", x: 40, y: 10, z: 300 },
        { key: "c", kind: "item", x: -30, y: 25, z: -120 },
    ];
    p.update(nodes, [
        { source: "a", target: "b", rel: "basis" },
        { source: "a", target: "c", rel: "targets" },
    ]);
    p.drag("c", { x: -200, y: 80, z: 500 });
    for (let i = 0; i < 120; i++) p.tick();
    for (const n of p.nodes.values()) assert.equal(n.z, 0);
    assert.ok(p.nodes.get("b").x !== 40 || p.nodes.get("b").y !== 10);
    assert.equal(p.sim.force("z"), undefined);
    p.sim.stop();
});
