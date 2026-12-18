import { ArrowUp, CodeXml, EyeOff, Loader2, Paperclip, Square } from "lucide-react";
import { toast } from "sonner";
import * as React from "react";
import { composerSurface } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { inputText } from "@/agent/feed/classify";
import {
    compactSession,
    cutInInputs,
    fetchMessage,
    initialChoice,
    patchSession,
    sendInput,
    startDraft,
    usePreferences,
    useProviders,
    useRoles,
    useTurns,
} from "@/agent/lib/client";
import { baseName, uploadFiles, useWorkspaceDirectory, workspacePath } from "@/editor";
import { roleLabel, stoppedByStop } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { matchesShortcut, useKeyLabel } from "@/keyboard";
import { useDeveloper } from "@/window";
import { cn } from "@ocellus/design";
import { type ComposerFile, ComposerFiles } from "./attachments";
import { useChatDropTarget } from "./chat-drop";
import { composerKey, updateComposer, useComposerState } from "./composer-state";
import { ModelPicker } from "./model-picker";
import { PromptEditor, type PromptEditorHandle } from "./prompt-editor";
import { usePromptMenus } from "./prompt-menus";
import { ThinkingEffortPicker } from "./thinking-effort-picker";
import { useT } from "@/i18n";

const MAX_ATTACHMENTS = 10;

