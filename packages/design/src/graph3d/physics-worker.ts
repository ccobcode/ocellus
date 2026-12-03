// 力仿真 Worker: 接收配置与图数据, 每步按节点顺序回传位置缓冲.
import { GraphPhysics, type PhysicsConfig, type PhysicsLink, type PhysicsNode } from "./physics.js";

export type PhysicsMessage = { revision: number } & (
    | { type: "config"; config: PhysicsConfig }
    | { type: "graph"; nodes: PhysicsNode[]; links: PhysicsLink[] }
    | { type: "drag" | "pin"; key: string; position: { x: number; y: number; z: number } }
    | { type: "release"; key: string }
    | { type: "pause"; paused: boolean }
);

/** DOM tsconfig 下无 WorkerGlobalScope, 手动声明 Worker 全局端口. */
const scope = globalThis as unknown as {
    postMessage(message: unknown, transfer: Transferable[]): void;
    onmessage: ((event: MessageEvent<PhysicsMessage>) => void) | null;
};
let physics: GraphPhysics | null = null;
let revision = 0;
let timer: ReturnType<typeof setTimeout> | undefined;
let paused = false;

function publish(sim: GraphPhysics) {
    const positions = new Float64Array(sim.nodes.size * 3);
    let i = 0;
    for (const { x, y, z } of sim.nodes.values()) {
        positions[i++] = x;
        positions[i++] = y;
        positions[i++] = z;
    }
    scope.postMessage({ revision, positions }, [positions.buffer]);
}

function step() {
    timer = undefined;
    if (!physics?.tick()) return;
    publish(physics);
    run();
}

function run() {
    if (!paused && timer === undefined && physics?.active()) timer = setTimeout(step, 1000 / 60);
}

scope.onmessage = ({ data }) => {
    revision = data.revision;
    if (data.type === "config") {
        physics = new GraphPhysics(data.config);
        return;
    }
    if (data.type === "pause") {
        paused = data.paused;
        if (paused) {
            clearTimeout(timer);
            timer = undefined;
        }
        run();
        return;
    }
    if (!physics) return;
    switch (data.type) {
        case "graph":
            physics.update(data.nodes, data.links);
            break;
        case "drag":
            physics.drag(data.key, data.position);
            break;
        case "release":
            physics.release(data.key);
            break;
        case "pin":
            if (physics.togglePin(data.key)) physics.drag(data.key, data.position);
            break;
    }
    if (!physics.active()) publish(physics);
    run();
};
