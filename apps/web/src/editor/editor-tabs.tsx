import { GitCompareArrows, Globe, Search } from "lucide-react";
import * as React from "react";
import { FileIcon } from "@/components/file-icon";
import { defineTabKind, defineTabMenu, screenTitle } from "@/window";
import type { GitDiffSide } from "@/editor/api";
import { absoluteWorkspacePath, baseName, workspacePath } from "./address";
import { BrowserTab, webTitle } from "./browser-tab";
import { copyPath } from "./copy-path";
import { DiffTab } from "./diff-tab";
import { NewTab } from "./new-tab";

declare module "@/window/tab-host" {
    interface WorkspaceTabMap {
        file: { path: string };
        diff: { repo: string; path: string; side: GitDiffSide };
        web: { url: string; title?: string };
        new: { id: number };
    }
}

const FileEditor = React.lazy(() => import("./editor-pane").then((m) => ({ default: m.FileEditor })));

const SIDE_TEXT: Record<GitDiffSide, string> = {
    worktree: "工作区对暂存区", // i18n-allow: 给模型看
    staged: "暂存区对HEAD", // i18n-allow: 给模型看
    untracked: "未跟踪的新文件", // i18n-allow: 给模型看
};

export function contributeEditorTabs() {
    defineTabMenu("editor.file-path", {
        order: 10,
        items: (tab, { dir, t }) =>
            tab.kind === "file"
                ? [
                      {
                          label: t("files.copyRelativePath"),
                          onSelect: () => void copyPath(t, workspacePath(tab.path, dir.path) || "."),
                      },
                      { label: t("files.copyPath"), onSelect: () => void copyPath(t, tab.path) },
                  ]
                : [],
    });
    defineTabKind("file", {
        key: (tab) => `f:${tab.path}`,
        title: (tab) => baseName(tab.path),
        detail: (tab, label) => baseName(tab.path.slice(0, -label.length - 1)),
        hint: (tab) => tab.path,
        icon: (_, label) => <FileIcon name={label} />,
        render: (tab, ctx) => (
            <React.Suspense fallback={null}>
                <FileEditor workspaceID={ctx.workspaceID} path={tab.path} onDirty={ctx.setDirty} />
            </React.Suspense>
        ),
        normalize: (tab, dir) => ({ ...tab, path: absoluteWorkspacePath(tab.path, dir.path, dir.home) }),
        // i18n-allow: 给模型看的屏幕文字不译
        screen: (tab) => `- 文件 ${tab.path}`,
    });
    defineTabKind("diff", {
        key: (tab) => `d:${tab.repo}:${tab.side}:${tab.path}`,
        title: (tab, t) => `${baseName(tab.path)} (${t(`git.side.${tab.side}`)})`,
        hint: (tab) => `${tab.repo}/${tab.path}`,
        icon: () => <GitCompareArrows className="size-4" />,
        render: (tab, ctx) => <DiffTab workspaceID={ctx.workspaceID} repo={tab.repo} path={tab.path} side={tab.side} />,
        // i18n-allow: 给模型看的屏幕文字不译
        screen: (tab) => `- 文件 ${tab.repo}/${tab.path} 的差异 (${SIDE_TEXT[tab.side]})`,
    });
    defineTabKind("web", {
        key: (tab) => `w:${tab.url}`,
        title: (tab) => tab.title ?? webTitle(tab.url),
        hint: (tab) => tab.url,
        icon: () => <Globe className="size-4" />,
        render: (tab, ctx) => <BrowserTab url={tab.url} onTitle={ctx.retitle} />,
        // i18n-allow: 给模型看的屏幕文字不译
        screen: (tab) => `- 网页 ${tab.url}${screenTitle(tab.title)}`,
    });
    defineTabKind("new", {
        key: (tab) => `n:${tab.id}`,
        title: (_, t) => t("tabs.new"),
        icon: () => <Search className="size-4" />,
        render: (_, ctx) => (
            <NewTab workspaceID={ctx.workspaceID} active={ctx.active} onOpen={ctx.replace} onClose={ctx.close} />
        ),
    });
}
