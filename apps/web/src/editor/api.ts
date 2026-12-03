import { useQuery } from "@tanstack/react-query";
import * as React from "react";
import { type TKey, tNow } from "@/i18n";
import { apiBlob, apiFetch, apiJSON, apiSend, HttpError, ok } from "@/lib/api";
import { wsURL } from "@/lib/console";
import { onFact, onRefocus } from "@/lib/changes";
import { errText, fetchOnce, type Refetch, refetchWhere, useFetch } from "@/lib/use-fetch";
import { command, deleteRow, type Outcome, saveRow } from "@/lib/use-list";

/** editor 领域接口封装 (工作空间文件, Git, 终端与执行环境). */
const EDITOR = "/api/v1/editor";

const gitOf = (workspaceID: number): Refetch => [`${EDITOR}/workspaces/${workspaceID}/git/`];

/** 文件树, 文件搜索与 Git 状态失效前缀 (打开中的文件内容由编辑器自行检测外部变更). */
export const filesOf = (workspaceID: number): Refetch => [
    `${EDITOR}/workspaces/${workspaceID}/files?`,
    `${EDITOR}/workspaces/${workspaceID}/files/search`,
    ...gitOf(workspaceID),
];

// 变更流 files 事实刷新对应工作空间, 窗口回到前台时刷新全部工作空间以覆盖宿主机外部修改.
onFact("files", (f) => (f.workspace ? filesOf(f.workspace) : undefined));
onRefocus(() => [
    `${EDITOR}/workspaces/*/files?`,
    `${EDITOR}/workspaces/*/files/search`,
    `${EDITOR}/workspaces/*/git/`,
]);

/** 面板打开期间的 60 秒兜底轮询, 覆盖宿主外的文件改动 (页面隐藏时暂停). */
export function useFilesFallback(workspaceID: number, active: boolean) {
    useQuery({
        queryKey: ["files-fallback", workspaceID],
        queryFn: () => {
            refetchWhere(filesOf(workspaceID));
            return null;
        },
        initialData: null,
        staleTime: Number.POSITIVE_INFINITY,
        refetchInterval: 60_000,
        enabled: active && workspaceID > 0,
    });
}

export interface FileEntry {
    name: string;
    path: string;
    kind: "file" | "dir";
    size: number;
}

export const filesURL = (workspaceID: number, dir: string) =>
    `${EDITOR}/workspaces/${workspaceID}/files?path=${encodeURIComponent(dir)}`;

export async function listDir(workspaceID: number, dir: string, signal?: AbortSignal): Promise<FileEntry[] | null> {
    try {
        const res = await apiJSON<FileEntry[]>(filesURL(workspaceID, dir), { signal });
        return ok(res) ? (res.data ?? []) : null;
    } catch {
        return null;
    }
}

/** 按名搜索工作空间文件 (空查询返回最近修改文件), 失败抛出 HttpError. */
export async function searchWorkspaceFiles(
    workspaceID: number,
    q: string,
    limit: number,
    signal?: AbortSignal,
): Promise<FileEntry[]> {
    const params = new URLSearchParams({ limit: String(limit), ...(q ? { q } : {}) });
    const res = await apiJSON<FileEntry[]>(`${EDITOR}/workspaces/${workspaceID}/files/search?${params}`, { signal });
    if (!ok(res)) throw new HttpError(res.code, res.message);
    return res.data ?? [];
}

export async function homeDirectory(): Promise<string | null> {
    const res = await apiJSON<DirectoryListing>(`${EDITOR}/directories?path=${encodeURIComponent("~/")}`).catch(
        () => null,
    );
    return res && ok(res) && res.data ? res.data.target : null;
}

const fileURL = (workspaceID: number, path: string) =>
    `${EDITOR}/workspaces/${workspaceID}/file?path=${encodeURIComponent(path)}`;

/** 工作空间文件; 二进制文件的 content 为 null. */
export interface WorkspaceFile {
    path: string;
    size: number;
    content: string | null;
}

