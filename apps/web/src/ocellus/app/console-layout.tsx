import { Bell, Menu, Moon, Search, Sun } from "lucide-react";
import * as React from "react";
import { Button, cn, setThemePref, THEME_PICKER_SHOWN, THEMES, useDark } from "@ocellus/design";
import { type TKey, useT } from "@/i18n";
import { KeyHint } from "@/keyboard";
import { workspaceIDOf } from "@/lib/console";
import { Link, usePathname } from "@/navigation";
import type { Crumb } from "@/ocellus/app/crumbs";
import { crumbsOf } from "@/ocellus/app/crumbs";
import { CONSOLE_NAV, consolePageOf, navBlock, subpageOf } from "@/ocellus/app/nav";
import { useOrganizationNav } from "@/ocellus/app/organization-nav";
import { organizationRouteOf } from "@/ocellus/app/places";
import { ScopeMark, ScopeSwitcher } from "@/ocellus/app/scope-switcher";
import { BlockTabs, RuleTabs, SettingsTabs, usePluginName } from "@/ocellus/app/section-tabs";
import { nodeNeedsAttention } from "@/ocellus/components/status";
import { usePluginPanes, useSessions } from "@/agent/lib/client";
import { type OverviewData, useFindingSummary, useActiveNodes } from "@/ocellus/lib/client";
import { type Account, NavUser } from "@/ocellus/components/nav-user";
import {
    type PageParent,
    PageTitle,
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarPanel,
    sidebarScroll,
    useWorkspaceDetail,
    useWorkspaceNames,
} from "@/window";
import { openCommandPalette } from "@/window/command-palette";
import { NavMain } from "@/window/sidebar/nav-main";
import { NavRail } from "@/window/sidebar/nav-rail";
import type { NavBadge } from "@/window/sidebar/sidebar-items";

/** 汇总各页待处理，运行中与异常状态徽标（计数为 0 时省略）。 */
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
    return {
        sessions: badge(running, "live", "nav.badge.sessions"),
        findings: badge(findings.data?.statuses.draft, "warning", "nav.badge.findings"),
        surveys: badge(overview?.surveys_active, "live", "nav.badge.surveys"),
        probes: badge(overview?.probes_active, "live", "nav.badge.probes"),
        fingerprints: badge(overview?.fingerprint_intakes_open, "warning", "nav.badge.intakes"),
        expkit: badge(overview?.expkit_intakes_open, "warning", "nav.badge.intakes"),
        nodes: nodesBadge,
        docker,
    };
}

