import type { T } from "@/i18n";
import { sessionHref, sessionsFrameOf } from "@/lib/console";
import { pluginHref } from "@/lib/plugin-address";
import { consolePageOf } from "@/ocellus/app/nav";
import { detailOf, graphOf, organizationHref, organizationRouteOf, recordLabel } from "@/ocellus/app/places";
import { organizationSectionLabel } from "@/ocellus/app/section-tabs";
import { navText, settingsPageOf } from "@/window/sidebar/sidebar-items";

export interface Crumb {
    label: string;
    href?: string;
    /** 组织名：点开切换到其他组织的同一页。 */
    organization?: number;
}

interface PluginNames {
    panes: { plugin: string; key: string; label: string }[];
    name: (plugin: string) => string;
}

/** 地址对应的面包屑；title 是页面加载后回报的标题，用于没有短编号的记录（会话，插件条目）。 */
export function crumbsOf(
    t: T,
    pathname: string,
    title: string,
    {
        organizationName,
        plugins,
    }: {
        organizationName: (id: number) => string | undefined;
        plugins: PluginNames;
    },
): Crumb[] {
    const missing = [{ label: t("page.missing.title") }];
    const route = organizationRouteOf(pathname);
    if (route) {
        const { id } = route;
        const crumbs: Crumb[] = [
            { label: t("nav.organizations"), href: "/organizations" },
            { label: organizationName(id) ?? `#${id}`, href: organizationHref(id), organization: id },
        ];
        if (route.kind === "missing") return [...crumbs, ...missing];
        if (route.kind === "section") return [...crumbs, { label: organizationSectionLabel(t, route.tab) }];
        if (route.kind === "graph") return [...crumbs, { label: t("graph.title") }];
        if (route.kind === "detail")
            return [
                ...crumbs,
                { label: organizationSectionLabel(t, route.section), href: organizationHref(id, route.section) },
                { label: recordLabel(route.detail) },
            ];
        if (route.kind === "sessions")
            return [
                ...crumbs,
                { label: t("nav.sessions"), href: sessionHref(0, id) },
                ...(route.session ? [{ label: title || `#${route.session}` }] : []),
            ];
        if (route.kind === "plugin") {
            const { plugin, key, node } = route.route;
            const own = plugins.panes.filter((pane) => pane.plugin === plugin);
            const pane = own.find((p) => p.key === key);
            return [
                ...crumbs,
                { label: plugins.name(plugin), ...(own[0] ? { href: pluginHref(id, plugin, own[0].key) } : {}) },
                { label: node ? title || node : (pane?.label ?? key) },
            ];
        }
        return crumbs;
    }
    const sessions = sessionsFrameOf(pathname);
    if (sessions)
        return [
            { label: t("nav.sessions"), href: sessionHref(0) },
            ...(sessions.sessionID ? [{ label: title || `#${sessions.sessionID}` }] : []),
        ];
    if (graphOf(pathname)) return [{ label: t("graph.title") }];
    const page = consolePageOf(pathname);
    if (!page) return missing;
    if (page.id === "settings") {
        const section = settingsPageOf(pathname);
        return [{ label: navText(page, t), href: page.url }, ...(section ? [{ label: navText(section, t) }] : [])];
    }
    const detail = detailOf(pathname);
    if (detail) return [{ label: navText(page, t), href: page.url }, { label: recordLabel(detail) }];
    return pathname === page.url || pathname === "/" ? [{ label: navText(page, t) }] : missing;
}
