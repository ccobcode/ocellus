import { FileClock, History, MessageSquareReply, Undo2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { listItemAction, rowAction } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@ocellus/design";
import { checkpointChanges, forkSession, restoreFiles } from "@/agent/lib/client";
import { workspacePath } from "@/agent/lib/messages";
import { cn } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import { prefillComposer } from "./composer-state";

type Mode = "files" | "both";

async function forkWithInput(
    t: T,
    sessionID: number,
    seq: number,
    text: string,
    attachments: string[],
    onOpenSession: (id: number) => void,
): Promise<string | undefined> {
    const res = await forkSession(sessionID, seq);
    if (!res.ok || !res.data) return res.ok ? t("rewind.failed") : res.message;
    prefillComposer(res.data, text, attachments);
    onOpenSession(res.data.id);
    return undefined;
}

/** 用户输入行上的分叉与文件快照回退菜单. */
export function RewindMenu({
    sessionID,
    seq,
    text,
    attachments,
    commit,
    onOpenSession,
}: {
    sessionID: number;
    seq: number;
    text: string;
    attachments: string[];
    /** 本轮开始时的文件快照提交号, 缺省时仅提供对话分叉. */
    commit?: string;
    onOpenSession: (id: number) => void;
}) {
    const t = useT();
    const [confirm, setConfirm] = React.useState<Mode | null>(null);
    const [changes, setChanges] = React.useState<string[] | null>(null);

    const rewind = () => forkWithInput(t, sessionID, seq, text, attachments, onOpenSession);

    const restore = async () => {
        if (!commit) return t("rewind.noSnapshot");
        const res = await restoreFiles(sessionID, commit);
        if (!res.ok || !res.data) return res.ok ? t("rewind.restoreFailed") : res.message;
        const backup = res.data.backup;
        toast.success(t("rewind.filesRestored"), {
            action: {
                label: t("rewind.undo"),
                onClick: async () => {
                    const undo = await restoreFiles(sessionID, backup);
                    if (!undo.ok) toast.error(undo.message);
                },
            },
        });
        return undefined;
    };

    const open = (mode: Mode) => {
        setChanges(null);
        setConfirm(mode);
        if (commit)
            checkpointChanges(sessionID, commit)
                .then((list) => setChanges(list ?? []))
                .catch((err: Error) => setChanges([t("rewind.changesFailed", { error: err.message })]));
    };

    return (
        <>
            <DropdownMenu>
                <DropdownMenuTrigger asChild>
                    <button
                        type="button"
                        aria-label={t("rewind.label")}
                        title={t("rewind.hint")}
                        className={cn(listItemAction, rowAction, "self-end")}
                    >
                        <History className="size-3.5" />
                    </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                    <DropdownMenuItem onSelect={() => void rewind().then((err) => err && toast.error(err))}>
                        <MessageSquareReply className="size-3.5" />
                        {t("rewind.conversation")}
                    </DropdownMenuItem>
                    {commit ? (
                        <>
                            <DropdownMenuItem onSelect={() => open("both")}>
                                <Undo2 className="size-3.5" />
                                {t("rewind.both")}
                            </DropdownMenuItem>
                            <DropdownMenuItem onSelect={() => open("files")}>
                                <FileClock className="size-3.5" />
                                {t("rewind.files")}
                            </DropdownMenuItem>
                        </>
                    ) : null}
                </DropdownMenuContent>
            </DropdownMenu>
            <ConfirmDialog
                open={confirm != null}
                onOpenChange={(v) => !v && setConfirm(null)}
                title={confirm === "both" ? t("rewind.confirmBoth") : t("rewind.confirmFiles")}
                confirmText={t("rewind.restore")}
                onConfirm={async () => {
                    const err = await restore();
                    if (err || confirm !== "both") return err;
                    return rewind();
                }}
            >
                <p className="text-sm text-muted-foreground">
                    {t("rewind.body")}
                    {confirm === "both" ? t("rewind.bodyFork") : ""}
                </p>
                <div className="mt-3 max-h-48 overflow-y-auto rounded-lg bg-fill px-3 py-2 font-mono text-xs leading-5">
                    {changes == null ? (
                        <span className="text-subtle-foreground">{t("rewind.reading")}</span>
                    ) : changes.length === 0 ? (
                        <span className="text-subtle-foreground">{t("rewind.noChanges")}</span>
                    ) : (
                        changes.map((line) => {
                            const [status, path] = line.split("\t");
                            return (
                                <div key={line} className="truncate">
                                    <span className="inline-block w-4 text-subtle-foreground">{status}</span>
                                    {workspacePath(path ?? status)}
                                </div>
                            );
                        })
                    )}
                </div>
            </ConfirmDialog>
        </>
    );
}
