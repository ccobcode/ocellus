// 主机派生图的纯函数视图模型: 派生森林构建, 折叠圆环与自左向右树形布局.
import type { GraphLink, GraphNode } from "@ocellus/design";
import { labelWidth } from "./model.ts";
import type { Derivation, DerivationHost, RelationKind } from "@/ocellus/lib/api";

/** 单台主机默认展开的子节点上限 (仅超出 1 台时不折叠). */
export const CHILD_LIMIT = 8;

/** 布局间距常量 (世界单位; ELBOW_BACK 为折线竖段留出关系文字空间). */
export const ROW = 56;
const COLUMN_ROOM = 260;
const ELBOW_BACK = 210;
const FAMILY_GAP = 24;

/** 派生森林节点; 主机键包含组织 ID 以隔离跨组织实例. */
export interface DerivationNode {
    key: string;
    kind: "all" | "organization" | "host";
    title: string;
    organizationID: number;
    host?: DerivationHost;
    parent: string | null;
    children: string[];
    /** 非主来路的补充派生关系 (选中时绘制虚线). */
    alsoFrom: string[];
    alsoTo: string[];
    relations: RelationKind[];
    registered: boolean;
    derived: boolean;
    /** 非组织成员的外部来源主机. */
    outside: boolean;
}

export interface DerivationForest {
    root: string;
    nodes: Map<string, DerivationNode>;
}

const byTitle = (nodes: Map<string, DerivationNode>) => (a: string, b: string) =>
    (nodes.get(a)?.title ?? a).localeCompare(nodes.get(b)?.title ?? b, undefined, { numeric: true });

/** 构建派生森林: 每台主机挂于最早派生来源下, 成环时优先在登记节点 (否则最小 ID) 处断环至组织根. */
export function buildForest(
    data: Derivation,
    organizations: readonly { id: number; name: string }[],
    allTitle: string,
): DerivationForest {
    const hosts = new Map(data.hosts.map((h) => [h.id, h]));
    const orgIDs = [...new Set(data.entries.map((e) => e.organization_id))];
    const nameOf = (id: number) => organizations.find((o) => o.id === id)?.name ?? `#${id}`;
    const nodes = new Map<string, DerivationNode>();
    const add = (node: Omit<DerivationNode, "children" | "alsoFrom" | "alsoTo">) => {
        const full = { ...node, children: [], alsoFrom: [], alsoTo: [] };
        nodes.set(node.key, full);
        return full;
    };
    const single = orgIDs.length === 1;
    const root = single ? `o:${orgIDs[0]}` : "all";
    if (!single)
        add({
            key: "all",
            kind: "all",
            title: allTitle,
            organizationID: 0,
            parent: null,
            relations: [],
            registered: false,
            derived: false,
            outside: false,
        });
    orgIDs.sort((a, b) => nameOf(a).localeCompare(nameOf(b), undefined, { numeric: true }));
    for (const org of orgIDs) {
        const orgKey = `o:${org}`;
        add({
            key: orgKey,
            kind: "organization",
            title: nameOf(org),
            organizationID: org,
            parent: single ? null : "all",
            relations: [],
            registered: false,
            derived: false,
            outside: false,
        });
        const keyOf = (id: number) => `h:${org}:${id}`;
        const entries = data.entries.filter((e) => e.organization_id === org);
        const members = new Set(entries.map((e) => e.host_id));
        const hostNode = (id: number) =>
            nodes.get(keyOf(id)) ??
            add({
                key: keyOf(id),
                kind: "host",
                title: hosts.get(id)?.key ?? `#${id}`,
                organizationID: org,
                host: hosts.get(id),
                parent: orgKey,
                relations: [],
                registered: false,
                derived: false,
                outside: !members.has(id),
            });
        const sources = new Map<number, number[]>();
        for (const e of entries) {
            const node = hostNode(e.host_id);
            if (!e.source_host_id) {
                node.registered = true;
                continue;
            }
            hostNode(e.source_host_id);
            node.derived = true;
            const list = sources.get(e.host_id) ?? [];
            if (!list.includes(e.source_host_id)) {
                if (!list.length) node.relations = e.relations;
                list.push(e.source_host_id);
            }
            sources.set(e.host_id, list);
        }
        for (const [id, list] of sources) {
            const node = nodes.get(keyOf(id)) as DerivationNode;
            node.parent = keyOf(list[0]);
            for (const other of list.slice(1)) {
                node.alsoFrom.push(keyOf(other));
                nodes.get(keyOf(other))?.alsoTo.push(node.key);
            }
        }
        // 断开派生环路.
        const settled = new Set<string>([orgKey]);
        for (const id of members) {
            for (;;) {
                const path: string[] = [];
                let at: string | null = keyOf(id);
                while (at && !settled.has(at) && !path.includes(at)) {
                    path.push(at);
                    at = nodes.get(at)?.parent ?? null;
                }
                if (!at || settled.has(at)) {
                    for (const k of path) settled.add(k);
                    break;
                }
                const ring = path.slice(path.indexOf(at)).map((k) => nodes.get(k) as DerivationNode);
                const cut =
                    ring.find((n) => n.registered) ??
                    ring.reduce((a, b) => ((a.host?.id ?? 0) <= (b.host?.id ?? 0) ? a : b));
                if (cut.parent) {
                    cut.alsoFrom.unshift(cut.parent);
                    nodes.get(cut.parent)?.alsoTo.push(cut.key);
                }
                cut.parent = orgKey;
                cut.relations = [];
            }
        }
    }
    for (const node of nodes.values()) if (node.parent) nodes.get(node.parent)?.children.push(node.key);
    const order = byTitle(nodes);
    for (const node of nodes.values()) node.children.sort(order);
    return { root, nodes };
}

