import { Check, ListChecks, Plus } from "lucide-react";
import * as React from "react";
import { HeaderAction } from "@ocellus/design";
import { useT } from "@/i18n";
import { useShortcut } from "@/keyboard";
import { cn } from "@ocellus/design";

/** 列表多选状态: chosen 仅包含当前 visible 内的已选项, Esc 退出选择模式. */
export function useSelection<K>(visible: readonly K[]) {
    const [selecting, setSelecting] = React.useState(false);
    const [picked, setPicked] = React.useState<ReadonlySet<K>>(new Set());
    const stop = React.useCallback(() => {
        setSelecting(false);
        setPicked(new Set());
    }, []);
    useShortcut("selection.exit", () => (selecting ? stop() : false));
    const chosen = visible.filter((k) => picked.has(k));
    const all = visible.length > 0 && chosen.length === visible.length;
    return {
        selecting,
        start: () => setSelecting(true),
        stop,
        picked,
        chosen,
        all,
        toggle: (k: K) =>
            setPicked((prev) => {
                const next = new Set(prev);
                if (!next.delete(k)) next.add(k);
                return next;
            }),
        toggleAll: () => setPicked(all ? new Set() : new Set(visible)),
        /** 仅保留指定键选中 (用于批量操作部分失败后重试). */
        keep: (keys: readonly K[]) => setPicked(new Set(keys)),
    };
}

export function SelectStart({ onClick }: { onClick: () => void }) {
    const t = useT();
    return (
        <HeaderAction icon={ListChecks} onClick={onClick}>
            {t("select.start")}
        </HeaderAction>
    );
}

export function SelectionActions({
    selection,
    children,
}: {
    selection: Pick<ReturnType<typeof useSelection>, "chosen" | "all" | "toggleAll" | "stop">;
    children: React.ReactNode;
}) {
    const t = useT();
    return (
        <>
            <span className="text-xs tabular-nums text-muted-foreground">
                {t("select.count", { count: selection.chosen.length })}
            </span>
            <HeaderAction icon={ListChecks} onClick={selection.toggleAll}>
                {t(selection.all ? "select.none" : "select.all")}
            </HeaderAction>
            {children}
            <HeaderAction icon={Plus} primary onClick={selection.stop} className="[&>svg]:hidden">
                {t("select.done")}
            </HeaderAction>
        </>
    );
}

/** 视觉勾选框 (配合 sr-only checkbox 使用). */
export function SelectMark({ picked, className }: { picked: boolean; className?: string }) {
    return (
        <span
            aria-hidden
            className={cn(
                "flex size-4 shrink-0 items-center justify-center rounded-xs border transition-colors",
                picked ? "border-foreground bg-foreground text-background" : "border-input",
                className,
            )}
        >
            {picked ? <Check className="size-3" strokeWidth={3} /> : null}
        </span>
    );
}

export function NameList({ names }: { names: readonly string[] }) {
    const t = useT();
    return (
        <ul className="mb-2 flex flex-col gap-0.5 text-foreground">
            {names.slice(0, 6).map((name, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 名字可能重复, 次序不变
                <li key={i} className="truncate">
                    {name}
                </li>
            ))}
            {names.length > 6 ? (
                <li className="text-muted-foreground">{t("select.more", { count: names.length - 6 })}</li>
            ) : null}
        </ul>
    );
}
