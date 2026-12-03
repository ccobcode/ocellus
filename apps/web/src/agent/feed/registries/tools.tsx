import type * as React from "react";
import { inputSummary, str, type ToolCall, workspacePath } from "@/agent/lib/messages";
import { runCount } from "@/agent/lib/meta";
import type { Status } from "@ocellus/design";
import type { T } from "@/i18n";
import { formatSpan } from "@ocellus/design";
import { FileChangeCard } from "../cards/file-change";
import { QuestionCard } from "../cards/question";
import { BashDetail, MessageDetail, ReadDetail, SpawnCard, splitExit } from "../cards/steps";
import type { ToolUse } from "../types";

/** 内置工具渲染规格: 摘要, 结果小字, 状态覆盖, 详情/断链卡片, 子会话计数与实时输出提取. */
export interface ToolSpec {
    summary?: (t: T, input: Record<string, unknown>) => string;
    meta?: (t: T, tool: ToolUse) => string;
    state?: (tool: ToolUse) => Status;
    Detail?: React.ComponentType<{ tool: ToolUse }>;
    Card?: React.ComponentType<{ entry: ToolUse }>;
    standalone?: boolean;
    keepSummary?: boolean;
    spawns?: boolean;
    output?: (tool: ToolUse) => string;
}

/** 插件导出的工具渲染规格, 键为去掉 "<plugin>__" 前缀的短名. */
export interface PluginToolSpec {
    standalone?: boolean;
    summary?: (input: Record<string, unknown>) => string;
    Card?: React.ComponentType<{ entry: ToolUse }>;
}

export type PluginTools = Record<string, PluginToolSpec>;

export interface PluginToolTable {
    plugin: string;
    tools: PluginTools;
}

const lineCount = (text: string) => (text ? text.replace(/\n$/, "").split("\n").length : 0);

const lines = (t: T, text: string) => {
    const n = lineCount(text);
    return n === 0 ? "" : runCount(t, "run.lines", n);
};

const tools: Record<string, ToolSpec> = {
    Bash: {
        summary: (_t, i) => str(i.description) || str(i.command),
        meta: (t, e) => lines(t, splitExit(e.result?.text ?? "").body),
        // 非零退出码按失败显示
        state: (e) => (e.status === "done" && (splitExit(e.result?.text ?? "").code ?? 0) !== 0 ? "fail" : e.status),
        Detail: BashDetail,
        output: (e) => splitExit(e.result?.text ?? "").body,
    },
    Read: {
        summary: (_t, i) => {
            const range = i.offset || i.limit ? ` (${i.offset ?? 1}${i.limit ? `+${i.limit}` : ""})` : "";
            return `${workspacePath(str(i.file_path))}${range}`;
        },
        Detail: ReadDetail,
    },
    Edit: { Card: FileChangeCard },
    Write: { Card: FileChangeCard },
    Glob: {
        summary: (t, i) =>
            [str(i.pattern), str(i.path) && t("tool.globIn", { path: workspacePath(str(i.path)) })]
                .filter(Boolean)
                .join(" "),
    },
    Grep: { summary: (_t, i) => [str(i.pattern), str(i.glob) && `(${str(i.glob)})`].filter(Boolean).join(" ") },
    Skill: { summary: (_t, i) => [str(i.skill), str(i.args)].filter(Boolean).join(" ") },
    Monitor: { summary: (_t, i) => str(i.description) || str(i.command) },
    ScheduleWakeup: { summary: (_t, i) => `${String(i.delaySeconds ?? "")}s · ${str(i.reason) || str(i.prompt)}` },
    CronCreate: { summary: (_t, i) => `${str(i.cron)} · ${str(i.prompt)}` },
    WebFetch: { summary: (_t, i) => str(i.url) },
    StepCreate: { summary: (_t, i) => str(i.subject), meta: () => "" },
    StepUpdate: {
        summary: (_t, i) => [`#${str(i.stepId)}`, str(i.status), str(i.subject)].filter(Boolean).join(" "),
        meta: () => "",
    },
    SendMessage: {
        summary: (_t, i) => {
            const to = str(i.to).replace(/^#/, "");
            const first =
                str(i.summary) ||
                (str(i.message)
                    .split("\n")
                    .find((l) => l.trim()) ??
                    "");
            return [to && `#${to}`, first.trim()].filter(Boolean).join(" · ");
        },
        Detail: MessageDetail,
        keepSummary: true,
    },
    SessionSpawn: { Card: SpawnCard, spawns: true },
    TeamList: { summary: (_t, i) => (str(i.workspace_id) ? `#${str(i.workspace_id)}` : "") },
    AskUserQuestion: { Card: QuestionCard },
};

export function toolSpec(name: string, plugin?: PluginToolTable): ToolSpec {
    const own = tools[name];
    if (own) return own;
    const prefix = plugin ? `${plugin.plugin}__` : "";
    const p = prefix && name.startsWith(prefix) ? plugin?.tools[name.slice(prefix.length)] : undefined;
    if (!p) return {};
    const summary = p.summary;
    return { standalone: p.standalone, Card: p.Card, summary: summary ? (_t, input) => summary(input) : undefined };
}

export const isStandalone = (spec: ToolSpec) => Boolean(spec.Card || spec.standalone);

export const toolSummary = (t: T, use: ToolCall, plugin?: PluginToolTable): string =>
    (toolSpec(use.name, plugin).summary ?? ((_t, input) => inputSummary(input)))(t, use.input);

export const toolState = (spec: ToolSpec, tool: ToolUse): Status => spec.state?.(tool) ?? tool.status;

export function toolMeta(t: T, spec: ToolSpec, tool: ToolUse, state: Status): string[] {
    if (state === "run" || state === "stop") return [];
    const parts = [spec.meta ? spec.meta(t, tool) : lines(t, tool.result?.text ?? "")];
    if ((tool.ms ?? 0) >= 1000) parts.push(formatSpan(tool.ms ?? 0));
    return parts.filter(Boolean);
}
