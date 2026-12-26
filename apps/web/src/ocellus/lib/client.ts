import type { SearchOption } from "@ocellus/design";
import * as React from "react";
import { pluginPath, useFormSession, useFormSessionByID } from "@/agent";
import { tNow } from "@/i18n";
import { errorText } from "@/lib/api";
import { onFact } from "@/lib/changes";
import { streamEvents } from "@/lib/sse";
import type { Organization, Page } from "@/lib/types";
import { fetchOnce, type Refetch, refetchWhere, useFetch, useFetchMany } from "@/lib/use-fetch";
import { command, deleteRow, saveRow, useList } from "@/lib/use-list";
import { useOptionLabel, useOptionSearch } from "@/lib/use-options";
import type {
    Asset,
    AssetDetailView,
    AssetGraphGroup,
    AssetGraphPage,
    AssetKind,
    AssetRegistration,
    AssetRow,
    AuthUser,
    Bridge,
    BridgeCreateInput,
    BridgeEffectiveView,
    BridgeHealth,
    BridgeHop,
    BridgeTestResult,
    BridgeTokenView,
    BridgeUpdateInput,
    BrowserContextOptions,
    BrowserScreenFrame,
    BrowserSession,
    BrowserTakeoverInput,
    CaptchaData,
    Derivation,
    DockerSnapshot,
    Exclusion,
    ExclusionAction,
    ExclusionBatchResult,
    ExclusionCategory,
    ExclusionInput,
    ExclusionMatchResult,
    ExpkitCreateIntakeInput,
    ExpkitDetail,
    ExpkitDraft,
    ExpkitExistingRuleSource,
    ExpkitInstallResult,
    ExpkitIntake,
    ExpkitIntakeCounts,
    ExpkitIntakeSnapshot,
    ExpkitPage,
    Finding,
    FindingGroup,
    FindingSummary,
    FindingWrite,
    Fingerprint,
    FingerprintCreateIntakeInput,
    FingerprintDraft,
    FingerprintInstallResult,
    FingerprintIntake,
    FingerprintIntakeCounts,
    FingerprintIntakeSnapshot,
    FingerprintIntakeStatus,
    HostDetail,
    HostGroup,
    HostKind,
    HostRegisterItem,
    HostRegistration,
    HostRow,
    HostSource,
    HostTotals,
    MCPToken,
    MCPTokenCreated,
    Network,
    NetworkAssignResult,
    NetworkMergePreview,
    Node,
    NodeCreated,
    OrganizationActivity,
    OrganizationDeletePreview,
    OrganizationProbeSettings,
    OrganizationSurveyDerivation,
    OverviewData,
    PathRecord,
    Probe,
    ProbeRule,
    ProbeRuleKind,
    ProbeSettings,
    ProbeSettingsInput,
    Resource,
    ResourceGroup,
    ResourceKind,
    ResourceValue,
    ResourceWrite,
    RoutePlan,
    Survey,
    SurveyDerivation,
    SurveyDerivationInput,
    SurveyDetail,
    TopologyView,
    WriteSkip,
} from "./api";
import {
    AUTO_SURVEY_SCOPES,
    BRIDGE_HOP_KINDS,
    EXCLUSION_ACTIONS,
    EXCLUSION_CATEGORIES,
    EXCLUSION_KINDS,
    FINDING_CATEGORIES,
    isProbeableResourceKind,
    networkOwnerless,
    PROBE_RULE_CATEGORIES,
    PROBE_RULE_KINDS,
    RESOURCE_KINDS,
    readsOf,
} from "./api";

export type {
    Asset,
    AssetDetail,
    AssetDetailView,
    AssetGraphGroup,
    AssetGraphKind,
    AssetGraphNode,
    AssetGraphPage,
    AssetGraphRel,
    AssetKind,
    AssetRef,
    AssetRegistration,
    AssetRow,
    AuthUser,
    AutoSurveyScope,
    Bridge,
    BridgeCreateInput,
    BridgeEffectiveView,
    BridgeHealth,
    BridgeHop,
    BridgeHopKind,
    BridgeTestResult,
    BridgeTokenView,
    BridgeUpdateInput,
    BrowserContextOptions,
    BrowserHealth,
    BrowserScreenFrame,
    BrowserSession,
    BrowserTakeoverInput,
    CaptchaData,
    CDNKind,
    Derivation,
    DerivationEntry,
    DerivationHost,
    DockerSnapshot,
    EndpointDetail,
    Exclusion,
    ExclusionAction,
    ExclusionBatchItem,
    ExclusionBatchResult,
    ExclusionCategory,
    ExclusionInput,
    ExclusionKind,
    ExclusionMatchResult,
    ExpkitBrokenEntry,
    ExpkitCreateIntakeInput,
    ExpkitDetail,
    ExpkitDraft,
    ExpkitDraftFile,
    ExpkitDraftValidation,
    ExpkitDraftWarning,
    ExpkitEntry,
    ExpkitEnvSpec,
    ExpkitExistingRuleSource,
    ExpkitInstallResult,
    ExpkitIntake,
    ExpkitIntakeCounts,
    ExpkitIntakeSnapshot,
    ExpkitIntakeStatus,
    ExpkitPage,
    ExpkitPayload,
    ExpkitPort,
    ExpkitTarget,
    Finding,
    FindingCategory,
    FindingGroup,
    FindingSummary,
    FindingWrite,
    Fingerprint,
    FingerprintCreateIntakeInput,
    FingerprintDraft,
    FingerprintDraftValidation,
    FingerprintDraftWarning,
    FingerprintInstallResult,
    FingerprintIntake,
    FingerprintIntakeCounts,
    FingerprintIntakeSnapshot,
    FingerprintIntakeStatus,
    HostBrief,
    HostDetail,
    HostFacet,
    HostGroup,
    HostKind,
    HostMembership,
    HostNetwork,
    HostRegisterItem,
    HostRegistration,
    HostRelation,
    HostRow,
    HostSource,
    HostTotals,
    MCPToken,
    MCPTokenCreated,
    Network,
    NetworkAssignResult,
    NetworkKeyRewrite,
    NetworkKind,
    NetworkMergeConflict,
    NetworkMergePreview,
    Node,
    NodeCreated,
    NodeTask,
    OrganizationActivity,
    OrganizationDeleteCount,
    OrganizationDeletePreview,
    OrganizationProbeSettings,
    OrganizationSurveyDerivation,
    OverviewData,
    PathRecord,
    Probe,
    ProbeRule,
    ProbeRuleKind,
    ProbeSettings,
    ProbeSettingsInput,
    Related,
    RelatedItem,
    Resource,
    ResourceGroup,
    ResourceKind,
    ResourceWrite,
    RouteCandidate,
    RouteMode,
    RoutePlan,
    Survey,
    SurveyDerivation,
    SurveyDerivationInput,
    SurveyDetail,
    TopologyAsset,
    TopologyBridge,
    TopologyFinding,
    TopologyHost,
    TopologyNetwork,
    TopologyNode,
    TopologyOrg,
    TopologyResource,
    TopologyView,
    WriteSkip,
} from "./api";
export {
    AUTO_SURVEY_SCOPES,
    BRIDGE_HOP_KINDS,
    EXCLUSION_ACTIONS,
    EXCLUSION_CATEGORIES,
    EXCLUSION_KINDS,
    FINDING_CATEGORIES,
    isProbeableResourceKind,
    networkOwnerless,
    PROBE_RULE_CATEGORIES,
    PROBE_RULE_KINDS,
    RESOURCE_KINDS,
};

const PAGE = { pageSize: 50 };

