// 共享方向遍历: 两套队列只沿各自方向行进; 写入允许的循环在查询时用 visited 截断.
export function walkGraph(ids, edges, roots, inDepth, outDepth) {
    const valid = new Set(ids),
        incoming = new Map(),
        outgoing = new Map();
    for (const e of edges) {
        if (!incoming.has(e.to)) incoming.set(e.to, []);
        if (!outgoing.has(e.from)) outgoing.set(e.from, []);
        incoming.get(e.to).push(e.from);
        outgoing.get(e.from).push(e.to);
    }
    const selected = new Set(roots.filter((id) => valid.has(id)));
    const walk = (map, depth) => {
        const distances = new Map([...selected].filter((id) => roots.includes(id)).map((id) => [id, 0]));
        const queue = [...distances.keys()];
        for (let i = 0; i < queue.length; i++) {
            const id = queue[i],
                distance = distances.get(id);
            if (distance >= depth) continue;
            for (const next of map.get(id) ?? [])
                if (valid.has(next) && !distances.has(next)) {
                    distances.set(next, distance + 1);
                    selected.add(next);
                    queue.push(next);
                }
        }
        return distances;
    };
    const before = walk(incoming, inDepth),
        after = walk(outgoing, outDepth);
    return { selected, before, after };
}
