import { GraphPhysics, type PhysicsConfig, type PhysicsLink, type PhysicsNode } from "./physics.js";
import type { PhysicsMessage } from "./physics-worker.js";

type Position = { x: number; y: number; z: number };
type Outgoing = PhysicsMessage extends infer M ? (M extends unknown ? Omit<M, "revision"> : never) : never;

/** 主线程力仿真代理: 优先运行于 Worker 并插值追赶位置, fixed 模式或 Worker 不可用时就地计算. */
export class PhysicsClient {
    nodes = new Map<string, PhysicsNode>();
    private readonly config: PhysicsConfig;
    private readonly invalidate: () => void;
    private worker: Worker | null = null;
    private local: GraphPhysics | null = null;
    private links: PhysicsLink[] = [];
    private positions: Float64Array | null = null;
    private revision = 0;
    private dragged: string | null = null;
    private remainder = 0;

    constructor(config: PhysicsConfig, invalidate: () => void) {
        this.config = config;
        this.invalidate = invalidate;
        if (config.fixed) {
            this.local = new GraphPhysics(config);
            return;
        }
        try {
            this.worker = new Worker(new URL("./physics-worker.ts", import.meta.url), { type: "module" });
            this.worker.onmessage = ({ data }: MessageEvent<{ revision: number; positions: Float64Array }>) => {
                if (data.revision !== this.revision || data.positions.length !== this.nodes.size * 3) return;
                this.positions = data.positions;
                this.invalidate();
            };
            this.worker.onerror = (event) => {
                event.preventDefault();
                this.fallBackToLocal();
                this.invalidate();
            };
            this.send({ type: "config", config });
        } catch {
            this.fallBackToLocal();
        }
    }

    private fallBackToLocal() {
        this.worker?.terminate();
        this.worker = null;
        this.local = new GraphPhysics(this.config);
        this.local.update([...this.nodes.values()], this.links);
        this.nodes = this.local.nodes;
        for (const node of this.nodes.values())
            if (node.pinned || node.key === this.dragged) this.local.drag(node.key, node);
    }

    private send(message: Outgoing) {
        if (!this.worker) return;
        if (message.type !== "drag") {
            this.positions = null;
            this.revision++;
        }
        this.worker.postMessage({ ...message, revision: this.revision });
    }

    update(nodes: PhysicsNode[], links: PhysicsLink[]) {
        this.links = links;
        if (this.local) {
            this.local.update(nodes, links);
            this.nodes = this.local.nodes;
            return;
        }
        // 已有节点沿用当前位置继续仿真
        this.nodes = new Map(
            nodes.map((node) => {
                const previous = this.nodes.get(node.key);
                return [
                    node.key,
                    previous
                        ? { ...node, x: previous.x, y: previous.y, z: previous.z, pinned: previous.pinned }
                        : { ...node },
                ];
            }),
        );
        this.send({ type: "graph", nodes, links });
    }

    drag(key: string, { x, y, z }: Position) {
        const node = this.nodes.get(key);
        if (!node) return;
        this.dragged = key;
        if (this.local) this.local.drag(key, { x, y, z });
        else {
            Object.assign(node, { x, y, z });
            this.send({ type: "drag", key, position: { x, y, z } });
        }
    }

    release(key: string | null | undefined) {
        if (!key || key !== this.dragged) return;
        this.dragged = null;
        if (this.local) this.local.release(key);
        else this.send({ type: "release", key });
    }

    togglePin(key: string) {
        if (this.local) return this.local.togglePin(key);
        const node = this.nodes.get(key);
        if (!node) return false;
        node.pinned = !node.pinned;
        const { x, y, z } = node;
        this.send({ type: "pin", key, position: { x, y, z } });
        return node.pinned;
    }

    pause(paused: boolean) {
        this.worker?.postMessage({ type: "pause", paused, revision: this.revision });
    }

    step(elapsed: number) {
        if (this.local) {
            this.remainder += elapsed;
            let moved = false;
            while (this.remainder >= 1000 / 60) {
                moved = this.local.tick() || moved;
                this.remainder -= 1000 / 60;
            }
            if (this.local.active()) this.invalidate();
            return moved;
        }
        const positions = this.positions;
        if (!positions) return false;
        const blend = 1 - Math.exp(-elapsed / 16);
        let moving = false;
        let i = 0;
        for (const node of this.nodes.values()) {
            const x = positions[i++];
            const y = positions[i++];
            const z = positions[i++];
            if (node.key === this.dragged) continue;
            const dx = x - node.x;
            const dy = y - node.y;
            const dz = z - node.z;
            if (Math.max(Math.abs(dx), Math.abs(dy), Math.abs(dz)) > 0.25) {
                node.x += dx * blend;
                node.y += dy * blend;
                node.z += dz * blend;
                moving = true;
            } else Object.assign(node, { x, y, z });
        }
        if (moving) this.invalidate();
        else this.positions = null;
        return true;
    }

    dispose() {
        this.worker?.terminate();
    }
}
