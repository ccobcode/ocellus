import type { T } from "@/i18n";
import { sessionHref, sessionsFrameOf } from "@/lib/console";
import { pluginHref } from "@/lib/plugin-address";
import { consolePageOf, subpageOf } from "@/ocellus/app/nav";
import { detailOf, graphOf, organizationHref, organizationRouteOf, recordLabel } from "@/ocellus/app/places";
import { organizationSectionLabel } from "@/ocellus/app/section-tabs";
import type { PageParent } from "@/window";
import { settingsPageOf } from "@/window/sidebar/sidebar-items";

export interface Crumb {
    label: string;
    href?: string;
    /** 所在的组织：宽屏的顶栏已在最左写明，只在窄屏显示。 */
    scope?: boolean;
}

interface PluginNames {
    panes: { plugin: string; key: string; label: string }[];
    name: (plugin: string) => string;
}

/** 地址在当前范围内的面包屑，组织内外写法相同；title 是页面加载后回报的标题，即末级记录的名称；加载之前与记录不存在时写编号。 */
export function crumbsOf(
    t: T,
    pathname: string,
    title: string,
    {
        organizationName,
        plugins,
        parent,
    }: {
        organizationName: (id: number) => string | undefined;
        plugins: PluginNames;
        /** 页面自报的上一级，见 usePageTitle。 */
        parent?: PageParent;
    },
): Crumb[] {
    const missing = [{ label: t("page.missing.title") }];
    const route = organizationRouteOf(pathname);
    if (route) {
        const { id } = route;
        const crumbs: Crumb[] = [{ label: organizationName(id) ?? `#${id}`, href: organizationHref(id), scope: true }];
        if (route.kind === "missing") return [...crumbs, ...missing];
        if (route.kind === "section") return [...crumbs, { label: organizationSectionLabel(t, route.tab) }];
        if (route.kind === "graph")
            return [
                ...crumbs,
                { label: organizationSectionLabel(t, "hosts"), href: organizationHref(id, "hosts") },
                { label: t("graph.title") },
            ];
        if (route.kind === "detail")
            return [
                ...crumbs,
                { label: organizationSectionLabel(t, route.section), href: organizationHref(id, route.section) },
                { label: title || recordLabel(route.detail) },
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
                parent
                    ? { label: t("nav.overview"), href: organizationHref(id) }
                    : { label: plugins.name(plugin), ...(own[0] ? { href: pluginHref(id, plugin, own[0].key) } : {}) },
                { label: node ? title || node : (pane?.label ?? key) },
            ];
        }
        return [...crumbs, { label: t("nav.overview") }];
    }
    const sessions = sessionsFrameOf(pathname);
    if (sessions)
        return [
            { label: t("nav.sessions"), href: sessionHref(0) },
            ...(sessions.sessionID ? [{ label: title || `#${sessions.sessionID}` }] : []),
        ];
    if (graphOf(pathname)) return [{ label: t("nav.hosts"), href: "/hosts" }, { label: t("graph.title") }];
    const page = consolePageOf(pathname);
    if (!page) return missing;
    if (page.id === "settings") {
        const section = settingsPageOf(pathname);
        return [{ label: t(page.title), href: page.url }, ...(section ? [{ label: t(section.title) }] : [])];
    }
    if (subpageOf(page, pathname)) return [{ label: t(page.title), href: page.url }, { label: t("nav.tab.intakes") }];
    const detail = detailOf(pathname);
    if (detail) return [{ label: t(page.title), href: page.url }, { label: title || recordLabel(detail) }];
    return pathname === page.url || pathname === "/" ? [{ label: t(page.title) }] : missing;
}
