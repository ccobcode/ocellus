import * as React from "react";
import { listItem, listItemOn } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { type FileEntry, homeDirectory, listDir, searchWorkspaceFiles, useWorkspaceDirectory } from "@/editor/api";
import { cn } from "@ocellus/design";
import { completionOf, readAddress, splitPath } from "./address";
import { AddressBar } from "./browser-tab";
import type { WorkspaceTab } from "@/window";

const MATCHES = 8;
const HITS = 20;
const DIRS = 4;
const DEBOUNCE = 120;

const searchFiles = (workspaceID: number, q: string, signal?: AbortSignal): Promise<FileEntry[]> =>
    searchWorkspaceFiles(workspaceID, q, HITS, signal).catch(() => []);

async function lookup(workspaceID: number, path: string): Promise<FileEntry | null> {
    if (workspaceID <= 0) return null;
    if (path === "~" || path === "~/") {
        const home = await homeDirectory();
        return home === null ? null : { name: "~", path: home, kind: "dir", size: 0 };
    }
    if (path === "" || path === "/" || /^[A-Za-z]:\/$/.test(path)) return { name: "", path, kind: "dir", size: 0 };
    const { dir, name } = splitPath(path);
    const entries = await listDir(workspaceID, dir);
    return (
        entries?.find((e) => e.name === name) ??
        entries?.find((e) => e.name.toLowerCase() === name.toLowerCase()) ??
        null
    );
}

type Note = { kind: "missing"; path: string } | { kind: "revealed"; path: string } | { kind: "invalid" };

