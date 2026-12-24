/** 每条历史记录（按 history.state.idx）离开时的滚动位置与页面状态；存于 sessionStorage，刷新后仍能后退到原处。 */
export interface Entry {
    top?: number;
    values: Record<string, unknown>;
}

const KEY = "ocellus.entries";
const LIMIT = 50;

function load(): Map<number, Entry> {
    try {
        const raw: unknown = JSON.parse(sessionStorage.getItem(KEY) ?? "[]");
        return new Map(Array.isArray(raw) ? (raw as [number, Entry][]) : []);
    } catch {
        return new Map();
    }
}

const kept = load();

export const entries = {
    at(idx: number): Entry {
        let entry = kept.get(idx);
        if (!entry) {
            entry = { values: {} };
            kept.set(idx, entry);
        }
        return entry;
    },
    /** 从 idx 起的旧条目已被新的历史取代。 */
    forget(idx: number) {
        for (const key of kept.keys()) if (key >= idx) kept.delete(key);
    },
    save() {
        try {
            sessionStorage.setItem(KEY, JSON.stringify([...kept].slice(-LIMIT)));
        } catch {
            // 存储不可用时只是刷新后不能回到原处
        }
    },
};
