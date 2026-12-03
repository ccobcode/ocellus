import * as React from "react";
import { FilePlus, Link2 } from "lucide-react";
import { CategoryTag, Fold, StatusBadge, StatusGlyph } from "@ocellus/design";
import { FileIcon } from "@/components/file-icon";
import { CopyButton } from "@ocellus/design";
import { useWorkspaceDirectory, useOpenFile, absoluteWorkspacePath, isAbsolutePath } from "@/editor";
import { TokenLine } from "@/components/highlighted";
import { workspacePath } from "@/agent/lib/messages";
import type { DiffHunk, FileChange } from "@/agent/lib/types";
import { useHighlight } from "@/lib/use-highlight";
import { cn } from "@ocellus/design";
import type { ToolUse } from "../types";
import { useT } from "@/i18n";
import { FeedWorkspace } from "@/agent/harness/workspace/attachments";
import { CardFrame } from "./frame";

const MAX_NEW_LINES = 2000;

const str = (v: unknown) => (typeof v === "string" ? v : "");

/** diff 行; cr 标记 CRLF 变更行以渲染 ␍ 区分纯换行改动. */
type Row = { sign: string; no?: number; text: string; cr?: boolean } | { gap: true };

function hunkRows(hunks: DiffHunk[]): Row[] {
    const rows: Row[] = [];
    hunks.forEach((h, i) => {
        if (i > 0) rows.push({ gap: true });
        let oldNo = h.old_start;
        let newNo = h.new_start;
        for (const line of h.lines) {
            const sign = line[0] ?? " ";
            const text = line.slice(1).replace(/\r$/, "");
            const cr = sign !== " " && line.endsWith("\r");
            rows.push({ sign, no: sign === "-" ? oldNo : newNo, text, cr });
            if (sign !== "+") oldNo++;
            if (sign !== "-") newNo++;
        }
    });
    return rows;
}

/** 优先按结果中的结构化 change 生成行, 缺省按 Edit/Write 入参回退. */
function rowsOf(e: ToolUse, change?: FileChange): { rows: Row[]; created: boolean; more: number } {
    const i = e.use.input;
    if (change?.hunks?.length) return { rows: hunkRows(change.hunks), created: false, more: 0 };
    if (change?.created || (!change && e.use.name === "Write")) {
        const lines = str(i.content).replace(/\n$/, "").split("\n");
        return {
            rows: lines.slice(0, MAX_NEW_LINES).map((text, n) => ({ sign: "+", no: n + 1, text })),
            created: true,
            more: Math.max(0, lines.length - MAX_NEW_LINES),
        };
    }
    if (!change && e.use.name === "Edit") {
        const side = (text: string, sign: string) => text.split("\n").map((line) => ({ sign, text: line }));
        return { rows: [...side(str(i.old_string), "-"), ...side(str(i.new_string), "+")], created: false, more: 0 };
    }
    return { rows: [], created: false, more: 0 };
}

