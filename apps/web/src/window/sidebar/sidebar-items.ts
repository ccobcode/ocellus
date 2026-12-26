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
    UserRoundCog,
    Users,
    Workflow as AutomatorIcon,
} from "lucide-react";
import type { MessageKey } from "@/i18n";

/** 页面名旁的提示：运行中是眼睛加个数，待处理与故障是淡底的胶囊。 */
export interface NavBadge {
    value: number | string;
    tone: "live" | "warning" | "danger";
    hint: string;
}

export interface NavItem {
    id: string;
    title: MessageKey;
    url: string;
    icon: LucideIcon;
    /** 窄栏里的短名；名称本就够短时不写。 */
    short?: MessageKey;
    /** 设置页标题下的说明；整页分区（page）写在自己的页头里。 */
    description?: MessageKey;
    /** 设置内全页布局分区（跳过居中单栏容器）。 */
    page?: boolean;
    match?: (pathname: string) => boolean;
    /** 子页面：左栏与顶栏都不列，与本页以顶栏下的一行标签切换，命令面板照列。 */
    pages?: NavItem[];
}

export interface NavGroup {
    id: string;
    /** 块名；首块没有，它的页面在窄栏里各占一项。 */
    title?: MessageKey;
    /** 窄栏里的短名；块名本就够短时不写。 */
    short?: MessageKey;
    /** 整块在窄栏里的图标；首块没有。 */
    icon?: LucideIcon;
    items: NavItem[];
}

/** 导航里的一页，名称已按界面语言取好。 */
export interface NavEntry {
    id: string;
    label: string;
    short?: string;
    url: string;
    icon: LucideIcon;
    badge?: NavBadge;
    /** 其下记录的数量，为 0 时不显示；hint 说明数的是什么。 */
    count?: { value: number; hint: string };
    /** 正在运行：亮起眼睛，值为其说明。 */
    live?: string;
}

/** 导航里的一块。 */
export interface NavBlock {
    id: string;
    /** 块名；首块没有，它的页面在窄栏里各占一项。 */
    label?: string;
    short?: string;
    icon?: LucideIcon;
    /** 窄栏里沉到底部，与上面各块隔开。 */
    foot?: boolean;
    items: NavEntry[];
}

export const SHORTCUTS_URL = "/settings/shortcuts";

export const settingsItem: NavItem = {
    id: "settings",
    title: "nav.settings",
    url: "/settings",
    icon: Settings,
};

/** 设置的各页，依次排成顶栏下的一行标签；相近的页相邻。 */
export const settingsSections: NavItem[] = [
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
    { id: "settings-teams", title: "settings.teams", url: "/settings/teams", icon: Users, page: true },
    { id: "settings-roles", title: "settings.roles", url: "/settings/roles", icon: UserRoundCog, page: true },
    {
        id: "settings-automators",
        title: "settings.automators",
        url: "/settings/automators",
        icon: AutomatorIcon,
        page: true,
    },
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
];

export const settingsPageOf = (pathname: string): NavItem | undefined =>
    settingsSections.find((page) => pathname === page.url || pathname.startsWith(`${page.url}/`));