// 与变更流共用 api.ts 的 KIND_READS 映射。
const REFETCH_ORGANIZATIONS = readsOf(["organization"]);
const REFETCH_NETWORKS = readsOf(["network", "host"]);
const REFETCH_BRIDGES = readsOf(["bridge"]);
const REFETCH_ASSETS = readsOf(["asset", "path", "host", "survey"]);
const REFETCH_FINGERPRINTS = readsOf(["fingerprint", "fingerprint_intake"]);
const REFETCH_RESOURCES = readsOf(["resource"]);
const REFETCH_FINDINGS = readsOf(["finding"]);
const REFETCH_SURVEYS = readsOf(["survey"]);
const REFETCH_PROBES = readsOf(["probe"]);
const REFETCH_PROBE_RULES = readsOf(["probe_rule"]);
const REFETCH_PROBE_SETTINGS = readsOf(["probe_settings"]);
const REFETCH_SURVEY_DERIVATION = readsOf(["survey_derivation"]);
const REFETCH_EXCLUSIONS = readsOf(["exclusion"]);
const REFETCH_MCP_TOKENS = readsOf(["mcp_token"]);
const REFETCH_DOCKER: Refetch = ["/api/v1/docker", "/api/v1/overview"];
const REFETCH_BROWSERS = readsOf(["browser_session"]);
const REFETCH_EXPKIT = readsOf(["expkit_rule", "expkit_intake"]);

/** 删除已安装 Expkit 规则；restored 为真时同 ID 内置规则恢复生效。 */
export const deleteExpkitRule = (id: string) =>
    command<{ restored: boolean }>(`/api/v1/expkit/rules/${encodeURIComponent(id)}`, "DELETE", undefined, {
        refetch: REFETCH_EXPKIT,
        failure: "list.deleteFailed",
    });
const REFETCH_NODES = readsOf(["node"]);

const ORGANIZATION_ACTIVITY = "/api/v1/organizations/activity";

// 变更流 ocellus 事实按实体种类重取对应读数，组织级写入同步刷新组织活动读数。
onFact("ocellus", (f) => (f.workspace ? [...readsOf(f.what), ORGANIZATION_ACTIVITY] : readsOf(f.what)));

const withQuery = (path: string, sp: URLSearchParams) => {
    const qs = sp.toString();
    return qs ? `${path}?${qs}` : path;
};

// ---- 认证 ----

export const fetchAuthMe = () => fetchOnce<AuthUser>("/api/v1/auth/me");

export const fetchAuthCaptcha = () => fetchOnce<CaptchaData>("/api/v1/auth/captcha");

export const signIn = (input: { username: string; password: string; captcha_id: string; captcha: string }) =>
    command<{ user: AuthUser }>("/api/v1/auth/login", "POST", input);

export const signOut = () => command("/api/v1/auth/logout", "POST");

// ---- 概览与组织 ----

export function useOverview() {
    return useFetch<OverviewData>("/api/v1/overview", { keepError: true });
}

export const deleteOrganization = (organizationID: number) =>
    deleteRow(`/api/v1/organizations/${organizationID}`, {
        refetch: REFETCH_ORGANIZATIONS,
    });

/** AI 按组织名称，主机与资产拟一段说明草稿，不写入组织。 */
export const draftOrganizationDescription = (organizationID: number) =>
    command<{ description: string }>(`/api/v1/organizations/${organizationID}/describe`, "POST");

export const saveOrganizationDescription = (organizationID: number, description: string) =>
    saveRow<Organization>(
        `/api/v1/organizations/${organizationID}`,
        "PUT",
        { description },
        {
            refetch: REFETCH_ORGANIZATIONS,
        },
    );

/** 组织的 MCP 令牌，取接口一页的上限（200 个）。 */
export function useMCPTokens(organizationID: number) {
    return useFetch<Page<MCPToken>>(`/api/v1/organizations/${organizationID}/mcp-tokens?limit=200`);
}

/** 新建 MCP 令牌，返回的明文仅展示一次。 */
export const createMCPToken = (organizationID: number, name: string) =>
    saveRow<MCPTokenCreated>(
        `/api/v1/organizations/${organizationID}/mcp-tokens`,
        "POST",
        { name },
        { refetch: REFETCH_MCP_TOKENS },
    );

export const deleteMCPToken = (organizationID: number, id: number) =>
    deleteRow(`/api/v1/organizations/${organizationID}/mcp-tokens/${id}`, { refetch: REFETCH_MCP_TOKENS });

const mcpEndpoint = (origin: string) => `${origin}/api/v1/mcp`;

export const mcpAddCommand = (origin: string, token: string) =>
    `claude mcp add --transport http ocellus ${mcpEndpoint(origin)} --header "Authorization: Bearer ${token}"`;

/** 通用的 mcpServers 配置，供其余 MCP 客户端粘贴。 */
export const mcpClientConfig = (origin: string, token: string) =>
    JSON.stringify(
        {
            mcpServers: {
                ocellus: {
                    type: "http",
                    url: mcpEndpoint(origin),
                    headers: { Authorization: `Bearer ${token}` },
                },
            },
        },
        null,
        2,
    );

export function useOrganizationDeletePreview(organizationID: number) {
    return useFetch<OrganizationDeletePreview>(
        organizationID > 0 ? `/api/v1/organizations/${organizationID}/delete-preview` : null,
    );
}

export const skipReason = (s: WriteSkip) =>
    s.reason === "excluded" ? tNow("write.skipExcluded") : (errorText(s.reason) ?? s.reason);

// ---- 主机、资产、路径、测绘与指纹 ----

/** 测绘与探针状态仅靠轮询刷新（ms）。 */
const SURVEY_POLL = 3000;
export const surveyActive = (s: { status: string }) => s.status === "queued" || s.status === "running";

export function useAssetsList(
    organizationID: number,
    query: string,
    kind: "all" | AssetKind,
    surveying: boolean,
    networkID = 0,
) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (networkID > 0) sp.set("network_id", String(networkID));
    if (query) sp.set("q", query);
    if (kind !== "all") sp.set("kind", kind);
    return useList<AssetRow>(withQuery("/api/v1/assets", sp), {
        ...PAGE,
        refetchInterval: surveying ? SURVEY_POLL : false,
    });
}

/** 合并资产观测；缺失主机自动登记进组织且不触发测绘。 */
export const upsertAsset = (body: {
    organization_id?: number | null;
    ip?: string;
    hostname?: string;
    port: number;
    transport?: string;
    protocol?: string;
    security?: string;
    raw_banner?: string;
    http_status_code?: number;
    http_title?: string;
}) => saveRow<Asset>("/api/v1/assets", "POST", body, { refetch: REFETCH_ASSETS });

export function useAssetDetail(assetID: number | null) {
    return useFetch<AssetDetailView>(assetID !== null ? `/api/v1/assets/${assetID}` : null);
}

export function useAssetMatchPreview(dsl: string) {
    const trimmed = dsl.trim();
    const sp = new URLSearchParams({ q: trimmed, limit: "5" });
    return useFetch<Page<Asset>>(trimmed ? withQuery("/api/v1/assets", sp) : null);
}

export const deleteAsset = (id: number) => deleteRow(`/api/v1/assets/${id}`, { refetch: REFETCH_ASSETS });

/** host 非空时按主机精确匹配，为 null 时暂不请求（等待所属主机就绪）。 */
export function usePathsList(organizationID: number, method: string, query: string, host?: string | null) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (method && method !== "all") sp.set("method", method);
    if (query) sp.set("q", query);
    if (host) sp.set("host", host);
    return useList<PathRecord>(host === null ? null : withQuery("/api/v1/paths", sp), PAGE);
}

export const createPath = (body: {
    organization_id?: number | null;
    url?: string;
    host?: string;
    port?: number;
    method?: string;
    path?: string;
    description?: string;
}) =>
    saveRow<PathRecord>("/api/v1/paths", "POST", body, {
        refetch: REFETCH_ASSETS,
    });

export const deletePath = (id: number) => deleteRow(`/api/v1/paths/${id}`, { refetch: REFETCH_ASSETS });

export function useHostsList(
    organizationID: number,
    query: string,
    kind: "all" | HostKind,
    source: "" | HostSource,
    apex = "",
    pageSize = PAGE.pageSize,
    networkID = 0,
    enabled = true,
) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (networkID > 0) sp.set("network_id", String(networkID));
    if (query) sp.set("q", query);
    if (kind !== "all") sp.set("kind", kind);
    if (source) sp.set("source", source);
    if (apex) sp.set("apex", apex);
    return useList<HostRow>(enabled ? withQuery("/api/v1/hosts", sp) : null, {
        pageSize,
        refetchInterval: (items) => (items?.some((h) => h.survey && surveyActive(h.survey)) ? SURVEY_POLL : false),
    });
}

