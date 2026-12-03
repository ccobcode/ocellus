/// <reference path="./d3-force-3d.d.ts" />
// 纯计算力仿真 (无 three/DOM 依赖), 供主线程, Worker 与单测共用.
import {
    forceCollide,
    forceLink,
    forceManyBody,
    forceSimulation,
    forceX,
    forceY,
    forceZ,
    type Simulation,
} from "d3-force-3d";

/** 可序列化仿真配置: 节点半径, 关系 [长度, 强度], 车道锚点种类 (laneKind), 平面模式 (planar, z=0) 与外部布局模式 (fixed). */
export interface PhysicsConfig {
    radius: Record<string, number>;
    defaultRadius: number;
    links?: Record<string, readonly [number, number]>;
    defaultLink?: readonly [number, number];
    laneKind?: string;
    planar?: boolean;
    fixed?: boolean;
    /** fixed 模式下换图直接落位, 跳过缓动与自动跟镜. */
    still?: boolean;
}

const DEFAULT_LINK = [120, 0.3] as const;

/** fixed 缓动步进系数与落定阈值 (世界单位). */
const EASE = 0.16;
const SETTLED = 0.25;

export interface PhysicsNode {
    key: string;
    kind: string;
    id?: string | number;
    lane?: string | number;
    x: number;
    y: number;
    z: number;
    vx?: number;
    vy?: number;
    vz?: number;
    fx?: number | null;
    fy?: number | null;
    fz?: number | null;
    pinned?: boolean;
}

export interface PhysicsLink {
    source: string;
    target: string;
    rel: string;
}

interface Spring {
    source: string;
    target: string;
    distance: number;
    strength: number;
}
type BoundSpring = Omit<Spring, "source" | "target"> & { source: PhysicsNode; target: PhysicsNode };

export const nodeRadius = (config: PhysicsConfig, n: { kind: string }) => config.radius[n.kind] ?? config.defaultRadius;

export function linkDistance(
    config: PhysicsConfig,
    link: { distance: number; source: PhysicsNode; target: PhysicsNode },
    degree: Map<string, number>,
) {
    const a = link.source;
    const b = link.target;
    const density = Math.min(2, 1 + 0.16 * Math.sqrt(Math.max(degree.get(a.key) ?? 0, degree.get(b.key) ?? 0)));
    return Math.max(link.distance * 1.8, (nodeRadius(config, a) + nodeRadius(config, b)) * 2.5) * density;
}

/** 增量保留节点位置的力仿真; fixed 模式下由外部给定目标坐标并缓动过渡. */
export class GraphPhysics {
    nodes = new Map<string, PhysicsNode>();
    readonly config: PhysicsConfig;
    private springs: Spring[] = [];
    private targets = new Map<string, { x: number; y: number; z: number }>();
    private moving = false;
    readonly sim: Simulation<PhysicsNode>;

    constructor(config: PhysicsConfig) {
        this.config = config;
        const radius = (n: PhysicsNode) => nodeRadius(config, n);
        this.sim = forceSimulation<PhysicsNode>([], config.planar ? 2 : 3)
            .stop()
            .velocityDecay(0.4)
            .alphaDecay(0.025)
            .force(
                "charge",
                forceManyBody<PhysicsNode>()
                    .strength((n) => -radius(n) * 28)
                    .distanceMin(30)
                    .distanceMax(1600),
            )
            .force("collision", forceCollide<PhysicsNode>((n) => radius(n) + 25).iterations(2))
            .force("x", forceX<PhysicsNode>(0).strength(0.0005))
            .force("z", config.planar ? null : forceZ<PhysicsNode>(0).strength(0.0005));
    }

