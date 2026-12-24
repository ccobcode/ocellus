import { Menu, Moon, Search, Sun } from "lucide-react";
import * as React from "react";
import {
    Button,
    cn,
    listItem,
    LogoMark,
    navItem,
    navItemIdle,
    navItemOn,
    PageSections,
    setThemePref,
    THEME_PICKER_SHOWN,
    THEMES,
    useDark,
} from "@ocellus/design";
import { type TKey, useT } from "@/i18n";
import { KeyHint } from "@/keyboard";
import { sessionHref, workspaceIDOf } from "@/lib/console";
import { pluginHref } from "@/lib/plugin-address";
import type { Organization } from "@/lib/types";
import { Link, usePathname, useRouter } from "@/navigation";
import type { Crumb } from "@/ocellus/app/crumbs";
import { crumbsOf } from "@/ocellus/app/crumbs";
import { CONSOLE_NAV } from "@/ocellus/app/nav";
import type { OrganizationRoute } from "@/ocellus/app/places";
import { organizationHref, organizationRouteOf } from "@/ocellus/app/places";
import { OrganizationTabs, SettingsTabs, usePageSections, usePluginName } from "@/ocellus/app/section-tabs";
import { nodeNeedsAttention } from "@/ocellus/components/status";
import { usePluginPanes, useSessions } from "@/agent/lib/client";
import { type OverviewData, useFindingSummary, useActiveNodes } from "@/ocellus/lib/client";
import { type Account, NavUser } from "@/ocellus/window";
import {
    PageTitle,
    recall,
    remember,
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarPanel,
    SidebarTitle,
    sidebarScroll,
    useWorkspaceDetail,
    useWorkspaceNames,
    WorkspaceSelect,
} from "@/window";
import { openCommandPalette } from "@/window/command-palette";
import { NavMain } from "@/window/sidebar/nav-main";
import type { NavBadge, NavItem } from "@/window/sidebar/sidebar-items";

/** 左栏里直接列出的组织数；其余从组织页，面包屑与快速搜索进入。 */
const LISTED_ORGANIZATIONS = 8;
const RECENT_ORGANIZATIONS = "recent-organizations";

/** 左栏列出的组织：放得下就全列，否则取当前与最近进入的几个，不足的按目录补齐。次序始终是目录的，不随点击重排。 */
function useListedOrganizations(organizations: Organization[], current: number): Organization[] {
    const [recent, setRecent] = React.useState(() => {
        const ids = recall(RECENT_ORGANIZATIONS);
        return Array.isArray(ids) ? ids.filter((id): id is number => typeof id === "number") : [];
    });
    React.useEffect(() => {
        if (current)
            setRecent((ids) => [current, ...ids.filter((id) => id !== current)].slice(0, LISTED_ORGANIZATIONS));
    }, [current]);
    React.useEffect(() => remember(RECENT_ORGANIZATIONS, recent), [recent]);
    const known = new Set(organizations.map((o) => o.id));
    const wanted = [...new Set([current, ...recent, ...known])].filter((id) => known.has(id));
    const listed = new Set(wanted.slice(0, LISTED_ORGANIZATIONS));
    return organizations.filter((o) => listed.has(o.id));
}

/** 汇总左栏待处理，运行中与异常状态徽标（计数为 0 时省略）。 */
function useNavBadges(overview: OverviewData | null): Record<string, NavBadge | undefined> {
    const t = useT();
    const findings = useFindingSummary({});
    const nodes = useActiveNodes();
    // 独立会话（非组织内）的运行中顶层会话数
    const running = useSessions({ top_level: true, unlisted: true, status: ["running"], limit: 1 }).data?.total ?? 0;
    const badge = (count: number | undefined, tone: NavBadge["tone"], hint: TKey): NavBadge | undefined =>
        count ? { value: count, tone, hint: t(hint, { count }) } : undefined;
    const nodesAttention = nodes.items.filter(nodeNeedsAttention).length;
    // 在册节点超出一页时只统计到前一页，徽标标成下限
    const nodesCapped = nodes.total > nodes.items.length;
    const intakes = (overview?.fingerprint_intakes_open ?? 0) + (overview?.expkit_intakes_open ?? 0);
    const jobs = (overview?.surveys_active ?? 0) + (overview?.probes_active ?? 0);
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
        jobs: badge(jobs, "live", "nav.badge.jobs"),
        rules: badge(intakes, "warning", "nav.badge.intakes"),
        surveys: badge(overview?.surveys_active, "live", "nav.badge.surveys"),
        probes: badge(overview?.probes_active, "live", "nav.badge.probes"),
        "fingerprint-intakes": badge(overview?.fingerprint_intakes_open, "warning", "nav.badge.intakes"),
        "expkit-intakes": badge(overview?.expkit_intakes_open, "warning", "nav.badge.intakes"),
        infrastructure: docker ?? nodesBadge,
        nodes: nodesBadge,
        docker,
    };
}