export function useHostDerivation(organizationID: number, enabled = true) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    return useFetch<Derivation>(enabled ? withQuery("/api/v1/hosts/derivation", sp) : null);
}

/** 仅拉取主机分组前的汇总计数（limit=1 跳过分组体）。 */
export function useHostTotals(
    organizationID: number,
    query: string,
    kind: "all" | HostKind,
    source: "" | HostSource,
    networkID = 0,
) {
    const sp = new URLSearchParams({ limit: "1" });
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (networkID > 0) sp.set("network_id", String(networkID));
    if (query) sp.set("q", query);
    if (kind !== "all") sp.set("kind", kind);
    if (source) sp.set("source", source);
    return useFetch<{ items: HostGroup[]; total: number; totals: HostTotals }>(withQuery("/api/v1/hosts/groups", sp), {
        keepError: true,
        keepPrevious: true,
    });
}

/** 批量登记主机（单次上限 500 项）。 */
export const registerHosts = (organizationID: number, items: HostRegisterItem[], networkID = 0) =>
    saveRow<{ items: HostRegistration[] }>(
        "/api/v1/hosts",
        "POST",
        {
            ...(organizationID > 0 ? { organization_id: organizationID } : {}),
            ...(networkID > 0 ? { network_id: networkID } : {}),
            items,
        },
        { refetch: REFETCH_ASSETS },
    );

/** 按行批量登记组织下的主机，资产与路径（单次上限 500 行）。 */
export const registerAssets = (organizationID: number, targets: string[]) =>
    saveRow<{ items: AssetRegistration[] }>(
        "/api/v1/assets/register",
        "POST",
        { organization_id: organizationID, targets },
        { refetch: REFETCH_ASSETS },
    );

export const createSurveys = (organizationID: number, items: HostRegisterItem[], networkID = 0) =>
    saveRow<{ items: HostRegistration[] }>(
        "/api/v1/surveys",
        "POST",
        {
            ...(organizationID > 0 ? { organization_id: organizationID } : {}),
            ...(networkID > 0 ? { network_id: networkID } : {}),
            items,
        },
        { refetch: REFETCH_ASSETS },
    );

/** 移出组织主机及其独占派生 IP，保留全局主机与资产。 */
export const removeHost = (organizationID: number, host: string) =>
    deleteRow(
        withQuery(
            `/api/v1/hosts/${encodeURIComponent(host)}`,
            new URLSearchParams({ organization_id: String(organizationID) }),
        ),
        { refetch: REFETCH_ASSETS },
    );

export function useHostDetail(host: string | null, organizationID: number) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    return useFetch<HostDetail>(host ? withQuery(`/api/v1/hosts/${encodeURIComponent(host)}`, sp) : null);
}

const RECENT = 200;

export function useOrganizationHosts(organizationID: number) {
    const base = `/api/v1/hosts?organization_id=${organizationID}`;
    const hosts = useFetch<Page<HostRow>>(`${base}&limit=${RECENT}`, {
        refetchInterval: (p) => (p?.items.some((h) => h.survey && surveyActive(h.survey)) ? SURVEY_POLL : false),
    });
    const summary = useHostTotals(organizationID, "", "all", "");
    const derived = useFetch<Page<HostRow>>(`${base}&kind=ip&source=derived&limit=1`);
    const totals = summary.data?.totals;
    return {
        hosts: hosts.data?.items ?? [],
        total: hosts.data?.total ?? 0,
        domains: totals?.domains ?? 0,
        ips: totals?.ips ?? 0,
        unsurveyed: totals?.unsurveyed ?? 0,
        derivedIPs: derived.data?.total ?? 0,
        loading: [hosts, summary, derived].some((r) => r.loading && !r.data),
        error: hosts.error ?? summary.error ?? derived.error,
        reload: () => {
            hosts.reload();
            summary.reload();
            derived.reload();
        },
    };
}

/** 组织名下的端点数与站点数，与资产列表按类型筛选的总数一致。 */
export function useOrganizationAssetCounts(organizationID: number) {
    const base = `/api/v1/assets?organization_id=${organizationID}&limit=1`;
    const endpoints = useFetch<Page<AssetRow>>(`${base}&kind=endpoint`);
    const sites = useFetch<Page<AssetRow>>(`${base}&kind=site`);
    return {
        endpoints: endpoints.data?.total ?? 0,
        sites: sites.data?.total ?? 0,
        loading: [endpoints, sites].some((r) => r.loading && !r.data),
    };
}

/** 活跃测绘（执行中与排队）按状态取总数，不受分页截断；items 为各状态最近的样本，存在活跃作业时轮询。 */
export function useActiveSurveys(organizationID: number) {
    const url = (status: "running" | "queued") => {
        const sp = new URLSearchParams({ status, limit: "20" });
        if (organizationID > 0) sp.set("organization_id", String(organizationID));
        return withQuery("/api/v1/surveys", sp);
    };
    const poll = (p: Page<Survey> | null) => (p?.total ? SURVEY_POLL : false);
    const running = useFetch<Page<Survey>>(url("running"), { refetchInterval: poll });
    const queued = useFetch<Page<Survey>>(url("queued"), { refetchInterval: poll });
    return {
        running: running.data?.total ?? 0,
        queued: queued.data?.total ?? 0,
        items: [...(running.data?.items ?? []), ...(queued.data?.items ?? [])],
        loading: [running, queued].some((r) => r.loading && !r.data),
    };
}

export function useOrganizationSurveys(organizationID: number) {
    const active = useActiveSurveys(organizationID);
    const recent = useFetch<Page<Survey>>(`/api/v1/surveys?organization_id=${organizationID}&limit=1`);
    return {
        running: active.running,
        queued: active.queued,
        latest: recent.data?.items[0] ?? null,
        loading: active.loading || (recent.loading && !recent.data),
    };
}

const RECON_ROLE = "ocellus:recon";

export function useRecon(organizationID: number) {
    const session = useFormSession(organizationID, RECON_ROLE);
    const raw = session.form?.items;
    const items = React.useMemo(
        () =>
            (raw ?? []).map((it): HostRegisterItem => ({
                target: String(it.target ?? ""),
                origin_of: typeof it.origin_of === "string" && it.origin_of ? it.origin_of : undefined,
                remark: typeof it.remark === "string" && it.remark ? it.remark : undefined,
            })),
        [raw],
    );
    return { ...session, items };
}

export function useSurveysList(organizationID: number, query: string, status: string) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (query) sp.set("q", query);
    if (status && status !== "all") sp.set("status", status);
    return useList<Survey>(withQuery("/api/v1/surveys", sp), {
        ...PAGE,
        refetchInterval: (items) => (items?.some(surveyActive) ? SURVEY_POLL : false),
    });
}

export const cancelSurvey = (id: number) =>
    command<Survey>(`/api/v1/surveys/${id}/cancel`, "POST", undefined, {
        refetch: REFETCH_SURVEYS,
    });

export function useSurveyDetail(surveyID: number | null) {
    return useFetch<SurveyDetail>(surveyID !== null ? `/api/v1/surveys/${surveyID}` : null, {
        refetchInterval: (data) => (data && surveyActive(data.survey) ? SURVEY_POLL : false),
    });
}

// ---- 网络拓扑与节点 ----

export const networkOption = (n: Network): SearchOption => ({
    key: String(n.id),
    label: n.key,
    mono: true,
    notes: [n.name !== n.key && n.name],
});

const and = (path: string) => (path.includes("?") ? "&" : "?");

/** enabled 为假时（如弹窗关闭）不发请求。 */
export function useNetworkOptions(
    organizationID: number,
    {
        kind = "",
        value = "",
        toOption = networkOption,
        enabled = true,
    }: {
        kind?: string;
        value?: string;
        toOption?: (n: Network) => SearchOption;
        enabled?: boolean;
    } = {},
) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (kind) sp.set("kind", kind);
    const base = enabled ? withQuery("/api/v1/networks", sp) : null;
    const search = useOptionSearch<Network>(base, toOption);
    const valueLabel = useOptionLabel<Network>(
        enabled && Number(value) > 0 ? `/api/v1/networks?ids=${value}` : null,
        (n) => n.key,
    );
    const two = useFetch<Page<Network>>(base && `${base}${and(base)}limit=1`);
    return { ...search, valueLabel, many: (two.data?.total ?? 0) > 1 };
}

