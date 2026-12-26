import * as React from "react";
import { SentAttachments } from "@/agent/harness/workspace/attachments";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { inputFitsSummary, str } from "@/agent/lib/messages";
import { BASE_ROLE, roleLabel, sessionLabel, sessionName, sessionStatus } from "@/agent/lib/meta";
import { ansiLines, stripAnsi, type Status, StatusBadge, StatusGlyph } from "@ocellus/design";
import { HighlightedPre, TokenLine } from "@/components/highlighted";
import { ListLineFacts } from "@ocellus/design";
import { useT } from "@/i18n";
import { useHighlight } from "@/lib/use-highlight";
import { cn } from "@ocellus/design";
import { useFeedEnv } from "../context";
import { firstLine, LiveOutputs } from "../row";
import { CardFrame } from "./frame";
import type { ToolUse } from "../types";

const detailText = "font-mono text-code break-all whitespace-pre-wrap text-muted-foreground select-text";
export const detailPre = cn(detailText, "max-h-[30rem] overflow-y-auto");

/** 拆出 Bash 输出首行 "exit=N" 中的退出码。 */
export function splitExit(text: string): { code: number | null; body: string } {
    const m = text.match(/^exit=(-?\d+)\n?/);
    return m ? { code: Number(m[1]), body: text.slice(m[0].length) } : { code: null, body: text };
}

export function ThinkingDetail({ text }: { text: string }) {
    return (
        <div className="text-sm leading-6 break-words text-muted-foreground">
            <ChatMarkdown text={text} />
        </div>
    );
}

export function BashDetail({ tool: e }: { tool: ToolUse }) {
    const t = useT();
    const live = React.useContext(LiveOutputs)[e.use.id] ?? "";
    const running = e.status === "run";
    const { body } = splitExit(e.result?.text ?? "");
    const output = running ? live : body;
    const empty = running ? t("feed.waitingOutput") : t("feed.noOutput");
    const described = Boolean(str(e.use.input.description));
    return (
        <div className="flex flex-col gap-1">
            {described ? (
                <p className="font-mono text-code break-all whitespace-pre-wrap text-foreground select-text">
                    $ {str(e.use.input.command)}
                </p>
            ) : null}
            <HighlightedPre value={output || empty} lang={running ? "text" : undefined} className={detailPre} />
        </div>
    );
}

export function MessageDetail({ tool: e }: { tool: ToolUse }) {
    const output = e.result?.text ?? "";
    return (
        <div className="flex flex-col gap-1">
            <p className="font-mono text-code break-all whitespace-pre-wrap text-foreground select-text">
                {str(e.use.input.message)}
            </p>
            {output ? (
                <HighlightedPre value={output} className={cn(detailPre, e.status === "fail" && "text-danger")} />
            ) : null}
        </div>
    );
}

/** 通用工具详情：含嵌套入参时在结果上方附完整 JSON，末尾附结果媒体。 */
export function GenericDetail({ tool: e, body }: { tool: ToolUse; body?: React.ReactNode }) {
    const t = useT();
    const live = React.useContext(LiveOutputs)[e.use.id] ?? "";
    const running = e.status === "run";
    const output = running && live ? live : (e.result?.text ?? "");
    const full = inputFitsSummary(e.use.input) ? "" : JSON.stringify(e.use.input, null, 2);
    return (
        <div className="flex flex-col gap-1.5">
            {full ? (
                <HighlightedPre value={full} lang="json" className={cn(detailPre, "text-subtle-foreground")} />
            ) : null}
            {body ?? (
                <HighlightedPre
                    value={output || t(running ? "feed.waitingResult" : "feed.noOutput")}
                    lang={running && live ? "text" : undefined}
                    className={cn(detailPre, e.status === "fail" && "text-danger")}
                />
            )}
            {e.result?.media.length ? (
                <SentAttachments items={e.result.media.map((path) => ({ path, media: true }))} />
            ) : null}
        </div>
    );
}