/** 折叠圆环键: 组织下收起无派生种子, 主机下收起超限子节点. */
export const ringKey = (owner: string) => `ring:${owner}`;
export const ringOwner = (key: string) => (key.startsWith("ring:") ? key.slice(5) : null);

const isIdle = (node: DerivationNode) => !node.children.length && !node.outside;

function visibleChildren(forest: DerivationForest, key: string, expanded: ReadonlySet<string>) {
    const node = forest.nodes.get(key);
    if (!node) return { shown: [], hidden: 0 };
    const open = expanded.has(ringKey(key));
    if (node.kind === "organization") {
        const kids = node.children.map((k) => forest.nodes.get(k) as DerivationNode);
        const idle = kids.filter(isIdle);
        const active = kids.filter((n) => !isIdle(n)).map((n) => n.key);
        if (idle.length > 1 && !open) return { shown: active, hidden: idle.length };
        return { shown: [...active, ...idle.map((n) => n.key)], hidden: 0 };
    }
    if (node.children.length > CHILD_LIMIT + 1 && !open)
        return { shown: node.children.slice(0, CHILD_LIMIT), hidden: node.children.length - CHILD_LIMIT };
    return { shown: node.children, hidden: 0 };
}

/** 计算展示目标节点集合所需展开的圆环键. */
export function ringsHiding(forest: DerivationForest, keys: Iterable<string>) {
    const rings = new Set<string>();
    for (const key of keys) {
        let at = forest.nodes.get(key);
        while (at?.parent) {
            const { shown, hidden } = visibleChildren(forest, at.parent, new Set());
            if (hidden && !shown.includes(at.key)) rings.add(ringKey(at.parent));
            at = forest.nodes.get(at.parent);
        }
    }
    return rings;
}

export function lineage(forest: DerivationForest, key: string) {
    const chain: DerivationNode[] = [];
    for (let at = forest.nodes.get(key); at; at = at.parent ? forest.nodes.get(at.parent) : undefined)
        chain.unshift(at);
    return chain;
}

export function matchesOf(forest: DerivationForest, query: string) {
    const q = query.trim().toLowerCase();
    if (!q) return [];
    return [...forest.nodes.values()].filter((n) => n.kind === "host" && n.title.toLowerCase().includes(q));
}

function lookOf(node: DerivationNode): { tone: string; solid: boolean } {
    if (node.kind === "all") return { tone: "ink", solid: false };
    if (node.kind === "organization") return { tone: "ink", solid: true };
    return { tone: node.outside ? "muted" : "ink", solid: node.host?.kind === "ip" };
}

export interface DerivationScene {
    nodes: GraphNode[];
    links: GraphLink[];
    childrenOf: Map<string, string[]>;
    rings: Map<string, number>;
    bounds: { minX: number; minY: number; maxX: number; maxY: number };
}

