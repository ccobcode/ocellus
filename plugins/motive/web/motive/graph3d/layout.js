// 3D 增量布局 (纯计算): 按目标分团横带排列, 团内分三列 (任务 / 知识库 / 目标与假设), 保留已有节点位置并仅放置新节点.

export const COLUMN_X = [-340, 0, 340];
export const LANE_GAP = 420;
const COLUMN = {
    task: 0,
    knowledge: 1,
    finding: 1,
    resource: 1,
    log: 1,
    goal: 2,
    hypothesis: 2,
    goal_review: 2,
};
export const columnOf = (kind) => COLUMN[kind] ?? 1;

const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));

const REACH = 500;

export class LaneLayout {
    constructor() {
        this.positions = new Map();
        this.laneY = new Map();
    }
    /** 增量计算节点位置: nodes=[{key, kind, lane}], lanes 为车道排序, springs=[[a, b, weight]]. */
    place(nodes, lanes, springs) {
        for (const lane of lanes) if (!this.laneY.has(lane)) this.laneY.set(lane, -this.laneY.size * LANE_GAP);
        let seed = 7;
        const rnd = () => {
            seed = (seed * 16807) % 2147483647;
            return seed / 2147483647 - 0.5;
        };
        const neighbors = new Map();
        const push = (key, other) => (neighbors.get(key) ?? neighbors.set(key, []).get(key)).push(other);
        for (const [a, b] of springs) {
            push(a, b);
            push(b, a);
        }
        const items = nodes.map((node) => {
            const ly = this.laneY.get(node.lane) ?? 0;
            const col = columnOf(node.kind);
            const old = this.positions.get(node.key);
            if (old) return { key: node.key, col, y: old.y, z: old.z, vy: 0, vz: 0, fixed: true, ly };
            const near = (neighbors.get(node.key) ?? []).map((key) => this.positions.get(key)).filter(Boolean);
            const mean = (axis) => near.reduce((sum, p) => sum + p[axis], 0) / near.length;
            return {
                key: node.key,
                col,
                y: near.length ? mean("y") + rnd() * 50 : ly + rnd() * 160,
                z: near.length ? mean("z") + rnd() * 50 : rnd() * 300,
                vy: 0,
                vz: 0,
                fixed: false,
                ly,
            };
        });
        const free = items.filter((item) => !item.fixed).length;
        if (free) {
            const index = new Map(items.map((item, i) => [item.key, i]));
            const pulls = springs
                .map(([a, b, w]) => [index.get(a), index.get(b), w ?? 1])
                .filter(([a, b]) => a != null && b != null);
            // 大图只做少量预布局, 后台仿真接着收敛.
            const rounds = Math.min(free === items.length ? 240 : 80, Math.floor(40_000_000 / (free * items.length)));
            const order = items.map((_, i) => i);
            for (let round = 0; round < rounds; round++) {
                const alpha = 1 - round / rounds;
                // 排开: 按 y 排序后只看 y 相差不到 REACH 的
                order.sort((i, j) => items[i].y - items[j].y);
                for (let p = 0; p < order.length; p++) {
                    const a = items[order[p]];
                    for (let q = p + 1; q < order.length; q++) {
                        const b = items[order[q]];
                        const dy = a.y - b.y;
                        if (-dy >= REACH) break;
                        if (a.fixed && b.fixed) continue;
                        const dc = Math.abs(a.col - b.col);
                        if (dc > 1) continue;
                        const dz = a.z - b.z;
                        const d2 = dy * dy + dz * dz + 1;
                        if (d2 > REACH * REACH) continue;
                        const d = Math.sqrt(d2);
                        const k = ((dc === 0 ? 2000 : 600) / d) * alpha;
                        a.vy += (dy / d) * k;
                        a.vz += (dz / d) * k;
                        b.vy -= (dy / d) * k;
                        b.vz -= (dz / d) * k;
                    }
                }
                for (const [ai, bi, w] of pulls) {
                    const a = items[ai];
                    const b = items[bi];
                    const dy = b.y - a.y;
                    const dz = b.z - a.z;
                    a.vy += dy * 0.03 * w * alpha;
                    a.vz += dz * 0.03 * w * alpha;
                    b.vy -= dy * 0.03 * w * alpha;
                    b.vz -= dz * 0.03 * w * alpha;
                }
                for (const item of items) {
                    item.vy -= (item.y - item.ly) * 0.012 * alpha;
                    item.vz -= item.z * 0.006 * alpha;
                    if (!item.fixed) {
                        item.y += clamp(item.vy, -40, 40);
                        item.z += clamp(item.vz, -40, 40);
                    }
                    item.vy *= 0.5;
                    item.vz *= 0.5;
                }
            }
        }
        for (const item of items) this.positions.set(item.key, { y: item.y, z: item.z });
        return new Map(items.map((item) => [item.key, { x: COLUMN_X[item.col], y: item.y, z: item.z }]));
    }
}