export const useWorkspaceFile = (workspaceID: number, path: string) =>
    useFetch<WorkspaceFile>(fileURL(workspaceID, path));

export const readWorkspaceFile = (workspaceID: number, path: string) =>
    fetchOnce<WorkspaceFile>(fileURL(workspaceID, path));

export const saveFile = (workspaceID: number, path: string, content: string) =>
    saveRow(
        `${EDITOR}/workspaces/${workspaceID}/file`,
        "PUT",
        { path, content },
        { refetch: [fileURL(workspaceID, path), ...filesOf(workspaceID)] },
    );

export const moveFile = (workspaceID: number, from: string, to: string) =>
    saveRow(`${EDITOR}/workspaces/${workspaceID}/move`, "POST", { from, to }, { refetch: filesOf(workspaceID) });

export const createFile = (workspaceID: number, path: string, kind: "file" | "dir") =>
    saveRow(`${EDITOR}/workspaces/${workspaceID}/files`, "POST", { path, kind }, { refetch: filesOf(workspaceID) });

export const deleteFile = (workspaceID: number, path: string) =>
    deleteRow(fileURL(workspaceID, path), { refetch: filesOf(workspaceID) });

export async function readFileBlob(workspaceID: number, path: string): Promise<Blob | null> {
    const res = await apiFetch(workspaceFileURL(workspaceID, path)).catch(() => null);
    return res?.ok ? res.blob() : null;
}

/** 工作空间沙箱环境变量; env 为 null 表示继承全局设置. */
export interface WorkspaceEnv {
    env: string | null;
    global: string;
}

export const useWorkspaceEnv = (workspaceID: number) =>
    useFetch<WorkspaceEnv>(workspaceID > 0 ? `${EDITOR}/workspaces/${workspaceID}/env` : null);

export const saveWorkspaceEnv = (workspaceID: number, env: string | null) =>
    saveRow(
        `${EDITOR}/workspaces/${workspaceID}/env`,
        "PUT",
        { env },
        { refetch: [`${EDITOR}/workspaces/${workspaceID}/env`] },
    );

/** 工作空间执行环境覆盖; 各字段为 null 表示继承全局设置. */
export interface EnvironmentView {
    environment: { mode: string | null; image: string | null; prompt: string | null };
    global_mode: string;
    global_image: string;
}

export const useWorkspaceEnvironment = (workspaceID: number) =>
    useFetch<EnvironmentView>(workspaceID > 0 ? `${EDITOR}/workspaces/${workspaceID}/environment` : null);

export const saveWorkspaceEnvironment = (workspaceID: number, environment: EnvironmentView["environment"]) =>
    saveRow(`${EDITOR}/workspaces/${workspaceID}/environment`, "PUT", environment, {
        refetch: [`${EDITOR}/workspaces/${workspaceID}/environment`],
    });

export const rebuildSandbox = (workspaceID: number) =>
    saveRow(`${EDITOR}/workspaces/${workspaceID}/sandbox/rebuild`, "POST", {});

export function terminalURL(workspaceID: number, cols: number, rows: number): string {
    return wsURL(`${EDITOR}/workspaces/${workspaceID}/terminal?cols=${cols}&rows=${rows}`);
}

async function dirFailure(path: string, method: "POST" | "PUT", paths: string[]): Promise<string | null> {
    try {
        const res = await apiSend(path, method, { paths });
        return ok(res) ? null : res.message || `HTTP ${res.code}`;
    } catch (err) {
        return errText(err);
    }
}

export async function chooseWorkspaceDirs(workspaceID: number, paths: string[]) {
    const path = `${EDITOR}/workspaces/${workspaceID}/directory`;
    const why = await dirFailure(path, "PUT", paths);
    if (!why) refetchWhere([path, ...filesOf(workspaceID)]);
    return why;
}

/** 宿主机目录补全结果; prefix 为末段输入前缀, usable 为假时 reason 说明原因. */
export interface DirectoryListing {
    path: string;
    parent: string;
    prefix?: string;
    dirs: { name: string; path: string }[];
    target: string;
    usable: boolean;
    reason?: string;
    reason_key?: string;
    reason_args?: Record<string, string | number>;
}