/** 组织名单：挂在左栏“组织”之下，点名直达该组织。 */
function OrganizationLinks({
    organizations,
    total,
    current,
    onNavigate,
}: {
    organizations: Organization[];
    total: number;
    current: number;
    onNavigate?: () => void;
}) {
    const t = useT();
    const listed = useListedOrganizations(organizations, current);
    if (listed.length === 0) return null;
    return (
        <ul data-organization-links="" className="ml-4.5 flex flex-col gap-px border-l border-border py-0.5 pl-1.5">
            {listed.map((o) => (
                <li key={o.id}>
                    <Link
                        href={organizationHref(o.id)}
                        onClick={onNavigate}
                        title={o.name}
                        aria-current={o.id === current ? "page" : undefined}
                        className={cn(navItem, "h-7", o.id === current ? navItemOn : navItemIdle)}
                    >
                        <span className="truncate">{o.name}</span>
                    </Link>
                </li>
            ))}
            {total > listed.length ? (
                <li>
                    <Link
                        href="/organizations"
                        onClick={onNavigate}
                        className={cn(listItem, "h-7 text-xs text-subtle-foreground")}
                    >
                        {t("nav.organizations.all", { count: total })}
                    </Link>
                </li>
            ) : null}
        </ul>
    );
}

function Breadcrumb({ crumbs, onSwitch }: { crumbs: Crumb[]; onSwitch: (organizationID: number) => void }) {
    const t = useT();
    return (
        <nav aria-label={t("nav.breadcrumb")} data-breadcrumb="" className="min-w-0 flex-1">
            {/* 窄屏只留末两级：上一级可点回，当前页看得见名字 */}
            <ol className="flex min-w-0 items-center text-sm max-md:[&>li:not(:nth-last-child(-n+2))]:hidden">
                {crumbs.map((crumb, i) => {
                    const last = i === crumbs.length - 1;
                    return (
                        <li
                            key={crumb.href ?? crumb.label}
                            className={cn("flex min-w-0 items-center", last ? "shrink" : "max-w-48 shrink-0")}
                        >
                            {i > 0 ? (
                                <span
                                    aria-hidden
                                    className={cn("px-1.5 text-subtle-foreground", !last && "max-md:hidden")}
                                >
                                    /
                                </span>
                            ) : null}
                            {crumb.organization ? (
                                <WorkspaceSelect
                                    label={t("nav.organizations")}
                                    value={String(crumb.organization)}
                                    onChange={(id) => onSwitch(Number(id))}
                                    className={cn(
                                        "-mx-1.5 h-7 w-auto max-w-none min-w-0 gap-1 border-0 bg-transparent px-1.5 shadow-none hover:bg-fill",
                                        last ? "font-medium text-foreground" : "text-muted-foreground",
                                    )}
                                />
                            ) : last || !crumb.href ? (
                                <span
                                    aria-current={last ? "page" : undefined}
                                    title={crumb.label}
                                    className="truncate font-medium text-foreground"
                                >
                                    {crumb.label}
                                </span>
                            ) : (
                                <Link
                                    href={crumb.href}
                                    className="truncate rounded-xs text-muted-foreground transition-colors hover:text-foreground focus-ring"
                                >
                                    {crumb.label}
                                </Link>
                            )}
                        </li>
                    );
                })}
            </ol>
        </nav>
    );
}

function ThemeButton() {
    const t = useT();
    const dark = useDark();
    const next = THEMES.find((theme) => (theme.kind === "dark") !== dark);
    if (!THEME_PICKER_SHOWN || !next) return null;
    const label = t("theme.switch", { name: t(next.nameKey) });
    const Icon = dark ? Sun : Moon;
    return (
        <Button
            variant="ghost"
            size="icon-md"
            aria-label={label}
            title={label}
            onClick={() => setThemePref(next.id)}
            className="text-muted-foreground"
        >
            <Icon aria-hidden className="size-4" />
        </Button>
    );
}

/** 切换组织时停在同一个分区；记录与会话属于原组织，落到它们所在的列表。 */
function samePageIn(route: OrganizationRoute | null, id: number): string {
    if (route?.kind === "section") return organizationHref(id, route.tab);
    if (route?.kind === "detail") return organizationHref(id, route.section);
    if (route?.kind === "sessions") return sessionHref(0, id);
    if (route?.kind === "graph") return `${organizationHref(id)}/graph`;
    if (route?.kind === "plugin" && !route.route.node) return pluginHref(id, route.route.plugin, route.route.key);
    return organizationHref(id);
}

const APP = "Ocellus";

