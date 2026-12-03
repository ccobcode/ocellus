import test from "node:test";
import assert from "node:assert/strict";
import {
    DASHED_RELS,
    MAIN_RELATIONS,
    changeText,
    connectionsByFlow,
    defaultFocusGoal,
    graphChanges,
    highlightByFlow,
    mergeChanges,
    nodeKey,
    referenceLinks,
    referenceSprings,
    selectGraph,
    traceLabel,
} from "../web/motive/graph-model.js";
import { RELATION_RULES } from "../src/graph-contract.js";

const node = (kind, id, extra = {}) => ({ kind, id, title: id, ...extra });
const edge = (src, rel, dst) => ({
    source_node_type: src[0],
    source_node_id: src[1],
    rel,
    target_node_type: dst[0],
    target_node_id: dst[1],
});
const data = {
    nodes: [
        node("goal", "g"),
        node("knowledge", "i"),
        node("hypothesis", "h"),
        node("task", "t"),
        node("log", "l"),
        node("goal_review", "r"),
    ],
    edges: [
        edge(["knowledge", "i"], "verifies", ["hypothesis", "h"]),
        edge(["task", "t"], "produces", ["knowledge", "i"]),
        edge(["goal_review", "r"], "reviews", ["goal", "g"]),
        edge(["knowledge", "i"], "basis", ["log", "l"]),
    ],
};

test("solid vs dashed relations partition all registered relation types cleanly", () => {
    const all = Object.keys(RELATION_RULES).sort();
    for (const rel of DASHED_RELS) assert.equal(MAIN_RELATIONS.has(rel), false, `${rel} is dashed, not solid`);
    assert.deepEqual([...new Set([...MAIN_RELATIONS, ...DASHED_RELS])].sort(), all);
});

test("selectGraph: by default only trunk kinds and trunk edges with both ends visible; expand kinds", () => {
    const main = selectGraph(data);
    assert.deepEqual(
        main.nodes.map((item) => item.id),
        ["g", "i", "h", "t"],
    );
    assert.deepEqual(
        main.edges.map((item) => item.rel),
        ["verifies", "produces"],
    );
    const expanded = selectGraph(data, { expandedKinds: new Set(["goal_review"]) });
    assert.deepEqual(
        expanded.nodes.map((item) => item.id),
        ["g", "i", "h", "t", "r"],
    );
    assert.deepEqual(
        expanded.edges.map((item) => item.rel),
        ["verifies", "produces", "reviews"],
    );
});

test("highlightByFlow: sources / both / uses each walk depth levels along the drawn direction; tests is knowledge entry → hypothesis; basis materials count as sources", () => {
    // t 产出 i, i 支持 g, i 检验 h (i → h), r 审查 g; 线 l → i 标作依据
    const links = [
        { id: "1", source: "t", target: "i", rel: "produces" },
        { id: "2", source: "i", target: "g", rel: "supports_goal" },
        { id: "3", source: "i", target: "h", rel: "verifies" },
        { id: "4", source: "r", target: "g", rel: "reviews" },
        { id: "5", source: "l", target: "i", rel: "basis" },
    ];
    const keys = ["t", "i", "g", "h", "r", "l"];
    const lit = (dir, depth, root = "i") => highlightByFlow(keys, links, root, { dir, depth });
    // 知识库的来源: 执行它的任务与它引用的日志; 用途: 它支持的目标与它检验的假设
    assert.deepEqual([...lit("up", "1").up].sort(), ["l", "t"]);
    assert.deepEqual([...lit("up", "1").links].sort(), ["1", "5"]);
    assert.deepEqual([...lit("down", "1").down].sort(), ["g", "h"]);
    assert.deepEqual([...lit("down", "1").links].sort(), ["2", "3"]);
    assert.deepEqual([...lit("both", "1").nodes].sort(), ["g", "h", "i", "l", "t"]);
    // 目标的来源: 一层是支持它的知识库与审查, 全部层再到执行知识库的任务与知识库引用的日志
    assert.deepEqual([...lit("up", "1", "g").up].sort(), ["i", "r"]);
    assert.deepEqual([...lit("up", "all", "g").up].sort(), ["i", "l", "r", "t"]);
    // 两边不混着走: 目标没有用途, 从目标往下什么都不点亮
    assert.equal(lit("down", "all", "g").down.size, 0);
    // 两层: 从任务往下到知识库, 再到知识库的用途
    assert.deepEqual([...lit("down", "2", "t").down].sort(), ["g", "h", "i"]);
    assert.equal(highlightByFlow(keys, links, "missing").nodes.size, 0);
    // 任务调查的假设在它的下游: 任务 → 假设
    const more = [...links, { id: "6", source: "t", target: "h", rel: "targets" }];
    assert.deepEqual([...highlightByFlow(keys, more, "t", { dir: "down", depth: "1" }).down].sort(), ["h", "i"]);
    assert.deepEqual([...highlightByFlow(keys, more, "h", { dir: "up", depth: "1" }).up].sort(), ["i", "t"]);
});