    update(nodes: PhysicsNode[], links: PhysicsLink[]) {
        if (this.config.fixed) return this.place(nodes);
        const keys = new Set(nodes.map((node) => node.key));
        const pairs = new Map<string, Spring>();
        for (const link of links) {
            if (link.source === link.target || !keys.has(link.source) || !keys.has(link.target)) continue;
            const key = [link.source, link.target].sort().join("|");
            const [distance, strength] = this.config.links?.[link.rel] ?? this.config.defaultLink ?? DEFAULT_LINK;
            if (!pairs.has(key) || (pairs.get(key)?.strength ?? 0) < strength)
                pairs.set(key, { source: link.source, target: link.target, distance, strength });
        }
        const springs = [...pairs.values()];
        const current = this.nodes;
        const same =
            current.size === nodes.length &&
            nodes.every((node) => {
                const old = current.get(node.key);
                return old?.kind === node.kind && old.lane === node.lane && old.id === node.id;
            }) &&
            this.springs.length === springs.length &&
            springs.every((s, i) => {
                const old = this.springs[i];
                return (
                    s.source === old.source &&
                    s.target === old.target &&
                    s.distance === old.distance &&
                    s.strength === old.strength
                );
            });
        if (same) return false;

        const next = nodes.map((node) => {
            const old = current.get(node.key);
            return old
                ? Object.assign(old, { kind: node.kind, lane: node.lane, id: node.id })
                : { ...node, z: this.config.planar ? 0 : node.z, vx: 0, vy: 0, vz: 0 };
        });
        this.nodes = new Map(next.map((node) => [node.key, node]));
        this.springs = springs;
        const laneKind = this.config.laneKind;
        const laneY = new Map(laneKind ? next.filter((n) => n.kind === laneKind).map((n) => [n.id, n.y]) : []);
        const degree = new Map<string, number>();
        for (const s of springs) for (const k of [s.source, s.target]) degree.set(k, (degree.get(k) ?? 0) + 1);
        // forceLink 会把端点键换成节点对象, 交给它的是一份拷贝
        const bound = springs.map((s) => ({ ...s })) as unknown as BoundSpring[];
        this.sim
            .force("link", null)
            .nodes(next)
            .force(
                "link",
                forceLink<PhysicsNode, BoundSpring>(bound)
                    .id((n) => n.key)
                    .distance((l) => linkDistance(this.config, l, degree))
                    .strength(
                        (l) =>
                            l.strength /
                            Math.sqrt(Math.max(degree.get(l.source.key) ?? 1, degree.get(l.target.key) ?? 1)),
                    ),
            )
            .force("y", forceY<PhysicsNode>((n) => laneY.get(n.lane) ?? 0).strength(0.001))
            .alpha(0.6);
        return true;
    }

    private place(nodes: PhysicsNode[]) {
        const current = this.nodes;
        const z = (node: PhysicsNode) => (this.config.planar ? 0 : node.z);
        this.nodes = new Map(
            nodes.map((node) => {
                const old = current.get(node.key);
                const next = old
                    ? Object.assign(old, { kind: node.kind, lane: node.lane, id: node.id })
                    : { ...node, z: z(node), vx: 0, vy: 0, vz: 0 };
                return [node.key, next];
            }),
        );
        this.targets = new Map(
            nodes.map((node) => {
                const n = this.nodes.get(node.key) as PhysicsNode;
                const held = n.pinned || n.fx != null;
                return [node.key, held ? { x: n.x, y: n.y, z: n.z } : { x: node.x, y: node.y, z: z(node) }];
            }),
        );
        if (this.config.still) {
            for (const [key, to] of this.targets) Object.assign(this.nodes.get(key) as PhysicsNode, to);
            this.moving = false;
            return true;
        }
        this.moving = true;
        return true;
    }

    drag(key: string, position: { x: number; y: number; z: number }) {
        const n = this.nodes.get(key);
        if (!n) return;
        n.x = n.fx = position.x;
        n.y = n.fy = position.y;
        n.z = n.fz = this.config.planar ? 0 : position.z;
        n.vx = n.vy = n.vz = 0;
        if (this.config.fixed) {
            this.targets.set(key, { x: n.x, y: n.y, z: n.z });
            return;
        }
        this.sim.alpha(0.25);
    }

    release(key: string | null | undefined) {
        const n = key ? this.nodes.get(key) : undefined;
        // fixed 模式下释放的节点停留在放下位置
        if (this.config.fixed) {
            if (n && !n.pinned) n.fx = n.fy = n.fz = null;
            return;
        }
        if (n && !n.pinned && n.fx != null) {
            n.fx = n.fy = n.fz = null;
            this.sim.alpha(Math.max(this.sim.alpha(), 0.25));
        }
    }

    togglePin(key: string) {
        const n = this.nodes.get(key);
        if (!n) return false;
        n.pinned = !n.pinned;
        if (this.config.fixed) {
            if (n.pinned) Object.assign(n, { fx: n.x, fy: n.y, fz: n.z });
            else n.fx = n.fy = n.fz = null;
            return n.pinned;
        }
        if (n.pinned) this.drag(key, n);
        else {
            this.release(key);
            this.sim.alpha(0.3);
        }
        return n.pinned;
    }

    active() {
        if (this.config.fixed) return this.moving;
        return this.sim.alpha() >= this.sim.alphaMin();
    }

    tick() {
        if (!this.active()) return false;
        if (this.config.fixed) {
            this.moving = false;
            for (const [key, n] of this.nodes) {
                const to = this.targets.get(key);
                if (!to || n.fx != null) continue;
                const dx = to.x - n.x;
                const dy = to.y - n.y;
                const dz = to.z - n.z;
                if (Math.max(Math.abs(dx), Math.abs(dy), Math.abs(dz)) <= SETTLED) {
                    Object.assign(n, to);
                    continue;
                }
                n.x += dx * EASE;
                n.y += dy * EASE;
                n.z += dz * EASE;
                this.moving = true;
            }
            return true;
        }
        this.sim.tick();
        return true;
    }
}