/** 新标签与路径跳转地址栏: 支持路径补全, 模糊搜文件与 URL 跳转; Esc 先清空后关闭. */
export function NewTab({
    workspaceID,
    active,
    onOpen,
    onReveal,
    onClose,
}: {
    workspaceID: number;
    active: boolean;
    onOpen: (tab: WorkspaceTab) => void;
    /** 选中目录时在文件栏展开定位 (仅路径跳转模式传入). */
    onReveal?: (path: string) => void;
    onClose: () => void;
}) {
    const t = useT();
    const listID = React.useId();
    const input = React.useRef<HTMLInputElement>(null);
    const directory = useWorkspaceDirectory(workspaceID).data;
    const root = directory?.path ?? "";
    const [text, setText] = React.useState("");
    const empty = !text.trim();
    const [note, setNote] = React.useState<Note | null>(null);
    const [picked, setPicked] = React.useState(-1);
    const [listing, setListing] = React.useState<{ dir: string; entries: FileEntry[] } | null>(null);

    React.useEffect(() => {
        if (active) input.current?.focus();
    }, [active]);

    const completion = React.useMemo(() => completionOf(text, root), [text, root]);
    const dir = workspaceID > 0 ? (completion?.dir ?? null) : null;
    React.useEffect(() => {
        if (dir === null) return;
        const abort = new AbortController();
        const timer = window.setTimeout(() => {
            void listDir(workspaceID, dir, abort.signal).then((entries) => {
                if (!abort.signal.aborted) setListing({ dir, entries: entries ?? [] });
            });
        }, DEBOUNCE);
        return () => {
            window.clearTimeout(timer);
            abort.abort();
        };
    }, [workspaceID, dir]);
    const query = workspaceID > 0 && /^[^\\/~:]+$/.test(text.trim()) ? text.trim() : null;
    const [hits, setHits] = React.useState<{ query: string; entries: FileEntry[] } | null>(null);
    React.useEffect(() => {
        if (query === null) return;
        const abort = new AbortController();
        const timer = window.setTimeout(() => {
            void searchFiles(workspaceID, query, abort.signal).then((entries) => {
                if (!abort.signal.aborted) setHits({ query, entries });
            });
        }, DEBOUNCE);
        return () => {
            window.clearTimeout(timer);
            abort.abort();
        };
    }, [workspaceID, query]);
    const found = query !== null && hits?.query === query ? hits.entries : [];
    const prefix = completion?.prefix.toLowerCase() ?? "";
    const listed =
        dir !== null && listing?.dir === dir
            ? listing.entries
                  .filter((e) => e.name.toLowerCase().startsWith(prefix))
                  .sort((a, b) => Number(b.kind === "dir") - Number(a.kind === "dir") || a.name.localeCompare(b.name))
            : [];
    const matches: FileEntry[] = empty
        ? (directory?.paths ?? (root ? [root] : [])).map((path) => ({ name: path, path, kind: "dir", size: 0 }))
        : query !== null
          ? [...listed.filter((e) => e.kind === "dir").slice(0, DIRS), ...found]
          : listed.slice(0, MATCHES);
    const chosen = matches[picked] ?? null;

    const edit = (next: string) => {
        setText(next);
        setNote(null);
        setPicked(-1);
    };
    const complete = (entry: FileEntry) => {
        edit(entry.kind === "dir" ? `${entry.path}/` : entry.path);
        input.current?.focus();
    };
    const open = (entry: FileEntry) => {
        if (entry.kind === "file") return onOpen({ kind: "file", path: entry.path });
        edit(entry.path ? `${entry.path.replace(/\/$/, "")}/` : "");
        if (!onReveal) return input.current?.focus();
        onReveal(entry.path);
        setNote({ kind: "revealed", path: entry.path || "/" });
    };
    const submit = async () => {
        if (chosen) return open(chosen);
        const address = readAddress(text, root, window.location.origin);
        if (!address) return;
        if (address.kind === "invalid") return setNote({ kind: "invalid" });
        if (address.kind === "web") return onOpen({ kind: "web", url: address.url });
        const entry = await lookup(workspaceID, address.path);
        if (entry) return open(entry);
        // 非精确路径时回退打开模糊搜索首项.
        const first =
            query === null ? null : (hits?.query === query ? found : await searchFiles(workspaceID, query))[0];
        if (first) return open(first);
        if (address.url) return onOpen({ kind: "web", url: address.url });
        setNote({ kind: "missing", path: text.trim() });
    };

    return (
        <div className="flex min-h-0 flex-1 flex-col">
            <div className="shrink-0 p-3">
                <AddressBar
                    inputRef={input}
                    value={text}
                    onChange={edit}
                    onSubmit={() => void submit()}
                    invalid={note?.kind === "invalid"}
                    hint={t("browser.invalid")}
                    placeholder={t("newtab.placeholder")}
                    aria-label={t("newtab.placeholder")}
                    role="combobox"
                    aria-expanded={matches.length > 0}
                    aria-controls={listID}
                    aria-autocomplete="list"
                    aria-activedescendant={chosen ? `${listID}-${picked}` : undefined}
                    onKeyDown={(e) => {
                        const context = { suggestions: matches.length > 0 };
                        if (matchesShortcut(e, "input.cancel")) {
                            e.preventDefault();
                            if (text) edit("");
                            else onClose();
                        } else if (
                            matchesShortcut(e, "completion.next", context) ||
                            matchesShortcut(e, "completion.previous", context)
                        ) {
                            e.preventDefault();
                            const step = matchesShortcut(e, "completion.next", context) ? 1 : -1;
                            setPicked(
                                (i) => (i + step + matches.length + (i < 0 && step < 0 ? 1 : 0)) % matches.length,
                            );
                        } else if (matchesShortcut(e, "completion.complete", context)) {
                            e.preventDefault();
                            complete(chosen ?? matches[0]);
                        }
                    }}
                />
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto scroll-y p-2">
                {note ? (
                    <p
                        role="status"
                        className={cn(
                            "px-2.5 py-1 text-xs select-text",
                            note.kind === "revealed" ? "text-muted-foreground" : "text-danger",
                        )}
                    >
                        {note.kind === "invalid"
                            ? t("browser.invalid")
                            : note.kind === "missing"
                              ? t("newtab.missing", { path: note.path })
                              : t("newtab.revealed", { path: note.path })}
                    </p>
                ) : null}
                <div id={listID} role="listbox" aria-label={t("newtab.matches")} className="flex flex-col">
                    {matches.map((entry, i) => (
                        // biome-ignore lint/a11y/useKeyWithClickEvents: 键盘在地址栏里操作 (上下键选, Tab 补全, 回车打开)
                        <div
                            key={entry.path}
                            id={`${listID}-${i}`}
                            role="option"
                            tabIndex={-1}
                            aria-selected={i === picked}
                            // 阻止失焦以保持输入焦点在地址栏.
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => (entry.kind === "dir" && !empty ? complete(entry) : open(entry))}
                            className={cn(listItem, "h-8 w-full gap-2 px-2.5", i === picked && listItemOn)}
                        >
                            <FileIcon name={entry.name} folder={entry.kind === "dir"} />
                            <span className="max-w-full min-w-0 shrink-0 truncate font-mono text-xs">
                                {entry.name}
                                {entry.kind === "dir" && !entry.name.endsWith("/") ? "/" : ""}
                            </span>
                            {query !== null && entry.kind === "file" ? (
                                <span className="min-w-0 truncate font-mono text-2xs text-subtle-foreground">
                                    {entry.path.slice(0, -entry.name.length).replace(/\/$/, "")}
                                </span>
                            ) : null}
                        </div>
                    ))}
                </div>
            </div>
        </div>
    );
}
