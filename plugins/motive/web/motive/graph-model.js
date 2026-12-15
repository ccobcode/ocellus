import { REFERENCE_DIRECTIONS } from "../../src/graph-contract.js";
import { walkGraph } from "../../src/graph-walk.js";
// 关联链视图模型 (纯函数, 面板与 3D 场景共用): 边方向与存储关系一致 (source → target), 来源与用途高亮沿同向传播.
import { labels, t } from "./i18n.js";

export const MAIN_RELATIONS = new Set([
    "has_host",
    "has_asset",
    "resolves",
    "produces",
    "covers",
    "verifies",
    "reviews",
    "refutes",
    "supersedes",
    "concludes",
]);
/** 主图默认显示的种类; 其余 (日志, 资源, 审查) 按需展开. */
export const MAIN_NODE_KINDS = new Set([
    "host",
    "asset",
    "goal",
    "hypothesis",
    "task",
    "knowledge",
    "finding",
    "digest",
]);

/** GraphScene 3D 场景配置 (几何体, 半径, 边弹簧 [理想长度, 刚度], 车道锚点种类与色调 token). */
export const SCENE_CONFIG = {
    shapes: {
        host: ["cylinder", 15, 15, 34, 6],
        asset: ["cylinder", 11, 11, 24, 8],
        digest: ["dodecahedron", 23, 0],
        goal: ["octahedron", 30, 0],
        hypothesis: ["tetrahedron", 28, 0],
        task: ["box", 30, 30, 30],
        knowledge: ["icosahedron", 21, 0],
        finding: ["dodecahedron", 23, 0],
        resource: ["capsule", 11, 16, 2, 8],
        log: ["box", 32, 10, 12],
        goal_review: ["torus", 15, 4, 6, 24],
    },
    fallbackShape: "knowledge",
    scale: { goal: 1.25 },
    radius: { goal: 36, hypothesis: 34, task: 32, knowledge: 26, finding: 28 },
    defaultRadius: 24,
    links: {
        produces: [100, 0.7],
        has_host: [100, 0.6],
        has_asset: [80, 0.6],
        resolves: [80, 0.6],
        asset_ref: [120, 0.4],
        basis: [100, 0.6],
        concludes: [100, 0.6],
        verifies: [120, 0.5],
        targets: [120, 0.5],
        blocked_by: [140, 0.35],
        refutes: [100, 0.5],
        supersedes: [100, 0.5],
    },
    defaultLink: [160, 0.15],
    laneKind: "goal",
    tones: {
        live: "--live",
        warning: "--warning-solid",
        danger: "--danger-solid",
        success: "--success-solid",
        muted: "--fg-muted",
    },
};

export const nodeKey = (kind, id) => `${kind}:${id}`;

/** 引用类关系 (以虚线渲染, 区别于主干实线). */
export const REFERENCE_RELS = new Set(["basis", "blocked_by", "targets", "context", "asset_ref"]);
/** 按存储方向归类入出边, 并按共享图契约 (REFERENCE_DIRECTIONS) 归类引用与被引用. */
export function connectionsByFlow(id, edges) {
    const sources = [],
        uses = [],
        references = [],
        referencedBy = [];
    for (const edge of edges ?? []) {
        if (edge.target_node_id === id) {
            sources.push({ edge, otherID: edge.source_node_id });
            if (REFERENCE_DIRECTIONS[edge.rel] === "incoming") references.push({ edge, otherID: edge.source_node_id });
            if (REFERENCE_DIRECTIONS[edge.rel] === "outgoing")
                referencedBy.push({ edge, otherID: edge.source_node_id });
        }
        if (edge.source_node_id === id) {
            uses.push({ edge, otherID: edge.target_node_id });
            if (REFERENCE_DIRECTIONS[edge.rel] === "incoming")
                referencedBy.push({ edge, otherID: edge.target_node_id });
            if (REFERENCE_DIRECTIONS[edge.rel] === "outgoing") references.push({ edge, otherID: edge.target_node_id });
        }
    }
    return { sources, uses, references, referencedBy };
}

/** Automator 登记的系统任务 (默认隐藏, 随 goal_review 类别一并展开). */
export const isSystemTask = (node) => node?.kind === "task" && node.created_by?.kind === "automator";

/** 筛选可见主图子图 (主干种类 + 展开种类 + 两端可见的主干边). */
export function selectGraph(data, { expandedKinds = new Set() } = {}) {
    const visibleKinds = new Set([...MAIN_NODE_KINDS, ...expandedKinds]);
    const showSystem = expandedKinds.has("goal_review");
    const nodes = (data?.nodes ?? []).filter(
        (node) => visibleKinds.has(node.kind) && (showSystem || !isSystemTask(node)),
    );
    const visible = new Set(nodes.map((node) => nodeKey(node.kind, node.id)));
    const edges = (data?.edges ?? []).filter(
        (edge) =>
            MAIN_RELATIONS.has(edge.rel) &&
            visible.has(nodeKey(edge.source_node_type, edge.source_node_id)) &&
            visible.has(nodeKey(edge.target_node_type, edge.target_node_id)),
    );
    return { nodes, edges };
}

const syncState = (node) => node.state ?? "";
const createdOf = (node) => node.created_at ?? node.meta?.createdAt ?? 0;

