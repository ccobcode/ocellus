// 后端的领域名 (片段的 origin.source) 与输入种类 (消息的 meta.input), 由 internal/agent/sources_test.go 按后端写出, 不手改.

export const SOURCES = [
    "children",
    "shells",
    "monitor",
    "environment",
    "project",
    "memory",
    "skill-listing",
    "tools",
    "mcp",
    "plugin-mentions",
    "workspace",
    "teams",
    "hooks",
    "steps",
    "skills",
    "peers",
    "attachments",
    "schedules",
    "mentions",
    "loop",
    "screen",
    "output-limit",
] as const;
export type Source = (typeof SOURCES)[number];

export const INPUT_KINDS = ["user", "external", "parent", "peer", "schedule", "compact", "replay", "continue"] as const;
export type InputKind = (typeof INPUT_KINDS)[number];
