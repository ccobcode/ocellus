import { Binary, Download, Eye, PencilLine } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { Tip } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { EmptyState } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { KeyHint, matchesShortcut, useShortcut } from "@/keyboard";
import {
    saveFile,
    useGitBase,
    useWorkspaceDirectory,
    useWorkspaceFile,
    useWorkspaceFileURL,
    workspaceFileURL,
} from "@/editor/api";
import { Markdown } from "@ocellus/design";
import { LinkBaseContext } from "@ocellus/design";
import CodeField from "./code-field";
import { PreviewFind } from "./editor-search";
import { workspaceFormatOptions } from "./format";
import { useT } from "@/i18n";
import { baseName, besidePath, workspacePath } from "./address";
import { downloadFile } from "./download";
import { useExitGuard } from "@/lib/exit-guard";
import { useOpenInWorkspace } from "@/window";

const isImage = (path: string) => /\.(png|jpe?g|gif|webp|ico|bmp)$/i.test(path);
const isSvg = (path: string) => /\.svg$/i.test(path);
const isMarkdown = (path: string) => /\.(md|markdown|mdx)$/i.test(path);

export function FileEditor({
    workspaceID,
    path,
    onDirty,
}: {
    workspaceID: number;
    path: string;
    onDirty: (dirty: boolean) => void;
}) {
    const t = useT();
    const file = useWorkspaceFile(workspaceID, path);
    const base = useGitBase(workspaceID, isImage(path) ? null : path);
    const git = base.data?.repo && !base.data.ignored ? base.data : null;
    const diffBase = React.useMemo(() => (!git ? null : git.tracked ? (git.content?.split("\n") ?? null) : []), [git]);
    const openTab = useOpenInWorkspace();
    const [content, setContent] = React.useState<string>("");
    const [initialContent, setInitialContent] = React.useState<string>("");
    const [isDirty, setIsDirty] = React.useState(false);
    useExitGuard(isDirty, "tab");
    const [saving, setSaving] = React.useState(false);
    const [previewing, setPreviewing] = React.useState(isMarkdown(path) || isSvg(path));
    const [finding, setFinding] = React.useState(false);
    const preview = React.useRef<HTMLDivElement>(null);

    const loadedContent = React.useRef<string | null | undefined>(undefined);
    const onDirtyRef = React.useRef(onDirty);
    onDirtyRef.current = onDirty;

    React.useEffect(() => {
        const value = file.data?.content;
        if (value === undefined || value === null || value === loadedContent.current) return;
        loadedContent.current = value;
        if (!isDirty) {
            setContent(value);
            setInitialContent(value);
            setIsDirty(false);
            onDirtyRef.current(false);
        }
    }, [file.data?.content, isDirty]);

    const handleChange = (newVal: string) => {
        setContent(newVal);
        const d = newVal !== initialContent;
        if (d !== isDirty) {
            setIsDirty(d);
            onDirtyRef.current(d);
        }
    };

    const save = async () => {
        if (saving) return;
        setSaving(true);
        const res = await saveFile(workspaceID, path, content);
        setSaving(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        setInitialContent(content);
        setIsDirty(false);
        onDirtyRef.current(false);
    };

    // 仅当前可见编辑器响应保存，始终拦截按键以避免触发浏览器 "保存网页"。
    const root = React.useRef<HTMLDivElement>(null);
    useShortcut("save", () => {
        if (root.current?.offsetParent == null) return false;
        if (isDirty && typeof file.data?.content === "string") void save();
    });

    const canPreview = isMarkdown(path) || isSvg(path);
    // 标签上已有文件名，这里写出它在哪个目录
    const folder = workspacePath(path, useWorkspaceDirectory(workspaceID).data?.path).slice(0, -baseName(path).length);
    const rawSrc = useWorkspaceFileURL(workspaceID, isImage(path) && !isSvg(path) ? path : null);

    return (
        <div ref={root} className="flex min-h-0 flex-1 flex-col bg-background">
            <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border-subtle pr-2 pl-4">
                <FileIcon name={baseName(path)} />
                <span title={path} className="flex min-w-0 font-mono text-sm">
                    <span className="min-w-0 shrink-[99] truncate text-subtle-foreground">{folder}</span>
                    <span className="min-w-0 truncate font-medium">{baseName(path)}</span>
                </span>
                {isDirty ? <span title={t("editor.dirty")} className="size-2 shrink-0 rounded-full bg-brand" /> : null}
                {git && !git.tracked ? (
                    <span title={t("git.status.untracked")} className="font-mono text-xs text-(--git-added)">
                        U
                    </span>
                ) : git?.content != null && git.content !== initialContent ? (
                    <span title={t("git.status.modified")} className="font-mono text-xs text-(--git-modified)">
                        M
                    </span>
                ) : null}
                <div className="flex-1" />
                {canPreview ? (
                    <Tip label={previewing ? t("editor.backToEdit") : t("editor.preview")}>
                        <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={t("editor.togglePreview")}
                            aria-pressed={previewing}
                            onClick={() => setPreviewing(!previewing)}
                            className="text-subtle-foreground hover:text-foreground aria-pressed:text-foreground"
                        >
                            {previewing ? <PencilLine className="size-3.5" /> : <Eye className="size-3.5" />}
                        </Button>
                    </Tip>
                ) : null}
                <Tip label={t("files.download")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("files.download")}
                        onClick={() => void downloadFile(t, workspaceID, path)}
                        className="text-subtle-foreground hover:text-foreground"
                    >
                        <Download className="size-3.5" />
                    </Button>
                </Tip>
                {isImage(path) && !isSvg(path) ? null : (
                    <Button
                        variant="ghost"
                        size="sm"
                        disabled={!isDirty || saving || file.data?.content == null}
                        onClick={() => void save()}
                        className="h-7 text-xs font-medium"
                    >
                        {t("editor.save")} <KeyHint id="save" className="text-2xs" />
                    </Button>
                )}
            </div>

            {isImage(path) && !isSvg(path) ? (
                <div className="flex min-h-0 flex-1 items-center justify-center overflow-auto bg-sidebar p-6">
                    {rawSrc ? (
                        <img
                            src={rawSrc}
                            alt={path}
                            className="max-h-full max-w-full object-contain rounded-lg ring-1 ring-border"
                        />
                    ) : null}
                </div>
            ) : file.loading && !file.data ? null : file.error ? (
                <p className="p-6 text-center text-sm text-danger">{file.error}</p>
            ) : file.data?.content === null ? (
                <EmptyState icon={Binary} title={t("editor.binary")}>
                    <Button variant="outline" size="sm" onClick={() => void downloadFile(t, workspaceID, path)}>
                        <Download className="size-3.5" />
                        {t("files.download")}
                    </Button>
                </EmptyState>
            ) : previewing && isSvg(path) ? (
                <div className="flex min-h-0 flex-1 items-center justify-center overflow-auto bg-sidebar p-6">
                    <img
                        src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(content)}`}
                        alt={path}
                        className="max-h-full max-w-full object-contain"
                    />
                </div>
            ) : previewing && isMarkdown(path) ? (
                <div className="flex min-h-0 flex-1 flex-col">
                    {finding ? <PreviewFind root={preview} onClose={() => setFinding(false)} /> : null}
                    <div
                        ref={preview}
                        role="document"
                        aria-label={path}
                        tabIndex={-1}
                        onKeyDown={(e) => {
                            if (!matchesShortcut(e, "editor.find")) return;
                            e.preventDefault();
                            setFinding(true);
                        }}
                        className="min-h-0 flex-1 overflow-y-auto px-6 pt-3 pb-8 text-md break-words outline-none"
                    >
                        <LinkBaseContext.Provider value={(rel) => workspaceFileURL(workspaceID, besidePath(path, rel))}>
                            <Markdown value={content} />
                        </LinkBaseContext.Provider>
                    </div>
                </div>
            ) : (
                <div className="relative flex min-h-0 flex-1">
                    <CodeField
                        path={path}
                        value={content}
                        onChange={handleChange}
                        formatOptions={() => workspaceFormatOptions(workspaceID, path)}
                        diffBase={diffBase}
                        onDiffClick={() =>
                            git &&
                            openTab?.({
                                kind: "diff",
                                repo: git.repo,
                                path: git.path,
                                side: git.tracked ? "worktree" : "untracked",
                            })
                        }
                        className="h-full w-full"
                    />
                </div>
            )}
        </div>
    );
}
