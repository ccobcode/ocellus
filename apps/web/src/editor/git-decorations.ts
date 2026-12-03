import * as React from "react";
import { useFetchMany } from "@/lib/use-fetch";
import { type GitRepo, type GitStatus, gitStatusURL, useFilesFallback, useGitRepos } from "./api";

export interface GitDecoration {
    letter: string;
    tone: "modified" | "added" | "conflict";
}

const RANK: Record<GitDecoration["tone"], number> = { conflict: 3, modified: 2, added: 1 };

function decorate(status: string, conflict: boolean): GitDecoration {
    if (conflict) return { letter: "!", tone: "conflict" };
    if (status === "?") return { letter: "U", tone: "added" };
    if (status === "A" || status === "R" || status === "C") return { letter: status, tone: "added" };
    return { letter: "M", tone: "modified" };
}

const NO_REPOS: GitRepo[] = [];

/** 汇总工作空间内各 Git 仓库状态, 返回按绝对路径索引的文件/目录装饰与忽略判断. */
export function useGitDecorations(workspaceID: number, enabled: boolean) {
    const repos = useGitRepos(enabled ? workspaceID : 0).data ?? NO_REPOS;
    const statuses = useFetchMany<GitStatus>(repos.map((r) => gitStatusURL(workspaceID, r.root)));
    useFilesFallback(workspaceID, enabled && repos.length > 0);
    const result = React.useMemo(() => {
        const files = new Map<string, GitDecoration>();
        const dirs = new Map<string, GitDecoration["tone"]>();
        const ignoredPaths = new Set<string>();
        const add = (root: string, path: string, d: GitDecoration) => {
            const abs = `${root}/${path.replace(/\/$/, "")}`;
            const prev = files.get(abs);
            if (!prev || RANK[d.tone] > RANK[prev.tone]) files.set(abs, d);
            for (let dir = abs.slice(0, abs.lastIndexOf("/")); dir.length >= root.length;) {
                const tone = dirs.get(dir);
                if (!tone || RANK[d.tone] > RANK[tone]) dirs.set(dir, d.tone);
                if (dir === root) break;
                dir = dir.slice(0, dir.lastIndexOf("/"));
            }
        };
        statuses.data.forEach((s, i) => {
            const root = repos[i]?.root.replace(/\/$/, "");
            if (!s || root === undefined) return;
            for (const c of [...s.staged, ...s.changes, ...s.untracked]) add(root, c.path, decorate(c.status, false));
            for (const c of s.conflicts) add(root, c.path, decorate(c.status, true));
            for (const path of s.ignored ?? []) ignoredPaths.add(`${root}/${path.replace(/\/$/, "")}`);
        });
        return { files, dirs, ignoredPaths };
    }, [repos, statuses.data]);
    const { ignoredPaths } = result;
    const ignored = React.useCallback(
        (path: string) => {
            for (let at = path; at.includes("/"); at = at.slice(0, at.lastIndexOf("/")))
                if (ignoredPaths.has(at)) return true;
            return false;
        },
        [ignoredPaths],
    );
    return { files: result.files, dirs: result.dirs, ignored };
}

export const GIT_TONE: Record<GitDecoration["tone"], string> = {
    modified: "text-(--git-modified)",
    added: "text-(--git-added)",
    conflict: "text-(--git-conflict)",
};
export const GIT_IGNORED = "text-(--git-ignored)";
