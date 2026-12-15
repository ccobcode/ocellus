/** window 领域 (外壳, 左侧菜单, 命令面板, 快捷键说明, 外观) 的英文词条 (见 i18n/en.ts): 组装根 (app/messages.ts) 合进整张词表. */
export const windowEn = {
    "console.renderFailed": "The console could not be displayed. Reload to try again.",
    "console.reload": "Reload",

    "nav.label": "Page navigation",
    "nav.settings": "Settings",

    "settings.appearance": "Appearance",
    "settings.appearance.description": "Kept in this browser only",
    "settings.notifications.description": "Kept in this browser only",
    "settings.shortcuts": "Shortcuts",
    "settings.sessions": "Sessions",
    "settings.group.harness": "Harness",
    "settings.providers": "Providers",
    "settings.runtime": "Runtime",
    "settings.sandbox": "Sandbox",
    "settings.mcpServers": "MCP servers",
    "settings.plugins": "Plugins",
    "settings.automators": "Automator",
    "settings.automators.nouns": "Automators",
    "settings.teams": "Teams",
    "settings.roles": "Role",
    "settings.skills": "Skills",
    "settings.memories": "Memory",
    "settings.group.diagnostics": "Diagnostics",
    "settings.failedRequests": "Request diagnostics",
    "settings.bugReports": "Feedback",

    "notify.kinds": "Notification types",
    "notify.kinds.note":
        "Notices appear at the top of the console. With permission, Ocellus can show system notifications in the background.",
    "notify.kind.finding": "New findings",
    "notify.kind.finding.note": "Findings recorded in any workspace",
    "notify.system": "System notifications",
    "notify.system.granted": "Allowed: a system notification appears while this tab is in the background",
    "notify.system.default": "Not allowed yet: notes appear only inside the console",
    "notify.system.denied": "Blocked by the browser: allow notifications for this site in the browser's site settings",
    "notify.system.unsupported": "This browser has no system notifications",
    "notify.system.allow": "Allow",
    "notify.finding.title.one": "New finding",
    "notify.finding.title.other": "{count} new findings",
    "notify.more.one": "and 1 more",
    "notify.more.other": "and {count} more",
    "notify.open": "Open",

    "split.resize": "Resize the side pane",

    "tabs.closeDirty": "Close {name} (unsaved changes)",
    "tabs.new": "New tab",
    "tabs.menu.close": "Close",
    "tabs.menu.closeOthers": "Close others",
    "tabs.menu.closeRight": "Close to the right",
    "tabs.menu.closeAll": "Close all",
    "tabs.menu.toSide": "Merge into the side pane",
    "tabs.menu.toOwn": "Open as its own tab",

    "window.paneTabs": "Side pane tabs",
    "window.tab.close": "Close {name}",

    "common.search": "Search",
    "palette.title": "Command palette",
    "palette.description": "Search workspaces, goals, sessions and commands",
    "palette.group.workspaces": "Workspaces",
    "palette.group.pages": "Pages",
    "palette.group.settings": "Settings",
    "palette.group.appearance": "Appearance",
    "palette.theme.light": "Light mode",
    "palette.theme.ink": "Ink mode",
    "palette.theme.system": "Follow the system appearance",
    "palette.placeholder": "Search content or commands",
    "palette.hint.select": "Select",
    "palette.hint.open": "Open",
    "palette.hint.close": "Close",
} as const;

declare module "@/i18n/translate" {
    interface MessageKeys extends Record<keyof typeof windowEn, true> {}
}