test("referenceLinks: dashed lines follow the stored direction; a task's basis and investigations are drawn by default", () => {
    const nodes = [
        node("goal", "g"),
        node("knowledge", "i"),
        node("hypothesis", "h"),
        node("task", "t"),
        node("task", "t0"),
        node("log", "l"),
    ];
    const visible = new Set(nodes.map((item) => nodeKey(item.kind, item.id)));
    const edges = [
        { edge_id: "e1", ...edge(["task", "t"], "basis", ["knowledge", "i"]) },
        { edge_id: "e2", ...edge(["task", "t"], "blocked_by", ["task", "t0"]) },
        { edge_id: "e3", ...edge(["task", "t"], "targets", ["hypothesis", "h"]) },
        { edge_id: "e5", ...edge(["knowledge", "i"], "basis", ["log", "l"]) },
        { edge_id: "e6", ...edge(["task", "t"], "produces", ["knowledge", "i"]) },
    ];
    const drawn = referenceLinks(edges, visible).map((link) => [link.id, link.source, link.target, link.always]);
    assert.deepEqual(drawn, [
        ["e1", "task:t", "knowledge:i", true],
        ["e2", "task:t", "task:t0", false],
        ["e3", "task:t", "hypothesis:h", true],
        ["e5", "knowledge:i", "log:l", false],
    ]);
    // 一端看不见的不画
    assert.deepEqual(
        referenceLinks(edges, new Set(["task:t", "hypothesis:h"])).map((link) => link.id),
        ["e3"],
    );
});

test("referenceLinks: a finding's basis (finding → knowledge entry) is drawn in the stored direction, by default", () => {
    const nodes = [node("knowledge", "i"), node("finding", "f")];
    const visible = new Set(nodes.map((item) => nodeKey(item.kind, item.id)));
    const edges = [{ edge_id: "b", ...edge(["finding", "f"], "basis", ["knowledge", "i"]) }];
    assert.deepEqual(
        referenceLinks(edges, visible).map((link) => [link.source, link.target, link.always]),
        [["finding:f", "knowledge:i", true]],
    );
});

test("traceLabel: the one-click trace-the-whole-chain button is named by kind: goal basis, knowledge entry logs, hypothesis tests, other sources", () => {
    assert.deepEqual(["goal", "knowledge", "hypothesis", "task", "log"].map(traceLabel), [
        "依据",
        "日志",
        "检验",
        "来源",
        "来源",
    ]);
});

test("graphChanges / mergeChanges / changeText: nodes and status changes that appear between syncs accumulate in the notice until dismissed; viewing prefers the newest of the main graph's kinds; with equal counts the main graph's kinds come first", () => {
    const base = [node("goal", "g", { state: "open" }), node("task", "t", { state: "ready" })];
    const first = graphChanges(null, base);
    assert.deepEqual([first.added.length, first.changed], [0, 0], "第一次读到图不算新增");
    const grown = [
        node("goal", "g", { state: "open" }),
        node("task", "t", { state: "completed" }),
        node("knowledge", "i1", { state: "valid", meta: { createdAt: 10 } }),
        node("knowledge", "i2", { state: "valid", meta: { createdAt: 20 } }),
        node("log", "l", { meta: { createdAt: 30 } }),
        node("hypothesis", "h", { state: "undetermined", meta: { createdAt: 5 } }),
    ];
    const second = graphChanges(first.snapshot, grown);
    assert.deepEqual(
        second.added.map((n) => n.id),
        ["i1", "i2", "l", "h"],
    );
    assert.equal(second.changed, 1);
    let pill = mergeChanges(null, second);
    assert.equal(pill.newest.id, "i2", "日志更新, 但主图默认不显示日志, 选主图种类里最新的");
    // 假设改变状态也算一处状态变化
    const third = graphChanges(
        second.snapshot,
        grown.map((n) => (n.id === "h" ? { ...n, state: "valid" } : n)),
    );
    assert.deepEqual([third.added.length, third.changed], [0, 1]);
    pill = mergeChanges(pill, third);
    const labels = { knowledge: "知识库", log: "日志", hypothesis: "假设" };
    assert.equal(
        changeText(pill, (kind) => labels[kind]),
        "新增 4 个 · 知识库 2, 假设 1, 日志 1; 2 处状态变化",
    );
    assert.equal(mergeChanges(pill, { added: [], changed: 0 }), pill, "没有变化时原样返回");
    assert.equal(
        changeText({ counts: new Map(), changed: 3 }, () => ""),
        "3 处状态变化",
    );
});

