// 资产拓扑 Graph 的纯函数视图模型：引擎配置，可达树布局，取景框与高亮。
import type { GraphConfig, GraphLink, GraphNode, GraphView } from "@ocellus/design";
import type {
    AssetGraphKind,
    AssetGraphNode,
    AssetGraphRel,
    BridgeHop,
    RoutePlan,
    TopologyAsset,
    TopologyBridge,
    TopologyFinding,
    TopologyHost,
    TopologyNetwork,
    TopologyNode,
    TopologyResource,
    TopologyView,
} from "@/ocellus/lib/client";

/** 图例与筛选的节点种类（按入口到目标的拓扑顺序）。 */
export const GRAPH_KINDS: readonly Exclude<AssetGraphKind, "all" | "organization">[] = [
    "node",
    "bridge",
    "network",
    "host",
    "asset",
    "resource",
    "finding",
];

const RING = "ring:";

/** 布局参考缩放（世界单位到屏幕像素）。 */
export const READABLE_SCALE = 0.5;
/** 布局间距（世界单位）。 */
export const ROW = 60;
const COLUMN_ROOM = 140;
const ELBOW_BACK = 70;
const FAMILY_GAP = 24;
const SECTION_GAP = 2 * ROW;

/** 资产拓扑与主机派生共用的平面图引擎配置。 */
export function assetGraphConfig(text: GraphConfig["text"], row = ROW): GraphConfig {
    return {
        planar: true,
        fixed: true,
        still: true,
        headOn: true,
        shapes: {
            all: ["icosahedron", 34, 1],
            organization: ["icosahedron", 26, 0],
            node: ["box", 20, 20, 20],
            bridge: ["tetrahedron", 17, 0],
            network: ["octahedron", 26, 0],
            host: ["cylinder", 12, 12, 24, 6],
            asset: ["cylinder", 8, 8, 16, 8],
            resource: ["capsule", 7, 11, 2, 8],
            finding: ["dodecahedron", 13, 0],
            group: ["torus", 12, 2.2, 6, 32],
        },
        fallbackShape: "host",
        radius: {
            all: 38,
            organization: 30,
            node: 20,
            bridge: 20,
            network: 30,
            host: 20,
            asset: 12,
            resource: 15,
            finding: 15,
            group: 15,
        },
        defaultRadius: 18,
        tones: {
            muted: "--fg-muted",
            success: "--success-solid",
            warning: "--warning-solid",
            danger: "--danger-solid",
            critical: "--sev-critical",
            high: "--sev-high",
            medium: "--sev-medium",
            low: "--sev-low",
        },
        focusReach: 4000,
        labelBudget: Infinity,
        labelRow: row,
        text,
    };
}

const OPEN_FINDING = new Set(["draft", "confirmed", "dispatched", "retesting"]);

export function lookOf(item: {
    kind: AssetGraphKind;
    type?: string;
    status?: string;
    online?: boolean;
    ready?: boolean;
    reachable?: boolean;
    unlocated?: boolean;
}): { tone: string; solid: boolean } {
    switch (item.kind) {
        case "all":
            return { tone: "ink", solid: false };
        case "organization":
            return { tone: "ink", solid: true };
        case "node":
            if (item.online || item.status === "online") return { tone: "success", solid: true };
            return { tone: "muted", solid: false };
        case "bridge":
            if (item.ready) return { tone: "ink", solid: true };
            return { tone: "danger", solid: false };
        case "network":
            if (item.reachable === false) return { tone: "danger", solid: false };
            if (item.type === "public") return { tone: "ink", solid: false };
            return { tone: item.type === "local" ? "muted" : "ink", solid: true };
        case "host":
            return { tone: "ink", solid: item.type === "ip" };
        case "asset":
            if (item.status === "alive") return { tone: "success", solid: true };
            return { tone: "muted", solid: item.status !== "dead" };
        case "resource":
            if (item.unlocated) return { tone: "danger", solid: false };
            return item.status === "valid" ? { tone: "warning", solid: true } : { tone: "muted", solid: false };
        case "finding":
            return OPEN_FINDING.has(item.status ?? "")
                ? { tone: item.type || "medium", solid: true }
                : { tone: "muted", solid: false };
    }
}

