import {
    BarChart3,
    Building2,
    Cable,
    Compass,
    Container,
    Fingerprint,
    FlaskConical,
    Globe,
    GraduationCap,
    HardDrive,
    House,
    KeyRound,
    Network,
    MessageSquare,
    Radar,
    Route,
    ScanSearch,
    ScrollText,
    Search,
    Server,
    ShieldAlert,
    SlidersHorizontal,
} from "lucide-react";
import * as React from "react";
import { LogoMark } from "@ocellus/design";
import { type TKey, useT } from "@/i18n";
import { nodeNeedsAttention } from "@/ocellus/components/status";
import { useSessions } from "@/agent/lib/client";
import { type OverviewData, useFindingSummary, useActiveNodes } from "@/ocellus/lib/client";
import { NavUser, useWindowState, WindowStateProvider } from "@/ocellus/window";
import {
    FrameMotion,
    MainCard,
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarPanel,
    SidebarTitle,
    sidebarScroll,
} from "@/window";
import { NavMain } from "@/window/sidebar/nav-main";
import { type NavBadge, type NavGroup, settingsItem } from "@/window/sidebar/sidebar-items";

/** 控制台左侧导航分组 (组织左栏从中筛选同组同序项, 合成项以首项为入口并在页头展示分区标签). */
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
            { id: "findings", title: "nav.findings", url: "/findings", icon: ShieldAlert },
            { id: "usage", title: "nav.usage", url: "/usage", icon: BarChart3 },
            { id: "sessions", title: "nav.sessions", url: "/sessions", icon: MessageSquare, drill: true },
        ],
    },
    {
        id: 2,
        label: "nav.group.assets",
        items: [
            { id: "networks", title: "nav.networks", url: "/networks", icon: Network },
            { id: "hosts", title: "nav.hosts", url: "/hosts", icon: HardDrive },
            {
                id: "assets",
                title: "nav.assets",
                url: "/assets",
                icon: Search,
                sections: [
                    { id: "assets", title: "nav.assets", url: "/assets", icon: Search },
                    { id: "paths", title: "nav.paths", url: "/paths", icon: Route },
                ],
            },
            { id: "resources", title: "nav.resources", url: "/resources", icon: KeyRound },
        ],
    },
    {
        id: 3,
        label: "nav.group.jobs",
        items: [
            { id: "surveys", title: "nav.surveys", url: "/surveys", icon: Compass },
            { id: "probes", title: "nav.probes", url: "/probes", icon: Radar },
            {
                id: "rules",
                title: "nav.rules",
                url: "/exclusions",
                icon: ScrollText,
                sections: [
                    { id: "exclusions", title: "nav.exclusions", url: "/exclusions", icon: SlidersHorizontal },
                    { id: "fingerprints", title: "nav.fingerprints", url: "/fingerprints", icon: Fingerprint },
                    { id: "probe-rules", title: "nav.probeRules", url: "/probe-rules", icon: ScanSearch },
                    { id: "expkit", title: "nav.expkit", url: "/expkit", icon: FlaskConical },
                ],
            },
            {
                id: "learning",
                title: "nav.learning",
                url: "/learning/fingerprints",
                icon: GraduationCap,
                sections: [
                    {
                        id: "fingerprint-intakes",
                        title: "nav.fingerprintIntakes",
                        url: "/learning/fingerprints",
                        icon: Fingerprint,
                    },
                    { id: "expkit-intakes", title: "nav.expkitIntakes", url: "/learning/expkit", icon: FlaskConical },
                ],
            },
        ],
    },
    {
        id: 4,
        items: [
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
            settingsItem,
        ],
    },
];

/** 导航徽标映射 (按菜单与子分区 id 索引), 供左栏与页头分区标签读取. */
export const NavBadgesContext = React.createContext<Record<string, NavBadge | undefined>>({});

export function ConsoleLayout({
    overview,
    username,
    onLogout,
    detailKey,
    children,
}: {
    overview: OverviewData | null;
    username?: string;
    onLogout?: () => void;
    detailKey?: string | null;
    children: React.ReactNode;
}) {
    return (
        <WindowStateProvider username={username} onLogout={onLogout}>
            <ConsoleFrame overview={overview} detailKey={detailKey}>
                {children}
            </ConsoleFrame>
        </WindowStateProvider>
    );
}