/** 按编号批量解析平面（去重排序后单次请求），不受列表分页上限截断。 */
export function useNetworksByID(ids: readonly number[]): ReadonlyMap<number, Network> {
    const key = [...new Set(ids.filter((id) => id > 0))].sort((a, b) => a - b).join(",");
    const res = useFetch<Page<Network>>(key ? `/api/v1/networks?ids=${key}&limit=200` : null);
    return React.useMemo(() => new Map((res.data?.items ?? []).map((n) => [n.id, n])), [res.data]);
}

export function useNodeOptions(
    f: { status?: string; networkID?: number },
    value: string,
    toOption: (n: Node) => SearchOption,
) {
    const sp = new URLSearchParams();
    if (f.status) sp.set("status", f.status);
    if (f.networkID && f.networkID > 0) sp.set("network_id", String(f.networkID));
    const search = useOptionSearch<Node>(withQuery("/api/v1/nodes", sp), toOption);
    const valueLabel = useOptionLabel<Node>(Number(value) > 0 ? `/api/v1/nodes?ids=${value}` : null, (n) => n.name);
    return { ...search, valueLabel };
}

export function useHostOptions(organizationID: number, value: string, enabled = true) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    const search = useOptionSearch<HostRow>(enabled ? withQuery("/api/v1/hosts", sp) : null, (h) => ({
        key: String(h.id),
        label: h.key,
        mono: true,
    }));
    const valueLabel = useOptionLabel<HostRow>(
        enabled && Number(value) > 0 ? `/api/v1/hosts?ids=${value}` : null,
        (h) => h.key,
    );
    return { ...search, valueLabel };
}

export function useResourceOptions(f: ResourceQuery, value: string, toOption: (c: Resource) => SearchOption) {
    const search = useOptionSearch<Resource>(withQuery("/api/v1/resources", resourceParams(f)), toOption);
    const valueLabel = useOptionLabel<Resource>(
        Number(value) > 0 ? `/api/v1/resources/${value}` : null,
        (c) => toOption(c).label,
    );
    return { ...search, valueLabel };
}

export function useBridgeOptions(
    f: BridgeQuery,
    value: string,
    toOption: (b: Bridge) => SearchOption,
    by: "id" | "name" = "id",
    enabled = true,
) {
    const keyed = (b: Bridge) => ({
        ...toOption(b),
        key: by === "id" ? String(b.id) : b.name,
    });
    const search = useOptionSearch<Bridge>(enabled ? withQuery("/api/v1/bridges", bridgeParams(f)) : null, keyed);
    const byID = useOptionLabel<Bridge>(
        enabled && by === "id" && Number(value) > 0 ? `/api/v1/bridges/${value}` : null,
        (b) => b.name,
    );
    return { ...search, valueLabel: by === "name" ? value || undefined : byID };
}

/** 网络台账：服务端分页，按组织，种类与检索词筛选。 */
export function useNetworksList(organizationID: number, kind: string, query: string) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (kind) sp.set("kind", kind);
    if (query) sp.set("q", query);
    return useList<Network>(withQuery("/api/v1/networks", sp), PAGE);
}

/** 私网平面（归并入口与向导用；organizationID 为 0 时跨组织），取接口一页的上限（200 个）；total 为服务端的私网总数，大于 items 时入口计数只是其中一部分。 */
export function usePrivateNetworks(organizationID: number) {
    const sp = new URLSearchParams({ kind: "private", limit: "200" });
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    const res = useFetch<Page<Network>>(`/api/v1/networks?${sp}`);
    return { items: res.data?.items ?? [], total: res.data?.total ?? 0 };
}

export function useAssetTopology(organizationID: number, focus?: string) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    if (focus && focus !== "all:0" && !focus.startsWith("organization:")) sp.set("focus", focus);
    return useFetch<TopologyView>(withQuery("/api/v1/graph/topology", sp), {
        keepPrevious: true,
    });
}

/** 按页拉取节点单组邻居，用于展开 "+N" 折叠环。 */
export function fetchAssetGraphPage(
    organizationID: number,
    node: string,
    group: Pick<AssetGraphGroup, "rel" | "dir" | "kind">,
    offset: number,
) {
    const [kind, id] = node.split(":");
    const sp = new URLSearchParams({
        rel: group.rel,
        dir: group.dir,
        end: group.kind,
        offset: String(offset),
    });
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    return fetchOnce<AssetGraphPage>(withQuery(`/api/v1/graph/${kind}/${id}/links`, sp));
}

export function useNetworkMergePreview(sourceNetworkID: number, targetNetworkID: number) {
    const valid = sourceNetworkID > 1 && targetNetworkID > 1 && sourceNetworkID !== targetNetworkID;
    const sp = new URLSearchParams({
        source_network_id: String(sourceNetworkID),
        target_network_id: String(targetNetworkID),
    });
    return useFetch<NetworkMergePreview>(valid ? withQuery("/api/v1/networks/merge-preview", sp) : null);
}

export const createNetwork = (body: {
    organization_id: number;
    slug?: string;
    name: string;
    cidr?: string;
    remark?: string;
}) =>
    saveRow<Network>("/api/v1/networks", "POST", body, {
        refetch: REFETCH_NETWORKS,
    });

export const mergeNetworks = (sourceNetworkID: number, targetNetworkID: number) =>
    command<Network>(
        "/api/v1/networks/merge",
        "POST",
        { source_network_id: sourceNetworkID, target_network_id: targetNetworkID },
        { refetch: REFETCH_NETWORKS },
    );

export const deleteNetwork = (id: number) => deleteRow(`/api/v1/networks/${id}`, { refetch: REFETCH_NETWORKS });

export const assignNetwork = (id: number, organizationID: number, admitHosts: boolean) =>
    command<NetworkAssignResult>(
        `/api/v1/networks/${id}/assign`,
        "POST",
        { organization_id: organizationID, admit_hosts: admitHosts },
        { refetch: REFETCH_NETWORKS },
    );

// ---- 网桥 ----

export interface BridgeQuery {
    organizationID?: number;
    includeGlobal?: boolean;
    enabled?: boolean;
    query?: string;
}

const bridgeParams = (f: BridgeQuery) => {
    const sp = new URLSearchParams();
    if (f.organizationID) sp.set("organization_id", String(f.organizationID));
    if (f.includeGlobal && f.organizationID) sp.set("include_global", "true");
    if (f.enabled !== undefined) sp.set("enabled", String(f.enabled));
    if (f.query) sp.set("q", f.query);
    return sp;
};

export function useBridgesList(f: BridgeQuery, pageSize = PAGE.pageSize, enabled = true) {
    return useList<Bridge>(enabled ? withQuery("/api/v1/bridges", bridgeParams(f)) : null, {
        pageSize,
    });
}

export function useBridgeHealth() {
    return useFetch<BridgeHealth>("/api/v1/bridges/health");
}

export function useEffectiveBridge(organizationID: number) {
    const sp = new URLSearchParams();
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    return useFetch<BridgeEffectiveView>(withQuery("/api/v1/bridges/effective", sp));
}

export const createBridge = (body: BridgeCreateInput) =>
    saveRow<Bridge>("/api/v1/bridges", "POST", body, {
        refetch: REFETCH_BRIDGES,
    });

export const updateBridge = (id: number, body: BridgeUpdateInput) =>
    saveRow<Bridge>(`/api/v1/bridges/${id}`, "PUT", body, {
        refetch: REFETCH_BRIDGES,
    });

export const deleteBridge = (id: number) => deleteRow(`/api/v1/bridges/${id}`, { refetch: REFETCH_BRIDGES });

export const fetchBridgeToken = (id: number) => fetchOnce<BridgeTokenView>(`/api/v1/bridges/${id}/token`);

export const rotateBridgeToken = (id: number) =>
    command<BridgeTokenView>(`/api/v1/bridges/${id}/rotate-token`, "POST", {}, { refetch: REFETCH_BRIDGES });

