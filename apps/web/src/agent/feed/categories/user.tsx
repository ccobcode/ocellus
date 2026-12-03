import { AlarmClock, ArrowUp, Loader2, Pencil, X } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { FeedWorkspace, SentAttachments } from "@/agent/harness/workspace/attachments";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { PromptEditor, type PromptEditorHandle } from "@/agent/harness/workspace/prompt-editor";
import { usePromptMenus } from "@/agent/harness/workspace/prompt-menus";
import { RewindMenu } from "@/agent/harness/workspace/rewind-menu";
import { rewriteInput } from "@/agent/lib/client";
import { listItemAction, rowAction } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { cn } from "@ocellus/design";
import { useFeedEnv } from "../context";
import { isHuman } from "../registries/inputs";
import { HoldContext } from "../row";
import type { InputItem } from "../types";

/** 正文栏与操作栏共用布局, 保持阅读态与就地编辑态对齐. */
const textColumn = "flex min-w-0 flex-1 flex-col gap-1.5";
const actionsColumn = "flex shrink-0 items-center gap-1";

/** 输入消息外框; 切换就地编辑时以自身为阅读锚点 (HoldContext), 避免向上偏移 (timeline.mjs 校验). */
export function InputLine({
    tone,
    actions,
    editor,
    children,
}: {
    tone: "user" | "other";
    actions?: React.ReactNode;
    editor?: React.ReactNode;
    children: React.ReactNode;
}) {
    const frame = React.useRef<HTMLDivElement>(null);
    const hold = React.useContext(HoldContext);
    const editing = editor != null;
    const was = React.useRef(editing);
    React.useLayoutEffect(() => {
        if (was.current === editing) return;
        was.current = editing;
        if (frame.current) hold(frame.current);
    }, [editing, hold]);
    return (
        <div
            ref={frame}
            data-editing={editing || undefined}
            className={cn(
                "group/row flex items-start gap-2",
                tone === "user"
                    ? "rounded-xl bg-fill py-2.5 pr-2.5 pl-4 data-editing:bg-background data-editing:ring-1 data-editing:ring-input data-editing:ring-inset"
                    : "border-l-2 border-border-strong pl-4",
            )}
        >
            {editing ? (
                editor
            ) : (
                <>
                    <div className={textColumn}>{children}</div>
                    {actions ? <div className={actionsColumn}>{actions}</div> : null}
                </>
            )}
        </div>
    );
}

export function UserMessage({ item: e, time }: { item: InputItem; time?: string }) {
    const t = useT();
    const { isChild, running, lastInputSeq, sessionID, commitBySeq, onOpenSession } = useFeedEnv();
    const human = isHuman(e.input);
    const editable = human && !running && !isChild && e.seq === lastInputSeq;
    const [editing, setEditing] = React.useState(false);
    return (
        <InputLine
            tone="user"
            editor={editing && editable ? <InputRewrite item={e} onDone={() => setEditing(false)} /> : undefined}
            actions={
                <>
                    {editable ? (
                        <button
                            type="button"
                            aria-label={t("input.rewrite")}
                            title={t("input.rewrite")}
                            onClick={() => setEditing(true)}
                            className={cn(listItemAction, rowAction)}
                        >
                            <Pencil className="size-3.5" />
                        </button>
                    ) : null}
                    {isChild || !human ? null : (
                        <RewindMenu
                            sessionID={sessionID}
                            seq={e.seq}
                            text={e.text}
                            attachments={e.files.map((f) => f.path)}
                            commit={commitBySeq.get(e.seq)}
                            onOpenSession={onOpenSession}
                        />
                    )}
                </>
            }
        >
            {e.schedule ? (
                <span className="flex items-center gap-1 text-xs leading-6 text-subtle-foreground">
                    <AlarmClock aria-hidden className="size-3.5" />
                    {t("feed.scheduled", { id: e.schedule })}
                </span>
            ) : null}
            <SentAttachments items={e.files} />
            {e.text.trim() ? (
                <div title={time} className="min-w-0 chat-text break-words text-foreground">
                    <ChatMarkdown text={e.text} variant="user" />
                </div>
            ) : null}
        </InputLine>
    );
}

/** 末条用户输入就地改写重发: 经 rewriteInput 分叉新会话并归档当前会话. */
function InputRewrite({ item: e, onDone }: { item: InputItem; onDone: () => void }) {
    const t = useT();
    const { sessionID, role, screen, running, onOpenSession } = useFeedEnv();
    const workspaceID = React.useContext(FeedWorkspace);
    const editor = React.useRef<PromptEditorHandle>(null);
    const [text, setText] = React.useState(e.text);
    const [caret, setCaret] = React.useState(e.text.length);
    const [busy, setBusy] = React.useState(false);
    const menus = usePromptMenus({
        session: { workspace_id: workspaceID, role },
        text,
        caret,
        off: busy,
        firstInput: true,
        running,
        editor,
    });
    React.useEffect(() => {
        editor.current?.focus();
    }, []);
    const ready = Boolean(text.trim() || e.files.length);
    const send = async () => {
        if (!ready || busy) return;
        setBusy(true);
        const res = await rewriteInput(sessionID, e.seq, text, screen);
        if (!res.ok || !res.data) {
            setBusy(false);
            toast.error(t("input.rewrite.failed"), { description: res.ok ? undefined : res.message });
            return;
        }
        onOpenSession(res.data.id);
        onDone();
    };
    return (
        <>
            <div className={cn(textColumn, "relative")}>
                <SentAttachments items={e.files} />
                {menus.menus}
                <PromptEditor
                    ref={editor}
                    text={text}
                    readOnly={busy}
                    placeholder=""
                    {...menus.chips}
                    onChange={(next, at) => {
                        setText(next);
                        setCaret(at);
                        menus.reset();
                    }}
                    onCaret={setCaret}
                    onKeyDown={(ev) => {
                        if (ev.isComposing || menus.onKey(ev)) return;
                        if (matchesShortcut(ev, "input.cancel")) {
                            ev.preventDefault();
                            onDone();
                        } else if (matchesShortcut(ev, "composer.send", { suggestions: menus.open })) {
                            ev.preventDefault();
                            void send();
                        }
                    }}
                    onPasteFiles={() => {}}
                    className="max-h-80 overflow-y-auto chat-text text-foreground"
                />
            </div>
            <div className={actionsColumn}>
                <button
                    type="button"
                    aria-label={t("common.cancel")}
                    title={t("common.cancel")}
                    disabled={busy}
                    onClick={onDone}
                    className={listItemAction}
                >
                    <X className="size-3.5" />
                </button>
                <Button
                    type="button"
                    size="icon-xs"
                    className="rounded-full"
                    aria-label={t("input.rewrite.send")}
                    title={t("input.rewrite.hint")}
                    disabled={!ready || busy}
                    onClick={() => void send()}
                >
                    {busy ? <Loader2 className="animate-spin" /> : <ArrowUp />}
                </Button>
            </div>
        </>
    );
}
