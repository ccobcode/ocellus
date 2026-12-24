import { Archive, ArchiveRestore, MessageSquare, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { ConfirmDialog } from "@ocellus/design";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { ListLine, ListLineAction, ListLineFacts, ListLineRow } from "@ocellus/design";
import { HeaderAction, LedgerLayout } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { NameList, SelectionActions, SelectMark, SelectStart, useSelection } from "@/components/selection";
import { SkeletonLines } from "@ocellus/design";
import { archiveSession, deleteSession, purgeSession, restoreSession, useSessions } from "@/agent/lib/client";
import { useT } from "@/i18n";
import type { MessageKey, PluralKey } from "@/i18n";
import { isTeamSession, roleLabel, sessionName } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { formatRelative } from "@ocellus/design";
import type { Outcome } from "@/lib/use-list";
import { useSpotGuard } from "@/lib/use-spot-guard";
import { useUndo } from "@/lib/use-triage";
import { useSearchParam } from "@/navigation";
import { openHref } from "@/window/lib/quick-open";
import { useWorkspaceNames } from "@/window/lib/workspace-list";
import { useNow } from "@ocellus/design";

type Tab = "archived" | "trash";

const DAY = 86_400_000;

const MOVES = {
    unarchive: {
        run: (id: number) => archiveSession(id, false),
        undo: (id: number) => archiveSession(id, true),
        verb: "settings.sessions.restored",
        summary: "settings.sessions.restoredCount",
    },
    trash: {
        run: deleteSession,
        undo: restoreSession,
        verb: "settings.sessions.trashed",
        summary: "settings.sessions.trashedCount",
    },
    restore: {
        run: restoreSession,
        undo: deleteSession,
        verb: "settings.sessions.restored",
        summary: "settings.sessions.restoredCount",
    },
} satisfies Record<
    string,
    {
        run: (id: number) => Promise<Outcome<unknown>>;
        undo: (id: number) => Promise<Outcome<unknown>>;
        verb: MessageKey;
        summary: PluralKey;
    }
>;
type Move = keyof typeof MOVES;

export default function SessionsPage() {
    const t = useT();
    const now = useNow();
    const [tab, setTab] = useSearchParam<Tab>("tab", "archived");
    const archived = useSessions({ archived: true, top_level: true, limit: 500 });
    const trash = useSessions({ deleted: true, top_level: true, limit: 500 });
    const list = tab === "archived" ? archived : trash;
    const rows = list.data?.items ?? [];
    const names = useWorkspaceNames();
    const { offer } = useUndo();
    const guard = useSpotGuard();
    const selection = useSelection(rows.map((s) => s.id));
    const chosen = rows.filter((s) => selection.picked.has(s.id));
    const [purging, setPurging] = React.useState<AgentSession[] | null>(null);

    const titleOf = (s: AgentSession) => sessionName(t, s);
    const switchTab = (next: Tab) => {
        setTab(next);
        selection.keep([]);
    };

    const move = async (kind: Move, list: AgentSession[]) => {
        const m = MOVES[kind];
        const failed: { id: number; error: string }[] = [];
        for (const s of list) {
            const res = await m.run(s.id);
            if (!res.ok) {
                failed.push({ id: s.id, error: res.message });
                continue;
            }
            if (isTeamSession(s) && (kind === "unarchive" || kind === "restore")) {
                toast(t(m.verb));
                continue;
            }
            offer({
                verb: t(m.verb),
                summary: m.summary,
                title: titleOf(s),
                undo: async () => {
                    const back = await m.undo(s.id);
                    if (!back.ok) toast.error(back.message);
                },
            });
        }
        if (failed.length === 0) return selection.stop();
        toast.error(
            list.length === 1
                ? failed[0].error
                : t("settings.sessions.failed", { count: failed.length, error: failed[0].error }),
        );
        if (selection.selecting) selection.keep(failed.map((f) => f.id));
    };
    const purge = async () => {
        if (!purging) return;
        const failed: { id: number; error: string }[] = [];
        for (const s of purging) {
            const res = await purgeSession(s.id);
            if (!res.ok) failed.push({ id: s.id, error: res.message });
        }
        if (failed.length === 0) {
            selection.stop();
            return;
        }
        if (selection.selecting) selection.keep(failed.map((f) => f.id));
        return t("settings.sessions.failed", { count: failed.length, error: failed[0].error });
    };

    const hrefOf = (s: AgentSession) => openHref("session", s.workspace_id, s.id);
    const whereOf = (s: AgentSession) =>
        names.get(s.workspace_id) ?? (s.workspace_name || t("settings.sessions.workspaceN", { id: s.workspace_id }));
    const whenOf = (s: AgentSession) => {
        if (tab === "archived")
            return [
                s.archived_at && t("settings.sessions.archivedAt", { time: formatRelative(t, s.archived_at, now) }),
            ];
        const left = s.expires_at ? Math.max(0, Math.ceil((Date.parse(s.expires_at) - now) / DAY)) : null;
        return [
            s.deleted_at && t("settings.sessions.deletedAt", { time: formatRelative(t, s.deleted_at, now) }),
            left !== null && t("settings.sessions.purgeIn", { count: left }),
        ];
    };
    const deleteLabel = tab === "archived" ? t("settings.sessions.delete") : t("settings.sessions.purge");
    const remove = (list: AgentSession[]) => (tab === "archived" ? void move("trash", list) : setPurging(list));

    return (
        <LedgerLayout
            title={t("settings.sessions.title")}
            description={t("settings.sessions.description")}
            tabs={
                <Segmented
                    value={tab}
                    onChange={switchTab}
                    ariaLabel={t("settings.sessions.title")}
                    options={[
                        {
                            value: "archived",
                            label: t("settings.sessions.archived"),
                            count: archived.data?.total || undefined,
                        },
                        { value: "trash", label: t("settings.sessions.trash"), count: trash.data?.total || undefined },
                    ]}
                />
            }
            selection={
                selection.selecting ? (
                    <SelectionActions selection={selection}>
                        <HeaderAction
                            icon={ArchiveRestore}
                            disabled={chosen.length === 0}
                            onClick={() => void move(tab === "archived" ? "unarchive" : "restore", chosen)}
                        >
                            {t("settings.sessions.restore")}
                        </HeaderAction>
                        <HeaderAction
                            icon={Trash2}
                            disabled={chosen.length === 0 || chosen.some(isTeamSession)}
                            onClick={() => remove(chosen)}
                            className="text-destructive"
                        >
                            {deleteLabel}
                        </HeaderAction>
                    </SelectionActions>
                ) : rows.length > 0 ? (
                    <SelectStart onClick={selection.start} />
                ) : null
            }
        >
            {list.error && !list.data ? (
                <ListEmpty kind="error" message={list.error} onRetry={list.reload} />
            ) : list.loading && !list.data ? (
                <SkeletonLines lines={4} />
            ) : rows.length === 0 ? (
                <EmptyState
                    icon={tab === "archived" ? Archive : Trash2}
                    title={tab === "archived" ? t("settings.sessions.noArchived") : t("settings.sessions.trashEmpty")}
                />
            ) : (
                <div className="min-w-0">
                    <ListLine topBorder>
                        {rows.map((s) => {
                            const picked = selection.picked.has(s.id);
                            return (
                                <ListLineRow
                                    key={s.id}
                                    href={selection.selecting ? undefined : hrefOf(s)}
                                    selected={selection.selecting ? picked : undefined}
                                    onSelect={selection.selecting ? () => selection.toggle(s.id) : undefined}
                                    selectLabel={titleOf(s)}
                                    lead={
                                        selection.selecting ? (
                                            <SelectMark picked={picked} />
                                        ) : (
                                            <MessageSquare
                                                aria-hidden
                                                className="size-3.5 shrink-0 text-muted-foreground"
                                            />
                                        )
                                    }
                                    title={<span className="truncate">{titleOf(s)}</span>}
                                    sub={<ListLineFacts facts={[whereOf(s), roleLabel(s.role)]} />}
                                    meta={<ListLineFacts inline facts={whenOf(s)} />}
                                    actions={
                                        selection.selecting ? undefined : (
                                            <>
                                                <ListLineAction
                                                    icon={ArchiveRestore}
                                                    label={t("settings.sessions.restore")}
                                                    ariaLabel={t("settings.sessions.restoreOne", { title: titleOf(s) })}
                                                    onClick={(e) => {
                                                        if (!guard(e))
                                                            void move(tab === "archived" ? "unarchive" : "restore", [
                                                                s,
                                                            ]);
                                                    }}
                                                />
                                                {!isTeamSession(s) ? (
                                                    <ListLineAction
                                                        icon={Trash2}
                                                        label={deleteLabel}
                                                        ariaLabel={t(
                                                            tab === "archived"
                                                                ? "settings.sessions.deleteOne"
                                                                : "settings.sessions.purgeOne",
                                                            { title: titleOf(s) },
                                                        )}
                                                        danger
                                                        onClick={(e) => {
                                                            if (!guard(e)) remove([s]);
                                                        }}
                                                    />
                                                ) : null}
                                            </>
                                        )
                                    }
                                />
                            );
                        })}
                    </ListLine>
                </div>
            )}
            <ConfirmDialog
                open={purging !== null}
                onOpenChange={(o) => !o && setPurging(null)}
                title={t("settings.sessions.purgeTitle", { count: purging?.length ?? 1 })}
                confirmText={t("settings.sessions.purge")}
                onConfirm={purge}
            >
                <NameList names={(purging ?? []).map(titleOf)} />
                {t("settings.sessions.purgeBody")}
            </ConfirmDialog>
        </LedgerLayout>
    );
}
