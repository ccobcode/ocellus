import {
    BarChart3,
    Boxes,
    Building2,
    Cable,
    Compass,
    Container,
    Fingerprint,
    FlaskConical,
    Globe,
    HardDrive,
    House,
    KeyRound,
    MessageSquareText,
    Network,
    Radar,
    Route,
    ScanSearch,
    Search,
    Server,
    ShieldAlert,
    SlidersHorizontal,
} from "lucide-react";
import type { T } from "@/i18n";
import {
    type NavBlock,
    type NavEntry,
    type NavGroup,
    type NavItem,
    settingsItem,
} from "@/window/sidebar/sidebar-items";

const under = (pathname: string, url: string) => pathname === url || pathname.startsWith(`${url}/`);

/**
 * 看全部组织时的页面，相近的同在一块。左栏里首块的页面各占一项，其余每块一项，块内的页面在顶栏排成标签。
 * 选定一个组织后（organization-nav.ts）左栏逐项同位：第四项那里是侦察，这里是组织；“规则”那里是插件。
 */
export const CONSOLE_NAV: NavGroup[] = [
    {
        id: "work",
        items: [
            {
                id: "overview",
                title: "nav.overview",
                url: "/overview",
                icon: House,
                match: (pathname) => pathname === "/" || pathname === "/overview",
            },
            { id: "sessions", title: "nav.sessions", url: "/sessions", icon: MessageSquareText },
            { id: "findings", title: "nav.findings", url: "/findings", icon: ShieldAlert },
            {
                id: "organizations",
                title: "nav.organizations",
                short: "nav.short.organizations",
                url: "/organizations",
                icon: Building2,
            },
        ],
    },
    {
        id: "assets",
        title: "nav.group.assets",
        icon: Boxes,
        items: [
            { id: "networks", title: "nav.networks", url: "/networks", icon: Network },
            {
                id: "hosts",
                title: "nav.hosts",
                url: "/hosts",
                icon: HardDrive,
                match: (pathname) => under(pathname, "/hosts") || under(pathname, "/graph"),
            },
            { id: "assets", title: "nav.assets", url: "/assets", icon: Search },
            { id: "paths", title: "nav.paths", url: "/paths", icon: Route },
            { id: "resources", title: "nav.resources", url: "/resources", icon: KeyRound },
        ],
    },
    {
        id: "jobs",
        title: "nav.group.jobs",
        icon: Radar,
        items: [
            { id: "surveys", title: "nav.surveys", url: "/surveys", icon: Compass },
            { id: "probes", title: "nav.probes", url: "/probes", icon: Radar },
            { id: "exclusions", title: "nav.exclusions", url: "/exclusions", icon: SlidersHorizontal },
        ],
    },
    {
        id: "rules",
        title: "nav.group.rules",
        icon: Fingerprint,
        items: [
            {
                id: "fingerprints",
                title: "nav.fingerprints",
                url: "/fingerprints",
                icon: Fingerprint,
                pages: [
                    {
                        id: "fingerprint-intakes",
                        title: "nav.fingerprintIntakes",
                        url: "/fingerprints/intakes",
                        icon: Fingerprint,
                    },
                ],
            },
            { id: "probe-rules", title: "nav.probeRules", url: "/probe-rules", icon: ScanSearch },
            {
                id: "expkit",
                title: "nav.expkit",
                url: "/expkit",
                icon: FlaskConical,
                pages: [
                    { id: "expkit-intakes", title: "nav.expkitIntakes", url: "/expkit/intakes", icon: FlaskConical },
                ],
            },
        ],
    },
    {
        id: "infrastructure",
        title: "nav.group.infrastructure",
        short: "nav.short.infrastructure",
        icon: Server,
        items: [
            { id: "nodes", title: "nav.nodes", url: "/nodes", icon: Server },
            { id: "bridges", title: "nav.bridges", url: "/bridges", icon: Cable },
            { id: "browser-sessions", title: "nav.browsers", url: "/browser-sessions", icon: Globe },
            { id: "docker", title: "nav.docker", url: "/docker", icon: Container },
        ],
    },
    {
        id: "system",
        title: "nav.group.manage",
        icon: settingsItem.icon,
        items: [{ id: "usage", title: "nav.usage", url: "/usage", icon: BarChart3 }, settingsItem],
    },
];

/** 一块在左栏里的名称与图标，配上该范围内的页面。 */
export function navBlock(t: T, id: string, items: NavEntry[]): NavBlock {
    const group = CONSOLE_NAV.find((g) => g.id === id);
    return {
        id,
        label: group?.title && t(group.title),
        short: group?.short && t(group.short),
        icon: group?.icon,
        items,
    };
}

/** 控制台的全部一级页面；命令面板逐页列出，连同其子页面。 */
export const CONSOLE_PAGES: NavItem[] = CONSOLE_NAV.flatMap((group) => group.items);

/** 地址所在的一级页面；详情与子页面的地址归它。 */
export const consolePageOf = (pathname: string): NavItem | undefined =>
    CONSOLE_PAGES.find((page) => (page.match ? page.match(pathname) : under(pathname, page.url)));

/** 一级页面与地址相符的子页面。 */
export const subpageOf = (page: NavItem | undefined, pathname: string): NavItem | undefined =>
    page?.pages?.find((sub) => sub.url === pathname);