/** Write/Edit 文件改动卡片: 展示路径, 增删行数与按语言高亮的 diff. */
export function FileChangeCard({ entry: e }: { entry: ToolUse }) {
    const t = useT();
    const onOpenFile = useOpenFile();
    const change = e.result?.change;
    const path = change?.path ?? workspacePath(str(e.use.input.file_path));
    const workspaceID = React.useContext(FeedWorkspace);
    const directory = useWorkspaceDirectory(workspaceID).data;
    const absolute = absoluteWorkspacePath(path, directory?.path ?? "", directory?.home);
    const failed = e.status === "fail";
    const done = e.status === "done";
    const { rows, created, more } = React.useMemo(
        () => (done ? rowsOf(e, change) : { rows: [], created: false, more: 0 }),
        [e, change, done],
    );
    const code = React.useMemo(() => rows.map((r) => ("gap" in r ? "" : r.text)).join("\n"), [rows]);
    const tokens = useHighlight(code, undefined, rows.length ? path : undefined);
    const added = change?.added ?? rows.filter((r) => !("gap" in r) && r.sign === "+").length;
    const removed = change?.removed ?? rows.filter((r) => !("gap" in r) && r.sign === "-").length;
    const width = `${String(rows.reduce((n, r) => Math.max(n, "gap" in r ? 0 : (r.no ?? 0)), 0)).length}ch`;
    return (
        <CardFrame
            icon={
                e.status === "run" ? (
                    <StatusGlyph status="run" className="size-3.5" />
                ) : (
                    <FileIcon name={path} className="size-3.5" />
                )
            }
            name={e.use.name}
            danger={failed}
            bare
            summary={
                onOpenFile && path ? (
                    <button
                        type="button"
                        onClick={() => onOpenFile(path)}
                        title={`${path}\n${t("editor.openInEditor")}`}
                        className="min-w-0 truncate text-left font-mono text-xs text-muted-foreground outline-none transition-colors hover:text-foreground focus-ring"
                    >
                        {path}
                    </button>
                ) : (
                    <span className="min-w-0 truncate font-mono text-xs text-muted-foreground">{path}</span>
                )
            }
            meta={
                <>
                    {created ? <CategoryTag icon={FilePlus}>{t("run.newFile")}</CategoryTag> : null}
                    {e.status === "stop" ? <StatusBadge size="sm" status="stop" label={t("run.interrupted")} /> : null}
                    {done && (added > 0 || removed > 0) ? (
                        <span className="shrink-0 font-mono text-2xs tabular-nums">
                            {added > 0 ? <span className="text-success">+{added}</span> : null}
                            {added > 0 && removed > 0 ? " " : null}
                            {removed > 0 ? <span className="text-danger">−{removed}</span> : null}
                        </span>
                    ) : null}
                </>
            }
            actions={
                <>
                    {e.use.name === "Write" && typeof e.use.input.content === "string" ? (
                        <CopyButton value={e.use.input.content} label={t("write.copyAll")} />
                    ) : null}
                    {path && isAbsolutePath(absolute) ? (
                        <CopyButton value={absolute} label={t("files.copyPath")} icon={Link2} />
                    ) : null}
                </>
            }
        >
            {failed ? (
                <p className="px-3 py-1 text-xs break-words whitespace-pre-wrap text-danger select-text">
                    {e.result?.text}
                </p>
            ) : rows.length > 0 ? (
                <Fold lines={rows.length} fade="from-(--code-fade)" className="bg-(--code-block) text-code-ink">
                    <div className="w-max min-w-full py-1 font-mono text-code">
                        {rows.map((r, n) =>
                            "gap" in r ? (
                                <div
                                    // biome-ignore lint/suspicious/noArrayIndexKey: 行的位置即身份
                                    key={n}
                                    className="px-3 text-code-dim select-none"
                                >
                                    ⋯
                                </div>
                            ) : (
                                <div
                                    // biome-ignore lint/suspicious/noArrayIndexKey: 行的位置即身份
                                    key={n}
                                    className={cn(
                                        "grid grid-cols-[auto_1.5ch_minmax(0,1fr)] gap-x-2 px-3 whitespace-pre",
                                        r.sign === "+" && "bg-diff-add",
                                        r.sign === "-" && "bg-diff-del",
                                    )}
                                >
                                    <span
                                        style={{ width }}
                                        className="text-right text-code-dim tabular-nums select-none"
                                    >
                                        {r.no ?? ""}
                                    </span>
                                    <span
                                        className={cn(
                                            "select-none",
                                            r.sign === "+" && "text-(--syn-inserted)",
                                            r.sign === "-" && "text-(--syn-deleted)",
                                        )}
                                    >
                                        {r.sign === " " ? "" : r.sign}
                                    </span>
                                    <span className="select-text">
                                        {tokens?.[n]?.length ? <TokenLine tokens={tokens[n]} /> : r.text || " "}
                                        {r.cr ? <span className="text-subtle-foreground select-none">␍</span> : null}
                                    </span>
                                </div>
                            ),
                        )}
                        {more > 0 || change?.clipped ? (
                            <div className="px-3 text-code-dim select-none">
                                {more > 0 ? `… ${more} more lines` : "… diff truncated"}
                            </div>
                        ) : null}
                    </div>
                </Fold>
            ) : null}
        </CardFrame>
    );
}
