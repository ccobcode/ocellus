import { Activity, Network, Terminal } from "lucide-react";
import * as React from "react";
import { type Status, StatusBadge } from "@ocellus/design";
import { ChatMarkdown } from "@/agent/harness/workspace/chat-markdown";
import { find, parseContext, textOf } from "@/agent/lib/context-xml";
import { type EndReason, endReasonText, parseTaskId } from "@/agent/lib/meta";
import { useSessionName } from "@/agent/lib/names";
import { HighlightedPre } from "@/components/highlighted";
import { useOpenFile } from "@/editor";
import { type T, useT } from "@/i18n";
import { type ContextBlock, stateField } from "../blocks";
import { useFeedEnv } from "../context";
import { FeedRow, firstLine, Parts } from "../row";

export interface ReminderCardProps {
    block: ContextBlock;
    time?: string;
}

const icon = "size-3.5 text-subtle-foreground";
const pre = "max-h-[30rem] overflow-y-auto font-mono text-xs leading-5 break-all whitespace-pre-wrap select-text";

function noticeElement(block: ContextBlock, name: string): string {
    return textOf(find(parseContext(block.parts.map((p) => p.text ?? "").join("")), name)).trim();
}

function noticeLabel(t: T, block: ContextBlock): string {
    if (stateField<string>(block, "status") === "failed") return t("session.failed");
    return endReasonText(t, (stateField<string>(block, "end_reason") ?? "natural") as EndReason);
}

function noticeStatus(block: ContextBlock, shell = false): Status {
    if (stateField<string>(block, "status") === "failed") return "fail";
    const reason = stateField<string>(block, "end_reason") ?? "natural";
    if (shell) {
        if (reason === "natural" && !stateField<number>(block, "exit_code")) return "done";
        return reason === "natural" || reason === "lost" || reason === "output_limit" ? "fail" : "stop";
    }
    if (reason === "api_error" || reason === "timeout") return "fail";
    if (reason === "natural") return "done";
    return reason === "max_turns" ? "pause" : "stop";
}

const taskOf = (block: ContextBlock) => parseTaskId(stateField<string>(block, "task_id")).id;

function NoticeName({ parts, state, status }: { parts: string[]; state: string; status?: Status }) {
    return (
        <>
            <Parts parts={parts} />
            {status ? (
                <StatusBadge size="sm" status={status} label={state} className="ml-2" />
            ) : (
                <span className="ml-2 text-subtle-foreground">{state}</span>
            )}
        </>
    );
}

function OpenLink({ onClick, children }: { onClick: () => void; children: React.ReactNode }) {
    return (
        <button
            type="button"
            onClick={onClick}
            className="mt-2 text-xs text-foreground underline underline-offset-3 hover:no-underline"
        >
            {children}
        </button>
    );
}

export function ChildNoticeCard({ block, time }: ReminderCardProps) {
    const t = useT();
    const { sessions, onOpenSession } = useFeedEnv();
    const id = taskOf(block);
    const result = React.useMemo(() => noticeElement(block, "result"), [block]);
    const name = useSessionName(id, sessions.get(id)?.title);
    // 子会话仍在后台运行时展示为阶段回复
    const label = stateField<boolean>(block, "running") ? (
        t("feed.reply", { name })
    ) : (
        <NoticeName parts={[name]} state={noticeLabel(t, block)} status={noticeStatus(block)} />
    );
    return (
        <FeedRow glyph={<Network className={icon} />} name={label} summary={firstLine(result)} title={time}>
            <div className="text-sm break-words text-muted-foreground">
                {result ? <ChatMarkdown text={result} /> : <p>{t("feed.noResult")}</p>}
            </div>
            <OpenLink onClick={() => onOpenSession(id)}>{t("session.openChild")}</OpenLink>
        </FeedRow>
    );
}

export function ShellNoticeCard({ block, time }: ReminderCardProps) {
    const t = useT();
    const onOpenFile = useOpenFile();
    const id = taskOf(block);
    const exit = stateField<number>(block, "exit_code");
    const output = React.useMemo(() => noticeElement(block, "result"), [block]);
    const path = React.useMemo(() => noticeElement(block, "output-file"), [block]);
    const result = [exit ? t("shell.exitCode", { code: exit }) : "", output].filter(Boolean).join("\n");
    return (
        <FeedRow
            glyph={<Terminal className={icon} />}
            name={
                <NoticeName
                    parts={[t("feed.shell", { id })]}
                    state={noticeLabel(t, block)}
                    status={noticeStatus(block, true)}
                />
            }
            summary={firstLine(result)}
            danger={Boolean(exit)}
            title={time}
        >
            <HighlightedPre value={result || t("feed.noOutput")} className={pre} />
            {onOpenFile && path ? (
                <OpenLink onClick={() => onOpenFile(path)}>
                    <span className="font-mono">{path}</span>
                </OpenLink>
            ) : null}
        </FeedRow>
    );
}

export function MonitorCard({ block, time }: ReminderCardProps) {
    const t = useT();
    const id = taskOf(block);
    const description = stateField<string>(block, "description") ?? "";
    const lines = React.useMemo(() => noticeElement(block, "event"), [block]);
    return (
        <FeedRow
            glyph={<Activity className={icon} />}
            name={<NoticeName parts={[t("feed.monitor", { id }), description]} state={t("feed.monitorOutput")} />}
            summary={firstLine(lines)}
            title={time}
        >
            <HighlightedPre value={lines} className={pre} />
        </FeedRow>
    );
}
