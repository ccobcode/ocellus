import * as React from "react";
import { toast } from "sonner";
import { listNow, type PluralKey, tNow } from "@/i18n";

/** 撤销窗口时长 (ms), 从最后一次操作起算, 超时后触发 settle. */
const UNDO_MS = 6000;

export interface UndoOffer {
    verb: string;
    /** 多条合并提示使用的复数词条 key. */
    summary: PluralKey;
    title: string;
    undo: () => void;
    /** 撤销窗口结束后的最终提交回调. */
    settle?: () => void;
}

interface Entry extends UndoOffer {
    owner: symbol;
    done: boolean;
}

/** 全局单例撤销批次: 连续操作合并为单条提示, 点击撤销按逆序全部回退. */
const batch: {
    entries: Entry[];
    toast: string | number | undefined;
    timer: number;
} = {
    entries: [],
    toast: undefined,
    timer: 0,
};

const summary = (entries: Entry[]) => {
    const counts = new Map<PluralKey, number>();
    for (const e of entries) counts.set(e.summary, (counts.get(e.summary) ?? 0) + 1);
    return listNow([...counts].map(([key, count]) => tNow(key, { count })));
};

function finish(entries: Entry[], how: "undo" | "settle") {
    for (const e of entries) {
        if (e.done) continue;
        e.done = true;
        if (how === "undo") e.undo();
        else e.settle?.();
    }
}

function render() {
    const live = batch.entries;
    window.clearTimeout(batch.timer);
    if (live.length === 0) {
        if (batch.toast !== undefined) toast.dismiss(batch.toast);
        batch.toast = undefined;
        return;
    }
    const one = live.length === 1 ? live[0] : null;
    batch.toast = toast.success(one ? one.verb : summary(live), {
        id: batch.toast,
        description: one ? one.title : undefined,
        duration: Number.POSITIVE_INFINITY,
        action: { label: tNow("common.undo"), onClick: () => close("undo") },
        // 手动关闭提示仅隐藏 UI, 撤销定时器照常到期结算.
        onDismiss: ({ id }) => {
            if (batch.toast === id) batch.toast = undefined;
        },
    });
    batch.timer = window.setTimeout(() => close("settle"), UNDO_MS);
}

function close(how: "undo" | "settle", only?: (e: Entry) => boolean) {
    const picked = only ? batch.entries.filter(only) : batch.entries;
    batch.entries = only ? batch.entries.filter((e) => !only(e)) : [];
    // 撤销按操作逆序执行.
    finish(how === "undo" ? [...picked].reverse() : picked, how);
    render();
}

/** 可撤销操作提示; 页面离开或组件卸载时立即结算对应待决项. */
export function useUndo() {
    const owner = React.useMemo(() => Symbol("undo"), []);

    const offer = React.useCallback(
        (o: UndoOffer) => {
            batch.entries = [...batch.entries, { ...o, owner, done: false }];
            render();
        },
        [owner],
    );

    React.useEffect(() => {
        const settleAll = () => close("settle");
        window.addEventListener("pagehide", settleAll);
        return () => {
            window.removeEventListener("pagehide", settleAll);
            if (batch.entries.some((e) => e.owner === owner)) close("settle", (e) => e.owner === owner);
        };
    }, [owner]);

    const undoLast = React.useCallback(() => {
        const last = batch.entries.findLast((e) => e.owner === owner);
        if (!last) return false;
        close("undo", (e) => e === last);
        return true;
    }, [owner]);

    return { offer, undoLast };
}

/** 聚焦指定分拣行 (依赖 data-triage-id 与 data-triage-focus 属性). */
export function focusTriageRow(id: number) {
    document
        .querySelector<HTMLElement>(
            `[data-triage-id="${id}"][data-triage-focus], [data-triage-id="${id}"] [data-triage-focus]`,
        )
        ?.focus();
}

const typing = (el: HTMLElement | null) => Boolean(el?.closest("input, textarea, select, [contenteditable='true']"));

/** 分拣列表快捷键与撤销封装: scope 内或空闲焦点响应 J/K 移动, 自定义按键操作与 Z 撤销. */
export function useTriage<T extends { id: number }>({
    rows,
    keys,
    scope,
}: {
    rows: T[];
    keys: Record<string, (row: T) => void>;
    scope: React.RefObject<HTMLElement | null>;
}) {
    const { offer, undoLast } = useUndo();

    const latest = React.useRef({ rows, keys });
    latest.current = { rows, keys };

    /** 行移出列表后将焦点移至相邻行. */
    const focusNeighbor = React.useCallback((id: number) => {
        const list = latest.current.rows;
        const i = list.findIndex((r) => r.id === id);
        const next = list[i + 1] ?? list[i - 1];
        if (next) requestAnimationFrame(() => focusTriageRow(next.id));
    }, []);

    React.useEffect(() => {
        const onKey = (e: KeyboardEvent) => {
            if (e.defaultPrevented || e.altKey) return;
            const target = e.target as HTMLElement | null;
            if (typing(target)) return;
            if (document.querySelector("[role='dialog'], [role='alertdialog']")) return;
            const box = scope.current;
            if (!box) return;
            const inside = Boolean(target && box.contains(target));
            const idle = !target || target === document.body;
            if (!inside && !idle) return;
            const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
            if (key === "z" && !e.shiftKey) {
                if (undoLast()) e.preventDefault();
                return;
            }
            if (e.metaKey || e.ctrlKey) return;
            const { rows, keys } = latest.current;
            const rowID = Number(target?.closest<HTMLElement>("[data-triage-id]")?.dataset.triageId);
            const i = inside ? rows.findIndex((r) => r.id === rowID) : -1;
            const step = ({ j: 1, ArrowDown: 1, k: -1, ArrowUp: -1 } as Record<string, number>)[key];
            if (step) {
                // 方向键仅在行内聚焦时接管以保留正常页面滚动; J/K 在空闲焦点时聚焦首行.
                if (i < 0 && (key.startsWith("Arrow") || box.offsetParent === null)) return;
                const next = i < 0 ? rows[0] : rows[Math.min(Math.max(i + step, 0), rows.length - 1)];
                if (next) {
                    e.preventDefault();
                    focusTriageRow(next.id);
                }
                return;
            }
            const row = rows[i];
            const action = row ? keys[key] : undefined;
            if (row && action) {
                e.preventDefault();
                action(row);
            }
        };
        window.addEventListener("keydown", onKey);
        return () => window.removeEventListener("keydown", onKey);
    }, [scope, undoLast]);

    return { offer, focusNeighbor };
}
