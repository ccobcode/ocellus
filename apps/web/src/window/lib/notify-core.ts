/** 通知去重与批合并纯逻辑 (无浏览器/React 依赖). */

export type NotifyKind = "finding";

export const NOTIFY_KINDS: readonly NotifyKind[] = ["finding"];

export interface NotifyItem {
    id: string;
    title: string;
    at?: string;
    workspace?: number;
    ref?: string;
}

export type Marker = { at: number };

const timeOf = (item: NotifyItem) => Date.parse(item.at ?? "") || 0;
const latest = (items: NotifyItem[]) => items.reduce((max, item) => Math.max(max, timeOf(item)), 0);

/** 首帧对齐本地游标水位 (不触发通知). */
export function baseline(marker: Marker | null, items: NotifyItem[], now: number): Marker {
    return { at: Math.max(marker?.at ?? 0, latest(items), now) };
}

/** 筛出晚于游标的新项 (按时间升序) 并推进水位. */
export function advance(marker: Marker, items: NotifyItem[]): { fresh: NotifyItem[]; next: Marker } {
    const at = marker.at;
    const fresh = items.filter((item) => timeOf(item) > at).sort((a, b) => timeOf(a) - timeOf(b));
    return { fresh, next: { at: Math.max(at, latest(fresh)) } };
}

export type Translate = (key: string, vars?: Record<string, string | number>) => string;

export interface Notice {
    kind: NotifyKind;
    title: string;
    body: string;
    target: string;
}

export interface Places {
    itemHref: (kind: NotifyKind, item: NotifyItem) => string;
    workspaceName: (id: number) => string | undefined;
}

const SHOWN = 3;

export function summarize(kind: NotifyKind, items: NotifyItem[], t: Translate, places: Places): Notice {
    const newestFirst = [...items].reverse();
    const lines = newestFirst.slice(0, SHOWN).map((item) => {
        const name = item.workspace === undefined ? undefined : places.workspaceName(item.workspace);
        return name ? `${item.title} · ${name}` : item.title;
    });
    if (items.length > SHOWN) lines.push(t("notify.more", { count: items.length - SHOWN }));
    const title = t(`notify.${kind}.title`, { count: items.length });
    return { kind, title, body: lines.join("\n"), target: places.itemHref(kind, newestFirst[0]) };
}

export interface Timers {
    set: (fn: () => void, ms: number) => unknown;
    clear: (handle: unknown) => void;
}

const realTimers: Timers = {
    set: (fn, ms) => setTimeout(fn, ms),
    clear: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
};

export interface Coalescer {
    push: (kind: NotifyKind, items: NotifyItem[]) => void;
    dispose: () => void;
}

/** 按种类在 wait 毫秒窗口内合并新项后批量投递. */
export function coalescer(
    wait: number,
    deliver: (kind: NotifyKind, items: NotifyItem[]) => void,
    timers: Timers = realTimers,
): Coalescer {
    const pending = new Map<NotifyKind, { items: NotifyItem[]; handle: unknown }>();
    return {
        push(kind, items) {
            if (items.length === 0) return;
            const open = pending.get(kind);
            if (open) {
                open.items.push(...items);
                return;
            }
            const batch = { items: [...items], handle: null as unknown };
            batch.handle = timers.set(() => {
                pending.delete(kind);
                deliver(kind, batch.items);
            }, wait);
            pending.set(kind, batch);
        },
        dispose() {
            for (const batch of pending.values()) timers.clear(batch.handle);
            pending.clear();
        },
    };
}