/** 控制台外框：左栏，顶栏与面包屑在每个页面上都一样，只有正文随地址变化；整页滚动，左栏与顶栏吸附在原处。 */
export function ConsoleLayout({
    overview,
    organizations,
    organizationTotal,
    account,
    children,
}: {
    overview: OverviewData | null;
    organizations: Organization[];
    organizationTotal: number;
    account: Account;
    children: React.ReactNode;
}) {
    const t = useT();
    const pathname = usePathname();
    const router = useRouter();
    const [navOpen, setNavOpen] = React.useState(false);
    const [title, setTitle] = React.useState("");
    const badges = useNavBadges(overview);
    const names = useWorkspaceNames();
    const current = workspaceIDOf(pathname);
    // 组织目录只读一页；当前组织不在其中时单独取来，左栏与面包屑照样认得它
    const here = useWorkspaceDetail(current).data;
    const directory = here && !organizations.some((o) => o.id === here.id) ? [...organizations, here] : organizations;
    const nameOf = (id: number) => names.get(id) ?? (here?.id === id ? here.name : undefined);
    const panes = usePluginPanes().data ?? [];
    const pluginName = usePluginName();
    const sections = usePageSections(pathname, badges);

    const route = organizationRouteOf(pathname);
    const tabs = route ? (
        <OrganizationTabs key={route.id} route={route} />
    ) : pathname.startsWith("/settings/") ? (
        <SettingsTabs pathname={pathname} />
    ) : null;
    const crumbs = crumbsOf(t, pathname, title, {
        organizationName: nameOf,
        plugins: { panes, name: pluginName },
    });
    const organization = route && route.kind !== "root" ? nameOf(route.id) : undefined;
    const documentTitle = [title || crumbs[crumbs.length - 1].label, organization, APP].filter(Boolean).join(" · ");
    React.useEffect(() => {
        document.title = documentTitle;
    }, [documentTitle]);
    React.useEffect(
        () => () => {
            document.title = APP;
        },
        [],
    );

    const groups = CONSOLE_NAV.map((group) => ({
        ...group,
        items: group.items.map((item) => ({ ...item, badge: badges[item.id] })),
    }));

    const header = (action?: React.ReactNode) => (
        <SidebarHeader action={action}>
            <Link href="/overview" className="flex min-w-0 items-center gap-2 rounded-md px-2.5 focus-ring">
                <LogoMark className="size-5 shrink-0 rounded-xs" />
                <SidebarTitle>{t("app.brand")}</SidebarTitle>
            </Link>
        </SidebarHeader>
    );
    const body = (onNavigate?: () => void) => (
        <>
            <div className={sidebarScroll}>
                <NavMain
                    label={t("nav.label")}
                    groups={groups}
                    near={current ? "organizations" : undefined}
                    under={(item: NavItem) =>
                        item.id === "organizations" ? (
                            <OrganizationLinks
                                organizations={directory}
                                total={organizationTotal}
                                current={current}
                                onNavigate={onNavigate}
                            />
                        ) : null
                    }
                    onNavigate={onNavigate}
                />
            </div>
            <NavUser account={account} onNavigate={onNavigate} />
        </>
    );

    return (
        <div
            data-console=""
            style={{ "--topbar": tabs ? "89px" : "49px" } as React.CSSProperties}
            className="flex min-h-dvh w-full [--page-h:calc(100dvh-var(--topbar))] [--right-width:320px] [--sidebar-width:240px]"
        >
            <SidebarPanel header={header()}>{body()}</SidebarPanel>
            <SidebarDrawer
                open={navOpen}
                onClose={() => setNavOpen(false)}
                header={header(<SidebarCloseButton onClick={() => setNavOpen(false)} />)}
            >
                {body(() => setNavOpen(false))}
            </SidebarDrawer>
            <div className="flex min-w-0 flex-1 flex-col">
                <div data-topbar="" className="sticky top-0 z-30 border-b border-border bg-background">
                    <div className="flex h-12 items-center gap-2 pr-3 pl-5 max-md:pl-2.5">
                        <Button
                            variant="ghost"
                            size="icon-md"
                            onClick={() => setNavOpen(true)}
                            aria-label={t("nav.open")}
                            className="shrink-0 text-muted-foreground md:hidden"
                        >
                            <Menu className="size-4" />
                        </Button>
                        <Breadcrumb crumbs={crumbs} onSwitch={(id) => router.push(samePageIn(route, id))} />
                        <button
                            type="button"
                            onClick={openCommandPalette}
                            className="hidden h-8 w-56 shrink-0 items-center gap-2 rounded-md border border-input px-2.5 text-sm text-subtle-foreground transition-colors hover:border-border-strong hover:text-foreground focus-ring lg:flex"
                        >
                            <Search aria-hidden className="size-3.5 shrink-0" />
                            <span className="min-w-0 flex-1 truncate text-left">{t("nav.quickSearch")}</span>
                            <KeyHint id="palette.toggle" className="text-2xs" />
                        </button>
                        <Button
                            variant="ghost"
                            size="icon-md"
                            onClick={openCommandPalette}
                            aria-label={t("nav.quickSearch")}
                            className="shrink-0 text-muted-foreground lg:hidden"
                        >
                            <Search className="size-4" />
                        </Button>
                        <ThemeButton />
                    </div>
                    {tabs}
                </div>
                <main data-main-surface="" className="flex min-w-0 flex-1 flex-col bg-background">
                    <PageTitle.Provider value={setTitle}>
                        <PageSections.Provider value={sections}>{children}</PageSections.Provider>
                    </PageTitle.Provider>
                </main>
            </div>
        </div>
    );
}
