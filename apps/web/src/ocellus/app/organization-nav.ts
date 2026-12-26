import { House, MessageSquareText } from "lucide-react";
import { paneIcon } from "@/agent";
import { usePluginPanes, useSessions } from "@/agent/lib/client";
import { useEnsurePlugins } from "@/agent/plugin-port";
import { useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import { pluginHref } from "@/lib/plugin-address";
import { navBlock } from "@/ocellus/app/nav";
import {
    ORGANIZATION_GROUPS,
    organizationHref,
    type OrganizationRoute,
    type OrganizationSection,
} from "@/ocellus/app/places";
import { organizationSectionIcon, organizationSectionLabel, usePluginName } from "@/ocellus/app/section-tabs";
import { useFindingSummary, useOrganizationActivity } from "@/ocellus/lib/client";
import type { PageParent } from "@/window";
import type { NavBlock, NavEntry } from "@/window/sidebar/sidebar-items";

const paneID = (plugin: string, key: string) => `plugin:${plugin}:${key}`;

/** 当前地址所属的一项；记录页归它的列表，资产 Graph 归主机，插件条目归它自报的上一级，没有时归该插件的第一个分区。 */
function currentOf(
    route: OrganizationRoute,
    panes: { plugin: string; key: string }[],
    parent?: PageParent,
): string | undefined {
    switch (route.kind) {
        case "root":
            return "overview";
        case "sessions":
            return "sessions";
        case "section":
            return route.tab;
        case "detail":
            return route.section;
        case "graph":
            return "hosts";
        case "plugin": {
            if (parent) return parent;
            const own = panes.filter((pane) => pane.plugin === route.route.plugin);
            const pane = own.find((p) => p.key === route.route.key) ?? own[0];
            return pane && paneID(pane.plugin, pane.key);
        }
        case "missing":
            return undefined;
    }
}

/** 一个组织的页面与当前页，id 为 0 时为空；分块，次序，名称与图标沿用 CONSOLE_NAV，切换范围时左栏各项不挪动。 */
export function useOrganizationNav(
    route: OrganizationRoute | null,
    parent?: PageParent,
): { blocks: NavBlock[]; current?: string } {
    const t = useT();
    const pluginName = usePluginName();
    const id = route?.id ?? 0;
    const panes = usePluginPanes().data ?? [];
    const plugins = [...new Set(panes.map((pane) => pane.plugin))];
    // 分区的图标在插件的前端模块里
    useEnsurePlugins(plugins);
    // 会话数与会话页列表里“会话”一组同口径：团队派生的会话不计
    const own = { top_level: true, workspace_id: id, limit: 1 };
    const sessions = useSessions(id ? { ...own, origin: "user" } : null).data?.total ?? 0;
    const running = useSessions(id ? { ...own, status: ["running"] } : null).data?.total ?? 0;
    const open = Object.values(useFindingSummary({ organizationID: id }).data?.open ?? {}).reduce<number>(
        (sum, n) => sum + (n ?? 0),
        0,
    );
    const jobs = useOrganizationActivity().data?.find((a) => a.organization_id === id)?.running_jobs ?? 0;
    if (!route) return { blocks: [] };
    const section = (key: OrganizationSection, more?: Partial<NavEntry>): NavEntry => ({
        id: key,
        label: organizationSectionLabel(t, key),
        url: organizationHref(id, key),
        icon: organizationSectionIcon(key),
        ...more,
    });
    const blocks: NavBlock[] = [
        navBlock(t, "work", [
            { id: "overview", label: t("nav.overview"), url: organizationHref(id), icon: House },
            {
                id: "sessions",
                label: t("nav.sessions"),
                url: sessionHref(0, id),
                icon: MessageSquareText,
                count: { value: sessions, hint: t("organization.tab.sessions.count", { count: sessions }) },
                live: running ? t("nav.badge.sessions", { count: running }) : undefined,
            },
            section("findings", {
                count: { value: open, hint: t("organization.tab.findings.count", { count: open }) },
            }),
            section("recon", {
                live: jobs ? t("organization.tab.recon.running", { count: jobs }) : undefined,
            }),
        ]),
        navBlock(
            t,
            "assets",
            ORGANIZATION_GROUPS.inventory.map((key) => section(key)),
        ),
        navBlock(
            t,
            "jobs",
            ORGANIZATION_GROUPS.jobs.map((key) => section(key)),
        ),
        ...plugins.map((plugin) => {
            const items = panes
                .filter((pane) => pane.plugin === plugin)
                .map((pane) => ({
                    id: paneID(plugin, pane.key),
                    label: pane.label,
                    url: pluginHref(id, plugin, pane.key),
                    icon: paneIcon(pane),
                }));
            return { id: `plugin:${plugin}`, label: pluginName(plugin), icon: items[0].icon, items };
        }),
        navBlock(
            t,
            "infrastructure",
            ORGANIZATION_GROUPS.infrastructure.map((key) => section(key)),
        ),
        navBlock(t, "system", [section("usage"), section("settings", { label: t("nav.organizationSettings") })]),
    ];
    return { blocks, current: currentOf(route, panes, parent) };
}
