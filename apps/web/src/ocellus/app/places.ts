import { sessionsFrameOf, workspaceIDOf } from "@/lib/console";
import type { Place } from "@/navigation";
import { normalizeSettingsSection } from "@/ocellus/app/pages/workspace";
import { inSettings } from "@/window/settings-layer";

/** 组织左栏分区表, 沿用 CONSOLE_NAV 的分组与次序, 仅保留组织相关项与组织专属分区. */
export const ORGANIZATION_TOP_SECTIONS = ["findings", "usage"] as const;
export const ORGANIZATION_ASSET_SECTIONS = ["networks", "hosts", "assets", "paths", "resources"] as const;
export const ORGANIZATION_JOB_SECTIONS = ["recon", "surveys", "probes", "exclusions"] as const;
export const ORGANIZATION_INFRASTRUCTURE_SECTIONS = ["bridges", "browser-sessions", "settings"] as const;
export const ORGANIZATION_OWN_SECTIONS = ["recon", "settings"] as const;
export const ORGANIZATION_SECTIONS = [
    ...ORGANIZATION_TOP_SECTIONS,
    ...ORGANIZATION_ASSET_SECTIONS,
    ...ORGANIZATION_JOB_SECTIONS,
    ...ORGANIZATION_INFRASTRUCTURE_SECTIONS,
] as const;
export type OrganizationSection = (typeof ORGANIZATION_SECTIONS)[number];

export const ORGANIZATION_TABS = ["overview", ...ORGANIZATION_SECTIONS] as const;
export type OrganizationTab = (typeof ORGANIZATION_TABS)[number];

export const organizationHref = (organizationID: number, tab: OrganizationTab = "overview") =>
    tab === "overview" ? `/organizations/${organizationID}` : `/organizations/${organizationID}/${tab}`;

/** 将全局路径挂至组织前缀下; organizationID 为空或 0 时原样返回. */
export const withinOrganization = (organizationID: number | undefined, href: string) =>
    organizationID ? `/organizations/${organizationID}${href}` : href;

/** 生成资产 Graph 地址; 根节点 (all:0 或当前组织) 映射至 /graph. */
export function graphHref(organizationID: number | undefined, node: string) {
    const [kind, id] = node.split(":");
    const root = kind === "all" || (kind === "organization" && Number(id) === organizationID);
    return withinOrganization(organizationID, root ? "/graph" : `/graph/${kind}/${id}`);
}

function graphNodeOf(path: string, root: string): string | null {
    if (path === "/graph") return root;
    const m = /^\/graph\/([a-z]+)\/(\d+)$/.exec(path);
    return m ? `${m[1]}:${m[2]}` : null;
}

export const graphOf = (pathname: string) => (workspaceIDOf(pathname) ? null : graphNodeOf(pathname, "all:0"));

const DETAIL_TAB = {
    finding: "findings",
    resource: "resources",
    host: "hosts",
    asset: "assets",
    survey: "surveys",
    probe: "probes",
} as const satisfies Record<string, OrganizationSection>;

export const detailBackHref = (kind: keyof typeof DETAIL_TAB, organizationID?: number) =>
    organizationID ? organizationHref(organizationID, DETAIL_TAB[kind]) : `/${kind}s`;

export const detailBackLabel = (kind: keyof typeof DETAIL_TAB): `nav.${keyof typeof DETAIL_TAB}s` => `nav.${kind}s`;

export type OrganizationDetail =
    | { kind: "host"; host: string; organization?: number }
    | { kind: "asset"; id: number; organization?: number }
    | { kind: "finding"; id: number; organization?: number }
    | { kind: "resource"; id: number; organization?: number }
    | { kind: "survey"; id: number; organization?: number }
    | { kind: "probe"; id: number; organization?: number };

/** 全局 (组织外) 路由解析出的详情目标; 浏览器会话接管渲染为独立外框. */
export type Detail =
    | OrganizationDetail
    | { kind: "expkit"; id: string }
    | { kind: "fingerprint"; id: number }
    | { kind: "browser"; id: number };

export type OrganizationRoute =
    | { id: number; kind: "root" }
    | { id: number; kind: "sessions"; session: number }
    | { id: number; kind: "section"; tab: OrganizationSection }
    | { id: number; kind: "detail"; detail: OrganizationDetail; section: OrganizationSection }
    | { id: number; kind: "graph"; node: string };