/** 估算节点文字签的世界宽度（上限 220px）。 */
export function labelWidth(title: string, badge?: string) {
    let px = 12;
    for (const ch of title) px += (ch.codePointAt(0) ?? 0) > 0x2e80 ? 11 : 6.6;
    if (badge) px += 10 + 6.6 * badge.length;
    return 2 * Math.min(220, px) + 40;
}

export interface ExpandableGroup {
    owner: string;
    rel: AssetGraphRel;
    dir: "out" | "in";
    kind: AssetGraphKind;
    total: number;
    shown: number;
}

export const ringKeyOf = (g: Pick<ExpandableGroup, "owner" | "rel" | "kind">) => `${RING}${g.owner}>${g.rel}.${g.kind}`;

export const isRingKey = (key: string) => key.startsWith(RING);

export interface TopologyItem {
    key: string;
    kind: Exclude<AssetGraphKind, "all" | "organization">;
    id: number;
    title: string;
    detail?: string;
    type: string;
    status: string;
    tone: string;
    solid: boolean;
    isolated?: boolean;
    node?: TopologyNode;
    bridge?: TopologyBridge;
    network?: TopologyNetwork;
    host?: TopologyHost;
    resource?: TopologyResource;
    asset?: TopologyAsset;
    finding?: TopologyFinding;
    expandable: ExpandableGroup[];
}

export interface TopologyLabels {
    defaultBridge: string;
    pinned: string;
    unlocated: string;
    unreachable: string;
    ringTitle: (kind: AssetGraphKind, hidden: number) => string;
}

export interface TopologyExtra {
    /** 原地展开已拉取的节点页（按 ringKeyOf 索引）。 */
    pages: ReadonlyMap<string, readonly AssetGraphNode[]>;
    /** 已全部展开的分组键（隐藏圆环）。 */
    done: ReadonlySet<string>;
}

export interface TopologyScene {
    nodes: GraphNode[];
    links: GraphLink[];
    items: Map<string, TopologyItem>;
    rings: Map<string, ExpandableGroup>;
    parentOf: Map<string, string>;
    childrenOf: Map<string, string[]>;
    bounds: { minX: number; minY: number; maxX: number; maxY: number };
    stats: {
        reachableNetworks: number;
        unreachableNetworks: number;
    };
}

/** 有地址但尚未归属网络平面的资源视为待定位（无地址凭据除外）。 */
export const unlocatedResource = (r: Pick<TopologyResource, "network_id" | "address">) =>
    r.network_id == null && Boolean(r.address);

function hopKey(h: BridgeHop): string | null {
    if (h.kind === "node" && h.node_id) return `node:${h.node_id}`;
    if (h.kind === "resource" && h.resource_id) return `resource:${h.resource_id}`;
    return null;
}

function planParents(plan?: RoutePlan): string[] {
    if (!plan?.reachable) return [];
    const hops = (plan.route ?? []).map(hopKey).filter((k): k is string => Boolean(k));
    const out = plan.mode === "bridge" && plan.bridge_id ? [`bridge:${plan.bridge_id}`] : [];
    if (plan.entry_node_id && hops.length === 0) out.push(`node:${plan.entry_node_id}`);
    return [...out, ...hops.reverse()];
}

function hostLabel(key: string, network?: TopologyNetwork) {
    const prefix = network ? `${network.key}/` : "";
    return prefix && key.startsWith(prefix) ? key.slice(prefix.length) : key;
}

const RANK: Record<string, number> = {
    node: 0,
    bridge: 1,
    network: 2,
    host: 3,
    foothold: 4,
    resource: 5,
    asset: 6,
    finding: 7,
    group: 9,
};

/**
 * 将拓扑快照编排为自左向右的可达树：入口节点为根，不可达平面与待定位资源置入底部警示区。
 * 实线仅表示拓扑归属与可达路线（派生血缘由 highlightTopology 按需绘制虚线），隐藏种类自动跳过并桥接上级。
 */
