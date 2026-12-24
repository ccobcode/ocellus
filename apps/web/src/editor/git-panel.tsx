import {
    ArrowDownToLine,
    ArrowUpFromLine,
    ChevronDown,
    ChevronRight,
    CloudUpload,
    CircleCheck,
    FileCode,
    GitBranch,
    Minus,
    MoreHorizontal,
    Plus,
    RefreshCw,
    Undo2,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { listItem, listItemAction, rowAction, Tip } from "@ocellus/design";
import { EmptyRow, EmptyState, ListEmpty } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { ConfirmDialog } from "@ocellus/design";
import { RightAside, RightAsideHeader, useOpenInWorkspace } from "@/window";
import { Button } from "@ocellus/design";
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from "@ocellus/design";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import { useT } from "@/i18n";
import { submitOnShortcut, useKeyLabel } from "@/keyboard";
import {
    type GitChange,
    type GitDiffSide,
    type GitStatus,
    gitCheckout,
    gitCommit,
    gitDiscard,
    gitStage,
    gitSync,
    gitUnstage,
    useGitBranches,
    useFilesFallback,
    useGitRepos,
    useGitStatus,
} from "@/editor/api";
import type { Outcome } from "@/lib/use-list";
import { cn } from "@ocellus/design";
import { useOpenFile } from "@/editor/open";
import { baseName, splitPath } from "./address";

type Group = "staged" | "changes" | "conflicts";

const TONES: Record<string, string> = {
    U: "text-(--git-added)",
    A: "text-(--git-added)",
    D: "text-(--git-deleted)",
    "!": "text-(--git-conflict)",
    R: "text-(--git-renamed)",
    C: "text-(--git-renamed)",
};
const letterOf = (change: GitChange, group: Group) =>
    group === "conflicts" ? "!" : change.status === "?" ? "U" : change.status;

/** 右侧源代码管理面板：支持多仓库切换，分支切换，暂存/提交/同步与行级 diff 打开。 */
export function GitPanel({ workspaceID, open }: { workspaceID: number; open: boolean }) {
    const t = useT();
    const repos = useGitRepos(open ? workspaceID : 0);
    const [picked, setPicked] = React.useState<string | null>(null);
    const repo = repos.data?.find((r) => r.root === picked)?.root ?? repos.data?.[0]?.root ?? null;
    const status = useGitStatus(open ? workspaceID : 0, repo);
    useFilesFallback(workspaceID, open && Boolean(repo));
    const reloadStatus = status.reload;

    const [busy, setBusy] = React.useState<string | null>(null);
    const run = async (key: string, call: () => Promise<Outcome<unknown>>) => {
        if (busy) return false;
        setBusy(key);
        // 失败时主动刷新状态以同步部分完成的操作（如冲突拉取）。
        const res = await call();
        setBusy(null);
        if (!res.ok) {
            reloadStatus();
            toast.error(t("git.failed"), { description: res.message });
        }
        return res.ok;
    };

    const s: GitStatus | null = status.data;
    const changes = s ? [...s.changes, ...s.untracked] : [];
    const [message, setMessage] = React.useState("");
    const canCommit = Boolean(repo && s?.staged.length && message.trim() && !busy);
    const commit = async () => {
        if (!repo || !canCommit) return;
        if (await run("commit", () => gitCommit(workspaceID, repo, message))) setMessage("");
    };
    const submitKey = useKeyLabel("form.submit");

    const openTab = useOpenInWorkspace();
    const openFile = useOpenFile();
    const showDiff = (change: GitChange, group: Group) => {
        if (!repo) return;
        if (group === "conflicts" || change.status === "D") return openFile?.(`${repo}/${change.path}`);
        const side: GitDiffSide = group === "staged" ? "staged" : change.status === "?" ? "untracked" : "worktree";
        openTab?.({ kind: "diff", repo, path: change.path, side });
    };

    const [discarding, setDiscarding] = React.useState<GitChange[] | null>(null);
    const discard = (items: GitChange[]) =>
        repo
            ? run("discard", () =>
                  gitDiscard(
                      workspaceID,
                      repo,
                      items.filter((c) => c.status !== "?").map((c) => c.path),
                      items.filter((c) => c.status === "?").map((c) => c.path),
                  ),
              )
            : Promise.resolve(false);

    const [branchMenu, setBranchMenu] = React.useState(false);
    const branches = useGitBranches(branchMenu ? workspaceID : 0, repo);
    const sync = (action: "fetch" | "pull" | "push") =>
        repo ? void run(action, () => gitSync(workspaceID, repo, action)) : undefined;

    return (
        <RightAside id={`git-panel-${workspaceID}`} aria-label={t("git.title")} open={open}>
            <RightAsideHeader title={t("git.title")}>
                <Tip label={t("git.refresh")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("git.refresh")}
                        disabled={!repo}
                        onClick={() => {
                            repos.reload();
                            reloadStatus();
                        }}
                        className="text-subtle-foreground"
                    >
                        <RefreshCw className={cn("size-3.5", status.loading && "animate-spin")} />
                    </Button>
                </Tip>
                <DropdownMenu modal={false}>
                    <Tip label={t("git.more")}>
                        <DropdownMenuTrigger asChild>
                            <Button
                                variant="ghost"
                                size="icon-xs"
                                aria-label={t("git.more")}
                                disabled={!repo || Boolean(busy)}
                                className="text-subtle-foreground hover:text-foreground"
                            >
                                <MoreHorizontal className="size-3.5" />
                            </Button>
                        </DropdownMenuTrigger>
                    </Tip>
                    <DropdownMenuContent align="end" className="w-44">
                        <DropdownMenuItem onSelect={() => sync("pull")}>
                            <ArrowDownToLine className="size-3.5" /> {t("git.pull")}
                        </DropdownMenuItem>
                        <DropdownMenuItem onSelect={() => sync("push")}>
                            <ArrowUpFromLine className="size-3.5" /> {t("git.push")}
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem onSelect={() => sync("fetch")}>
                            <RefreshCw className="size-3.5" /> {t("git.fetch")}
                        </DropdownMenuItem>
                    </DropdownMenuContent>
                </DropdownMenu>
            </RightAsideHeader>

            {repos.error ? (
                <ListEmpty kind="error" size="sm" message={repos.error} onRetry={repos.reload} />
            ) : repos.data && repos.data.length === 0 ? (
                <EmptyState size="sm" icon={GitBranch} title={t("git.noRepo")} />
            ) : null}

            {repos.data && repos.data.length > 1 ? (
                <Select value={repo ?? undefined} onValueChange={setPicked}>
                    <SelectTrigger aria-label={t("git.repo")} className="mx-0.5 mb-1 w-auto">
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {repos.data.map((r) => (
                            <SelectItem key={r.root} value={r.root} title={r.root}>
                                {r.name}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            ) : null}

            {repo && s ? (
                <>
                    <div className="flex h-8 shrink-0 items-center gap-1 px-1">
                        <DropdownMenu modal={false} onOpenChange={setBranchMenu}>
                            <DropdownMenuTrigger asChild>
                                <button
                                    type="button"
                                    aria-label={t("git.branch")}
                                    disabled={Boolean(busy)}
                                    className={cn(listItem, "h-7 min-w-0 gap-1.5 px-1.5")}
                                >
                                    <GitBranch className="size-3.5 shrink-0" />
                                    <span className="min-w-0 truncate font-mono text-xs">
                                        {s.detached
                                            ? t("common.noted", { text: s.branch, note: t("git.detached") })
                                            : s.branch}
                                    </span>
                                    <ChevronDown className="size-3 shrink-0" />
                                </button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent align="start" className="max-h-72 w-56 overflow-y-auto">
                                {(branches.data ?? []).map((b) => (
                                    <DropdownMenuItem
                                        key={b}
                                        disabled={b === s.branch}
                                        onSelect={() => void run("checkout", () => gitCheckout(workspaceID, repo, b))}
                                    >
                                        <GitBranch className="size-3.5" />
                                        <span className="min-w-0 truncate font-mono text-xs">{b}</span>
                                    </DropdownMenuItem>
                                ))}
                            </DropdownMenuContent>
                        </DropdownMenu>
                        <div className="flex-1" />
                        {!s.upstream && !s.detached ? (
                            <Tip label={t("git.publish")}>
                                <Button
                                    variant="ghost"
                                    size="icon-xs"
                                    aria-label={t("git.publish")}
                                    disabled={Boolean(busy)}
                                    onClick={() => sync("push")}
                                    className="text-subtle-foreground hover:text-foreground"
                                >
                                    <CloudUpload className={cn("size-3.5", busy === "push" && "animate-pulse")} />
                                </Button>
                            </Tip>
                        ) : (
                            <>
                                {s.behind ? (
                                    <Tip label={t("git.behind", { count: s.behind })}>
                                        <Button
                                            variant="ghost"
                                            size="xs"
                                            disabled={Boolean(busy)}
                                            onClick={() => sync("pull")}
                                            className="gap-0.5 px-1.5 font-mono text-xs text-muted-foreground"
                                        >
                                            <ArrowDownToLine className="size-3" />
                                            {s.behind}
                                        </Button>
                                    </Tip>
                                ) : null}
                                {s.ahead ? (
                                    <Tip label={t("git.ahead", { count: s.ahead })}>
                                        <Button
                                            variant="ghost"
                                            size="xs"
                                            disabled={Boolean(busy)}
                                            onClick={() => sync("push")}
                                            className="gap-0.5 px-1.5 font-mono text-xs text-muted-foreground"
                                        >
                                            <ArrowUpFromLine className="size-3" />
                                            {s.ahead}
                                        </Button>
                                    </Tip>
                                ) : null}
                            </>
                        )}
                    </div>

                    <form
                        className="flex shrink-0 flex-col gap-1.5 px-1 pt-1 pb-2"
                        onSubmit={(e) => {
                            e.preventDefault();
                            void commit();
                        }}
                        onKeyDown={submitOnShortcut}
                    >
                        <Textarea
                            value={message}
                            onChange={(e) => setMessage(e.target.value)}
                            placeholder={t("git.message", { key: submitKey, branch: s.branch })}
                            aria-label={t("git.commitMessage")}
                            rows={2}
                            className="min-h-14 resize-none text-sm"
                        />
                        <Button type="submit" size="sm" disabled={!canCommit}>
                            {t("git.commit")}
                        </Button>
                    </form>

                    <div className="-mx-2 flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pb-2 scroll-y">
                        {s.conflicts.length ? (
                            <Section
                                title={t("git.conflicts")}
                                items={s.conflicts}
                                group="conflicts"
                                busy={Boolean(busy)}
                                onOpen={showDiff}
                                onOpenFile={(c) => openFile?.(`${repo}/${c.path}`)}
                                onStage={(items) =>
                                    void run("stage", () =>
                                        gitStage(
                                            workspaceID,
                                            repo,
                                            items.map((c) => c.path),
                                        ),
                                    )
                                }
                            />
                        ) : null}
                        {s.staged.length ? (
                            <Section
                                title={t("git.staged")}
                                items={s.staged}
                                group="staged"
                                busy={Boolean(busy)}
                                onOpen={showDiff}
                                onOpenFile={(c) => openFile?.(`${repo}/${c.path}`)}
                                onUnstage={(items) =>
                                    void run("unstage", () =>
                                        gitUnstage(
                                            workspaceID,
                                            repo,
                                            items === s.staged ? [] : items.map((c) => c.path),
                                        ),
                                    )
                                }
                            />
                        ) : null}
                        <Section
                            title={t("git.changes")}
                            items={changes}
                            group="changes"
                            busy={Boolean(busy)}
                            empty={
                                !s.staged.length && !s.conflicts.length ? (
                                    <EmptyRow icon={CircleCheck}>{t("git.noChanges")}</EmptyRow>
                                ) : null
                            }
                            onOpen={showDiff}
                            onOpenFile={(c) => openFile?.(`${repo}/${c.path}`)}
                            onStage={(items) =>
                                void run("stage", () =>
                                    gitStage(workspaceID, repo, items === changes ? [] : items.map((c) => c.path)),
                                )
                            }
                            onDiscard={setDiscarding}
                        />
                    </div>
                </>
            ) : status.error ? (
                <p className="px-2.5 py-2 text-sm text-danger">{status.error}</p>
            ) : null}

            <ConfirmDialog
                open={Boolean(discarding)}
                onOpenChange={(o) => !o && setDiscarding(null)}
                title={
                    discarding?.length === 1
                        ? t("git.discardTitle", { name: baseName(discarding[0].path) })
                        : t("git.discardAllTitle", { count: discarding?.length ?? 0 })
                }
                confirmText={t("git.discard")}
                onConfirm={async () => {
                    if (discarding) await discard(discarding);
                    return undefined;
                }}
            >
                {t("git.discardBody")}
            </ConfirmDialog>
        </RightAside>
    );
}

function Section({
    title,
    items,
    group,
    busy,
    empty,
    onOpen,
    onOpenFile,
    onStage,
    onUnstage,
    onDiscard,
}: {
    title: string;
    items: GitChange[];
    group: Group;
    busy: boolean;
    empty?: React.ReactNode;
    onOpen: (change: GitChange, group: Group) => void;
    onOpenFile: (change: GitChange) => void;
    onStage?: (items: GitChange[]) => void;
    onUnstage?: (items: GitChange[]) => void;
    onDiscard?: (items: GitChange[]) => void;
}) {
    const t = useT();
    const [closed, setClosed] = React.useState(false);
    const actions = (target: GitChange[], whole: boolean) => (
        <>
            {whole ? null : (
                <RowButton label={t("git.openFile")} onClick={() => onOpenFile(target[0])}>
                    <FileCode className="size-3.5" />
                </RowButton>
            )}
            {onDiscard ? (
                <RowButton
                    label={whole ? t("git.discardAll") : t("git.discard")}
                    disabled={busy}
                    onClick={() => onDiscard(target)}
                >
                    <Undo2 className="size-3.5" />
                </RowButton>
            ) : null}
            {onStage ? (
                <RowButton
                    label={whole ? t("git.stageAll") : t("git.stage")}
                    disabled={busy}
                    onClick={() => onStage(target)}
                >
                    <Plus className="size-3.5" />
                </RowButton>
            ) : null}
            {onUnstage ? (
                <RowButton
                    label={whole ? t("git.unstageAll") : t("git.unstage")}
                    disabled={busy}
                    onClick={() => onUnstage(target)}
                >
                    <Minus className="size-3.5" />
                </RowButton>
            ) : null}
        </>
    );
    return (
        <section className="flex flex-col">
            <div className="group/row flex h-7 shrink-0 items-center gap-1 pr-1">
                <button
                    type="button"
                    aria-expanded={!closed}
                    onClick={() => setClosed(!closed)}
                    className="flex min-w-0 flex-1 items-center gap-1 rounded-md px-1 text-xs font-medium text-muted-foreground outline-none hover:text-foreground focus-ring"
                >
                    {closed ? (
                        <ChevronRight className="size-3.5 shrink-0" />
                    ) : (
                        <ChevronDown className="size-3.5 shrink-0" />
                    )}
                    <span className="truncate">{title}</span>
                </button>
                {items.length ? <div className={cn("flex items-center", rowAction)}>{actions(items, true)}</div> : null}
                {items.length ? (
                    <span className="rounded-full bg-fill px-1.5 text-2xs leading-4 tabular-nums text-subtle-foreground">
                        {items.length}
                    </span>
                ) : null}
            </div>
            {closed
                ? null
                : items.length
                  ? items.map((change) => {
                        const letter = letterOf(change, group);
                        const tone = TONES[letter] ?? "text-(--git-modified)";
                        const dir = splitPath(change.path).dir;
                        return (
                            <div
                                key={`${change.status}:${change.path}`}
                                className="group/row flex h-7 items-center gap-0.5 rounded-lg pr-1 transition-colors hover:bg-fill"
                            >
                                <button
                                    type="button"
                                    title={change.orig ? `${change.orig} → ${change.path}` : change.path}
                                    onClick={() => onOpen(change, group)}
                                    className="flex min-w-0 flex-1 items-center gap-2 self-stretch rounded-lg pl-5 text-left text-sm text-muted-foreground outline-none focus-ring focus-visible:ring-inset"
                                >
                                    <FileIcon name={baseName(change.path)} />
                                    <span
                                        className={cn(
                                            "min-w-0 truncate",
                                            tone,
                                            change.status === "D" && "line-through",
                                        )}
                                    >
                                        {baseName(change.path)}
                                    </span>
                                    <span className="min-w-0 flex-1 truncate text-xs text-subtle-foreground">
                                        {dir}
                                    </span>
                                </button>
                                <div className="hidden shrink-0 items-center group-hover/row:flex group-has-[:focus-visible]/row:flex">
                                    {actions([change], false)}
                                </div>
                                <span
                                    className={cn(
                                        "w-4 shrink-0 text-center font-mono text-xs group-hover/row:hidden group-has-[:focus-visible]/row:hidden",
                                        tone,
                                    )}
                                >
                                    {letter}
                                </span>
                            </div>
                        );
                    })
                  : empty}
        </section>
    );
}

function RowButton({
    label,
    disabled,
    onClick,
    children,
}: {
    label: string;
    disabled?: boolean;
    onClick: () => void;
    children: React.ReactNode;
}) {
    return (
        <Tip label={label}>
            <button
                type="button"
                aria-label={label}
                disabled={disabled}
                onClick={(e) => {
                    e.stopPropagation();
                    onClick();
                }}
                className={cn(listItemAction, "disabled:opacity-50")}
            >
                {children}
            </button>
        </Tip>
    );
}
