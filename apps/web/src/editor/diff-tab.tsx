import { FileCode, FileDiff, GitCompare } from "lucide-react";
import * as React from "react";
import { CategoryTag, Tip } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { useT } from "@/i18n";
import { type GitDiffSide, useGitDiff } from "@/editor/api";
import { cn } from "@ocellus/design";
import { useOpenFile } from "@/editor/open";
import { baseName } from "./address";
import { diffRows } from "./unified-diff";

export function DiffTab({
    workspaceID,
    repo,
    path,
    side,
}: {
    workspaceID: number;
    repo: string;
    path: string;
    side: GitDiffSide;
}) {
    const t = useT();
    const diff = useGitDiff(workspaceID, repo, path, side);
    const openFile = useOpenFile();
    const rows = React.useMemo(() => diffRows(diff.data?.diff ?? "", diff.data?.truncated ?? false), [diff.data]);
    return (
        <div className="flex min-h-0 flex-1 flex-col bg-background">
            <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border-subtle pr-2 pl-4">
                <FileIcon name={baseName(path)} />
                <span title={`${repo}/${path}`} className="min-w-0 truncate font-mono text-sm font-medium">
                    {path}
                </span>
                <CategoryTag icon={GitCompare}>{t(`git.side.${side}`)}</CategoryTag>
                <div className="flex-1" />
                {side !== "staged" && openFile ? (
                    <Tip label={t("git.openFile")}>
                        <Button
                            variant="ghost"
                            size="icon-xs"
                            aria-label={t("git.openFile")}
                            onClick={() => openFile(`${repo}/${path}`)}
                            className="text-subtle-foreground hover:text-foreground"
                        >
                            <FileCode className="size-3.5" />
                        </Button>
                    </Tip>
                ) : null}
            </div>
            {diff.error && !diff.data ? (
                <ListEmpty kind="error" message={diff.error} onRetry={diff.reload} className="flex-1" />
            ) : diff.data && !diff.data.diff ? (
                <EmptyState icon={FileDiff} title={t("git.noDiff")} className="flex-1" />
            ) : (
                <div className="min-h-0 flex-1 overflow-auto bg-code-pane py-2 text-code-ink select-text">
                    <pre className="min-w-max font-mono text-code">
                        {rows.map((row, i) => (
                            // biome-ignore lint/suspicious/noArrayIndexKey: 差异的行, 次序即身份
                            <div key={i} className={cn("px-4 whitespace-pre", row.className)}>
                                {row.text || " "}
                            </div>
                        ))}
                    </pre>
                    {diff.data?.truncated ? (
                        <p className="px-4 pt-2 text-xs text-subtle-foreground">{t("git.diffTruncated")}</p>
                    ) : null}
                </div>
            )}
        </div>
    );
}