export function topologyScene(
    topology: TopologyView,
    kinds: ReadonlySet<AssetGraphKind>,
    labels: TopologyLabels,
    extra?: TopologyExtra,
): TopologyScene {
    const netByID = new Map(topology.networks.map((n) => [n.id, n]));
    const hostByID = new Map(topology.hosts.map((h) => [h.id, h]));
    const resByID = new Map(topology.resources.map((r) => [r.id, r]));
    const assetByID = new Map(topology.assets.map((a) => [a.id, a]));

    // 合并原地展开的邻居页。
    for (const [ring, list] of extra?.pages ?? []) {
        const [owner, rest] = ring.slice(RING.length).split(">");
        const [ownerKind, ownerIDText] = owner.split(":");
        const ownerID = Number(ownerIDText);
        if (!ownerID) continue;
        for (const gn of list) {
            if (ownerKind === "network" && rest === "member.host" && !hostByID.has(gn.id)) {
                hostByID.set(gn.id, {
                    id: gn.id,
                    key: gn.label,
                    kind: gn.type === "domain" ? "domain" : "ip",
                    network_id: ownerID,
                    cdn: gn.detail,
                    assets: gn.children,
                });
            } else if (ownerKind === "network" && rest === "in_network.resource" && !resByID.has(gn.id)) {
                resByID.set(gn.id, {
                    id: gn.id,
                    organization_id: gn.organization_id ?? topology.organization_id,
                    kind: gn.type as TopologyResource["kind"],
                    label: gn.label,
                    status: gn.status,
                    network_id: ownerID,
                    summary: gn.detail,
                });
            } else if (ownerKind === "host" && rest === "has_asset.asset" && !assetByID.has(gn.id)) {
                assetByID.set(gn.id, {
                    id: gn.id,
                    host_id: ownerID,
                    kind: gn.type === "site" ? "site" : "endpoint",
                    label: gn.label,
                    detail: gn.detail,
                    status: gn.status,
                });
            }
        }
    }

    // 1. 收集候选节点与上级。
    interface Slot {
        key: string;
        kind: AssetGraphKind | "group";
        label: string;
        badge?: string;
        tone: string;
        solid: boolean;
        parents: string[];
        rank: number;
        isolated: boolean;
    }
    const items = new Map<string, TopologyItem>();
    const slots = new Map<string, Slot>();
    const add = (
        item: Omit<TopologyItem, "tone" | "solid" | "expandable">,
        slot: Omit<Slot, "key" | "kind" | "tone" | "solid">,
        look: { tone: string; solid: boolean },
    ) => {
        items.set(item.key, { ...item, ...look, expandable: [] });
        slots.set(item.key, { key: item.key, kind: item.kind, ...look, ...slot });
    };

    for (const n of topology.nodes) {
        const online = n.status === "active" && n.online;
        add(
            {
                key: `node:${n.id}`,
                kind: "node",
                id: n.id,
                title: n.name,
                detail: n.instance_name,
                type: n.status,
                status: n.status !== "active" ? n.status : n.online ? "online" : "offline",
                node: n,
            },
            { label: n.name, parents: [], rank: online ? RANK.node : RANK.node + 0.5, isolated: false },
            lookOf({ kind: "node", status: n.status, online: n.online }),
        );
    }
    for (const b of topology.bridges) {
        add(
            {
                key: `bridge:${b.id}`,
                kind: "bridge",
                id: b.id,
                title: b.name,
                detail: b.effective_default ? labels.defaultBridge : undefined,
                type: b.is_default ? "default" : "bridge",
                status: b.ready ? "ready" : !b.enabled ? "disabled" : "unready",
                bridge: b,
            },
            {
                label: b.name,
                badge: b.effective_default ? labels.defaultBridge : undefined,
                parents: b.hops
                    .map(hopKey)
                    .filter((k): k is string => Boolean(k))
                    .reverse(),
                rank: RANK.bridge,
                isolated: false,
            },
            lookOf({ kind: "bridge", ready: b.ready }),
        );
    }
    let unreachable = 0;
    for (const n of topology.networks) {
        const reachable = Boolean(n.plan?.reachable);
        if (!reachable) unreachable++;
        add(
            {
                key: `network:${n.id}`,
                kind: "network",
                id: n.id,
                title: n.key,
                detail: n.cidr || (n.name && n.name !== n.key ? n.name : undefined),
                type: n.kind,
                status: reachable ? "reachable" : "unreachable",
                isolated: !reachable,
                network: n,
            },
            {
                label: n.name || n.key,
                badge: reachable ? undefined : labels.unreachable,
                parents: planParents(n.plan),
                rank: RANK.network,
                isolated: !reachable,
            },
            lookOf({ kind: "network", type: n.kind, reachable }),
        );
    }
    for (const h of hostByID.values()) {
        const network = netByID.get(h.network_id);
        add(
            {
                key: `host:${h.id}`,
                kind: "host",
                id: h.id,
                title: h.key,
                detail: h.cdn,
                type: h.kind,
                status: "active",
                host: h,
            },
            {
                label: hostLabel(h.key, network),
                parents: [`network:${h.network_id}`],
                rank: RANK.host,
                isolated: false,
            },
            lookOf({ kind: "host", type: h.kind }),
        );
    }
    for (const r of resByID.values()) {
        const unlocated = unlocatedResource(r);
        const host = r.host_id ? hostByID.get(r.host_id) : undefined;
        const parents: string[] = [];
        if (host && r.network_id != null && host.network_id === r.network_id) parents.push(`host:${host.id}`);
        if (r.network_id != null) parents.push(`network:${r.network_id}`);
        else if (host && !unlocated) parents.push(`host:${host.id}`);
        add(
            {
                key: `resource:${r.id}`,
                kind: "resource",
                id: r.id,
                title: r.label,
                detail: r.address || r.summary,
                type: r.kind,
                status: r.status,
                isolated: unlocated,
                resource: r,
            },
            {
                label: r.label,
                badge: unlocated ? labels.unlocated : r.route?.length ? labels.pinned : undefined,
                parents,
                rank: r.foothold ? RANK.foothold : RANK.resource,
                isolated: unlocated,
            },
            lookOf({ kind: "resource", status: r.status, unlocated }),
        );
    }
    for (const a of assetByID.values()) {
        add(
            {
                key: `asset:${a.id}`,
                kind: "asset",
                id: a.id,
                title: a.label,
                detail: a.detail,
                type: a.kind,
                status: a.status,
                asset: a,
            },
            { label: a.label, parents: [`host:${a.host_id}`], rank: RANK.asset, isolated: true },
            lookOf({ kind: "asset", status: a.status }),
        );
    }
    for (const f of topology.findings) {
        add(
            {
                key: `finding:${f.id}`,
                kind: "finding",
                id: f.id,
                title: f.title,
                detail: f.category,
                type: f.severity,
                status: f.status,
                finding: f,
            },
            {
                label: f.title,
                parents: [
                    ...(f.asset_ids ?? []).map((id) => `asset:${id}`),
                    ...(f.host_ids ?? []).map((id) => `host:${id}`),
                ],
                rank: RANK.finding,
                isolated: true,
            },
            lookOf({ kind: "finding", type: f.severity, status: f.status }),
        );
    }

    // 2. 为未完整展示的邻居组生成 "+N" 圆环。
    const rings = new Map<string, ExpandableGroup>();
    const count = <T>(list: Iterable<T>, of: (x: T) => Iterable<number>) => {
        const out = new Map<number, number>();
        for (const x of list) for (const id of new Set(of(x))) out.set(id, (out.get(id) ?? 0) + 1);
        return out;
    };
    const hostsOn = count(hostByID.values(), (h) => [h.network_id, ...(h.attached_network_ids ?? [])]);
    const resourcesOn = count(resByID.values(), (r) => (r.network_id != null ? [r.network_id] : []));
    const assetsOn = count(assetByID.values(), (a) => [a.host_id]);
    const ring = (g: ExpandableGroup) => {
        const key = ringKeyOf(g);
        if (g.total <= g.shown || extra?.done.has(key)) return;
        rings.set(key, g);
        items.get(g.owner)?.expandable.push(g);
        slots.set(key, {
            key,
            kind: "group",
            label: labels.ringTitle(g.kind, g.total - g.shown),
            tone: "muted",
            solid: false,
            parents: [g.owner],
            rank: RANK.group,
            isolated: true,
        });
    };
    for (const n of topology.networks) {
        const owner = `network:${n.id}`;
        ring({ owner, rel: "member", dir: "out", kind: "host", total: n.hosts, shown: hostsOn.get(n.id) ?? 0 });
        ring({
            owner,
            rel: "in_network",
            dir: "out",
            kind: "resource",
            total: n.resources,
            shown: resourcesOn.get(n.id) ?? 0,
        });
    }
    for (const h of hostByID.values()) {
        ring({
            owner: `host:${h.id}`,
            rel: "has_asset",
            dir: "out",
            kind: "asset",
            total: h.assets,
            shown: assetsOn.get(h.id) ?? 0,
        });
    }

    // 3. 确定树父节点并防御性破环。
    const treeParent = new Map<string, string>();
    for (const s of slots.values()) {
        const p = s.parents.find((k) => k !== s.key && slots.has(k));
        if (p) treeParent.set(s.key, p);
    }
    for (const key of slots.keys()) {
        const seen = new Set<string>([key]);
        for (let p = treeParent.get(key); p; p = treeParent.get(p)) {
            if (seen.has(p)) {
                treeParent.delete(key);
                break;
            }
            seen.add(p);
        }
    }
    // 过滤隐藏种类并将可见子节点桥接至最近可见上级。
    const shown = (s: Slot): boolean =>
        s.kind === "group"
            ? kinds.has(rings.get(s.key)?.kind ?? "all") &&
              Boolean(slots.get(s.parents[0]) && shown(slots.get(s.parents[0]) as Slot))
            : kinds.has(s.kind);
    const visible = new Set([...slots.values()].filter(shown).map((s) => s.key));
    const parentOf = new Map<string, string>();
    for (const key of visible) {
        let p = treeParent.get(key);
        while (p && !visible.has(p)) p = treeParent.get(p);
        if (p) parentOf.set(key, p);
    }

    // 4. 排序子节点与根节点（可达子树在前，警示区在后）。
    const order = (a: string, b: string) => {
        const sa = slots.get(a) as Slot;
        const sb = slots.get(b) as Slot;
        return sa.rank - sb.rank || sa.label.localeCompare(sb.label, undefined, { numeric: true });
    };
    const childrenOf = new Map<string, string[]>();
    const roots: string[] = [];
    for (const key of visible) {
        const p = parentOf.get(key);
        if (!p) roots.push(key);
        else childrenOf.set(p, [...(childrenOf.get(p) ?? []), key]);
    }
    for (const kids of childrenOf.values()) kids.sort(order);
    const isolatedRoot = (key: string) => (slots.get(key) as Slot).isolated;
    roots.sort((a, b) => Number(isolatedRoot(a)) - Number(isolatedRoot(b)) || order(a, b));

    // 5. 按代计算列坐标。
    const depthOf = new Map<string, number>();
    const isolatedOf = new Map<string, boolean>();
    const walk = (key: string, depth: number, isolated: boolean) => {
        depthOf.set(key, depth);
        isolatedOf.set(key, isolated);
        for (const kid of childrenOf.get(key) ?? []) walk(kid, depth + 1, isolated);
    };
    for (const root of roots) walk(root, 0, isolatedRoot(root));
    const widest: number[] = [];
    for (const [key, depth] of depthOf) {
        const s = slots.get(key) as Slot;
        widest[depth] = Math.max(widest[depth] ?? 0, labelWidth(s.label, s.badge));
    }
    const columnX: number[] = [0];
    for (let d = 1; d < widest.length; d++) columnX[d] = columnX[d - 1] + widest[d - 1] + COLUMN_ROOM;

    // 6. 自上而下排布叶子并居中父节点。
    const y = new Map<string, number>();
    let cursor = 0;
    const bushy = (key: string) => (childrenOf.get(key)?.length ?? 0) > 0;
    const place = (key: string): number => {
        const kids = childrenOf.get(key) ?? [];
        if (!kids.length) {
            const at = -cursor;
            cursor += ROW;
            y.set(key, at);
            return at;
        }
        const ys = kids.map((kid, i) => {
            if (i > 0 && (bushy(kid) || bushy(kids[i - 1]))) cursor += FAMILY_GAP;
            return place(kid);
        });
        const at = (ys[0] + ys[ys.length - 1]) / 2;
        y.set(key, at);
        return at;
    };
    roots.forEach((root, i) => {
        if (i > 0) cursor += isolatedRoot(root) !== isolatedRoot(roots[i - 1]) ? SECTION_GAP : FAMILY_GAP;
        place(root);
    });

    // 7. 生成场景节点与折线。
    const nodes: GraphNode[] = [];
    const links: GraphLink[] = [];
    let [minX, minY, maxX, maxY] = [0, 0, 0, 0];
    for (const [key, depth] of depthOf) {
        const s = slots.get(key) as Slot;
        const x = columnX[depth];
        const at = y.get(key) ?? 0;
        nodes.push({
            key,
            kind: s.kind,
            title: s.label,
            badge: s.badge,
            tone: s.tone,
            solid: s.solid,
            x,
            y: at,
            z: 0,
        });
        const item = items.get(key);
        if (item) item.isolated = isolatedOf.get(key);
        minX = Math.min(minX, x);
        maxX = Math.max(maxX, x + labelWidth(s.label, s.badge));
        minY = Math.min(minY, at);
        maxY = Math.max(maxY, at);
    }
    for (const [parent, kids] of childrenOf) {
        for (const kid of kids) {
            links.push({
                id: `${parent}>${kid}`,
                source: parent,
                target: kid,
                elbow: columnX[depthOf.get(kid) ?? 0] - ELBOW_BACK,
            });
        }
    }
    for (const key of items.keys()) if (!visible.has(key)) items.delete(key);

    return {
        nodes,
        links,
        items,
        rings,
        parentOf,
        childrenOf,
        bounds: { minX, minY: minY - ROW / 2, maxX, maxY: maxY + ROW / 2 },
        stats: {
            reachableNetworks: topology.networks.length - unreachable,
            unreachableNetworks: unreachable,
        },
    };
}

