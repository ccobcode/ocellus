import type * as React from "react";
import { ChildNoticeCard, MonitorCard, type ReminderCardProps, ShellNoticeCard } from "../cards/events";
import type { Source } from "./names";

/** 上下文来源渲染规格; inputField 为 true 的来源由输入气泡消费, 其余渲染为 reminder 行. */
export interface SourceSpec {
    Card?: React.ComponentType<ReminderCardProps>;
    inputField?: boolean;
}

export const sourceSpecs = {
    children: { Card: ChildNoticeCard },
    shells: { Card: ShellNoticeCard },
    monitor: { Card: MonitorCard },
    environment: {},
    project: {},
    memory: {},
    "skill-listing": {},
    tools: {},
    mcp: {},
    "plugin-mentions": {},
    workspace: {},
    teams: {},
    hooks: {},
    steps: {},
    skills: { inputField: true },
    peers: { inputField: true },
    attachments: { inputField: true },
    schedules: { inputField: true },
    mentions: {},
    loop: {},
    screen: {},
    "output-limit": {},
} satisfies Record<Source, SourceSpec>;

const unknownSource: SourceSpec = {};

export function sourceSpec(source: string): SourceSpec {
    return (sourceSpecs as Record<string, SourceSpec>)[source] ?? unknownSource;
}