export const testBridge = (id: number, target = "", tor = false) =>
    command<BridgeTestResult>(`/api/v1/bridges/${id}/test`, "POST", {
        ...(target.trim() ? { target: target.trim() } : {}),
        ...(tor ? { tor } : {}),
    });

/** 节点心跳在线状态的轮询间隔（ms）。 */
const NODE_POLL = 10_000;

/** 在册节点（导航的异常徽标）：取接口一页的上限（200 个）；total 为服务端的在册节点总数，大于 items 时徽标计数只是下限。 */
export function useActiveNodes() {
    const res = useFetch<Page<Node>>("/api/v1/nodes?status=active&limit=200", { refetchInterval: NODE_POLL });
    return { items: res.data?.items ?? [], total: res.data?.total ?? 0 };
}

/** 节点台账：服务端分页，轮询心跳在线状态。 */
export function useNodesList() {
    return useList<Node>("/api/v1/nodes", { ...PAGE, refetchInterval: NODE_POLL });
}

/** 新建节点，返回的令牌仅展示一次。 */
export const createNode = (name: string, networkID = 1) =>
    saveRow<NodeCreated>("/api/v1/nodes", "POST", { name, network_id: networkID }, { refetch: REFETCH_NODES });

export const updateNodeNetwork = (id: number, networkID: number) =>
    saveRow<Node>(`/api/v1/nodes/${id}`, "PUT", { network_id: networkID }, { refetch: REFETCH_NODES });

export const revokeNode = (id: number) =>
    command<Node>(`/api/v1/nodes/${id}/revoke`, "POST", {}, { refetch: REFETCH_NODES });

/** 删除已吊销节点（历史测绘与探针记录保留）。 */
export const deleteNode = (id: number) => deleteRow(`/api/v1/nodes/${id}`, { refetch: REFETCH_NODES });

export const nodeInstallCommand = (gateway: string, token: string) =>
    `curl -fsSL ${gateway}/api/v1/nodes/install.sh | OCELLUS_NODE_TOKEN=${token} OCELLUS_GATEWAY=${gateway} sh`;

export function useFingerprintsList(query: string, category: string, enabledFilter: "all" | "enabled" | "disabled") {
    const sp = new URLSearchParams();
    if (query) sp.set("q", query);
    if (category) sp.set("category", category);
    if (enabledFilter === "enabled") sp.set("enabled", "true");
    if (enabledFilter === "disabled") sp.set("enabled", "false");
    return useList<Fingerprint>(withQuery("/api/v1/fingerprints", sp), PAGE);
}

export const saveFingerprint = (
    editingID: number | null,
    body: {
        name: string;
        category: string;
        rule_dsl: string;
        description: string;
        enabled: boolean;
    },
) =>
    editingID
        ? saveRow<Fingerprint>(`/api/v1/fingerprints/${editingID}`, "PUT", body, {
              refetch: REFETCH_FINGERPRINTS,
          })
        : saveRow<Fingerprint>("/api/v1/fingerprints", "POST", body, {
              refetch: REFETCH_FINGERPRINTS,
          });

export const deleteFingerprint = (id: number) =>
    deleteRow(`/api/v1/fingerprints/${id}`, { refetch: REFETCH_FINGERPRINTS });

export function useFingerprintDetail(id: number | null) {
    return useFetch<Fingerprint>(id !== null ? `/api/v1/fingerprints/${id}` : null);
}

/** 录入台账的筛选："open" 为待审批与编写中，"all" 不限状态。 */
export type IntakeScope = "open" | "all" | FingerprintIntakeStatus;

const intakeParams = (scope: IntakeScope, query: string) => {
    const sp = new URLSearchParams();
    if (scope === "open") sp.set("status", "pending,authoring");
    else if (scope !== "all") sp.set("status", scope);
    if (query) sp.set("q", query);
    return sp;
};

const intakeQuery = (query: string) => {
    const sp = new URLSearchParams();
    if (query) sp.set("q", query);
    return sp;
};

export function useFingerprintIntakesList(scope: IntakeScope, query: string) {
    return useList<FingerprintIntake>(withQuery("/api/v1/fingerprints/intakes", intakeParams(scope, query)), PAGE);
}

/** 关键词命中的录入在各状态下的数量，与列表共用同一个检索。 */
export function useFingerprintIntakeCounts(query: string) {
    return useFetch<FingerprintIntakeCounts>(withQuery("/api/v1/fingerprints/intakes/counts", intakeQuery(query)), {
        keepPrevious: true,
    }).data;
}

/** 审阅中的录入；列表翻页或筛选变化后仍按编号读取最新状态。 */
export function useFingerprintIntake(id: number | null) {
    return useFetch<FingerprintIntake>(id !== null ? `/api/v1/fingerprints/intakes/${id}` : null).data;
}

export const createFingerprintIntake = (input: FingerprintCreateIntakeInput) =>
    saveRow<FingerprintIntake>("/api/v1/fingerprints/intakes", "POST", input, {
        refetch: REFETCH_FINGERPRINTS,
    });

export const approveFingerprintIntake = (id: number, note = "") =>
    command<FingerprintIntake>(
        `/api/v1/fingerprints/intakes/${id}/approve`,
        "POST",
        note.trim() ? { note: note.trim() } : {},
        { refetch: REFETCH_FINGERPRINTS },
    );

export const rejectFingerprintIntake = (id: number, note = "") =>
    command<FingerprintIntake>(
        `/api/v1/fingerprints/intakes/${id}/reject`,
        "POST",
        note.trim() ? { note: note.trim() } : {},
        { refetch: REFETCH_FINGERPRINTS },
    );

interface IntakeSnapshots {
    fingerprints: FingerprintIntakeSnapshot;
    expkit: ExpkitIntakeSnapshot;
}

/** 读取录入终审快照，reviewed 为最新提交草稿，安装按 sha256 校验。 */
export function useIntakeSnapshot<K extends keyof IntakeSnapshots>(kind: K, id: number | null, handedIn: number) {
    const res = useFetch<IntakeSnapshots[K]>(
        id !== null && handedIn > 0 ? `/api/v1/${kind}/intakes/${id}/snapshot` : null,
    );
    useFollowHandedIn(res.reload, handedIn);
    const items: IntakeSnapshots[K]["items"] = res.data?.items ?? [];
    const reviewed: IntakeSnapshots[K]["items"][number] | null = items.length > 0 ? items[items.length - 1] : null;
    return { ...res, sha256: res.data?.sha256 ?? "", reviewed };
}

/** 编写表单产出新草稿时刷新快照（快照来源为表单会话，独立于 ocellus 变更流）。 */
function useFollowHandedIn(reload: () => void, handedIn: number) {
    const seen = React.useRef(handedIn);
    React.useEffect(() => {
        if (seen.current > 0 && handedIn > seen.current) reload();
        seen.current = Math.max(seen.current, handedIn);
    }, [handedIn, reload]);
}

/** 按 sha256 安装终审草稿；409 intake.snapshotChanged 表示草稿已更新。 */
export const installFingerprintIntake = (id: number, sha256: string, allowOverride: boolean) =>
    command<FingerprintInstallResult>(
        `/api/v1/fingerprints/intakes/${id}/install`,
        "POST",
        { sha256, allow_override: allowOverride },
        { refetch: REFETCH_FINGERPRINTS },
    );

export function useFingerprintAuthorForm(sessionID: number | null) {
    const base = useFormSessionByID(sessionID);
    const drafts = React.useMemo(
        () =>
            (base.form?.items ?? [])
                .filter(
                    (it): it is Record<string, unknown> =>
                        typeof it.name === "string" && typeof it.rule_dsl === "string",
                )
                .map((it) => it as unknown as FingerprintDraft),
        [base.form?.items],
    );
    return { ...base, drafts };
}
// ---- 资源 ----

export interface ResourceQuery {
    organizationID?: number;
    hostID?: number;
    sourceHostID?: number;
    sourceResourceID?: number;
    kind?: string;
    status?: string;
    query?: string;
}