function Breadcrumb({ crumbs, className }: { crumbs: Crumb[]; className?: string }) {
    const t = useT();
    return (
        <nav aria-label={t("nav.breadcrumb")} data-breadcrumb="" className={cn("min-w-0 flex-1", className)}>
            {/* 窄屏只留末两级：上一级可点回，当前页看得见名字 */}
            <ol className="flex min-w-0 items-center text-sm max-md:[&>li:not(:nth-last-child(-n+2))]:hidden">
                {crumbs.map((crumb, i) => {
                    const last = i === crumbs.length - 1;
                    return (
                        <li
                            key={crumb.scope ? "scope" : (crumb.href ?? crumb.label)}
                            className={cn(
                                "flex min-w-0 items-center",
                                last ? "shrink" : "max-w-48 shrink-0",
                                crumb.scope && "md:hidden",
                            )}
                        >
                            {i > 0 ? (
                                <span
                                    aria-hidden
                                    className={cn(
                                        "px-1.5 text-subtle-foreground",
                                        !last && "max-md:hidden",
                                        crumbs[i - 1].scope && "md:hidden",
                                    )}
                                >
                                    /
                                </span>
                            ) : null}
                            {last || !crumb.href ? (
                                <span
                                    aria-current={last ? "page" : undefined}
                                    title={crumb.label}
                                    className="truncate text-foreground"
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

const APP = "Ocellus";

/** 只在全部组织里有的页面，故障在前；它们的待处理与故障在组织内另行提示。 */
const PLATFORM_PAGES = ["docker", "nodes", "fingerprints", "expkit"];

/**
 * 控制台外框。宽屏：窄栏与窗口同底，正文是浮在上面的一张圆角纸；顶栏先写范围（全部组织或一个组织），再写位置：
 * 列表页列出同一块的各页（标签），记录页写路径（面包屑）。窄屏：左栏收进抽屉，顶栏只有面包屑。
 * 整页滚动，左栏与顶栏吸附在原处，纸的四边由最上层的一道边框遮住，正文从它下面滚过。
 */
export function ConsoleLayout({
    overview,
    account,
    children,
}: {
    overview: OverviewData | null;
    account: Account;
    children: React.ReactNode;
}) {
    const t = useT();
    const pathname = usePathname();
    const [navOpen, setNavOpen] = React.useState(false);
    const [{ title, parent }, setPage] = React.useState<{ title: string; parent?: PageParent }>({ title: "" });
    const report = React.useCallback((title: string, parent?: PageParent) => setPage({ title, parent }), []);
    const badges = useNavBadges(overview);
    const names = useWorkspaceNames();
    const current = workspaceIDOf(pathname);
    // 组织目录只读一页；当前组织不在其中时单独取来，顶栏与标题照样写出它的名字
    const here = useWorkspaceDetail(current).data;
    const nameOf = (id: number) => names.get(id) ?? (here?.id === id ? here.name : undefined);
    const panes = usePluginPanes().data ?? [];
    const pluginName = usePluginName();

    const route = organizationRouteOf(pathname);
    const consolePage = consolePageOf(pathname);
    // 规则与录入两页带标签行，单条规则的详情页不带
    const shown = subpageOf(consolePage, pathname) ?? consolePage;
    const tabs = pathname.startsWith("/settings/") ? (
        <SettingsTabs pathname={pathname} />
    ) : consolePage?.pages && shown?.url === pathname ? (
        <RuleTabs page={consolePage} current={shown.id} badge={badges[consolePage.id]} />
    ) : null;
    const crumbs = crumbsOf(t, pathname, title, {
        organizationName: nameOf,
        plugins: { panes, name: pluginName },
        parent,
    });
    // 组织的概览以组织名为题
    const page = route?.kind === "root" ? undefined : title || crumbs[crumbs.length - 1].label;
    const documentTitle = [page, route && (nameOf(route.id) ?? `#${route.id}`), APP].filter(Boolean).join(" · ");
    React.useEffect(() => {
        document.title = documentTitle;
    }, [documentTitle]);
    React.useEffect(
        () => () => {
            document.title = APP;
        },
        [],
    );

    const organization = useOrganizationNav(route, parent);
    const everywhere = CONSOLE_NAV.map((group) =>
        navBlock(
            t,
            group.id,
            group.items.map(({ id, title, short, url, icon }) => ({
                id,
                label: t(title),
                short: short && t(short),
                url,
                icon,
                badge: badges[id],
            })),
        ),
    );
    // 组织内没有这几页，有事时在最后补一块，点开回到全部组织
    const pages = everywhere.flatMap((b) => b.items);
    const pending = PLATFORM_PAGES.flatMap((id) => pages.filter((page) => page.id === id && page.badge));
    const { blocks, current: lit } = route
        ? {
              blocks: pending.length
                  ? [
                        ...organization.blocks,
                        {
                            id: "pending",
                            label: t("nav.group.pending"),
                            short: t("nav.short.pending"),
                            icon: Bell,
                            foot: true,
                            items: pending,
                        },
                    ]
                  : organization.blocks,
              current: organization.current,
          }
        : { blocks: everywhere, current: consolePage?.id };
    const navLabel = t(route ? "organization.tabs" : "nav.label");
    const block = blocks.find((b) => b.items.some((item) => item.id === lit));
    // 在一条记录里，不是块内的某一页（或它的子页面）自己
    const inside =
        !tabs && !block?.items.some((item) => item.url === pathname) && crumbs.filter((c) => !c.scope).length > 1;
    const scope = { id: route?.id ?? 0, name: route ? nameOf(route.id) : undefined };

    const close = () => setNavOpen(false);

    return (
        <div
            className={cn(
                "app-bg flex min-h-dvh w-full [--page-h:calc(100dvh-var(--topbar)-var(--sheet))] [--sheet:0px] [--sidebar-width:76px] md:[--sheet:8px]",
                tabs ? "[--topbar:89px] md:[--topbar:101px]" : "[--topbar:49px] md:[--topbar:61px]",
            )}
        >
            <SidebarPanel>
                <ScopeMark {...scope} />
                <NavRail label={navLabel} blocks={blocks} current={lit} />
                <NavUser account={account} rail />
            </SidebarPanel>
            <SidebarDrawer
                open={navOpen}
                onClose={close}
                header={
                    <SidebarHeader action={<SidebarCloseButton onClick={close} />}>
                        <ScopeSwitcher {...scope} variant="row" onNavigate={close} />
                    </SidebarHeader>
                }
            >
                <div className={sidebarScroll}>
                    <NavMain label={navLabel} blocks={blocks} current={lit} onNavigate={close} />
                </div>
                <NavUser account={account} onNavigate={close} />
            </SidebarDrawer>
            <div className="flex min-w-0 flex-1 flex-col md:py-(--sheet) md:pr-(--sheet)">
                <div data-topbar="" className="sticky top-(--sheet) z-30 border-b border-border bg-background">
                    <div
                        className={cn(
                            "flex h-12 items-center gap-2 pr-3 pl-5 max-md:pl-2.5 md:h-13",
                            tabs && "md:border-b md:border-border-subtle",
                        )}
                    >
                        <Button
                            variant="ghost"
                            size="icon-md"
                            onClick={() => setNavOpen(true)}
                            aria-label={t("nav.open")}
                            className="shrink-0 text-muted-foreground md:hidden"
                        >
                            <Menu className="size-4" />
                        </Button>
                        <div className="hidden min-w-0 shrink-0 md:flex">
                            <ScopeSwitcher {...scope} variant="name" />
                        </div>
                        <Breadcrumb crumbs={crumbs} className={cn(!inside && "md:hidden")} />
                        {inside ? null : (
                            <div className="hidden h-full min-w-0 flex-1 pl-2 md:block">
                                {block?.label && lit && block.items.length > 1 ? (
                                    <BlockTabs block={block} current={lit} />
                                ) : null}
                            </div>
                        )}
                        <button
                            type="button"
                            onClick={openCommandPalette}
                            className="hidden h-8 w-56 shrink-0 items-center gap-2 rounded-md border border-input px-2.5 text-sm text-subtle-foreground transition-colors hover:text-foreground focus-ring lg:flex"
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
                    <PageTitle.Provider value={report}>{children}</PageTitle.Provider>
                </main>
            </div>
            <div
                aria-hidden
                className="pointer-events-none fixed inset-y-0 right-0 left-(--sidebar-width) z-30 hidden overflow-hidden md:block"
            >
                <div className="absolute inset-y-(--sheet) right-(--sheet) left-0 rounded-[14px] shadow-[0_0_0_100vmax_var(--app-bg)]" />
            </div>
        </div>
    );
}
