import { EyeOff, GitFork, Pencil } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { keysWidth, SESSION_ACTIONS, type SessionKey, SessionKeys, sessionKeys } from "@/agent/harness/session-actions";
import { forkSession, patchSession } from "@/agent/lib/client";
import { BASE_ROLE, isTeamSession, sessionLabel, sessionName, sessionStatus } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { listItem, listItemOn, rowMeta, type Status, StatusGlyph } from "@ocellus/design";
import { OverflowText } from "@ocellus/design";
import {
    ContextMenu,
    ContextMenuContent,
    ContextMenuItem,
    ContextMenuSeparator,
    ContextMenuTrigger,
} from "@ocellus/design";
import { Input } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { Link, useRouter } from "@/navigation";
import { formatAgo, formatRelative } from "@ocellus/design";
import { useNow } from "@ocellus/design";
import { cn } from "@ocellus/design";

export function SessionRow({
    session: s,
    selected,
    icon,
    identity,
    statusOverride,
    href,
    onNavigate,
    onChanged,
    onRun,
}: {
    session: AgentSession;
    selected: boolean;
    icon?: React.ReactNode;
    identity?: string;
    statusOverride?: Status;
    href: (sessionID: number) => string;
    onNavigate?: () => void;
    onChanged: () => void;
    onRun: (key: SessionKey, session: AgentSession, event?: React.MouseEvent) => void;
}) {
    const t = useT();
    const router = useRouter();
    const now = useNow();
    const [editing, setEditing] = React.useState(false);
    const [draft, setDraft] = React.useState("");
    // 先清同步标记，避免 Enter 后的失焦再次提交；菜单关闭时保留输入焦点。
    const editingRef = React.useRef(false);
    const startEdit = () => {
        editingRef.current = true;
        setDraft(s.title);
        setEditing(true);
    };
    const endEdit = () => {
        editingRef.current = false;
        setEditing(false);
    };
    const rename = async () => {
        if (!editingRef.current) return;
        const title = draft.trim();
        endEdit();
        if (!title || title === s.title) return;
        const result = await patchSession(s.id, { title });
        if (result.ok) onChanged();
        else toast.error(result.message);
    };
    const fork = async () => {
        const result = await forkSession(s.id);
        if (!result.ok || !result.data) {
            toast.error(result.ok ? t("session.forkFailed") : result.message);
            return;
        }
        onChanged();
        router.push(href(result.data.id));
    };
    const title = sessionName(t, s);
    const editable = !isTeamSession(s);
    const keys = sessionKeys(s);
    const rowKeys = keys;
    const state = statusOverride ?? sessionStatus(s);
    const failed = state === "fail";
    const status = sessionLabel(t, s);
    const hint = [
        title,
        [identity, status, formatRelative(t, s.updated_at, now)].filter(Boolean).join(" · "),
        s.pinned ? t("session.pinned") : "",
        s.internal ? t("session.internal") : "",
    ]
        .filter(Boolean)
        .join("\n");
    if (editing)
        return (
            <Input
                autoFocus
                value={draft}
                placeholder={title}
                onFocus={(e) => e.currentTarget.select()}
                onChange={(e) => setDraft(e.target.value)}
                onBlur={() => void rename()}
                onKeyDown={(e) => {
                    if (matchesShortcut(e, "input.confirm")) void rename();
                    if (matchesShortcut(e, "input.cancel")) endEdit();
                }}
                aria-label={t("session.name")}
            />
        );

    const agent = s.role === BASE_ROLE && !s.automator_id;
    const line = (
        <div
            data-session-row
            className={cn(
                listItem,
                "group/row relative h-8 px-0",
                failed && "text-danger hover:text-danger",
                selected ? listItemOn : "data-[state=open]:bg-fill",
            )}
        >
            <Link
                href={href(s.id)}
                onClick={onNavigate}
                draggable={false}
                aria-current={selected ? "page" : undefined}
                title={hint}
                onDoubleClick={editable ? startEdit : undefined}
                className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-lg pr-1 pl-2.5 text-left focus-ring focus-visible:ring-inset"
            >
                {icon}
                <OverflowText title={title} className="text-foreground" />
                {s.internal ? (
                    <EyeOff
                        role="img"
                        aria-label={t("session.internal")}
                        className="size-3.5 shrink-0 text-muted-foreground"
                    />
                ) : null}
                <span className="sr-only">{status}</span>
                <span
                    className={cn(
                        "flex h-6 shrink-0 items-center justify-end gap-1.5",
                        keysWidth(rowKeys.length),
                        rowKeys.length > 0 && rowMeta,
                        "transition-none",
                    )}
                >
                    {agent ? (
                        s.status === "running" ? (
                            <StatusGlyph status="run" />
                        ) : (
                            <span className="text-2xs tabular-nums text-subtle-foreground">
                                {formatAgo(t, s.user_input_at || s.created_at, now)}
                            </span>
                        )
                    ) : (
                        <StatusGlyph status={state} />
                    )}
                </span>
            </Link>
            <SessionKeys session={s} keys={rowKeys} onRun={onRun} />
        </div>
    );
    if (!editable && keys.length === 0) return line;
    return (
        <ContextMenu modal={false}>
            <ContextMenuTrigger asChild>{line}</ContextMenuTrigger>
            <ContextMenuContent className="w-40" onCloseAutoFocus={(e) => editingRef.current && e.preventDefault()}>
                {editable && (
                    <>
                        <ContextMenuItem onSelect={startEdit}>
                            <Pencil className="size-3.5" />
                            {t("session.rename")}
                        </ContextMenuItem>
                        <ContextMenuItem onSelect={() => void fork()}>
                            <GitFork className="size-3.5" />
                            {t("session.fork")}
                        </ContextMenuItem>
                    </>
                )}
                {keys.map((key) => {
                    const { label, icon: Icon, danger } = SESSION_ACTIONS[key];
                    return (
                        <React.Fragment key={key}>
                            {danger && <ContextMenuSeparator />}
                            <ContextMenuItem
                                variant={danger ? "destructive" : "default"}
                                onSelect={() => onRun(key, s)}
                            >
                                <Icon className={key === "stop" ? "size-3 fill-current" : "size-3.5"} />
                                {t(label)}
                            </ContextMenuItem>
                        </React.Fragment>
                    );
                })}
            </ContextMenuContent>
        </ContextMenu>
    );
}
