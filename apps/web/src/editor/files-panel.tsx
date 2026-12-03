import {
    AppWindow,
    ChevronDown,
    ClipboardPaste,
    Copy,
    Download,
    FilePlus,
    FolderOpen,
    FolderPlus,
    MoreHorizontal,
    Pencil,
    Plus,
    RefreshCw,
    Scissors,
    Trash2,
    Upload,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { listItemAction, rowAction, Tip } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { ListEmpty } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import {
    ContextMenu,
    ContextMenuContent,
    ContextMenuItem,
    ContextMenuSeparator,
    ContextMenuTrigger,
} from "@ocellus/design";
import { RightAside, RightAsideHeader, useOpenInWorkspace } from "@/window";
import { Button } from "@ocellus/design";
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from "@ocellus/design";
import {
    chooseWorkspaceDirs,
    createFile,
    deleteFile,
    type FileEntry,
    filesURL,
    moveFile,
    readFileBlob,
    uploadFiles,
    useWorkspaceDirectory,
} from "@/editor/api";
import { DirectoryPicker } from "./directory-picker";
import { useFetchMany } from "@/lib/use-fetch";
import { cn } from "@ocellus/design";
import { absoluteWorkspacePath, baseName, PATH_DRAG, splitPath, workspacePath } from "./address";
import { copyPath } from "./copy-path";
import { downloadFile } from "./download";
import { GIT_IGNORED, GIT_TONE, type GitDecoration, useGitDecorations } from "./git-decorations";
import { newTab, useOpenFile } from "@/editor/open";
import { useT } from "@/i18n";
import { matchesShortcut, useKeyLabel, useShortcut } from "@/keyboard";

const joinPath = (dir: string, name: string) => (dir ? `${dir.replace(/\/$/, "")}/${name}` : name);
const canMoveInto = (from: string, dir: string) =>
    dir !== from && !dir.startsWith(`${from.replace(/\/$/, "")}/`) && splitPath(from).dir !== dir;
const EXPAND_DELAY = 600;
/** 删除前内存缓存上限, 用于支持文件撤回删除. */
const UNDO_DELETE_LIMIT = 20 * 1024 * 1024;

interface FileStep {
    undo: () => Promise<string | null>;
    redo: () => Promise<string | null>;
    before: string;
    after: string;
}

const ROW =
    "group/row relative flex w-full min-w-0 select-none items-center gap-1.5 py-1 text-sm text-muted-foreground outline-none hover:bg-fill hover:text-foreground focus-visible:outline-1 focus-visible:-outline-offset-1 focus-visible:outline-brand";

function GitMark({ file, dir }: { file?: GitDecoration; dir?: GitDecoration["tone"] }) {
    if (file)
        return (
            <span className={cn("mr-4 ml-[5px] shrink-0 text-[0.9em] font-semibold opacity-75", GIT_TONE[file.tone])}>
                {file.letter}
            </span>
        );
    if (dir)
        return (
            <span className={cn("mr-4 ml-[5px] grid shrink-0 place-items-center opacity-75", GIT_TONE[dir])}>
                <span className="size-1.5 rounded-full bg-current" />
            </span>
        );
    return null;
}

function Twistie({ open }: { open: boolean }) {
    return (
        <span aria-hidden className="grid size-4 shrink-0 translate-x-[3px] place-items-center">
            <ChevronDown className={cn("size-4 transition-transform", !open && "-rotate-90")} />
        </span>
    );
}
const ROW_ON = "bg-fill-strong text-foreground hover:bg-fill-strong";
const INDENT0 = 8;
const INDENT = 12;

function Guides({ level }: { level: number }) {
    return Array.from({ length: level }, (_, k) => (
        <span
            // biome-ignore lint/suspicious/noArrayIndexKey: 第几级即身份
            key={k}
            aria-hidden
            style={{ left: INDENT0 + k * INDENT + 8 }}
            className="pointer-events-none absolute inset-y-0 w-px bg-transparent transition-colors group-hover/tree:bg-border"
        />
    ));
}

export function FilesPanel({
    workspaceID,
    closed,
    active,
    reveal,
}: {
    workspaceID: number;
    closed: boolean;
    active?: string | null;
    /** 外部触发的目录展开定位请求 (seq 递增时生效). */
    reveal?: { path: string; seq: number } | null;
}) {
    const t = useT();
    const directory = useWorkspaceDirectory(workspaceID);
    const git = useGitDecorations(workspaceID, !closed);
    const roots = React.useMemo(
        () =>
            (directory.data?.paths ?? []).map((path) => {
                const normalized = path.replaceAll("\\", "/");
                return normalized === "/" || /^[A-Za-z]:\/$/.test(normalized)
                    ? normalized
                    : normalized.replace(/\/$/, "");
            }),
        [directory.data],
    );
    const primary = roots[0] ?? "";
    // 路径跳转命中工作空间外目录时作为临时浏览根.
    const [browse, setBrowse] = React.useState<{ workspaceID: number; path: string } | null>(null);
    const browsing = browse?.workspaceID === workspaceID ? browse.path : "";
    const shown = React.useMemo(() => (browsing ? [browsing, ...roots] : roots), [browsing, roots]);
    const root = shown[0] ?? "";
    const onOpen = useOpenFile();
    const openTab = useOpenInWorkspace();
    const fileInputRef = React.useRef<HTMLInputElement>(null);
    const [uploadDir, setUploadDir] = React.useState("");
    const [addingDir, setAddingDir] = React.useState(false);
    const [expanded, setExpanded] = React.useState<Set<string>>(new Set<string>());
    const dirs = React.useMemo(
        () => (closed || workspaceID <= 0 || !primary ? [] : [...expanded].filter(Boolean)),
        [closed, workspaceID, primary, expanded],
    );
    const tree = useFetchMany<FileEntry[]>(dirs.map((dir) => filesURL(workspaceID, dir === primary ? "" : dir)));
    const childrenMap = React.useMemo(() => {
        const map: Record<string, FileEntry[]> = {};
        dirs.forEach((dir, i) => {
            const entries = tree.data[i];
            if (entries) map[dir] = entries.map((e) => ({ ...e, path: absoluteWorkspacePath(e.path, primary) }));
        });
        return map;
    }, [dirs, tree.data, primary]);
    const [renamingPath, setRenamingPath] = React.useState<string | null>(null);
    const [renameValue, setRenameValue] = React.useState("");
    const [deletingPaths, setDeletingPaths] = React.useState<string[]>([]);
    const [contextItem, setContextItem] = React.useState<FileEntry | null>(null);
    const [contextRoot, setContextRoot] = React.useState("");
    const dragging = React.useRef<string[] | null>(null);
    const [dropDir, setDropDir] = React.useState<string | null>(null);
    const [cutPaths, setCutPaths] = React.useState<string[]>([]);
    const [selection, setSelection] = React.useState<string[]>([]);
    const selected = React.useMemo(() => new Set(selection), [selection]);
    const anchor = React.useRef("");
    const activePath = active ? absoluteWorkspacePath(active, primary) : "";
    React.useEffect(() => {
        if (!activePath) return;
        setSelection([activePath]);
        anchor.current = activePath;
    }, [activePath]);
    const expandTimer = React.useRef<{ path: string; timer: number } | null>(null);
    const [cursor, setCursor] = React.useState("");
    const treeRef = React.useRef<HTMLDivElement>(null);
    const history = React.useRef<{ done: FileStep[]; undone: FileStep[] }>({ done: [], undone: [] });
    const record = (step: FileStep) => {
        history.current.done.push(step);
        history.current.undone = [];
    };
    const inTurn = async <T,>(items: T[], run: (item: T) => Promise<string | null>) => {
        for (const item of items) {
            const error = await run(item);
            if (error) return error;
        }
        return null;
    };

    const loadedRoot = React.useRef("");
    // 仅在工作空间或根目录变化时重置状态, Activity 恢复时保留展开位置.
    React.useEffect(() => {
        const key = `${workspaceID}:${shown.join("\n")}`;
        if (loadedRoot.current === key) return;
        loadedRoot.current = key;
        setExpanded(new Set(shown));
        setRenamingPath(null);
        setDeletingPaths([]);
        setCutPaths([]);
        setSelection([]);
        history.current = { done: [], undone: [] };
    }, [shown, workspaceID]);

    const toggleExpand = (path: string) => {
        setExpanded((prev) => {
            const next = new Set(prev);
            if (next.has(path)) next.delete(path);
            else next.add(path);
            return next;
        });
    };

    // 目录数据就绪后定位并聚焦目标行.
    const pending = React.useRef<{ path: string; focus: boolean } | null>(null);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 目录读到了 (或展开了) 再找那一行
    React.useEffect(() => {
        const want = pending.current;
        if (!want) return;
        const row = treeRef.current?.querySelector<HTMLElement>(`[data-path="${CSS.escape(want.path)}"]`);
        if (!row) return;
        pending.current = null;
        if (want.focus) row.focus();
        else row.scrollIntoView({ block: "nearest" });
    }, [childrenMap, expanded]);
    // 目录定位: 命中现有根则逐级展开, 否则设为临时浏览根.
    const revealPath = reveal?.path;
    const revealSeq = reveal?.seq;
    // biome-ignore lint/correctness/useExhaustiveDependencies: 每次跳转 (seq 变) 做一次
    React.useEffect(() => {
        if (!revealSeq || revealPath === undefined || !workspaceID || !primary) return;
        const target = absoluteWorkspacePath(revealPath, primary);
        const under = roots.find((r) => target === r || target.startsWith(`${r}/`));
        if (!under) {
            setBrowse({ workspaceID, path: target });
            return;
        }
        const chain: string[] = [];
        for (let p = target; p.length >= under.length; p = splitPath(p).dir) {
            chain.unshift(p);
            if (p === under) break;
        }
        setExpanded((prev) => new Set([...prev, ...chain]));
        pending.current = { path: target, focus: false };
    }, [revealSeq, revealPath, workspaceID, primary]);

    const refreshing = tree.loading;
    const asked = React.useRef(false);
    const refresh = () => {
        asked.current = true;
        directory.reload();
        tree.reload();
    };
    React.useEffect(() => {
        if (!asked.current || tree.loading) return;
        asked.current = false;
        if (tree.error) toast.error(t("files.refreshFailed"), { description: tree.error });
    }, [tree.loading, tree.error, t]);

    const moveRaw = async (from: string, to: string) => {
        const res = await moveFile(workspaceID, from, to);
        return res.ok ? null : res.message;
    };
    const createRaw = async (path: string, kind: "file" | "dir") => {
        const res = await createFile(workspaceID, path, kind);
        return res.ok ? null : res.message;
    };
    const deleteRaw = async (path: string) => {
        const res = await deleteFile(workspaceID, path);
        return res.ok ? null : res.message;
    };
    const restoreRaw = async (path: string, content: Blob) => {
        const res = await uploadFiles(workspaceID, [new File([content], baseName(path))], splitPath(path).dir);
        return res.ok ? null : res.message;
    };

    const createNew = async (kind: "file" | "dir", dir = root) => {
        const defaultName = kind === "dir" ? t("files.newFolderName") : t("files.newFileName");
        const target = joinPath(dir, defaultName);
        const error = await createRaw(target, kind);
        if (error) {
            toast.error(t("files.createFailed", { name: defaultName }), { description: error });
            return;
        }
        record({ undo: () => deleteRaw(target), redo: () => createRaw(target, kind), before: dir, after: target });
        if (dir) setExpanded((prev) => new Set(prev).add(dir));
        setRenamingPath(target);
        setRenameValue(defaultName);
    };

    const submitRename = async () => {
        if (!renamingPath) return;
        const clean = renameValue.trim();
        const oldBase = baseName(renamingPath);
        if (!clean || clean === oldBase) {
            setRenamingPath(null);
            return;
        }
        const from = renamingPath;
        const target = joinPath(splitPath(from).dir, clean);
        const error = await moveRaw(from, target);
        if (error) toast.error(t("files.renameFailed", { name: oldBase }), { description: error });
        else
            record({
                undo: () => moveRaw(target, from),
                redo: () => moveRaw(from, target),
                before: from,
                after: target,
            });
        setRenamingPath(null);
        focusRow(error ? from : target);
    };

    const move = async (froms: string[], dir: string) => {
        const pairs: [string, string][] = [];
        for (const from of froms) {
            if (!canMoveInto(from, dir)) continue;
            const name = baseName(from);
            const to = joinPath(dir, name);
            setExpanded((prev) => new Set(prev).add(dir));
            const error = await moveRaw(from, to);
            if (error) toast.error(t("files.moveFailed", { name }), { description: error });
            else pairs.push([from, to]);
        }
        if (pairs.length)
            record({
                undo: () => inTurn(pairs, ([from, to]) => moveRaw(to, from)),
                redo: () => inTurn(pairs, ([from, to]) => moveRaw(from, to)),
                before: pairs[0][0],
                after: pairs[0][1],
            });
    };

    const stopExpand = () => {
        if (expandTimer.current) window.clearTimeout(expandTimer.current.timer);
        expandTimer.current = null;
    };
    const expandLater = (path: string) => {
        if (expandTimer.current?.path === path) return;
        stopExpand();
        const timer = window.setTimeout(() => {
            expandTimer.current = null;
            setExpanded((prev) => new Set(prev).add(path));
        }, EXPAND_DELAY);
        expandTimer.current = { path, timer };
    };
    const endDrag = () => {
        dragging.current = null;
        setDropDir(null);
        stopExpand();
    };
    React.useEffect(
        () => () => {
            if (expandTimer.current) window.clearTimeout(expandTimer.current.timer);
        },
        [],
    );

    /** 目录拖放处理器: 树内拖放执行移动, 外部拖入执行上传. */
    const dropTarget = (dir: string, collapsed = false) => ({
        onDragOver: (e: React.DragEvent) => {
            const from = dragging.current;
            const files = !from && e.dataTransfer.types.includes("Files");
            if (!from && !files) return;
            e.stopPropagation();
            if (from && !from.some((p) => canMoveInto(p, dir))) {
                e.dataTransfer.dropEffect = "none";
                setDropDir(null);
                return;
            }
            e.preventDefault();
            e.dataTransfer.dropEffect = from ? "move" : "copy";
            setDropDir(dir);
            if (collapsed) expandLater(dir);
            else if (expandTimer.current?.path !== dir) stopExpand();
        },
        onDrop: (e: React.DragEvent) => {
            const from = dragging.current;
            const files = e.dataTransfer.files;
            if (!from && files.length === 0) return;
            e.preventDefault();
            e.stopPropagation();
            endDrag();
            if (from) void move(from, dir);
            else void upload(files, dir);
        },
    });

    const entryOf = (path: string) =>
        Object.values(childrenMap)
            .flat()
            .find((e) => e.path === path);
    const undoableDelete =
        deletingPaths.length > 0 &&
        deletingPaths.every((path) => {
            const entry = entryOf(path);
            return entry?.kind === "file" && entry.size <= UNDO_DELETE_LIMIT;
        });
    const confirmDelete = async () => {
        const paths = deletingPaths;
        if (!paths.length) return;
        const next = neighborRow(paths);
        const saved: [string, Blob][] = [];
        for (const path of paths) {
            const content = undoableDelete ? await readFileBlob(workspaceID, path) : null;
            const error = await deleteRaw(path);
            if (error) return error;
            if (content) saved.push([path, content]);
        }
        if (saved.length)
            record({
                undo: () => inTurn(saved, ([path, content]) => restoreRaw(path, content)),
                redo: () => inTurn(saved, ([path]) => deleteRaw(path)),
                before: saved[0][0],
                after: next,
            });
        if (next) focusRow(next);
    };

    const rows = () => [...(treeRef.current?.querySelectorAll<HTMLElement>("[data-path]") ?? [])];
    const focusRow = (path: string) => {
        setCursor(path);
        const row = treeRef.current?.querySelector<HTMLElement>(`[data-path="${CSS.escape(path)}"]`);
        if (row) requestAnimationFrame(() => row.focus());
        else pending.current = { path, focus: true };
    };
    const neighborRow = (paths: string[]) => {
        const list = rows().map((r) => r.dataset.path ?? "");
        const gone = (p: string) => paths.some((q) => p === q || p.startsWith(`${q}/`));
        const at = Math.max(...paths.map((p) => list.indexOf(p)));
        const first = Math.min(...paths.map((p) => list.indexOf(p)));
        return list.slice(at + 1).find((p) => !gone(p)) ?? list.slice(0, first).findLast((p) => !gone(p)) ?? "";
    };
    const visible = () =>
        rows().flatMap((r) => (r.dataset.path && !shown.includes(r.dataset.path) ? [r.dataset.path] : []));
    const selectOnly = (path: string) => {
        setSelection(shown.includes(path) ? [] : [path]);
        anchor.current = path;
    };
    const selectRange = (path: string) => {
        const list = visible();
        const from = list.indexOf(anchor.current);
        const to = list.indexOf(path);
        if (from < 0 || to < 0) return selectOnly(path);
        setSelection(list.slice(Math.min(from, to), Math.max(from, to) + 1));
    };
    /** 操作目标集: 若已选中则取全部选中项并剔除已被父目录包含的子项. */
    const targetsOf = (path: string) => {
        const list = (selected.has(path) ? selection : [path]).filter((p) => !shown.includes(p));
        return list.filter((p) => !list.some((q) => q !== p && p.startsWith(`${q}/`)));
    };
    const focused = (e: KeyboardEvent) => {
        const row = (e.target as Element | null)?.closest<HTMLElement>("[data-path]");
        const path = row?.dataset.path;
        if (!path) return null;
        const entry = Object.values(childrenMap)
            .flat()
            .find((x) => x.path === path);
        return { path, row, entry, root: shown.includes(path), dir: shown.includes(path) || entry?.kind === "dir" };
    };
    const step = (e: KeyboardEvent, by: number, extend = false) => {
        const list = rows();
        const at = list.findIndex((r) => r.contains(e.target as Node));
        const path = list[Math.min(list.length - 1, Math.max(0, at + by))]?.dataset.path;
        if (!path) return;
        if (extend) selectRange(path);
        else selectOnly(path);
        focusRow(path);
    };
    const runStep = async (from: "done" | "undone") => {
        const h = history.current;
        const s = h[from].pop();
        if (!s) return;
        const error = await (from === "done" ? s.undo() : s.redo());
        if (error) {
            toast.error(t(from === "done" ? "files.undoFailed" : "files.redoFailed"), { description: error });
            return;
        }
        (from === "done" ? h.undone : h.done).push(s);
        const at = from === "done" ? s.before : s.after;
        if (at) {
            setExpanded((prev) => new Set(prev).add(splitPath(at).dir));
            focusRow(at);
        }
    };
    const keys = { element: treeRef };
    useShortcut("files.next", (e) => step(e, 1), keys);
    useShortcut("files.previous", (e) => step(e, -1), keys);
    useShortcut("files.extendNext", (e) => step(e, 1, true), keys);
    useShortcut("files.extendPrevious", (e) => step(e, -1, true), keys);
    useShortcut("files.selectAll", () => setSelection(visible()), keys);
    useShortcut(
        "files.expand",
        (e) => {
            const f = focused(e);
            if (!f?.dir) return;
            if (!expanded.has(f.path)) toggleExpand(f.path);
            else step(e, 1);
        },
        keys,
    );
    useShortcut(
        "files.collapse",
        (e) => {
            const f = focused(e);
            if (!f) return;
            if (f.dir && expanded.has(f.path)) toggleExpand(f.path);
            else if (!f.root) focusRow(splitPath(f.path).dir);
        },
        keys,
    );
    useShortcut(
        "files.open",
        (e) => {
            const f = focused(e);
            if (!f) return;
            if (f.dir) toggleExpand(f.path);
            else onOpen?.(f.path);
        },
        keys,
    );
    useShortcut(
        "files.rename",
        (e) => {
            const f = focused(e);
            if (!f || f.root) return false;
            setRenamingPath(f.path);
            setRenameValue(baseName(f.path));
        },
        keys,
    );
    useShortcut(
        "files.delete",
        (e) => {
            const f = focused(e);
            const paths = f ? targetsOf(f.path) : [];
            if (!paths.length) return false;
            setDeletingPaths(paths);
        },
        keys,
    );
    useShortcut(
        "files.cut",
        (e) => {
            const f = focused(e);
            const paths = f ? targetsOf(f.path) : [];
            if (!paths.length) return false;
            setCutPaths(paths);
        },
        keys,
    );
    useShortcut(
        "files.paste",
        (e) => {
            const f = focused(e);
            if (!f || !cutPaths.length) return false;
            const dir = f.dir ? f.path : splitPath(f.path).dir;
            if (!cutPaths.some((p) => canMoveInto(p, dir))) return false;
            setCutPaths([]);
            void move(cutPaths, dir);
        },
        keys,
    );
    useShortcut(
        "files.cancel",
        () => {
            if (cutPaths.length) setCutPaths([]);
            else if (selection.length > 1 && cursor) selectOnly(cursor);
            else return false;
        },
        keys,
    );
    useShortcut("files.undo", () => void runStep("done"), keys);
    useShortcut("files.redo", () => void runStep("undone"), keys);
    const ownerOf = (path: string) => shown.find((r) => path === r || path.startsWith(`${r}/`)) ?? root;
    const relativeOf = (path: string) => workspacePath(path, ownerOf(path)) || ".";
    const pathsOf = (path: string) => (selected.has(path) && selection.length > 1 ? selection : [path]);
    useShortcut(
        "files.copyPath",
        (e) => {
            const f = focused(e);
            if (f) void copyPath(t, pathsOf(f.path).join("\n"));
        },
        keys,
    );
    useShortcut(
        "files.copyRelativePath",
        (e) => {
            const f = focused(e);
            if (f) void copyPath(t, pathsOf(f.path).map(relativeOf).join("\n"));
        },
        keys,
    );
    const undoKey = useKeyLabel("files.undo");

    const upload = async (files: FileList | File[], dir = root) => {
        if (!files || files.length === 0) return;
        const res = await uploadFiles(workspaceID, Array.from(files), dir);
        if (!res.ok) toast.error(t("files.uploadFailed", { error: res.message }));
    };

    const menuItems = (
        Item: typeof DropdownMenuItem | typeof ContextMenuItem,
        Separator: typeof DropdownMenuSeparator | typeof ContextMenuSeparator,
        item: FileEntry | null,
    ) => {
        const dir = item ? (item.kind === "dir" ? item.path : splitPath(item.path).dir) : contextRoot || root;
        const path = item?.path ?? dir;
        const pasting = cutPaths.filter((p) => canMoveInto(p, dir));
        return (
            <>
                {item ? (
                    <>
                        <Item onSelect={() => (item.kind === "dir" ? toggleExpand(item.path) : onOpen?.(item.path))}>
                            <FolderOpen className="size-3.5" /> {t("files.open")}
                        </Item>
                        <Separator />
                    </>
                ) : null}
                <Item onSelect={() => void createNew("file", dir)}>
                    <FilePlus className="size-3.5" /> {t("files.newFile")}
                </Item>
                <Item onSelect={() => void createNew("dir", dir)}>
                    <FolderPlus className="size-3.5" /> {t("files.newFolder")}
                </Item>
                <Item
                    onSelect={() => {
                        setUploadDir(dir);
                        fileInputRef.current?.click();
                    }}
                >
                    <Upload className="size-3.5" /> {t("files.uploadHere")}
                </Item>
                {item?.kind === "file" ? (
                    <Item onSelect={() => void downloadFile(t, workspaceID, item.path)}>
                        <Download className="size-3.5" /> {t("files.download")}
                    </Item>
                ) : null}
                <Separator />
                {item ? (
                    <Item
                        onSelect={() => {
                            setRenamingPath(item.path);
                            setRenameValue(item.name);
                        }}
                    >
                        <Pencil className="size-3.5" /> {t("files.rename")}
                    </Item>
                ) : null}
                {item ? (
                    <Item onSelect={() => setCutPaths(targetsOf(item.path))}>
                        <Scissors className="size-3.5" /> {t("files.cut")}
                    </Item>
                ) : null}
                {pasting.length ? (
                    <Item
                        onSelect={() => {
                            setCutPaths([]);
                            void move(pasting, dir);
                        }}
                    >
                        <ClipboardPaste className="size-3.5" />{" "}
                        {pasting.length === 1
                            ? t("files.paste", { name: baseName(pasting[0]) })
                            : t("files.pasteMany", { count: pasting.length })}
                    </Item>
                ) : null}
                <Item onSelect={() => void copyPath(t, pathsOf(path).map(relativeOf).join("\n"))}>
                    <Copy className="size-3.5" /> {t("files.copyRelativePath")}
                </Item>
                <Item onSelect={() => void copyPath(t, pathsOf(path).join("\n"))}>
                    <Copy className="size-3.5" /> {t("files.copyPath")}
                </Item>
                <Item onSelect={refresh}>
                    <RefreshCw className="size-3.5" /> {t("files.refresh")}
                </Item>
                {item ? (
                    <>
                        <Separator />
                        <Item variant="destructive" onSelect={() => setDeletingPaths(targetsOf(item.path))}>
                            <Trash2 className="size-3.5" /> {t("files.delete")}
                        </Item>
                    </>
                ) : null}
            </>
        );
    };

    const tabStop = cursor || shown[0];
    const renderTree = (dir = "", level = 0): React.ReactNode => {
        const list = workspaceID ? (childrenMap[dir] ?? []) : [];
        return list.map((item) => {
            const isDir = item.kind === "dir";
            const isOpen = isDir && expanded.has(item.path);
            const isSelected = selected.has(item.path);
            const isRenaming = renamingPath === item.path;
            const target = isDir ? item.path : splitPath(item.path).dir;
            const fileMark = isDir ? undefined : git.files.get(item.path);
            const dirMark = isDir ? git.dirs.get(item.path) : undefined;
            const tone = fileMark?.tone ?? dirMark;

            return (
                <div key={item.path} className="flex flex-col">
                    {/* biome-ignore lint/a11y/useKeyWithClickEvents: 树的按键走键表的 files.* (见 keyboard/keymap) */}
                    <div
                        role="treeitem"
                        aria-level={level + 2}
                        aria-expanded={isDir ? isOpen : undefined}
                        aria-selected={isSelected}
                        tabIndex={tabStop === item.path ? 0 : -1}
                        data-path={item.path}
                        onFocus={(e) => e.target === e.currentTarget && setCursor(item.path)}
                        draggable={!isRenaming}
                        onDragStart={(e) => {
                            // 写入 PATH_DRAG 供聊天区直接作为附件接收 (仅文件).
                            const paths = targetsOf(item.path);
                            const files = paths.filter((p) => entryOf(p)?.kind !== "dir");
                            dragging.current = paths;
                            e.dataTransfer.effectAllowed = files.length ? "copyMove" : "move";
                            e.dataTransfer.setData("text/plain", paths.join("\n"));
                            if (files.length) e.dataTransfer.setData(PATH_DRAG, files.join("\n"));
                        }}
                        onDragEnd={endDrag}
                        {...dropTarget(target, isDir && !isOpen)}
                        onContextMenu={() => {
                            if (!selected.has(item.path)) selectOnly(item.path);
                            setContextItem(item);
                            setContextRoot("");
                        }}
                        style={{ paddingLeft: INDENT0 + level * INDENT }}
                        className={cn(
                            ROW,
                            isSelected && ROW_ON,
                            isDir && dropDir === item.path && "bg-fill-strong ring-1 ring-border-strong ring-inset",
                            cutPaths.includes(item.path) && "opacity-50",
                        )}
                        onClick={(e) => {
                            if (e.shiftKey) return selectRange(item.path);
                            selectOnly(item.path);
                            if (isDir) toggleExpand(item.path);
                            else onOpen?.(item.path);
                        }}
                    >
                        <Guides level={level} />
                        {isDir ? <Twistie open={isOpen} /> : <span aria-hidden className="size-4 shrink-0" />}
                        <FileIcon name={item.path} folder={isDir} open={isOpen} />

                        {isRenaming ? (
                            <input
                                ref={(el) => el?.focus()}
                                value={renameValue}
                                aria-label={t("files.rename")}
                                onChange={(e) => setRenameValue(e.target.value)}
                                onBlur={submitRename}
                                onFocus={(e) => {
                                    // 重命名文件时默认仅选中扩展名前的部分.
                                    const dot = isDir ? -1 : e.currentTarget.value.lastIndexOf(".");
                                    e.currentTarget.setSelectionRange(0, dot > 0 ? dot : e.currentTarget.value.length);
                                }}
                                onKeyDown={(e) => {
                                    if (matchesShortcut(e, "input.confirm")) e.currentTarget.blur();
                                    if (matchesShortcut(e, "input.cancel")) {
                                        setRenamingPath(null);
                                        focusRow(item.path);
                                    }
                                }}
                                onClick={(e) => e.stopPropagation()}
                                className="h-lh min-w-0 flex-1 bg-background px-1 text-sm text-foreground outline-1 outline-brand"
                            />
                        ) : (
                            <span
                                className={cn(
                                    "min-w-0 flex-1 truncate",
                                    tone ? GIT_TONE[tone] : git.ignored(item.path) && GIT_IGNORED,
                                )}
                            >
                                {item.name}
                            </span>
                        )}

                        {!isRenaming ? (
                            <div className={cn("flex shrink-0 items-center", rowAction)}>
                                <DropdownMenu modal={false}>
                                    <DropdownMenuTrigger asChild>
                                        <button
                                            type="button"
                                            aria-label={t("files.actions", { name: item.name })}
                                            onClick={(e) => e.stopPropagation()}
                                            className={cn(listItemAction, "size-[18px]")}
                                        >
                                            <MoreHorizontal className="size-3" />
                                        </button>
                                    </DropdownMenuTrigger>
                                    <DropdownMenuContent
                                        align="end"
                                        className="w-40"
                                        onClick={(e) => e.stopPropagation()}
                                    >
                                        {menuItems(DropdownMenuItem, DropdownMenuSeparator, item)}
                                    </DropdownMenuContent>
                                </DropdownMenu>
                            </div>
                        ) : null}
                        {!isRenaming ? <GitMark file={fileMark} dir={dirMark} /> : null}
                    </div>

                    {isOpen ? renderTree(item.path, level + 1) : null}
                </div>
            );
        });
    };

    const renderRoot = (dir: string) => {
        const open = expanded.has(dir);
        return (
            <div key={dir} className="mb-2 flex flex-col last:mb-0">
                {/* biome-ignore lint/a11y/useKeyWithClickEvents: 同下面的条目 */}
                <div
                    role="treeitem"
                    aria-level={1}
                    aria-expanded={open}
                    aria-selected={false}
                    tabIndex={tabStop === dir ? 0 : -1}
                    data-path={dir}
                    onFocus={(e) => e.target === e.currentTarget && setCursor(dir)}
                    title={dir}
                    {...dropTarget(dir, !open)}
                    onContextMenu={() => {
                        setContextItem(null);
                        setContextRoot(dir);
                    }}
                    onClick={() => toggleExpand(dir)}
                    style={{ paddingLeft: INDENT0 }}
                    className={cn(
                        ROW,
                        "font-medium text-foreground",
                        dropDir === dir && "bg-fill-strong ring-1 ring-border-strong ring-inset",
                    )}
                >
                    <Twistie open={open} />
                    <FileIcon name={dir} folder root open={open} />
                    <span
                        className={cn(
                            "min-w-0 flex-1 truncate",
                            git.dirs.has(dir) && GIT_TONE[git.dirs.get(dir) ?? "modified"],
                        )}
                    >
                        {baseName(dir) || dir}
                    </span>
                    <GitMark dir={git.dirs.get(dir)} />
                </div>
                {open ? renderTree(dir, 1) : null}
            </div>
        );
    };

    return (
        <RightAside
            id={`files-panel-${workspaceID}`}
            data-files-panel
            data-root={root}
            aria-label={t("files.title")}
            open={!closed}
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
                e.preventDefault();
                if (e.dataTransfer?.files?.length) {
                    void upload(e.dataTransfer.files, root);
                }
            }}
        >
            <RightAsideHeader title={t("files.title")}>
                <Tip label={t("files.refresh")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("files.refresh")}
                        disabled={!root || refreshing}
                        onClick={refresh}
                        className="text-subtle-foreground"
                    >
                        <RefreshCw className={cn("size-3.5", refreshing && "animate-spin")} />
                    </Button>
                </Tip>
                <DropdownMenu modal={false}>
                    <Tip label={t("files.newOrUpload")}>
                        <DropdownMenuTrigger asChild>
                            <Button
                                variant="ghost"
                                size="icon-xs"
                                aria-label={t("files.newOrUpload")}
                                disabled={!root}
                                className="text-subtle-foreground hover:text-foreground"
                            >
                                <Plus className="size-3.5" />
                            </Button>
                        </DropdownMenuTrigger>
                    </Tip>
                    <DropdownMenuContent align="end" className="w-52">
                        {openTab ? (
                            <>
                                <DropdownMenuItem onSelect={() => openTab(newTab())}>
                                    <AppWindow className="size-3.5" /> {t("tabs.new")}
                                </DropdownMenuItem>
                                <DropdownMenuSeparator />
                            </>
                        ) : null}
                        <DropdownMenuItem onSelect={() => setAddingDir(true)}>
                            <FolderPlus className="size-3.5" /> {t("workspace.dir.add")}
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        {menuItems(DropdownMenuItem, DropdownMenuSeparator, null)}
                    </DropdownMenuContent>
                </DropdownMenu>
            </RightAsideHeader>
            <DirectoryPicker
                open={addingDir}
                onOpenChange={setAddingDir}
                start={primary}
                onPick={(path) => {
                    setAddingDir(false);
                    void chooseWorkspaceDirs(workspaceID, [...roots, path]).then(
                        (why) => why && toast.error(t("workspace.dir.saveFailed"), { description: why }),
                    );
                }}
            />
            <input
                ref={fileInputRef}
                type="file"
                multiple
                hidden
                onChange={(e) => {
                    const files = e.target.files;
                    if (files && files.length > 0) {
                        void upload(files, uploadDir);
                    }
                    e.target.value = "";
                }}
            />

            <ContextMenu modal={false}>
                <ContextMenuTrigger
                    asChild
                    disabled={!root || Boolean(renamingPath)}
                    onContextMenu={(e) => {
                        if (!(e.target instanceof Element) || !e.target.closest("[data-path]")) {
                            setContextItem(null);
                            setContextRoot("");
                        }
                    }}
                >
                    <div
                        ref={treeRef}
                        data-files-tree
                        data-area="files"
                        role="tree"
                        aria-label={t("files.title")}
                        {...(root ? dropTarget(root) : {})}
                        onDragLeave={(e) => {
                            if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget)))
                                setDropDir(null);
                        }}
                        className={cn(
                            "group/tree mt-1 min-h-0 flex-1 overflow-y-auto py-0.5 outline-none scroll-y",
                            root && dropDir === root && "ring-1 ring-border-strong ring-inset",
                        )}
                    >
                        {directory.error ? (
                            <ListEmpty kind="error" size="sm" message={directory.error} onRetry={directory.reload} />
                        ) : (
                            shown.map(renderRoot)
                        )}
                    </div>
                </ContextMenuTrigger>
                <ContextMenuContent
                    className="w-48"
                    onCloseAutoFocus={(e) => {
                        if (renamingPath) e.preventDefault();
                    }}
                >
                    {menuItems(ContextMenuItem, ContextMenuSeparator, contextItem)}
                </ContextMenuContent>
            </ContextMenu>

            <ConfirmDialog
                open={deletingPaths.length > 0}
                onOpenChange={(op) => !op && setDeletingPaths([])}
                title={
                    deletingPaths.length > 1
                        ? t("files.deleteTitleMany", { count: deletingPaths.length })
                        : t("files.deleteTitle", { name: baseName(deletingPaths[0] ?? "") })
                }
                confirmText={t("files.delete")}
                onConfirm={confirmDelete}
            >
                {undoableDelete ? t("files.deleteBodyUndo", { key: undoKey }) : t("files.deleteBody")}
            </ConfirmDialog>
        </RightAside>
    );
}