/** 汇总左栏待处理, 运行中与异常状态徽标 (计数为 0 时省略). */
function useNavBadges(overview: OverviewData | null): Record<string, NavBadge | undefined> {
    const t = useT();
    const findings = useFindingSummary({});
    const nodes = useActiveNodes();
    // 独立会话外框 (非组织内) 的运行中顶层会话数
    const running = useSessions({ top_level: true, unlisted: true, status: ["running"], limit: 1 }).data?.total ?? 0;
    const badge = (count: number | undefined, tone: NavBadge["tone"], hint: TKey): NavBadge | undefined =>
        count ? { value: count, tone, hint: t(hint, { count }) } : undefined;
    const nodesAttention = nodes.items.filter(nodeNeedsAttention).length;
    // 在册节点超出一页时只统计到前一页, 徽标标成下限
    const nodesCapped = nodes.total > nodes.items.length;
    const intakes = (overview?.fingerprint_intakes_open ?? 0) + (overview?.expkit_intakes_open ?? 0);
    const docker: NavBadge | undefined =
        overview && !overview.docker_available
            ? { value: "!", tone: "danger", hint: t("nav.badge.docker") }
            : undefined;
    const nodesBadge = nodesCapped
        ? nodesAttention
            ? {
                  value: `${nodesAttention}+`,
                  tone: "warning" as const,
                  hint: t("nav.badge.nodesAtLeast", { count: nodesAttention, shown: nodes.items.length }),
              }
            : undefined
        : badge(nodesAttention, "warning", "nav.badge.nodes");
    const sessions = badge(running, "live", "nav.badge.sessions");
    return {
        sessions: sessions && { ...sessions, working: true },
        findings: badge(findings.data?.statuses.draft, "warning", "nav.badge.findings"),
        surveys: badge(overview?.surveys_active, "live", "nav.badge.surveys"),
        probes: badge(overview?.probes_active, "live", "nav.badge.probes"),
        learning: badge(intakes, "warning", "nav.badge.intakes"),
        "fingerprint-intakes": badge(overview?.fingerprint_intakes_open, "warning", "nav.badge.intakes"),
        "expkit-intakes": badge(overview?.expkit_intakes_open, "warning", "nav.badge.intakes"),
        infrastructure: docker ?? nodesBadge,
        nodes: nodesBadge,
        docker,
    };
}

function ConsoleFrame({
    overview,
    detailKey,
    children,
}: {
    overview: OverviewData | null;
    detailKey?: string | null;
    children: React.ReactNode;
}) {
    const t = useT();
    const { mobileNavOpen, setMobileNavOpen } = useWindowState();
    const badges = useNavBadges(overview);
    const navGroups = CONSOLE_NAV.map((group) => ({
        ...group,
        items: group.items.map((item) => ({ ...item, badge: badges[item.id] })),
    }));

    const renderSidebarHeader = (mobile: boolean) => (
        <SidebarHeader action={mobile ? <SidebarCloseButton onClick={() => setMobileNavOpen(false)} /> : undefined}>
            <span className="flex min-w-0 items-center gap-2 px-2.5">
                <LogoMark className="size-5 shrink-0 rounded-xs" />
                <SidebarTitle>{t("app.brand")}</SidebarTitle>
            </span>
        </SidebarHeader>
    );
    const renderSidebarBody = (mobile: boolean) => {
        const onNavigate = mobile ? () => setMobileNavOpen(false) : undefined;
        return (
            <>
                <div className={sidebarScroll}>
                    <NavMain groups={navGroups} onNavigate={onNavigate} />
                </div>
                <NavUser onNavigate={onNavigate} />
            </>
        );
    };

    return (
        <NavBadgesContext.Provider value={badges}>
            <FrameMotion name="ocellus">
                <div className="group/console app-bg relative flex h-dvh w-full overflow-clip [--sidebar-width:240px]">
                    <SidebarPanel header={renderSidebarHeader(false)}>{renderSidebarBody(false)}</SidebarPanel>
                    <SidebarDrawer
                        open={mobileNavOpen}
                        onClose={() => setMobileNavOpen(false)}
                        header={renderSidebarHeader(true)}
                    >
                        {renderSidebarBody(true)}
                    </SidebarDrawer>
                    <MainCard name={detailKey ? "ocellus-detail" : "ocellus"} page={detailKey ?? "pages"}>
                        {children}
                    </MainCard>
                </div>
            </FrameMotion>
        </NavBadgesContext.Provider>
    );
}