/** 会话输入框: 支持插队/排队发送, 附件上传与路径拖放, /指令与 @引用菜单, 开发者指令及草稿建会话. */
export function Composer({
    session,
    running,
    onStop,
    onSent,
    meta,
    queue,
    onReportBug,
    onCreated,
    screen,
}: {
    session: AgentSession;
    running: boolean;
    onStop: () => void;
    onSent: () => void;
    meta?: React.ReactNode;
    queue?: React.ReactNode;
    onReportBug?: () => void;
    onCreated?: (session: AgentSession) => void;
    screen?: string;
}) {
    const t = useT();
    const drafting = Boolean(onCreated);
    const providers = useProviders();
    const { key: stateKey, state: editing, update } = useComposerState(session);
    const { text: typed, caret, files, choice, busy, error } = editing;
    const start = initialChoice(usePreferences(drafting));
    const shown = drafting
        ? {
              ...session,
              model: choice.model ?? start.model,
              thinking: choice.thinking ?? start.thinking,
              effort: choice.effort ?? start.effort,
          }
        : session;
    const roles = useRoles();
    const counterpart = roles.data?.find((r) => r.name === session.role)?.display_name || roleLabel(session.role);
    const internal = Boolean(drafting ? choice.internal : session.internal);
    const toggleInternal = async () => {
        if (drafting) {
            update((cur) => ({ choice: { ...cur.choice, internal: !internal } }));
            return;
        }
        const res = await patchSession(session.id, { internal: !internal });
        if (!res.ok) toast.error(res.message);
    };
    const devMode = useDeveloper();
    const developer = !drafting && devMode && editing.developer;
    const editor = React.useRef<PromptEditorHandle>(null);
    // 按会话轮次索引翻阅历史输入 (⌃P/⌃N), 用户编辑内容即退出翻阅
    const turns = useTurns(drafting ? 0 : session.id);
    const recall = React.useRef<{ at: number; saved: string; shown: string } | null>(null);
    const current = React.useRef(typed);
    current.current = typed;
    const show = (text: string) => {
        if (recall.current) recall.current.shown = text;
        editor.current?.replace(0, current.current.length, text);
    };
    const browse = (dir: -1 | 1): boolean => {
        const list = turns.data ?? [];
        const r = recall.current;
        if (!r && dir > 0) return false;
        const at = (r ? r.at : list.length) + dir;
        if (at < 0) return true;
        if (at >= list.length) {
            recall.current = null;
            if (r) editor.current?.replace(0, current.current.length, r.saved);
            return true;
        }
        recall.current = { at, saved: r ? r.saved : typed, shown: "" };
        const turn = list[at];
        show(turn.text);
        // 轮次索引截断在 512 字符, 达上限时异步补拉完整消息
        if (turn.text.length >= 512)
            void fetchMessage(session.id, turn.seq)
                .then((m) => {
                    if (m && recall.current?.at === at) show(inputText(m));
                })
                .catch(() => {});
        return true;
    };
    const picker = React.useRef<HTMLInputElement>(null);
    const uploading = files.some((f) => !f.path && !f.error);
    const ready = files.filter((f) => f.path);

    const menus = usePromptMenus({
        session,
        text: typed,
        caret,
        off: busy || developer,
        firstInput: drafting,
        running,
        editor,
        onAction: (name) => {
            if (name === "bug") onReportBug?.();
        },
    });
    const menuOpen = menus.open;

    const queueKey = useKeyLabel("composer.queue");
    const sendKey = useKeyLabel("composer.send");
    const stopKey = useKeyLabel("composer.stop");
    const newlineKey = useKeyLabel("composer.newline");
    const keys = running
        ? t("composer.keys.running", { send: sendKey, queue: queueKey, newline: newlineKey })
        : t("composer.keys.idle", { send: sendKey, newline: newlineKey });

    const refusal = session.read_only_reason
        ? t(`composer.readOnly.${session.read_only_reason}`, { role: session.role })
        : null;

    const activeComposer = React.useRef(false);
    const lastCaret = React.useRef(caret);
    lastCaret.current = caret;
    React.useLayoutEffect(() => {
        activeComposer.current = true;
        return () => {
            activeComposer.current = false;
        };
    }, []);

    // 仅在无其他可编辑控件获焦时自动聚焦输入框
    React.useEffect(() => {
        if (busy || refusal) return;
        const a = document.activeElement;
        const typing =
            a instanceof HTMLInputElement ||
            a instanceof HTMLTextAreaElement ||
            (a as HTMLElement | null)?.isContentEditable;
        if (!typing) editor.current?.focus(lastCaret.current);
    }, [busy, refusal]);

    const directory = useWorkspaceDirectory(session.workspace_id).data;
    const primary = directory?.path ?? "";
    const workspaceDir = directory?.ocellus ?? "";

    // 同批同名文件 (如多次粘贴 image.png) 加序号去重后上传至 uploads/<stamp>
    const addFiles = async (list: File[]) => {
        const room = MAX_ATTACHMENTS - files.length;
        if (list.length === 0 || room <= 0 || developer || busy || !workspaceDir) return;
        const seen = new Map<string, number>();
        const named = list.slice(0, room).map((f) => {
            const n = seen.get(f.name) ?? 0;
            seen.set(f.name, n + 1);
            return n ? new File([f], `${n}-${f.name}`, { type: f.type }) : f;
        });
        const added: ComposerFile[] = named.map((f) => ({
            key: crypto.randomUUID(),
            name: f.name,
            preview: f.type.startsWith("image/") ? URL.createObjectURL(f) : undefined,
        }));
        update((cur) => ({ files: [...cur.files, ...added] }));
        const stamp = new Date().toISOString().replace(/[-:]/g, "").replace("T", "-").slice(0, 15);
        const res = await uploadFiles(session.workspace_id, named, `${workspaceDir}/uploads/${stamp}`);
        update((cur) => ({
            files: cur.files.map((f) => {
                const i = added.findIndex((a) => a.key === f.key);
                if (i < 0) return f;
                return res.ok ? { ...f, path: res.data[i] } : { ...f, error: res.message };
            }),
            ...(!res.ok && { error: t("composer.uploadFailed", { error: res.message }) }),
        }));
    };

    const addPaths = (list: string[]) => {
        const have = new Set(files.map((f) => f.path));
        const added: ComposerFile[] = list
            .map((abs) => workspacePath(abs, primary) || abs)
            .filter((path) => !have.has(path))
            .slice(0, MAX_ATTACHMENTS - files.length)
            .map((path) => ({ key: crypto.randomUUID(), name: baseName(path), path }));
        if (added.length === 0 || developer || busy) return;
        update((cur) => ({ files: [...cur.files, ...added] }));
    };

    useChatDropTarget(
        (drop) => {
            if (drop.files.length) void addFiles(drop.files);
            if (drop.paths.length) addPaths(drop.paths);
        },
        !developer && !busy && !refusal && files.length < MAX_ATTACHMENTS,
    );

    const removeFile = (key: string) => {
        if (busy) return;
        update((cur) => {
            const f = cur.files.find((x) => x.key === key);
            if (f?.preview) URL.revokeObjectURL(f.preview);
            return { files: cur.files.filter((x) => x.key !== key) };
        });
    };

    // queue=false 在运行中先将已有排队输入转为插队 (空输入时仅执行插队), queue=true 排入下一轮
    const send = async (queue = false) => {
        const text = typed.trim();
        const hasContent = Boolean(text || ready.length);
        const cutIn = !queue;
        if ((!hasContent && (queue || drafting || !running)) || busy || uploading || refusal) return;
        const compact = developer ? null : /^\/compact(?:\s+([\s\S]*))?$/.exec(text);
        if (compact && running) {
            update({ error: t("composer.compactBusy") });
            return;
        }
        update({ busy: true, error: null });
        if (cutIn && running && !drafting) {
            const result = await cutInInputs(session.id);
            if (!result.ok) {
                update({ busy: false, error: result.message });
                return;
            }
            onSent();
            if (!hasContent) {
                update({ busy: false });
                return;
            }
        }
        if (onCreated) {
            const created = await startDraft(
                session,
                text,
                ready.map((f) => f.path as string),
                choice,
                screen,
            );
            if (created.ok && created.data) {
                if (created.sendError) {
                    const s = created.data;
                    updateComposer(composerKey(s.workspace_id, s.id, s.role), () => ({
                        ...editing,
                        choice: {},
                        error: created.sendError ?? null,
                    }));
                } else {
                    for (const f of files) if (f.preview) URL.revokeObjectURL(f.preview);
                }
                updateComposer(stateKey, () => null);
                if (activeComposer.current) onCreated(created.data);
            } else {
                update({ busy: false, error: created.ok ? t("composer.notCreated") : created.message });
            }
            return;
        }
        const res = compact
            ? await compactSession(session.id, compact[1]?.trim() ?? "")
            : await sendInput(session.id, text, {
                  attachments: ready.map((f) => f.path as string),
                  role: developer ? "developer" : undefined,
                  nextRound: queue,
                  screen,
              });
        if (res.ok) {
            for (const f of files) if (f.preview) URL.revokeObjectURL(f.preview);
            updateComposer(stateKey, () => null);
            recall.current = null;
            turns.reload();
            onSent();
        } else {
            update({ busy: false, error: res.message });
        }
    };

    const stopButton = (
        <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("composer.stop")}
            title={t("composer.stop.hint", { key: stopKey })}
            className="rounded-full text-danger hover:bg-danger-subtle hover:text-danger"
            onClick={onStop}
        >
            <Square className="size-3 fill-current" />
        </Button>
    );

    if (refusal) {
        return (
            <div className={composerSurface}>
                {meta ? <div className="flex min-w-0 items-center gap-1.5 px-2.5 pt-2.5">{meta}</div> : null}
                <div className="flex min-w-0 items-center gap-3 px-4 py-3 text-xs text-muted-foreground">
                    <ModelPicker session={session} providers={providers.data ?? []} readOnly />
                    <ThinkingEffortPicker session={session} readOnly />
                    <span className="min-w-0 flex-1 text-center">{refusal}</span>
                    {running ? stopButton : null}
                </div>
            </div>
        );
    }

    return (
        <div className="shrink-0">
            {error ? (
                <div className="mb-2 rounded-lg bg-danger-subtle px-3 py-1.5 text-xs text-danger">
                    {t("composer.sendFailed", { error })}
                </div>
            ) : null}
            <section
                aria-label={t("composer.label")}
                className={cn(composerSurface, "@container relative", developer && "border-warning-solid")}
                onDragOver={(e) => {
                    if (e.dataTransfer.types.includes("Files")) e.preventDefault();
                }}
                onDrop={(e) => {
                    if (e.dataTransfer.files.length === 0) return;
                    e.preventDefault();
                    void addFiles(Array.from(e.dataTransfer.files));
                }}
            >
                {meta ? <div className="flex min-w-0 items-center gap-1.5 px-2.5 pt-2.5">{meta}</div> : null}
                {queue}
                <ComposerFiles items={files} onRemove={removeFile} disabled={busy} />
                {menus.menus}
                <PromptEditor
                    ref={editor}
                    text={typed}
                    readOnly={busy}
                    {...menus.chips}
                    onChange={(text, at) => {
                        if (recall.current && text !== recall.current.shown) recall.current = null;
                        update({ text, caret: at });
                        menus.reset();
                    }}
                    onCaret={(at) => {
                        if (at !== caret) update({ caret: at });
                    }}
                    onPasteFiles={(pasted) => void addFiles(pasted)}
                    onKeyDown={(e) => {
                        if (e.isComposing) return;
                        if (matchesShortcut(e, "composer.queue")) {
                            e.preventDefault();
                            void send(true);
                            return;
                        }
                        if (menus.onKey(e)) return;
                        const turn = matchesShortcut(e, "composer.historyPrevious", { suggestions: menuOpen })
                            ? -1
                            : matchesShortcut(e, "composer.historyNext", { suggestions: menuOpen })
                              ? 1
                              : 0;
                        if (turn && editor.current?.atEdge(turn < 0 ? "up" : "down") && browse(turn)) {
                            e.preventDefault();
                            return;
                        }
                        if (running && matchesShortcut(e, "composer.stop", { suggestions: menuOpen })) {
                            e.preventDefault();
                            onStop();
                            return;
                        }
                        if (matchesShortcut(e, "composer.send", { suggestions: menuOpen })) {
                            e.preventDefault();
                            void send();
                        }
                    }}
                    placeholder={
                        developer
                            ? t("composer.placeholder.developer", { keys })
                            : running
                              ? t("composer.placeholder.running", { who: counterpart, keys })
                              : session.status === "idle"
                                ? t("composer.placeholder.idle", { keys })
                                : stoppedByStop(session)
                                  ? t("composer.placeholder.stopped", { keys })
                                  : t("composer.placeholder.ask", { who: counterpart, keys })
                    }
                    className="max-h-60 min-h-[66px] overflow-y-auto px-4 pt-3.5 pb-1 chat-text"
                />
                <div className="flex min-w-0 items-center gap-1.5 px-2.5 pt-1.5 pb-2.5">
                    <input
                        ref={picker}
                        type="file"
                        multiple
                        hidden
                        onChange={(e) => {
                            void addFiles(Array.from(e.target.files ?? []));
                            e.target.value = "";
                        }}
                    />
                    <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        muted
                        className="rounded-full"
                        aria-label={t("composer.attach")}
                        title={
                            developer
                                ? t("composer.attach.developer")
                                : t("composer.attach.hint", { max: MAX_ATTACHMENTS })
                        }
                        disabled={files.length >= MAX_ATTACHMENTS || developer || busy || !workspaceDir}
                        onClick={() => picker.current?.click()}
                    >
                        <Paperclip />
                    </Button>
                    {session.parent_session_id == null ? (
                        <Button
                            type="button"
                            variant={internal ? "secondary" : "ghost"}
                            size="icon-sm"
                            muted={!internal}
                            className="rounded-full"
                            aria-label={t("composer.internal")}
                            aria-pressed={internal}
                            title={internal ? t("composer.internal.on") : t("composer.internal.off")}
                            disabled={busy}
                            onClick={() => void toggleInternal()}
                        >
                            <EyeOff />
                        </Button>
                    ) : null}
                    {drafting || !devMode ? null : (
                        <Button
                            type="button"
                            variant={developer ? "secondary" : "ghost"}
                            size="icon-sm"
                            muted={!developer}
                            className="rounded-full"
                            aria-label={t("composer.developer")}
                            aria-pressed={developer}
                            title={
                                developer
                                    ? t("composer.developer.on")
                                    : files.length > 0
                                      ? t("composer.developer.removeFiles")
                                      : t("composer.developer")
                            }
                            disabled={files.length > 0 || busy}
                            onClick={() => {
                                update({ developer: !developer });
                                editor.current?.focus(caret);
                            }}
                        >
                            <CodeXml />
                        </Button>
                    )}
                    <ModelPicker
                        session={shown}
                        providers={providers.data ?? []}
                        onPick={
                            drafting ? (model) => update((cur) => ({ choice: { ...cur.choice, model } })) : undefined
                        }
                    />
                    <ThinkingEffortPicker
                        session={shown}
                        onPick={
                            drafting
                                ? (field, value) => update((cur) => ({ choice: { ...cur.choice, [field]: value } }))
                                : undefined
                        }
                    />
                    <div className="flex-1" />
                    {running ? stopButton : null}
                    <Button
                        type="button"
                        size="icon-sm"
                        className="rounded-full"
                        aria-label={
                            busy ? t("composer.sending") : running ? t("composer.send.cutIn") : t("composer.send")
                        }
                        title={
                            running ? t("run.sendHint", { send: sendKey, queue: queueKey }) : t("composer.send.hint")
                        }
                        disabled={(!typed.trim() && ready.length === 0) || busy || uploading}
                        onClick={() => void send()}
                    >
                        {busy ? <Loader2 className="animate-spin" /> : <ArrowUp />}
                    </Button>
                </div>
            </section>
        </div>
    );
}