const resourceParams = (f: ResourceQuery) => {
    const sp = new URLSearchParams();
    if (f.organizationID) sp.set("organization_id", String(f.organizationID));
    if (f.hostID) sp.set("host_id", String(f.hostID));
    if (f.sourceHostID) sp.set("source_host_id", String(f.sourceHostID));
    if (f.sourceResourceID) sp.set("source_resource_id", String(f.sourceResourceID));
    if (f.kind && f.kind !== "all") sp.set("kind", f.kind);
    if (f.status && f.status !== "all") sp.set("status", f.status);
    if (f.query) sp.set("q", f.query);
    return sp;
};

export function useResourcesList(f: ResourceQuery, pageSize = PAGE.pageSize) {
    return useList<Resource>(withQuery("/api/v1/resources", resourceParams(f)), {
        pageSize,
    });
}

export function useRelatedResources(f: ResourceQuery, enabled = true, limit = 20) {
    const sp = resourceParams(f);
    sp.set("limit", String(limit));
    return useFetch<Page<Resource>>(enabled ? withQuery("/api/v1/resources", sp) : null);
}

export function useResourceGroups(f: ResourceQuery, by: "kind" | "status") {
    const sp = resourceParams(f);
    sp.set("by", by);
    return useFetch<{ items: ResourceGroup[] }>(withQuery("/api/v1/resources/groups", sp), {
        keepError: true,
        keepPrevious: true,
    });
}

export function useResource(resourceID: number) {
    return useFetch<Resource>(`/api/v1/resources/${resourceID}`);
}

/** 按需拉取资源明文口令，绕过查询缓存。 */
export const fetchResourceValue = (id: number) => fetchOnce<ResourceValue>(`/api/v1/resources/${id}/value`);

export const createResource = (body: {
    organization_id: number;
    host_id?: number;
    network_id?: number;
    kind: ResourceKind;
    title?: string;
    summary?: string;
    address?: string;
    username?: string;
    password?: string;
    source?: string;
}) =>
    saveRow<ResourceWrite>("/api/v1/resources", "POST", body, {
        refetch: REFETCH_RESOURCES,
    });

export const updateResource = (
    id: number,
    body: {
        host_id?: number;
        network_id?: number;
        status?: "valid" | "invalid";
        title?: string;
        summary?: string;
        password?: string;
    },
) =>
    saveRow<ResourceWrite>(`/api/v1/resources/${id}`, "PUT", body, {
        refetch: REFETCH_RESOURCES,
    });

export const setResourceRoute = (id: number, body: { via_bridge_id: number } | { route: BridgeHop[] }) =>
    saveRow<ResourceWrite>(`/api/v1/resources/${id}/route`, "PUT", body, {
        refetch: REFETCH_RESOURCES,
    });

export const clearResourceRoute = (id: number) =>
    deleteRow(`/api/v1/resources/${id}/route`, { refetch: REFETCH_RESOURCES });

export const deleteResource = (id: number) => deleteRow(`/api/v1/resources/${id}`, { refetch: REFETCH_RESOURCES });

// ---- 漏洞，探针，Expkit，Docker ----

export const createFinding = (body: {
    organization_id: number;
    title: string;
    severity: string;
    category: string;
    summary: string;
    body_md?: string;
    expkit_rule_id?: string;
    asset_refs?: string[];
}) =>
    saveRow<FindingWrite>("/api/v1/findings", "POST", body, {
        refetch: REFETCH_FINDINGS,
    });

/** 漏洞状态分组常量；查询接口直接支持 open/closed 简写。 */
export const FINDING_OPEN_STATUSES = ["draft", "confirmed", "dispatched", "retesting"] as const;
export const FINDING_CLOSED_STATUSES = ["fixed", "accepted", "false_positive"] as const;

/** 漏洞筛选参数；status 支持逗号分隔或 open/closed，host="none" 匹配无受影响资产项。 */
export interface FindingQuery {
    organizationID?: number;
    severity?: string;
    category?: string;
    status?: string;
    host?: string;
    assetIDs?: number[];
    query?: string;
}

const findingParams = (f: FindingQuery) => {
    const sp = new URLSearchParams();
    if (f.organizationID) sp.set("organization_id", String(f.organizationID));
    if (f.severity && f.severity !== "all") sp.set("severity", f.severity);
    if (f.category && f.category !== "all") sp.set("category", f.category);
    if (f.status) sp.set("status", f.status);
    if (f.host) sp.set("host", f.host);
    if (f.assetIDs?.length) sp.set("asset_id", f.assetIDs.join(","));
    if (f.query) sp.set("q", f.query);
    return sp;
};

/** 命令面板检索 Ocellus 自己的漏洞，主机与资产：每类取前 limit 条，organizationID 为 0 时跨组织，空查询不发请求。 */
export function useRecordSearch(query: string, organizationID: number, limit: number) {
    const sp = new URLSearchParams({ q: query, limit: String(limit) });
    if (organizationID > 0) sp.set("organization_id", String(organizationID));
    const at = (path: string) => (query ? withQuery(path, sp) : null);
    const findings = useFetch<Page<Finding>>(at("/api/v1/findings"), { keepPrevious: true });
    const hosts = useFetch<Page<HostRow>>(at("/api/v1/hosts"), { keepPrevious: true });
    const assets = useFetch<Page<AssetRow>>(at("/api/v1/assets"), { keepPrevious: true });
    return {
        findings: findings.data?.items ?? [],
        hosts: hosts.data?.items ?? [],
        assets: assets.data?.items ?? [],
        busy: [findings, hosts, assets].some((r) => r.loading),
    };
}

export function useFindingsList(f: FindingQuery | null, pageSize = PAGE.pageSize) {
    return useList<Finding>(f && withQuery("/api/v1/findings", findingParams(f)), { pageSize });
}

export function useOrganizationActivity() {
    return useFetch<OrganizationActivity[]>(ORGANIZATION_ACTIVITY, {
        keepError: true,
        keepPrevious: true,
    });
}

export function useFindingSummary(f: FindingQuery) {
    return useFetch<FindingSummary>(withQuery("/api/v1/findings/summary", findingParams(f)), {
        keepError: true,
        keepPrevious: true,
    });
}

export function useFindingGroups(f: FindingQuery, by: "severity" | "host" | "organization") {
    const sp = findingParams(f);
    sp.set("by", by);
    return useFetch<{ items: FindingGroup[] }>(withQuery("/api/v1/findings/groups", sp), {
        keepError: true,
        keepPrevious: true,
    });
}

export function useFinding(findingID: number) {
    return useFetch<Finding>(`/api/v1/findings/${findingID}`);
}

export const updateFinding = (
    id: number,
    body: {
        title?: string;
        severity?: string;
        status?: string;
        category?: string;
        summary?: string;
        body_md?: string;
        boundaries?: string;
        remark?: string;
        /** 传入即整体替换受影响资产列表。 */
        asset_refs?: string[];
    },
) =>
    saveRow<FindingWrite>(`/api/v1/findings/${id}`, "PUT", body, {
        refetch: REFETCH_FINDINGS,
    });

export const deleteFinding = (id: number) => deleteRow(`/api/v1/findings/${id}`, { refetch: REFETCH_FINDINGS });

export interface ProbeQuery {
    organizationID?: number;
    resourceID?: number;
    resourceKind?: string;
    status?: string;
    query?: string;
}

export function useProbesList(f: ProbeQuery, pageSize = PAGE.pageSize) {
    const sp = new URLSearchParams();
    if (f.organizationID) sp.set("organization_id", String(f.organizationID));
    if (f.resourceID) sp.set("resource_id", String(f.resourceID));
    if (f.resourceKind && f.resourceKind !== "all") sp.set("resource_kind", f.resourceKind);
    if (f.status && f.status !== "all") sp.set("status", f.status);
    if (f.query) sp.set("q", f.query);
    return useList<Probe>(withQuery("/api/v1/probes", sp), {
        pageSize,
        refetchInterval: (items) => (items?.some(surveyActive) ? SURVEY_POLL : false),
    });
}

export function useResourceProbes(resourceID: number) {
    return useFetch<Page<Probe>>(resourceID > 0 ? `/api/v1/probes?resource_id=${resourceID}&limit=20` : null, {
        refetchInterval: (p) => (p?.items.some(surveyActive) ? SURVEY_POLL : false),
    });
}