/** 生成自左向右折线布局的派生树场景 (组织与根与首个子节点齐平, 主机在其子节点居中). */
export function derivationScene(
    forest: DerivationForest,
    expanded: ReadonlySet<string>,
    ringTitle: (owner: DerivationNode, hidden: number) => string,
): DerivationScene {
    const childrenOf = new Map<string, string[]>();
    const rings = new Map<string, number>();
    const depthOf = new Map<string, number>();
    const titleOf = new Map<string, { title: string; badge?: string }>();
    const walk = (key: string, depth: number) => {
        const node = forest.nodes.get(key) as DerivationNode;
        depthOf.set(key, depth);
        const assets = node.host?.assets ?? 0;
        titleOf.set(key, { title: node.title, badge: assets > 0 ? String(assets) : undefined });
        const { shown, hidden } = visibleChildren(forest, key, expanded);
        const kids = [...shown];
        for (const kid of shown) walk(kid, depth + 1);
        if (hidden) {
            const ring = ringKey(key);
            rings.set(ring, hidden);
            depthOf.set(ring, depth + 1);
            titleOf.set(ring, { title: ringTitle(node, hidden) });
            kids.push(ring);
        }
        childrenOf.set(key, kids);
    };
    walk(forest.root, 0);

    // 按代计算列坐标.
    const widest: number[] = [];
    for (const [key, depth] of depthOf) {
        const { title, badge } = titleOf.get(key) as { title: string; badge?: string };
        widest[depth] = Math.max(widest[depth] ?? 0, labelWidth(title, badge));
    }
    const columnX: number[] = [0];
    for (let d = 1; d < widest.length; d++) columnX[d] = columnX[d - 1] + widest[d - 1] + COLUMN_ROOM;

    // 排布行坐标.
    const y = new Map<string, number>();
    let cursor = 0;
    const place = (key: string): number => {
        const kids = childrenOf.get(key) ?? [];
        if (!kids.length) {
            const at = -cursor;
            cursor += ROW;
            y.set(key, at);
            return at;
        }
        const kind = forest.nodes.get(key)?.kind;
        const ys = kids.map((kid, i) => {
            if (
                kind === "organization" &&
                i > 0 &&
                (childrenOf.get(kid)?.length || childrenOf.get(kids[i - 1])?.length)
            )
                cursor += FAMILY_GAP;
            return place(kid);
        });
        // 组织与根对齐首个子节点以便首屏可见, 主机居中.
        const at = kind === "host" ? (ys[0] + ys[ys.length - 1]) / 2 : ys[0];
        y.set(key, at);
        return at;
    };
    place(forest.root);

    const nodes: GraphNode[] = [];
    const links: GraphLink[] = [];
    let [minX, minY, maxX, maxY] = [0, 0, 0, 0];
    for (const [key, depth] of depthOf) {
        const x = columnX[depth];
        const at = y.get(key) ?? 0;
        const { title, badge } = titleOf.get(key) as { title: string; badge?: string };
        const node = forest.nodes.get(key);
        nodes.push(
            node
                ? { key, kind: node.kind, title, badge, ...lookOf(node), x, y: at, z: 0 }
                : { key, kind: "group", title, tone: "muted", solid: false, x, y: at, z: 0 },
        );
        minX = Math.min(minX, x);
        maxX = Math.max(maxX, x + labelWidth(title, badge));
        minY = Math.min(minY, at);
        maxY = Math.max(maxY, at);
    }
    for (const [parent, kids] of childrenOf)
        for (const kid of kids) {
            const relations = forest.nodes.get(kid)?.relations ?? [];
            links.push({
                id: `${parent}>${kid}`,
                source: parent,
                target: kid,
                label: relations.length ? relations.map((r) => r.toUpperCase()).join(", ") : undefined,
                elbow: columnX[depthOf.get(kid) ?? 0] - ELBOW_BACK,
            });
        }
    return { nodes, links, childrenOf, rings, bounds: { minX, minY: minY - ROW / 2, maxX, maxY: maxY + ROW / 2 } };
}

export function litOf(forest: DerivationForest, scene: DerivationScene, key: string) {
    const lit = new Set(lineage(forest, key).map((n) => n.key));
    const down = (at: string) => {
        lit.add(at);
        for (const kid of scene.childrenOf.get(at) ?? []) down(kid);
    };
    down(key);
    return lit;
}