/** 解析 Read 输出的 "行号\t内容" 格式（兼容末行截断说明），不匹配返回 null。 */
function numberedLines(text: string) {
    const rows = text.replace(/\n$/, "").split("\n");
    const note = rows.length && !/^\d+\t/.test(rows.at(-1) ?? "") ? rows.pop() : undefined;
    const numbers: number[] = [];
    const lines: string[] = [];
    for (const row of rows) {
        const m = /^(\d+)\t(.*)$/.exec(row);
        if (!m) return null;
        numbers.push(Number(m[1]));
        lines.push(m[2]);
    }
    return numbers.length ? { numbers, lines, note } : null;
}

export function ReadDetail({ tool: e }: { tool: ToolUse }) {
    const read = React.useMemo(() => numberedLines(e.result?.text ?? ""), [e.result?.text]);
    const source = React.useMemo(() => read?.lines.join("\n") ?? "", [read]);
    const colored = React.useMemo(() => ansiLines(source), [source]);
    const highlighted = useHighlight(source, undefined, read ? str(e.use.input.file_path) : undefined);
    const tokens = colored ?? highlighted;
    if (!read || e.status === "fail") return <GenericDetail tool={e} />;
    const width = `${String(read.numbers.at(-1)).length}ch`;
    return (
        <GenericDetail
            tool={e}
            body={
                <pre className={detailPre}>
                    <code className="grid">
                        {read.lines.map((line, i) => (
                            <span key={read.numbers[i]} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3">
                                <span style={{ width }} className="text-right text-code-dim tabular-nums select-none">
                                    {read.numbers[i]}
                                </span>
                                <span>
                                    {tokens?.[i]?.length ? <TokenLine tokens={tokens[i]} /> : stripAnsi(line) || " "}
                                </span>
                            </span>
                        ))}
                        {read.note ? <span>{read.note}</span> : null}
                    </code>
                </pre>
            }
        />
    );
}

/** SessionSpawn 子会话卡片，按 tool_use_id 匹配子会话状态。 */
export function SpawnCard({ entry: e }: { entry: ToolUse }) {
    const t = useT();
    const { childByCall, onOpenSession } = useFeedEnv();
    const i = e.use.input;
    const child = childByCall.get(e.use.id);
    const childID = child?.id ?? 0;
    // 同步等待（run_in_background=false）返回子会话结果，后台派生仅返回已启动提示
    const waited = i.run_in_background === false && e.status === "done";
    const result = waited ? (e.result?.text ?? "") : "";
    const task = str(i.prompt);
    const status: Status = child
        ? sessionStatus(child)
        : e.status === "run"
          ? "run"
          : e.status === "fail"
            ? "fail"
            : "stop";
    const name = str(i.description) || (child ? sessionName(t, child) : t("feed.subSession"));
    const role = str(i.role) || child?.role || BASE_ROLE;
    return (
        <CardFrame
            icon={<StatusGlyph status={status} />}
            name={e.use.name}
            summary={
                childID ? (
                    <button
                        type="button"
                        onClick={() => onOpenSession(childID)}
                        title={`${t("session.openChild")}\n${t("session.untitled", { id: childID })}`}
                        className="min-w-0 truncate text-left text-foreground underline-offset-3 outline-none hover:underline focus-ring"
                    >
                        {name}
                    </button>
                ) : (
                    <span className="min-w-0 truncate text-foreground">{name}</span>
                )
            }
            meta={
                <span className="flex max-w-[45%] shrink-0 items-center gap-1.5">
                    <ListLineFacts inline facts={[roleLabel(role)]} />
                    {child ? <StatusBadge size="sm" status={status} label={sessionLabel(t, child)} /> : null}
                </span>
            }
        >
            <p title={result || task} className="truncate text-sm text-muted-foreground">
                {result ? t("feed.result", { text: firstLine(result) }) : firstLine(task)}
            </p>
        </CardFrame>
    );
}