export function useProbe(probeID: number) {
    return useFetch<Probe>(probeID > 0 ? `/api/v1/probes/${probeID}` : null, {
        refetchInterval: (p) => (p && surveyActive(p) ? SURVEY_POLL : false),
    });
}

export function useProbeRoutePreview(resourceID: number | null) {
    return useFetch<RoutePlan>(resourceID ? `/api/v1/probes/preview?resource_id=${resourceID}` : null);
}

export function useProbeRoutePreviews(resourceIDs: readonly number[], bridgeID = 0) {
    return useFetchMany<RoutePlan>(
        resourceIDs.map((id) =>
            bridgeID > 0
                ? `/api/v1/probes/preview?resource_id=${id}&bridge_id=${bridgeID}`
                : `/api/v1/probes/preview?resource_id=${id}`,
        ),
    );
}

export const cancelProbe = (id: number) =>
    command<Probe>(`/api/v1/probes/${id}/cancel`, "POST", undefined, {
        refetch: REFETCH_PROBES,
    });

export const triggerProbe = (resourceID: number, remark?: string, bridgeID = 0) =>
    saveRow<{ probe: Probe; route: RoutePlan }>(
        "/api/v1/probes",
        "POST",
        {
            resource_id: resourceID,
            bridge_id: bridgeID > 0 ? bridgeID : undefined,
            remark: remark || undefined,
        },
        { refetch: REFETCH_PROBES },
    );

export async function triggerProbes(resourceIDs: readonly number[], remark?: string, bridgeID = 0) {
    const results = await Promise.all(
        resourceIDs.map((id) =>
            command<{ probe: Probe; route: RoutePlan }>("/api/v1/probes", "POST", {
                resource_id: id,
                bridge_id: bridgeID > 0 ? bridgeID : undefined,
                remark: remark || undefined,
            }),
        ),
    );
    const queued = results.filter((r) => r.ok).length;
    const failed = results.flatMap((r) => (r.ok ? [] : [r.message]));
    if (queued > 0) refetchWhere(REFETCH_PROBES);
    return { queued, failed };
}

export function useProbeRulesList(query: string, kind: string, enabledFilter: "all" | "enabled" | "disabled") {
    const sp = new URLSearchParams();
    if (query) sp.set("q", query);
    if (kind && kind !== "all") sp.set("kind", kind);
    if (enabledFilter === "enabled") sp.set("enabled", "true");
    if (enabledFilter === "disabled") sp.set("enabled", "false");
    return useList<ProbeRule>(withQuery("/api/v1/probe-rules", sp), PAGE);
}

export const saveProbeRule = (
    editingID: number | null,
    body: {
        name: string;
        kind: ProbeRuleKind;
        category: string;
        pattern: string;
        spec: Record<string, unknown>;
        description: string;
        enabled: boolean;
    },
) =>
    editingID
        ? saveRow<ProbeRule>(`/api/v1/probe-rules/${editingID}`, "PUT", body, {
              refetch: REFETCH_PROBE_RULES,
          })
        : saveRow<ProbeRule>("/api/v1/probe-rules", "POST", body, {
              refetch: REFETCH_PROBE_RULES,
          });

export const deleteProbeRule = (id: number) => deleteRow(`/api/v1/probe-rules/${id}`, { refetch: REFETCH_PROBE_RULES });

// ---- 探针配置（全局与组织）----

export function useGlobalProbeSettings(enabled = true) {
    return useFetch<ProbeSettings>(enabled ? "/api/v1/probe-settings" : null);
}

export const saveGlobalProbeSettings = (body: ProbeSettingsInput) =>
    saveRow<ProbeSettings>("/api/v1/probe-settings", "PUT", body, {
        refetch: REFETCH_PROBE_SETTINGS,
    });

export function useOrganizationProbeSettings(organizationID: number, enabled = true) {
    return useFetch<OrganizationProbeSettings>(
        enabled && organizationID > 0 ? `/api/v1/organizations/${organizationID}/probe-settings` : null,
    );
}

export const saveOrganizationProbeSettings = (organizationID: number, body: ProbeSettingsInput) =>
    saveRow<OrganizationProbeSettings>(`/api/v1/organizations/${organizationID}/probe-settings`, "PUT", body, {
        refetch: REFETCH_PROBE_SETTINGS,
    });

export const resetOrganizationProbeSettings = (organizationID: number) =>
    command<OrganizationProbeSettings>(`/api/v1/organizations/${organizationID}/probe-settings`, "DELETE", undefined, {
        refetch: REFETCH_PROBE_SETTINGS,
    });

// ---- 测绘派生（全局与组织）----

export function useGlobalSurveyDerivation(enabled = true) {
    return useFetch<SurveyDerivation>(enabled ? "/api/v1/survey-derivation" : null);
}

export const saveGlobalSurveyDerivation = (body: SurveyDerivationInput) =>
    saveRow<SurveyDerivation>("/api/v1/survey-derivation", "PUT", body, {
        refetch: REFETCH_SURVEY_DERIVATION,
    });

export function useOrganizationSurveyDerivation(organizationID: number, enabled = true) {
    return useFetch<OrganizationSurveyDerivation>(
        enabled && organizationID > 0 ? `/api/v1/organizations/${organizationID}/survey-derivation` : null,
    );
}

export const saveOrganizationSurveyDerivation = (organizationID: number, body: SurveyDerivationInput) =>
    saveRow<OrganizationSurveyDerivation>(`/api/v1/organizations/${organizationID}/survey-derivation`, "PUT", body, {
        refetch: REFETCH_SURVEY_DERIVATION,
    });

export const resetOrganizationSurveyDerivation = (organizationID: number) =>
    command<OrganizationSurveyDerivation>(
        `/api/v1/organizations/${organizationID}/survey-derivation`,
        "DELETE",
        undefined,
        {
            refetch: REFETCH_SURVEY_DERIVATION,
        },
    );

// ---- 排除规则 ----

export interface ExclusionQuery {
    organizationID: number;
    kind?: string;
    category?: string;
    action?: string;
    enabled?: "all" | "enabled" | "disabled";
    query?: string;
}

export function useExclusionsList(f: ExclusionQuery, pageSize = PAGE.pageSize) {
    const sp = new URLSearchParams();
    sp.set("organization_id", String(Math.max(0, f.organizationID)));
    if (f.kind && f.kind !== "all") sp.set("kind", f.kind);
    if (f.category && f.category !== "all") sp.set("category", f.category);
    if (f.action) sp.set("action", f.action);
    if (f.enabled === "enabled") sp.set("enabled", "true");
    if (f.enabled === "disabled") sp.set("enabled", "false");
    if (f.query) sp.set("q", f.query);
    return useList<Exclusion>(withQuery("/api/v1/exclusions", sp), { pageSize });
}

/** 更新排除规则时剥离 organization_id（作用域仅创建时确定）。 */
export function saveExclusion(editingID: number | null, body: ExclusionInput) {
    if (!editingID)
        return saveRow<Exclusion>("/api/v1/exclusions", "POST", body, {
            refetch: REFETCH_EXCLUSIONS,
        });
    const { organization_id: _scope, ...patch } = body;
    return saveRow<Exclusion>(`/api/v1/exclusions/${editingID}`, "PUT", patch, {
        refetch: REFETCH_EXCLUSIONS,
    });
}

export const deleteExclusion = (id: number) => deleteRow(`/api/v1/exclusions/${id}`, { refetch: REFETCH_EXCLUSIONS });

export const batchCreateExclusions = (body: {
    organization_id: number;
    text: string;
    category?: ExclusionCategory;
    action?: ExclusionAction;
    reason?: string;
    expires_at?: string | null;
}) =>
    command<ExclusionBatchResult>("/api/v1/exclusions/batch", "POST", body, {
        refetch: REFETCH_EXCLUSIONS,
    });

export const testExclusion = (organizationID: number, target: string) =>
    command<ExclusionMatchResult>("/api/v1/exclusions/test", "POST", {
        organization_id: Math.max(0, organizationID),
        target,
    });

export const cloneGlobalExclusions = (organizationID: number) =>
    command<{ cloned: number }>(
        `/api/v1/organizations/${organizationID}/exclusions/clone`,
        "POST",
        {},
        {
            refetch: REFETCH_EXCLUSIONS,
        },
    );

