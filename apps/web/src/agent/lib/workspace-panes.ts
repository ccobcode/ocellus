export const BUILTIN_PANES = ["overview"] as const;

export type BuiltinPane = (typeof BUILTIN_PANES)[number];
export type WorkspacePane = "chat" | BuiltinPane | string;

export const isBuiltinPane = (v: string | null | undefined): v is BuiltinPane =>
    BUILTIN_PANES.includes(v as BuiltinPane);

export const isWorkspacePane = (v: string | null | undefined, pluginKeys: string[] = []): v is WorkspacePane =>
    isBuiltinPane(v) || pluginKeys.includes(v ?? "");
