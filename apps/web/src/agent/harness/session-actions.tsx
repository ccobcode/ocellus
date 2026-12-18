import { Archive, ArchiveRestore, type LucideIcon, Square, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { listItemAction, rowAction, Tip } from "@ocellus/design";
import { archiveSession, deleteSession, interruptSession, purgeSession } from "@/agent/lib/client";
import { isTeamSession, sessionName } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { useSpotGuard } from "@/lib/use-spot-guard";
import { useUndo } from "@/lib/use-triage";
import { cn } from "@ocellus/design";
import { type TKey, useT } from "@/i18n";

export type SessionKey = "stop" | "archive" | "restore" | "delete";

/** 后台团队会话支持停止, 删除 (团队随后接替) 与恢复已归档项; 普通会话支持停止/归档/恢复与删除. */
export function sessionKeys(s: AgentSession): SessionKey[] {
    if (isTeamSession(s)) {
        if (s.archived_at) return ["restore"];
        return s.status === "running" ? ["stop", "delete"] : ["delete"];
    }
    if (s.archived_at) return ["restore", "delete"];
    return [s.status === "running" ? "stop" : "archive", "delete"];
}

/** 预留行尾操作键宽度 (单键 24px, 间隔 2px), 避免悬停切换时标题跳动. */
export function keysWidth(n: number): string {
    return n >= 2 ? "min-w-[50px]" : "min-w-6";
}

/** 会话行操作: 删除先本地隐藏并在撤销窗口结束后提交 (团队会话不进回收站, 彻底删除), 停止立即生效. */
export function useSessionActions({
    onChanged,
    onRemoved,
}: {
    onChanged: () => void;
    onRemoved?: (s: AgentSession) => void;
}) {
    const t = useT();
    const { offer } = useUndo();
    const [hidden, setHidden] = React.useState<ReadonlySet<number>>(() => new Set());
    const hide = (id: number, on: boolean) =>
        setHidden((prev) => {
            const next = new Set(prev);
            if (on) next.add(id);
            else next.delete(id);
            return next;
        });
    const changed = onChanged;

    const setArchived = async (s: AgentSession, archived: boolean, undoable = true) => {
        const res = await archiveSession(s.id, archived);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        changed();
        if (undoable && !(isTeamSession(s) && !archived)) {
            offer({
                verb: archived ? t("session.archivedToast") : t("session.restoredToast"),
                summary: archived ? "session.archivedCount" : "session.restoredCount",
                title: sessionName(t, s),
                undo: () => void setArchived(s, !archived, false),
            });
        } else if (isTeamSession(s) && !archived) {
            toast(t("session.restoredToast"));
        }
    };

    const remove = (s: AgentSession) => {
        hide(s.id, true);
        onRemoved?.(s);
        offer({
            verb: t("session.deletedToast"),
            summary: "session.deletedCount",
            title: sessionName(t, s),
            undo: () => hide(s.id, false),
            settle: async () => {
                const res = await (isTeamSession(s) ? purgeSession : deleteSession)(s.id);
                if (!res.ok) {
                    hide(s.id, false);
                    toast.error(res.message);
                    return;
                }
                changed();
            },
        });
    };

    const stop = async (s: AgentSession) => {
        const res = await interruptSession(s.id);
        if (!res.ok) toast.error(t("session.stopFailed", { error: res.message }));
        changed();
    };

    // 指针连点保护; 键盘与右键菜单无指针坐标时跳过
    const guard = useSpotGuard();

    const run = (key: SessionKey, s: AgentSession, e?: React.MouseEvent) => {
        if (guard(e)) return;
        if (key === "stop") void stop(s);
        else if (key === "archive") void setArchived(s, true);
        else if (key === "restore") void setArchived(s, false);
        else remove(s);
    };

    return { hidden, run };
}

export const SESSION_ACTIONS: Record<SessionKey, { label: TKey; icon: LucideIcon; danger?: boolean }> = {
    stop: { label: "session.action.stop", icon: Square },
    archive: { label: "session.action.archive", icon: Archive },
    restore: { label: "session.action.restore", icon: ArchiveRestore },
    delete: { label: "session.action.delete", icon: Trash2, danger: true },
};

export function SessionKeys({
    session,
    keys,
    onRun,
    className,
}: {
    session: AgentSession;
    keys: SessionKey[];
    onRun: (key: SessionKey, s: AgentSession, e?: React.MouseEvent) => void;
    className?: string;
}) {
    const t = useT();
    if (keys.length === 0) return null;
    const title = sessionName(t, session);
    return (
        <div
            className={cn(
                "absolute inset-y-0 right-1 flex items-center gap-0.5",
                rowAction,
                "transition-none",
                className,
            )}
        >
            {keys.map((k) => {
                const { icon: Icon, danger, label: labelKey } = SESSION_ACTIONS[k];
                const label = t(labelKey);
                return (
                    <Tip key={k} label={label}>
                        <button
                            type="button"
                            aria-label={`${label} ${title}`}
                            onClick={(e) => onRun(k, session, e)}
                            className={cn(listItemAction, danger && "hover:text-danger")}
                        >
                            <Icon className={k === "stop" ? "size-3 fill-current" : "size-3.5"} />
                        </button>
                    </Tip>
                );
            })}
        </div>
    );
}