/** 对比两次同步的节点快照 (prev 为 null 时仅建快照, 零增量). */
export function graphChanges(prev, nodes) {
    const added = [];
    let changed = 0;
    if (prev)
        for (const node of nodes ?? []) {
            if (!prev.has(node.id)) added.push(node);
            else if (prev.get(node.id) !== syncState(node)) changed++;
        }
    return { added, changed, snapshot: new Map((nodes ?? []).map((node) => [node.id, syncState(node)])) };
}
/** 累计增量提示并挑选定位目标 (主图默认显示的节点优先于辅助种类). */
export function mergeChanges(pill, { added, changed }) {
    if (!added.length && !changed) return pill;
    const counts = new Map(pill?.counts ?? []);
    for (const node of added) counts.set(node.kind, (counts.get(node.kind) ?? 0) + 1);
    const rank = (node) => (node ? [MAIN_NODE_KINDS.has(node.kind) ? 1 : 0, createdOf(node)] : [-1, 0]);
    let newest = pill?.newest ?? null;
    for (const node of added) {
        const [a, b] = rank(node);
        const [c, d] = rank(newest);
        if (a > c || (a === c && b >= d)) newest = node;
    }
    return { counts, changed: (pill?.changed ?? 0) + changed, newest };
}
const PILL_ORDER = ["goal", "hypothesis", "task", "knowledge", "finding", "resource", "log", "goal_review"];
const pillRank = (kind) => (PILL_ORDER.includes(kind) ? PILL_ORDER.indexOf(kind) : PILL_ORDER.length);
export function changeText(pill, labelOf) {
    const total = [...pill.counts.values()].reduce((sum, n) => sum + n, 0);
    const kinds = [...pill.counts]
        .sort((a, b) => b[1] - a[1] || pillRank(a[0]) - pillRank(b[0]))
        .slice(0, 3)
        .map(([kind, n]) => t("graph.kindCount", { label: labelOf(kind), count: n }))
        .join(t("common.listSeparator"));
    return [
        total ? t("graph.added", { total, kinds }) : "",
        pill.changed ? t("graph.changed", { count: pill.changed }) : "",
    ]
        .filter(Boolean)
        .join(t("common.clauseSeparator"));
}

const TRACE_LABEL = labels("trace", ["goal", "finding", "knowledge", "hypothesis"]);
export const traceLabel = (kind) => TRACE_LABEL[kind] ?? t("trace.other");

export const DASHED_RELS = new Set(["basis", "blocked_by", "targets", "context", "asset_ref"]);
const DRAWN_REVERSED = new Set();
/** 默认常驻显示的虚线: targets, asset_ref 及任务/发现的 basis; 其余虚线在选中时显示. */
const drawnByDefault = (edge) =>
    edge.rel === "targets" ||
    edge.rel === "asset_ref" ||
    (edge.rel === "basis" && (edge.source_node_type === "task" || edge.source_node_type === "finding"));

/** 生成两端可见的引用虚线列表 (方向与存储一致, always 标明默认常驻显示). */
export function referenceLinks(edges, visibleKeys) {
    const links = (edges ?? [])
        .filter((edge) => DASHED_RELS.has(edge.rel))
        .map((edge) => {
            const src = nodeKey(edge.source_node_type, edge.source_node_id);
            const dst = nodeKey(edge.target_node_type, edge.target_node_id);
            const [source, target] = DRAWN_REVERSED.has(edge.rel) ? [dst, src] : [src, dst];
            return {
                id: edge.edge_id ?? `${edge.rel}:${src}>${dst}`,
                source,
                target,
                rel: edge.rel,
                always: drawnByDefault(edge),
            };
        });
    return links.filter((link) => visibleKeys.has(link.source) && visibleKeys.has(link.target));
}

/** 沿边方向独立遍历来源 (in_depth) 与用途 (out_depth), 返回高亮节点集与连接集. */
export function highlightByFlow(keys, links, rootKey, { dir = "both", depth = "1", in_depth, out_depth } = {}) {
    const d = (value) => (value === "all" ? Infinity : Number(value));
    const { selected, before, after } = walkGraph(
        keys,
        links.map((e) => ({ from: e.source, to: e.target })),
        [rootKey],
        d(in_depth ?? (dir === "down" ? 0 : depth)),
        d(out_depth ?? (dir === "up" ? 0 : depth)),
    );
    return {
        nodes: selected,
        links: new Set(links.filter((e) => selected.has(e.source) && selected.has(e.target)).map((e) => e.id)),
        up: new Set([...before.keys()].filter((k) => k !== rootKey)),
        down: new Set([...after.keys()].filter((k) => k !== rootKey)),
    };
}

export const metaReferences = () => [];
/** 收集两端可见的引用弱弹簧 (targets 仅限指向假设). */
export function referenceSprings(edges, nodes, visibleKeys) {
    const keyOf = new Map((nodes ?? []).map((node) => [node.id, nodeKey(node.kind, node.id)]));
    const pairs = (edges ?? [])
        .filter(
            (edge) =>
                REFERENCE_RELS.has(edge.rel) && (edge.rel !== "targets" || edge.target_node_type === "hypothesis"),
        )
        .map((edge) => [
            nodeKey(edge.source_node_type, edge.source_node_id),
            nodeKey(edge.target_node_type, edge.target_node_id),
        ]);
    for (const node of nodes ?? [])
        for (const id of metaReferences(node)) pairs.push([keyOf.get(node.id), keyOf.get(id)]);
    return pairs
        .filter(([source, target]) => source !== target && visibleKeys.has(source) && visibleKeys.has(target))
        .map(([source, target]) => ({ source, target }));
}

/** 选取 Graph 默认聚焦目标: 优先最新进行中 (open) 目标, 否则最新目标. */
export function defaultFocusGoal(m) {
    let open = null;
    let any = null;
    for (const node of m.nodes.values()) {
        if (node.kind !== "goal") continue;
        if (!any || node.at >= any.at) any = node;
        if (node.state === "open" && (!open || node.at >= open.at)) open = node;
    }
    return (open ?? any)?.id ?? null;
}
