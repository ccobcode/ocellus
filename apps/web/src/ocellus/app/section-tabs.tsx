import { SectionTabs } from "@ocellus/design";
import { type LucideIcon, Settings, Telescope } from "lucide-react";
import type * as React from "react";
import { usePluginPanes, usePlugins, useSessions } from "@/agent/lib/client";
import { type T, useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import { pluginHref } from "@/lib/plugin-address";
import { useFindingSummary, useOrganizationActivity } from "@/ocellus/lib/client";
import { CONSOLE_PAGES, consoleGroupOf, consolePageOf } from "@/ocellus/app/nav";
import {
    ORGANIZATION_GROUPS,
    organizationGroupOf,
    type OrganizationRoute,
    organizationRouteOf,
    type OrganizationSection,
    organizationHref,
} from "@/ocellus/app/places";
import { type NavBadge, type NavItem, navText, settingsPageOf, settingsSections } from "@/window/sidebar/sidebar-items";

const PAGES = new Map(CONSOLE_PAGES.map((page) => [page.id, page]));

const GROUP_LABEL = {
    inventory: "nav.group.assets",
    jobs: "organization.tab.recon",
    infrastructure: "nav.infrastructure",
} as const;

export function organizationSectionLabel(t: T, section: OrganizationSection): string {
    if (section === "recon" || section === "settings") return t(`organization.tab.${section}`);
    const page = PAGES.get(section);
    return page ? navText(page, t) : section;
}

export function organizationSectionIcon(section: OrganizationSection): LucideIcon {
    if (section === "recon") return Telescope;
    if (section === "settings") return Settings;
    return PAGES.get(section)?.icon ?? Settings;
}

const settingsGroupOf = (pathname: string) => {
    const page = settingsPageOf(pathname);
    return page && settingsSections.find((group) => group.items.includes(page));
};

/** 当前地址的同组页面链接，页头以它为标题；记录页，会话页与单独成项的页面没有。 */
export function usePageSections(pathname: string, badges: Record<string, NavBadge | undefined>): React.ReactNode {
    const t = useT();
    const panes = usePluginPanes().data ?? [];
    const pluginName = usePluginName();
    const pageTabs = (items: NavItem[]) =>
        items.map((page) => ({ key: page.id, href: page.url, label: navText(page, t), badge: badges[page.id] }));

    const route = organizationRouteOf(pathname);
    if (route?.kind === "section") {
        const group = organizationGroupOf(route.tab);
        if (!group) return null;
        return (
            <SectionTabs
                label={t(GROUP_LABEL[group])}
                current={route.tab}
                tabs={ORGANIZATION_GROUPS[group].map((section) => ({
                    key: section,
                    href: organizationHref(route.id, section),
                    label: organizationSectionLabel(t, section),
                }))}
            />
        );
    }
    if (route?.kind === "plugin" && !route.route.node) {
        const { plugin, key } = route.route;
        const own = panes.filter((pane) => pane.plugin === plugin);
        if (own.length < 2) return null;
        return (
            <SectionTabs
                label={pluginName(plugin)}
                current={key}
                tabs={own.map((p) => ({ key: p.key, href: pluginHref(route.id, plugin, p.key), label: p.label }))}
            />
        );
    }
    if (route) return null;
    const settings = settingsGroupOf(pathname);
    if (settings)
        return (
            <SectionTabs
                label={t(settings.label)}
                current={settingsPageOf(pathname)?.id ?? ""}
                tabs={pageTabs(settings.items)}
            />
        );
    const page = consolePageOf(pathname);
    const group = page && pathname === page.url ? consoleGroupOf(page.id) : undefined;
    return group && page ? (
        <SectionTabs label={navText(group, t)} current={page.id} tabs={pageTabs(group.sections)} />
    ) : null;
}

export function usePluginName(): (id: string) => string {
    const plugins = usePlugins().data;
    return (id) => plugins?.find((p) => p.id === id)?.name ?? id;
}

const tabOfSection = (section: OrganizationSection) => organizationGroupOf(section) ?? section;

/** 当前地址所在的组织标签；记录页停在它的列表所在的标签上。 */
function organizationTabOf(route: OrganizationRoute): string {
    if (route.kind === "root") return "overview";
    if (route.kind === "sessions") return "sessions";
    if (route.kind === "section") return tabOfSection(route.tab);
    if (route.kind === "detail") return tabOfSection(route.section);
    if (route.kind === "graph") return "inventory";
    if (route.kind === "plugin") return `plugin:${route.route.plugin}`;
    return "";
}

/** 组织页的标签行：每个标签都是链接，在该组织的任何页面上都不变。 */
export function OrganizationTabs({ route }: { route: OrganizationRoute }) {
    const t = useT();
    const { id } = route;
    const panes = usePluginPanes().data ?? [];
    const pluginName = usePluginName();
    // 会话数与会话页列表里“会话”一组同口径：团队派生的会话不计
    const sessions = useSessions({ top_level: true, workspace_id: id, origin: "user", limit: 1 }).data?.total ?? 0;
    const running = useSessions({ top_level: true, workspace_id: id, status: ["running"], limit: 1 }).data?.total ?? 0;
    const open = Object.values(useFindingSummary({ organizationID: id }).data?.open ?? {}).reduce<number>(
        (sum, n) => sum + (n ?? 0),
        0,
    );
    const jobs = useOrganizationActivity().data?.find((a) => a.organization_id === id)?.running_jobs ?? 0;
    const section = (key: OrganizationSection, label = organizationSectionLabel(t, key)) => ({
        key: tabOfSection(key),
        href: organizationHref(id, key),
        label,
    });
    return (
        <SectionTabs
            bar
            label={t("organization.tabs")}
            current={organizationTabOf(route)}
            tabs={[
                { key: "overview", href: organizationHref(id), label: t("nav.overview") },
                {
                    key: "sessions",
                    href: sessionHref(0, id),
                    label: t("nav.sessions"),
                    count: { value: sessions, hint: t("organization.tab.sessions.count", { count: sessions }) },
                    live: running ? t("nav.badge.sessions", { count: running }) : undefined,
                },
                {
                    ...section("findings"),
                    count: { value: open, hint: t("organization.tab.findings.count", { count: open }) },
                },
                section("hosts", t(GROUP_LABEL.inventory)),
                {
                    ...section("recon"),
                    live: jobs ? t("organization.tab.recon.running", { count: jobs }) : undefined,
                },
                section("bridges", t(GROUP_LABEL.infrastructure)),
                section("usage"),
                ...panes
                    .filter((pane, i) => panes.findIndex((p) => p.plugin === pane.plugin) === i)
                    .map((pane) => ({
                        key: `plugin:${pane.plugin}`,
                        href: pluginHref(id, pane.plugin, pane.key),
                        label: pluginName(pane.plugin),
                    })),
                section("settings"),
            ]}
        />
    );
}

/** 设置页的标签行：每个标签打开该组的第一页。 */
export function SettingsTabs({ pathname }: { pathname: string }) {
    const t = useT();
    return (
        <SectionTabs
            bar
            label={t("nav.settings")}
            current={String(settingsGroupOf(pathname)?.id ?? "")}
            tabs={settingsSections.map((group) => ({
                key: String(group.id),
                href: group.items[0].url,
                label: t(group.label),
            }))}
        />
    );
}