/** 按 READABLE_SCALE 计算可读视口范围：全图放得下时居中，否则从左上对齐。 */
export function readableBox(
    bounds: { minX: number; minY: number; maxX: number; maxY: number },
    visible: { w: number; h: number },
) {
    const w = visible.w / READABLE_SCALE;
    const h = visible.h / READABLE_SCALE;
    const cx = (bounds.minX + bounds.maxX) / 2;
    const cy = (bounds.minY + bounds.maxY) / 2;
    const [minX, maxX] = bounds.maxX - bounds.minX <= w ? [cx - w / 2, cx + w / 2] : [bounds.minX, bounds.minX + w];
    const [minY, maxY] = bounds.maxY - bounds.minY <= h ? [cy - h / 2, cy + h / 2] : [bounds.maxY - h, bounds.maxY];
    return { minX, minY, maxX, maxY };
}

/** 计算选中节点的高亮集合（树来路，直接下级，相关路线与派生血缘虚线 refs）。 */
export function highlightTopology(
    scene: TopologyScene,
    selectedKey: string | null,
    livePlan?: RoutePlan | null,
): GraphView {
    const item = selectedKey ? scene.items.get(selectedKey) : undefined;
    if (!selectedKey || !item) return { focus: null, lit: null, edges: null, refs: [] };
    const lit = new Set<string>();
    const refs: [string, string][] = [];
    const withPath = (key: string) => {
        for (let k: string | undefined = key; k && !lit.has(k); k = scene.parentOf.get(k)) lit.add(k);
    };
    const point = (key: string | null | undefined) => {
        if (key && scene.items.has(key)) withPath(key);
    };
    const also = (key: string) => {
        if (scene.items.has(key)) lit.add(key);
    };
    const ref = (from: string) => {
        if (!scene.items.has(from)) return false;
        refs.push([from, selectedKey]);
        lit.add(from);
        return true;
    };

    withPath(selectedKey);
    for (const kid of scene.childrenOf.get(selectedKey) ?? []) lit.add(kid);
    switch (item.kind) {
        case "resource": {
            const r = item.resource;
            if (!r) break;
            if (livePlan) {
                point(livePlan.entry_node_id ? `node:${livePlan.entry_node_id}` : null);
                point(livePlan.bridge_id ? `bridge:${livePlan.bridge_id}` : null);
                for (const h of livePlan.route ?? []) point(hopKey(h));
            }
            for (const h of r.route ?? []) point(hopKey(h));
            if (!(r.source_resource_id && ref(`resource:${r.source_resource_id}`)) && r.source_host_id)
                ref(`host:${r.source_host_id}`);
            break;
        }
        case "bridge":
            for (const h of item.bridge?.hops ?? []) point(hopKey(h));
            for (const id of item.bridge?.reach ?? []) also(`network:${id}`);
            break;
        case "host": {
            const h = item.host;
            if (!h) break;
            for (const id of h.attached_network_ids ?? []) also(`network:${id}`);
            if (h.local_network_id) also(`network:${h.local_network_id}`);
            if (h.source_host_id) ref(`host:${h.source_host_id}`);
            break;
        }
        case "finding":
            for (const id of item.finding?.asset_ids ?? []) point(`asset:${id}`);
            break;
    }
    const edges = new Set(scene.links.filter((l) => lit.has(l.source) && lit.has(l.target)).map((l) => l.id));
    return { focus: selectedKey, lit, edges, refs };
}