export function directoryReason(l: Pick<DirectoryListing, "reason" | "reason_key" | "reason_args">): string {
    if (l.reason_key) {
        const id = `errors.${l.reason_key}` as TKey;
        const text = tNow(id, l.reason_args);
        if (text !== id) return text;
    }
    return l.reason ?? "";
}

export const useDirectoryListing = (path: string | null, hidden: boolean) =>
    useFetch<DirectoryListing>(
        path === null ? null : `${EDITOR}/directories?path=${encodeURIComponent(path)}${hidden ? "&hidden=1" : ""}`,
        { keepPrevious: true },
    );

/** 工作空间目录信息: path 为默认目录 (paths[0]), ocellus 为运行时产物目录 workspaces/<id>/. */
export interface WorkspaceDirectory {
    path: string;
    ocellus?: string;
    home?: string;
    paths: string[];
    chosen: boolean;
    exists: boolean;
}

export const useWorkspaceDirectory = (workspaceID: number) =>
    useFetch<WorkspaceDirectory>(workspaceID > 0 ? `${EDITOR}/workspaces/${workspaceID}/directory` : null);

export interface GitRepo {
    root: string;
    name: string;
}
export interface GitChange {
    path: string;
    status: string;
    orig?: string;
}
export interface GitStatus {
    branch: string;
    detached: boolean;
    upstream?: string;
    ahead: number;
    behind: number;
    staged: GitChange[];
    changes: GitChange[];
    untracked: GitChange[];
    conflicts: GitChange[];
    /** 忽略路径列表 (整目录以 "/" 结尾). */
    ignored: string[];
}
export type GitDiffSide = "worktree" | "staged" | "untracked";

const gitQuery = (repo: string) => `repo=${encodeURIComponent(repo)}`;
export const useGitRepos = (workspaceID: number) =>
    useFetch<GitRepo[]>(workspaceID > 0 ? `${EDITOR}/workspaces/${workspaceID}/git/repos` : null);
export const gitStatusURL = (workspaceID: number, repo: string) =>
    `${EDITOR}/workspaces/${workspaceID}/git/status?${gitQuery(repo)}`;
export const useGitStatus = (workspaceID: number, repo: string | null) =>
    useFetch<GitStatus>(workspaceID > 0 && repo ? gitStatusURL(workspaceID, repo) : null);
export const useGitDiff = (workspaceID: number, repo: string, path: string, side: GitDiffSide) =>
    useFetch<{ diff: string; truncated: boolean }>(
        `${EDITOR}/workspaces/${workspaceID}/git/diff?${gitQuery(repo)}&path=${encodeURIComponent(path)}${side === "staged" ? "&staged=1" : side === "untracked" ? "&untracked=1" : ""}`,
    );
/** 编辑器行级改动标记基准 (未在 Git 仓库时 repo 为空). */
export interface GitBase {
    repo: string;
    path: string;
    tracked: boolean;
    ignored: boolean;
    content: string | null;
}
export const useGitBase = (workspaceID: number, path: string | null) =>
    useFetch<GitBase>(
        workspaceID > 0 && path
            ? `${EDITOR}/workspaces/${workspaceID}/git/base?path=${encodeURIComponent(path)}`
            : null,
    );
export const useGitBranches = (workspaceID: number, repo: string | null) =>
    useFetch<string[]>(
        workspaceID > 0 && repo ? `${EDITOR}/workspaces/${workspaceID}/git/branches?${gitQuery(repo)}` : null,
    );
/** 暂存指定路径 (paths 为空表示全部). */
export const gitStage = (workspaceID: number, repo: string, paths: string[]) =>
    command<GitStatus>(
        `${EDITOR}/workspaces/${workspaceID}/git/stage`,
        "POST",
        { repo, paths },
        { refetch: gitOf(workspaceID) },
    );