export function useExpkit() {
    return useFetch<ExpkitPage>("/api/v1/expkit/rules");
}

export function useExpkitDetail(id: string | null) {
    return useFetch<ExpkitDetail>(id ? `/api/v1/expkit/rules/${encodeURIComponent(id)}` : null);
}

export function useExpkitRuleSource(id: string | null) {
    return useFetch<ExpkitExistingRuleSource>(id ? `/api/v1/expkit/rules/${encodeURIComponent(id)}/source` : null);
}

export function useExpkitIntakesList(scope: IntakeScope, query: string) {
    return useList<ExpkitIntake>(withQuery("/api/v1/expkit/intakes", intakeParams(scope, query)), PAGE);
}

/** 关键词命中的录入在各状态下的数量，与列表共用同一个检索。 */
export function useExpkitIntakeCounts(query: string) {
    return useFetch<ExpkitIntakeCounts>(withQuery("/api/v1/expkit/intakes/counts", intakeQuery(query)), {
        keepPrevious: true,
    }).data;
}

/** 审阅中的录入；列表翻页或筛选变化后仍按编号读取最新状态。 */
export function useExpkitIntake(id: number | null) {
    return useFetch<ExpkitIntake>(id !== null ? `/api/v1/expkit/intakes/${id}` : null).data;
}

export const createExpkitIntake = (input: ExpkitCreateIntakeInput) =>
    saveRow<ExpkitIntake>("/api/v1/expkit/intakes", "POST", input, {
        refetch: REFETCH_EXPKIT,
    });

export const approveExpkitIntake = (id: number, note = "") =>
    command<ExpkitIntake>(`/api/v1/expkit/intakes/${id}/approve`, "POST", note.trim() ? { note: note.trim() } : {}, {
        refetch: REFETCH_EXPKIT,
    });

export const rejectExpkitIntake = (id: number, note = "") =>
    command<ExpkitIntake>(`/api/v1/expkit/intakes/${id}/reject`, "POST", note.trim() ? { note: note.trim() } : {}, {
        refetch: REFETCH_EXPKIT,
    });

/** 按 sha256 安装终审草稿；409 intake.snapshotChanged 表示草稿已更新。 */
export const installExpkitIntake = (id: number, sha256: string, allowOverride: boolean) =>
    command<ExpkitInstallResult>(
        `/api/v1/expkit/intakes/${id}/install`,
        "POST",
        { sha256, allow_override: allowOverride },
        { refetch: REFETCH_EXPKIT },
    );

export function useExpkitAuthorForm(sessionID: number | null) {
    const base = useFormSessionByID(sessionID);
    const drafts = React.useMemo(
        () =>
            (base.form?.items ?? [])
                .filter(
                    (it): it is Record<string, unknown> =>
                        typeof it.id === "string" && typeof it.profile_yaml === "string" && Array.isArray(it.files),
                )
                .map((it) => it as unknown as ExpkitDraft),
        [base.form?.items],
    );
    return { ...base, drafts };
}

export function useDocker() {
    return useFetch<DockerSnapshot>("/api/v1/docker");
}

export const pullDockerImage = (image: string) =>
    command<DockerSnapshot>("/api/v1/docker/images/pull", "POST", { image }, { refetch: REFETCH_DOCKER });

export const removeDockerImage = (image: string) =>
    deleteRow(`/api/v1/docker/images?${new URLSearchParams({ image })}`, {
        refetch: REFETCH_DOCKER,
    });

export interface WorkspaceConcurrency {
    max_task_concurrency: number;
}

/** Motive 工作空间并发任务上限（默认 12，0 为不限）。 */
export function useWorkspaceConcurrency(organizationID: number) {
    return useFetch<WorkspaceConcurrency>(organizationID > 0 ? pluginPath("motive", organizationID, "config") : null);
}

export const setWorkspaceConcurrency = (organizationID: number, maxTaskConcurrency: number) =>
    command<WorkspaceConcurrency>(
        pluginPath("motive", organizationID, "config"),
        "PUT",
        { max_task_concurrency: maxTaskConcurrency },
        { refetch: [pluginPath("motive", organizationID, "config")] },
    );

// ---- 浏览器会话 ----

export interface BrowserSessionQuery {
    organizationID?: number;
    status?: string;
    query?: string;
}

export function useBrowserHealth(enabled = true) {
    const res = useFetch<OverviewData>(enabled ? "/api/v1/overview" : null, {
        keepError: true,
    });
    return { ...res, data: res.data?.browser };
}

export function useBrowserSessionsList(f: BrowserSessionQuery | null, pageSize = PAGE.pageSize) {
    let path: string | null = null;
    if (f) {
        const sp = new URLSearchParams();
        if (f.organizationID) sp.set("organization_id", String(f.organizationID));
        if (f.status && f.status !== "all") sp.set("status", f.status);
        if (f.query) sp.set("q", f.query);
        path = withQuery("/api/v1/browser-sessions", sp);
    }
    return useList<BrowserSession>(path, { pageSize });
}

export const openBrowserSession = (body: {
    organization_id: number;
    origin: string;
    name?: string;
    bridge?: string;
    context_options?: BrowserContextOptions;
    ttl_sec?: number;
    remark?: string;
}) =>
    saveRow<BrowserSession>("/api/v1/browser-sessions", "POST", body, {
        refetch: REFETCH_BROWSERS,
    });

export const hibernateBrowserSession = (id: number) =>
    command<BrowserSession>(`/api/v1/browser-sessions/${id}/hibernate`, "POST", undefined, {
        refetch: REFETCH_BROWSERS,
    });

export const closeBrowserSession = (id: number) =>
    command<BrowserSession>(`/api/v1/browser-sessions/${id}/close`, "POST", undefined, { refetch: REFETCH_BROWSERS });

/** 获取或续期接管租约（同时唤醒休眠会话），租约期内独占浏览器控制权。 */
export const acquireBrowserLease = (id: number) =>
    command<BrowserSession>(`/api/v1/browser-sessions/${id}/lease`, "POST", undefined, { refetch: REFETCH_BROWSERS });

/** 释放接管租约；keepalive 保障页面卸载时请求发出。 */
export const releaseBrowserLease = (id: number) =>
    command<BrowserSession>(`/api/v1/browser-sessions/${id}/lease`, "DELETE", undefined, {
        keepalive: true,
        refetch: REFETCH_BROWSERS,
    });

export function useBrowserSession(id: number) {
    return useFetch<BrowserSession>(id > 0 ? `/api/v1/browser-sessions/${id}` : null);
}

export function useBrowserScreen(sessionID: number | null) {
    return useFetch<BrowserScreenFrame>(
        sessionID !== null ? `/api/v1/browser-sessions/${sessionID}/screen?quality=75` : null,
    );
}

export type BrowserStreamEnd = "session_inactive" | "lease_ended" | "stream_closed" | "error";

/** 订阅接管实时画面流，结束时触发一次 onEnd 并返回取消函数（重连由调用方控制）。 */
export function followBrowserScreen(
    sessionID: number,
    onFrame: (frame: BrowserScreenFrame) => void,
    onEnd: (reason: BrowserStreamEnd) => void,
): () => void {
    const ac = new AbortController();
    let ended = false;
    const end = (reason: BrowserStreamEnd) => {
        if (ended || ac.signal.aborted) return;
        ended = true;
        onEnd(reason);
    };
    streamEvents(
        `/api/v1/browser-sessions/${sessionID}/screen/stream?quality=70`,
        ac.signal,
        (data) => {
            const ev = JSON.parse(data) as
                { kind: "frame"; frame: BrowserScreenFrame } | { kind: "end"; reason: BrowserStreamEnd };
            if (ev.kind === "frame") onFrame(ev.frame);
            else end(ev.reason);
        },
        () => {},
    ).then(
        () => end("stream_closed"),
        () => end("error"),
    );
    return () => ac.abort();
}

/** 发送单步接管交互并返回最新画面（高频调用，跳过列表刷新）。 */
export const sendBrowserInput = (sessionID: number, input: BrowserTakeoverInput) =>
    command<BrowserScreenFrame>(`/api/v1/browser-sessions/${sessionID}/input`, "POST", input);