test("connectionsByFlow: in/out direction is independent of reference category; self-loops are kept", () => {
    const edges = [
        { source_node_id: "a", target_node_id: "b", rel: "basis" },
        { source_node_id: "b", target_node_id: "b", rel: "supersedes" },
    ];
    const flow = connectionsByFlow("b", edges);
    assert.equal(flow.sources.length, 2);
    assert.equal(flow.uses.length, 1);
    assert.equal(flow.references.length, 0);
    assert.equal(flow.referencedBy.length, 1);
});

test("referenceSprings: material references become weak springs only when both ends are visible; a task pulls toward every hypothesis it investigates", () => {
    const visible = new Set(["knowledge:i", "log:l"]);
    assert.deepEqual(referenceSprings(data.edges, data.nodes, visible), [{ source: "knowledge:i", target: "log:l" }]);
    assert.deepEqual(referenceSprings(data.edges, data.nodes, new Set(["knowledge:i"])), []);
    const edges = [
        edge(["task", "t"], "targets", ["hypothesis", "h1"]),
        edge(["task", "t"], "targets", ["hypothesis", "h2"]),
    ];
    const all = new Set(["task:t", "hypothesis:h1", "hypothesis:h2"]);
    assert.deepEqual(referenceSprings(edges, [], all), [
        { source: "task:t", target: "hypothesis:h1" },
        { source: "task:t", target: "hypothesis:h2" },
    ]);
});

test("referenceSprings: no relations fabricated from node fields", () => {
    const nodes = [node("goal", "g"), node("task", "t", { meta: { spec: JSON.stringify({ goalID: "g" }) } })];
    assert.deepEqual(referenceSprings([], nodes, new Set(["goal:g", "task:t"])), []);
});

test("selectGraph: refutes and supersedes between knowledge entries are drawn as trunk edges; sources and uses split by new → old", () => {
    const pair = {
        nodes: [node("knowledge", "old"), node("knowledge", "new"), node("knowledge", "newer")],
        edges: [
            edge(["knowledge", "new"], "refutes", ["knowledge", "old"]),
            edge(["knowledge", "newer"], "supersedes", ["knowledge", "new"]),
        ],
    };
    assert.deepEqual(
        selectGraph(pair).edges.map((item) => item.rel),
        ["refutes", "supersedes"],
    );
    assert.deepEqual(
        connectionsByFlow("old", [{ rel: "refutes", source_node_id: "new", target_node_id: "old" }]).sources.map(
            (item) => item.otherID,
        ),
        ["new"],
        "旧知识库的来源里是推翻它的新知识库",
    );
});

test("entering Graph focuses the newest in-progress goal by default, the newest of all goals when none is in progress, and nothing when there are no goals", () => {
    const graph = (...goals) => ({ nodes: new Map(goals.map((g) => [g.id, { kind: "goal", ...g }])) });
    assert.equal(
        defaultFocusGoal(
            graph(
                { id: "old", state: "open", at: 10 },
                { id: "new", state: "open", at: 30 },
                { id: "met", state: "met", at: 50 },
            ),
        ),
        "new",
        "进行中的优先, 达成的再新也不选",
    );
    assert.equal(
        defaultFocusGoal(graph({ id: "a", state: "met", at: 10 }, { id: "b", state: "abandoned", at: 20 })),
        "b",
        "没有进行中的取全部里最新建的",
    );
    assert.equal(defaultFocusGoal(graph({ id: "d", state: "met", at: 40 }, { id: "o", state: "open", at: 5 })), "o");
    assert.equal(defaultFocusGoal(graph({ id: "x", state: "open", at: 7 }, { id: "y", state: "open", at: 7 })), "y");
    const mixed = graph({ id: "g", state: "open", at: 1 });
    mixed.nodes.set("i", { id: "i", kind: "knowledge", state: "valid", at: 99 });
    assert.equal(defaultFocusGoal(mixed), "g", "只看目标");
    assert.equal(defaultFocusGoal({ nodes: new Map() }), null);
});