/** 取消暂存指定路径 (paths 为空表示全部). */
export const gitUnstage = (workspaceID: number, repo: string, paths: string[]) =>
    command<GitStatus>(
        `${EDITOR}/workspaces/${workspaceID}/git/unstage`,
        "POST",
        { repo, paths },
        { refetch: gitOf(workspaceID) },
    );
/** 丢弃工作区改动 (untracked 项直接删除). */
export const gitDiscard = (workspaceID: number, repo: string, paths: string[], untracked: string[]) =>
    command<GitStatus>(
        `${EDITOR}/workspaces/${workspaceID}/git/discard`,
        "POST",
        { repo, paths, untracked },
        { refetch: filesOf(workspaceID) },
    );
export const gitCommit = (workspaceID: number, repo: string, message: string) =>
    command<GitStatus>(
        `${EDITOR}/workspaces/${workspaceID}/git/commit`,
        "POST",
        { repo, message },
        { refetch: gitOf(workspaceID) },
    );
export const gitCheckout = (workspaceID: number, repo: string, branch: string) =>
    command<GitStatus>(
        `${EDITOR}/workspaces/${workspaceID}/git/checkout`,
        "POST",
        { repo, branch },
        { refetch: filesOf(workspaceID) },
    );
export const gitSync = (workspaceID: number, repo: string, action: "fetch" | "pull" | "push") =>
    command<GitStatus>(
        `${EDITOR}/workspaces/${workspaceID}/git/sync`,
        "POST",
        { repo, action },
        { refetch: action === "pull" ? filesOf(workspaceID) : gitOf(workspaceID) },
    );

export function initializeWorkspaceDirectory(workspaceID: number) {
    return command<null>(`${EDITOR}/workspaces/${workspaceID}/directory`, "POST", undefined, {
        refetch: [`${EDITOR}/workspaces/${workspaceID}/directory`, ...filesOf(workspaceID)],
    });
}

export async function uploadFiles(workspaceID: number, files: File[], dir = ""): Promise<Outcome<string[]>> {
    const form = new FormData();
    form.append("dir", dir);
    for (const f of files) form.append("files", f);
    try {
        const env = await apiJSON<{ uploaded?: string[] }>(`${EDITOR}/workspaces/${workspaceID}/upload`, {
            method: "POST",
            body: form,
        });
        if (ok(env)) {
            refetchWhere(filesOf(workspaceID));
            return { ok: true, data: env.data?.uploaded ?? [] };
        }
        return { ok: false, code: env.code, message: env.message || `HTTP ${env.code}` };
    } catch (err) {
        return { ok: false, code: 0, message: errText(err) };
    }
}

export const workspaceFileURL = (workspaceID: number, path: string) =>
    `${EDITOR}/workspaces/${workspaceID}/raw?path=${encodeURIComponent(path)}`;

/** 下载工作空间文件 (上限 100 MB), 失败抛出 HttpError. */
export const downloadWorkspaceFile = (workspaceID: number, path: string) =>
    apiBlob(`${EDITOR}/workspaces/${workspaceID}/download?path=${encodeURIComponent(path)}`);

export function workspaceFileOf(url: string): { workspaceID: number; path: string } | null {
    const parsed = new URL(url, "http://local");
    const match = /\/editor\/workspaces\/(\d+)\/raw$/.exec(parsed.pathname);
    const path = parsed.searchParams.get("path");
    return match && path ? { workspaceID: Number(match[1]), path } : null;
}

export function useWorkspaceFileURL(workspaceID: number, path: string | null): string | null {
    const [src, setSrc] = React.useState<string | null>(null);
    React.useEffect(() => {
        setSrc(null);
        if (!path) return;
        let objectURL: string | null = null;
        let cancelled = false;
        readFileBlob(workspaceID, path)
            .then((blob) => {
                if (cancelled || !blob) return;
                objectURL = URL.createObjectURL(blob);
                setSrc(objectURL);
            })
            .catch(() => {});
        return () => {
            cancelled = true;
            if (objectURL) URL.revokeObjectURL(objectURL);
        };
    }, [workspaceID, path]);
    return src;
}
