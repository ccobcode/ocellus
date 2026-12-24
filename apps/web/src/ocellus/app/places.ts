import { sessionsFrameOf, workspaceIDOf } from "@/lib/console";
import type { PluginRoute } from "@/lib/plugin-address";
import { pluginRouteOf } from "@/lib/plugin-address";

/** 组织页的分区（各有地址 /organizations/<id>/<section>），按所在标签分组。 */
export const ORGANIZATION_GROUPS = {
    inventory: ["networks", "hosts", "assets", "paths", "resources"],
    jobs: ["recon", "surveys", "probes", "exclusions"],
    infrastructure: ["bridges", "browser-sessions"],
} as const;
export const ORGANIZATION_SECTIONS = [
    "findings",
    ...ORGANIZATION_GROUPS.inventory,
    ...ORGANIZATION_GROUPS.jobs,
    ...ORGANIZATION_GROUPS.infrastructure,
    "usage",
    "settings",
] as const;
export type OrganizationSection = (typeof ORGANIZATION_SECTIONS)[number];
export type OrganizationGroup = keyof typeof ORGANIZATION_GROUPS;

export const organizationGroupOf = (section: OrganizationSection): OrganizationGroup | null =>
    (Object.keys(ORGANIZATION_GROUPS) as OrganizationGroup[]).find((group) =>
        (ORGANIZATION_GROUPS[group] as readonly string[]).includes(section),
    ) ?? null;

export const organizationHref = (organizationID: number, section?: OrganizationSection) =>
    section ? `/organizations/${organizationID}/${section}` : `/organizations/${organizationID}`;

/** 将全局路径挂至组织前缀下；organizationID 为空或 0 时原样返回。 */
export const withinOrganization = (organizationID: number | null | undefined, href: string) =>
    organizationID ? `/organizations/${organizationID}${href}` : href;

/** 生成资产 Graph 地址；根节点（all:0 或当前组织）映射至 /graph。 */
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

const RECORD_SECTION = {
    finding: "findings",
    resource: "resources",
    host: "hosts",
    asset: "assets",
    survey: "surveys",
    probe: "probes",
    browser: "browser-sessions",
} as const satisfies Record<string, OrganizationSection>;
export type RecordKind = keyof typeof RECORD_SECTION;

/** 主机与资产可同时属于多个组织；恰好一个时以它为归属，否则记录只在全局地址下完整可见。 */
export const soleOrganization = (organizations: readonly number[]): number =>
    organizations.length === 1 ? organizations[0] : 0;

/** 记录所在的列表页（记录已删除时的去处）。 */
export const recordListHref = (kind: RecordKind, organizationID?: number) =>
    withinOrganization(organizationID, `/${RECORD_SECTION[kind]}`);

/** 记录自己的页面地址：归属组织的记录以组织地址为准。 */
export const recordHref = (kind: RecordKind, id: number | string, organizationID?: number | null) =>
    withinOrganization(organizationID, `/${RECORD_SECTION[kind]}/${encodeURIComponent(id)}`);

export type RecordRef = { kind: "host"; host: string } | { kind: Exclude<RecordKind, "host">; id: number };

export type OrganizationRoute =
    | { id: number; kind: "root" }
    | { id: number; kind: "sessions"; session: number }
    | { id: number; kind: "section"; tab: OrganizationSection }
    | {
          id: number;
          kind: "detail";
          detail: RecordRef;
          section: OrganizationSection;
      }
    | { id: number; kind: "graph"; node: string }
    | { id: number; kind: "plugin"; route: PluginRoute }
    | { id: number; kind: "missing" };

const RECORD_KIND = {
    assets: "asset",
    findings: "finding",
    resources: "resource",
    surveys: "survey",
    probes: "probe",
    "browser-sessions": "browser",
} as const;

function recordOf(path: string): RecordRef | null {
    const host = /^\/hosts\/(.+)$/.exec(path);
    if (host) return { kind: "host", host: decodeURIComponent(host[1]) };
    const m = /^\/([a-z-]+)\/(\d+)$/.exec(path);
    const kind = m && RECORD_KIND[m[1] as keyof typeof RECORD_KIND];
    return kind ? { kind, id: Number(m[2]) } : null;
}

/** 解析 /organizations/<id>… 下的路由形态；不是组织地址时返回 null。 */
export function organizationRouteOf(pathname: string): OrganizationRoute | null {
    const org = /^\/organizations\/(\d+)(\/[^?#]*)?$/.exec(pathname);
    if (!org) return null;
    const id = Number(org[1]);
    const rest = (org[2] ?? "").replace(/\/$/, "");
    if (!rest) return { id, kind: "root" };
    const sessions = sessionsFrameOf(pathname);
    if (sessions) return { id, kind: "sessions", session: sessions.sessionID };
    const plugin = pluginRouteOf(pathname);
    if (plugin) return { id, kind: "plugin", route: plugin };
    const detail = recordOf(rest);
    if (detail) return { id, kind: "detail", detail, section: RECORD_SECTION[detail.kind] };
    const graph = graphNodeOf(rest, `organization:${id}`);
    if (graph) return { id, kind: "graph", node: graph };
    const tab = ORGANIZATION_SECTIONS.find((t) => `/${t}` === rest);
    if (tab) return { id, kind: "section", tab };
    return { id, kind: "missing" };
}

/** 组织外的详情地址：规则与指纹属于全局；其余记录在加载后转到所属组织下的地址。 */
export type GlobalDetail = RecordRef | { kind: "expkit"; id: string } | { kind: "fingerprint"; id: number };

export function detailOf(pathname: string): GlobalDetail | null {
    if (workspaceIDOf(pathname)) return null;
    const rule = /^\/expkit\/([^/?#]+)$/.exec(pathname);
    if (rule) return { kind: "expkit", id: decodeURIComponent(rule[1]) };
    const fp = /^\/fingerprints\/(\d+)$/.exec(pathname);
    if (fp) return { kind: "fingerprint", id: Number(fp[1]) };
    return recordOf(pathname);
}

export const recordLabel = (detail: GlobalDetail): string =>
    detail.kind === "host" ? detail.host : detail.kind === "expkit" ? detail.id : `#${detail.id}`;
