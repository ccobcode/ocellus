import {
    BarChart3,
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
    MessageSquare,
    Network,
    Radar,
    Route,
    ScanSearch,
    ScrollText,
    Search,
    Server,
    ShieldAlert,
    SlidersHorizontal,
} from "lucide-react";
import { type NavGroup, type NavItem, settingsItem } from "@/window/sidebar/sidebar-items";

const under = (pathname: string, url: string) => pathname === url || pathname.startsWith(`${url}/`);

/** 左栏导航：每组同类页面只占一项（组内各页的链接排在标题行），在任何页面上都不变。 */
export const CONSOLE_NAV: NavGroup[] = [
    {
        id: 1,
        items: [
            {
                id: "overview",
                title: "nav.overview",
                url: "/overview",
                icon: House,
                match: (pathname) => pathname === "/" || pathname === "/overview",
            },
            { id: "organizations", title: "nav.organizations", url: "/organizations", icon: Building2 },
            { id: "sessions", title: "nav.sessions", url: "/sessions", icon: MessageSquare },
            { id: "findings", title: "nav.findings", url: "/findings", icon: ShieldAlert },
        ],
    },
    {
        id: 2,
        items: [
            {
                id: "inventory",
                title: "nav.group.assets",
                url: "/hosts",
                icon: HardDrive,
                match: (pathname) => under(pathname, "/graph"),
                sections: [
                    { id: "networks", title: "nav.networks", url: "/networks", icon: Network },
                    { id: "hosts", title: "nav.hosts", url: "/hosts", icon: HardDrive },
                    { id: "assets", title: "nav.assets", url: "/assets", icon: Search },
                    { id: "paths", title: "nav.paths", url: "/paths", icon: Route },
                    { id: "resources", title: "nav.resources", url: "/resources", icon: KeyRound },
                ],
            },
            {
                id: "jobs",
                title: "nav.group.jobs",
                url: "/surveys",
                icon: Radar,
                sections: [
                    { id: "surveys", title: "nav.surveys", url: "/surveys", icon: Compass },
                    { id: "probes", title: "nav.probes", url: "/probes", icon: Radar },
                    { id: "exclusions", title: "nav.exclusions", url: "/exclusions", icon: SlidersHorizontal },
                ],
            },
            {
                id: "rules",
                title: "nav.rules",
                url: "/fingerprints",
                icon: ScrollText,
                sections: [
                    { id: "fingerprints", title: "nav.fingerprints", url: "/fingerprints", icon: Fingerprint },
                    { id: "probe-rules", title: "nav.probeRules", url: "/probe-rules", icon: ScanSearch },
                    { id: "expkit", title: "nav.expkit", url: "/expkit", icon: FlaskConical },
                    {
                        id: "fingerprint-intakes",
                        title: "nav.fingerprintIntakes",
                        url: "/learning/fingerprints",
                        icon: Fingerprint,
                    },
                    { id: "expkit-intakes", title: "nav.expkitIntakes", url: "/learning/expkit", icon: FlaskConical },
                ],
            },
            {
                id: "infrastructure",
                title: "nav.infrastructure",
                url: "/nodes",
                icon: Server,
                sections: [
                    { id: "nodes", title: "nav.nodes", url: "/nodes", icon: Server },
                    { id: "bridges", title: "nav.bridges", url: "/bridges", icon: Cable },
                    { id: "browser-sessions", title: "nav.browsers", url: "/browser-sessions", icon: Globe },
                    { id: "docker", title: "nav.docker", url: "/docker", icon: Container },
                ],
            },
        ],
    },
    { id: 3, items: [{ id: "usage", title: "nav.usage", url: "/usage", icon: BarChart3 }, settingsItem] },
];

const ITEMS = CONSOLE_NAV.flatMap((group) => group.items);

/** 控制台的全部一级页面（合成项拆成各页），命令面板逐页列出。 */
export const CONSOLE_PAGES: NavItem[] = ITEMS.flatMap((item) => item.sections ?? [item]);

/** 地址所在的一级页面；详情地址归其列表页。 */
export const consolePageOf = (pathname: string): NavItem | undefined =>
    CONSOLE_PAGES.find((page) => (page.match ? page.match(pathname) : under(pathname, page.url)));

/** 页面所在的合成项；单独成项的页面返回 undefined。 */
export const consoleGroupOf = (pageID: string): (NavItem & { sections: NavItem[] }) | undefined =>
    ITEMS.find(
        (item): item is NavItem & { sections: NavItem[] } => item.sections?.some((page) => page.id === pageID) ?? false,
    );