function entityOf(path: string, organization?: number): OrganizationDetail | null {
    const host = /^\/hosts\/(.+)$/.exec(path);
    if (host) return { kind: "host", host: decodeURIComponent(host[1]), organization };
    const m = /^\/(assets|findings|resources|surveys|probes)\/(\d+)$/.exec(path);
    if (!m) return null;
    const kind = (
        {
            assets: "asset",
            findings: "finding",
            resources: "resource",
            surveys: "survey",
            probes: "probe",
        } as const
    )[m[1] as "assets"];
    return { kind, id: Number(m[2]), organization };
}

/** 解析 /organizations/<id>... 下的路由形态. */
export function organizationRouteOf(pathname: string): OrganizationRoute | null {
    const org = /^\/organizations\/(\d+)(\/[^?#]*)?$/.exec(pathname);
    if (!org) return null;
    const id = Number(org[1]);
    const rest = (org[2] ?? "").replace(/\/$/, "");
    if (!rest) return { id, kind: "root" };
    const sessions = sessionsFrameOf(pathname);
    if (sessions) return { id, kind: "sessions", session: sessions.sessionID };
    const nested = entityOf(rest, id);
    if (nested) return { id, kind: "detail", detail: nested, section: DETAIL_TAB[nested.kind] };
    const graph = graphNodeOf(rest, `organization:${id}`);
    if (graph) return { id, kind: "graph", node: graph };
    const tab = ORGANIZATION_SECTIONS.find((t) => `/${t}` === rest);
    if (tab) return { id, kind: "section", tab };
    return { id, kind: "root" };
}

export function detailOf(pathname: string): Detail | null {
    if (workspaceIDOf(pathname)) return null;
    const rule = /^\/expkit\/([^/?#]+)$/.exec(pathname);
    if (rule) return { kind: "expkit", id: decodeURIComponent(rule[1]) };
    const browser = /^\/browser-sessions\/(\d+)$/.exec(pathname);
    if (browser) return { kind: "browser", id: Number(browser[1]) };
    const fp = /^\/fingerprints\/(\d+)$/.exec(pathname);
    if (fp) return { kind: "fingerprint", id: Number(fp[1]) };
    return entityOf(pathname);
}

export const detailKeyOf = (detail: Detail) =>
    detail.kind === "host" ? `host:${detail.host}` : `${detail.kind}:${detail.id}`;

function workspaceView(query: URLSearchParams): string {
    const tab = query.get("tab");
    return tab ? `tab:${tab}` : "overview";
}

const sessionView = (session: number, query: URLSearchParams) => (query.get("draft") ? "draft" : `session:${session}`);

/** 计算控制台页面层级供 navigation 过渡使用: 设置为弹层, 一级页深度 0, 详情/会话/组织主视图深度 1, 组织子页与 Graph 深度 2. */
export function placeOf(url: URL): Place {
    const path = url.pathname;
    if (inSettings(path)) {
        return { layer: true, depth: 0, view: normalizeSettingsSection(path.split("/")[2]) };
    }
    const frame = sessionsFrameOf(path);
    if (frame && !frame.workspaceID)
        return { layer: false, depth: 1, view: sessionView(frame.sessionID, url.searchParams) };
    const org = organizationRouteOf(path);
    if (org) {
        if (org.kind === "sessions") {
            return { layer: false, depth: 2, view: `${org.id}:${sessionView(org.session, url.searchParams)}` };
        }
        if (org.kind === "detail") {
            return { layer: false, depth: 2, view: `${org.id}:${detailKeyOf(org.detail)}` };
        }
        if (org.kind === "graph") return { layer: false, depth: 2, view: `${org.id}:graph` };
        if (org.kind === "section") {
            return { layer: false, depth: 1, view: `${org.id}:${org.tab}` };
        }
        return { layer: false, depth: 1, view: `${org.id}:${workspaceView(url.searchParams)}` };
    }
    if (graphOf(path)) return { layer: false, depth: 2, view: "graph" };
    const detail = detailOf(path);
    if (detail) {
        return { layer: false, depth: 1, view: detailKeyOf(detail) };
    }
    return { layer: false, depth: 0, view: path === "/" ? "/overview" : path };
}
