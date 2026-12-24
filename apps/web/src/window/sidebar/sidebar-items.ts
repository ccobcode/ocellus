import {
    ArchiveRestore,
    Bell,
    BookOpen,
    BrainCircuit,
    Bug,
    Cable,
    Container,
    CircleAlert,
    Keyboard,
    type LucideIcon,
    Palette,
    Puzzle,
    Server,
    Settings,
    Settings2,
    Users,
    Workflow as AutomatorIcon,
} from "lucide-react";
import type { MessageKey } from "@/i18n";
import type { T } from "@/i18n/translate";

export interface NavBadge {
    value: number | string;
    tone: "live" | "warning" | "danger";
    hint: string;
    /** 标记活跃 AI 任务，将菜单图标替换为睁眼状态。 */
    working?: boolean;
}

export interface NavItem {
    id: string;
    title?: MessageKey;
    text?: string;
    url: string;
    icon: LucideIcon;
    /** 设置页标题下的说明；整页分区（page）写在自己的页头里。 */
    description?: MessageKey;
    /** 设置内全页布局分区（跳过居中单栏容器）。 */
    page?: boolean;
    badge?: NavBadge;
    match?: (pathname: string) => boolean;
    /** 合并展示的子页面组（页头排成链接行，命令面板独立列出）。 */
    sections?: NavItem[];
}

export interface NavGroup {
    id: number;
    label?: MessageKey;
    items: NavItem[];
}

export function navText(item: Pick<NavItem, "title" | "text">, t: T): string {
    return item.text ?? (item.title ? t(item.title) : "");
}

export const SHORTCUTS_URL = "/settings/shortcuts";

export const settingsItem: NavItem = {
    id: "settings",
    title: "nav.settings",
    url: "/settings",
    icon: Settings,
};

/** 设置的分组（顶栏下的标签），组内各页在页头排成链接行；目录按用途分，每组不超过四页，一行放得下。 */
export const settingsSections: (NavGroup & { label: MessageKey })[] = [
    {
        id: 1,
        label: "settings.group.general",
        items: [
            {
                id: "settings-appearance",
                title: "settings.appearance",
                url: "/settings/appearance",
                icon: Palette,
                description: "settings.appearance.description",
            },
            {
                id: "settings-notifications",
                title: "settings.notifications",
                url: "/settings/notifications",
                icon: Bell,
                description: "settings.notifications.description",
            },
            {
                id: "settings-shortcuts",
                title: "settings.shortcuts",
                url: SHORTCUTS_URL,
                icon: Keyboard,
                description: "settings.shortcuts.composer",
            },
            {
                id: "settings-sessions",
                title: "settings.sessions",
                url: "/settings/sessions",
                icon: ArchiveRestore,
                page: true,
            },
        ],
    },
    {
        id: 2,
        label: "settings.group.runtime",
        items: [
            {
                id: "settings-providers",
                title: "settings.providers",
                url: "/settings/providers",
                icon: Server,
                description: "settings.providers.description",
            },
            {
                id: "settings-runtime",
                title: "settings.runtime",
                url: "/settings/runtime",
                icon: Settings2,
                description: "settings.runtime.description",
            },
            {
                id: "settings-sandbox",
                title: "settings.sandbox",
                url: "/settings/sandbox",
                icon: Container,
                description: "settings.sandbox.description",
            },
        ],
    },
    {
        id: 3,
        label: "settings.group.extensions",
        items: [
            {
                id: "settings-mcp-servers",
                title: "settings.mcpServers",
                url: "/settings/mcp-servers",
                icon: Cable,
                description: "settings.mcpServers.description",
            },
            {
                id: "settings-plugins",
                title: "settings.plugins",
                url: "/settings/plugins",
                icon: Puzzle,
                description: "settings.plugins.description",
            },
            {
                id: "settings-skills",
                title: "settings.skills",
                url: "/settings/skills",
                icon: BookOpen,
                page: true,
            },
            {
                id: "settings-memories",
                title: "settings.memories",
                url: "/settings/memories",
                icon: BrainCircuit,
                page: true,
            },
        ],
    },
    {
        id: 4,
        label: "settings.group.teams",
        items: [
            { id: "settings-teams", title: "settings.teams", url: "/settings/teams", icon: Users, page: true },
            { id: "settings-roles", title: "settings.roles", url: "/settings/roles", icon: BrainCircuit, page: true },
            {
                id: "settings-automators",
                title: "settings.automators",
                url: "/settings/automators",
                icon: AutomatorIcon,
                page: true,
            },
        ],
    },
    {
        id: 5,
        label: "settings.group.diagnostics",
        items: [
            {
                id: "settings-failed-requests",
                title: "settings.failedRequests",
                url: "/settings/failed-requests",
                icon: CircleAlert,
                page: true,
            },
            {
                id: "settings-bug-reports",
                title: "settings.bugReports",
                url: "/settings/bug-reports",
                icon: Bug,
                page: true,
            },
        ],
    },
];

const SETTINGS_PAGES = settingsSections.flatMap((group) => group.items);

export const settingsPageOf = (pathname: string): NavItem | undefined =>
    SETTINGS_PAGES.find((page) => pathname === page.url || pathname.startsWith(`${page.url}/`));
