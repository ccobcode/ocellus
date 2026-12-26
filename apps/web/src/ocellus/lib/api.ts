/** Ocellus 接口数据契约；请求与 hook 定义在 client.ts。 */

export interface CountItem {
    key: string;
    count: number;
}

export interface Distribution {
    total: number;
    items: CountItem[];
}

export interface AssetStats {
    hosts: number;
    endpoints: number;
    sites: number;
    certificates: number;
    fingerprints: number;
    fingerprints_enabled: number;
    seen_last_24h: number;
    top_ports: Distribution;
    top_protocols: Distribution;
    top_technologies: Distribution;
    top_countries: Distribution;
}

export interface OverviewData {
    counts: {
        organizations: number;
        assets: number;
        paths: number;
        resources: number;
        findings: number;
    };
    asset_stats: AssetStats;
    surveys_active?: number;
    probes_active?: number;
    fingerprint_intakes_open?: number;
    expkit_count: number;
    expkit_intakes_open?: number;
    docker_available: boolean;
    browser: BrowserHealth;
    docker_images: number;
}

export interface AuthUser {
    username: string;
}

export interface CaptchaData {
    id: string;
    image: string;
}

export interface PathRecord {
    id: number;
    key: string;
    organization_id: number;
    host: string;
    port: number;
    method: string;
    path: string;
    description?: string;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export type ResourceKind =
    | "ssh"
    | "mysql"
    | "postgresql"
    | "redis"
    | "mongodb"
    | "aws"
    | "alibaba-cloud"
    | "tencent-cloud"
    | "s3"
    | "openai"
    | "anthropic"
    | "other";

export const RESOURCE_KINDS: ResourceKind[] = [
    "ssh",
    "mysql",
    "postgresql",
    "redis",
    "mongodb",
    "aws",
    "alibaba-cloud",
    "tencent-cloud",
    "s3",
    "openai",
    "anthropic",
    "other",
];

export const isProbeableResourceKind = (tp: string): boolean => tp !== "" && tp !== "other";

export interface Resource {
    id: number;
    key?: string;
    organization_id: number;
    host_id?: number;
    host_key?: string;
    /** 单资源覆盖路由（代理口令已脱敏），缺省时按当前拓扑计算。 */
    route?: BridgeHop[];
    network_id?: number;
    network_key?: string;
    kind: ResourceKind;
    title?: string;
    summary?: string;
    address?: string;
    username?: string;
    extra?: Record<string, unknown>;
    source?: string;
    source_method?: string;
    source_host_id?: number;
    source_host_key?: string;
    source_resource_id?: number;
    has_secret: boolean;
    status: "valid" | "invalid";
    remark?: string;
    created_at: string;
    updated_at: string;
}

/** 入组织闸门略过的引用；reason 为 "excluded" 或错误 key。 */
export interface WriteSkip {
    ref: string;
    reason: string;
}

export interface ResourceWrite extends Resource {
    skipped?: WriteSkip[];
}

export type NetworkKind = "public" | "local" | "private";

export interface Network {
    id: number;
    key: string;
    kind: NetworkKind;
    name: string;
    organization_id?: number;
    owner_host_id?: number;
    owner_host?: string;
    cidr?: string;
    hosts: number;
    bridges: number;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export interface NetworkAssignResult {
    network: Network;
    assigned: boolean;
    admitted: number;
    already: number;
    refused: number;
}

export const networkOwnerless = (n: { kind: string; organization_id?: number | null }) =>
    n.kind === "private" && !n.organization_id;

export type OrganizationDeleteCount =
    | "surveys_cancelled"
    | "probes_cancelled"
    | "resources"
    | "findings"
    | "paths"
    | "memberships"
    | "exclusions"
    | "bridges"
    | "probe_settings"
    | "survey_derivation"
    | "ownerless_networks"
    | "ownerless_nodes"
    | "unavailable_global_bridges";

export interface OrganizationDeletePreview {
    organization: { id: number; name: string };
    counts: Partial<Record<OrganizationDeleteCount, number>>;
    items: {
        ownerless_networks?: {
            id: number;
            key: string;
            kind: NetworkKind;
            hosts: number;
        }[];
        ownerless_nodes?: { id: number; name: string }[];
        /** 借用该组织资源作跳点的全局网桥。 */
        unavailable_global_bridges?: {
            id: number;
            name: string;
            is_default: boolean;
        }[];
    };
}

export interface HostNetwork {
    host_id: number;
    host?: string;
    host_network_id?: number;
    network_id: number;
    network_key: string;
    kind: NetworkKind;
    name: string;
    organization_id?: number;
    local_ip?: string;
    created_at: string;
    updated_at: string;
}

export interface HostBrief {
    id: number;
    key: string;
    kind: HostKind;
    source_method?: string;
}

export interface NetworkKeyRewrite {
    from: string;
    to: string;
}

export interface NetworkMergeConflict {
    source_host_id: number;
    target_host_id: number;
    address: string;
    source_assets: number;
    target_assets: number;
}

export interface NetworkMergePreview {
    source: Network;
    target: Network;
    direct_move_count: number;
    rewrite_examples: NetworkKeyRewrite[];
    conflicts: NetworkMergeConflict[];
    resources_rebound: number;
}

export type BridgeHopKind = "node" | "resource" | "proxy";

export const BRIDGE_HOP_KINDS: readonly BridgeHopKind[] = ["node", "resource", "proxy"];

export interface BridgeHop {
    kind: BridgeHopKind;
    node_id?: number;
    resource_id?: number;
    address?: string;
    proxy_url?: string;
    label?: string;
}

export interface BridgeNetworkRef {
    id: number;
    key: string;
    name?: string;
}

export interface Bridge {
    id: number;
    organization_id: number;
    /** 链尾在调用方组织可见范围内可达的网络平面 ID。 */
    reach: number[];
    reach_networks: BridgeNetworkRef[];
    name: string;
    hops: BridgeHop[];
    is_default: boolean;
    tun: boolean;
    expose: boolean;
    enabled: boolean;
    remark?: string;
    ready: boolean;
    /** 启用但未就绪的原因。 */
    problem?: string;
    created_at: string;
    updated_at: string;
}

export interface BridgeEffectiveView {
    organization_id: number;
    inherited: boolean;
    effective?: Bridge;
    global?: Bridge;
    custom?: Bridge;
}

export interface BridgeCreateInput {
    organization_id: number;
    name: string;
    hops: BridgeHop[];
    is_default?: boolean;
    tun?: boolean;
    expose?: boolean;
    remark?: string;
}

export interface BridgeUpdateInput {
    name?: string;
    hops?: BridgeHop[];
    is_default?: boolean;
    tun?: boolean;
    expose?: boolean;
    enabled?: boolean;
    remark?: string;
}

export interface BridgeTokenView {
    expose: boolean;
    gateway_user: string;
    auth_token: string;
    socks5_url?: string;
    http_url?: string;
}

export interface BridgeTestResult {
    ok: boolean;
    exit_kind: string;
    latency_ms: number;
    error?: string;
    /** 要求验证 Tor 出口时的结果。 */
    tor?: { is_tor: boolean; ip: string };
}

export interface BridgeHealth {
    listen_addr: string;
    listening: boolean;
    connected_nodes: number;
}

/** 资产 Graph 节点种类（"all" 为全局视图根节点）。 */
export type AssetGraphKind =
    "all" | "organization" | "node" | "bridge" | "network" | "host" | "asset" | "resource" | "finding";

/** 资产 Graph 有向边：拓扑归属/可达关系与派生血缘（derived，harvested）。 */
export type AssetGraphRel =
    | "has_organization"
    | "has_network"
    | "has_bridge"
    | "has_resource"
    | "has_finding"
    | "resident"
    | "member"
    | "in_network"
    | "owns"
    | "has_asset"
    | "affected_by"
    | "a"
    | "aaaa"
    | "cname"
    | "cert"
    | "origin"
    | "grants"
    | "hop"
    | "pinned_via"
    | "derived"
    | "harvested";

/** 资产 Graph 节点；key 形如 <kind>:<id>，type 为种类内细分。 */
export interface AssetGraphNode {
    key: string;
    kind: AssetGraphKind;
    id: number;
    type: string;
    label: string;
    detail?: string;
    status: string;
    organization_id?: number;
    children: number;
}

/** 节点按（rel，dir，kind）聚合的邻居分组；provenance 为真表示纯派生血缘。 */
export interface AssetGraphGroup {
    rel: AssetGraphRel;
    dir: "in" | "out";
    kind: AssetGraphKind;
    provenance?: boolean;
    total: number;
    nodes: AssetGraphNode[];
}

export interface AssetGraphPage {
    provenance?: boolean;
    total: number;
    nodes: AssetGraphNode[];
}

export interface TopologyOrg {
    id: number;
    key: string;
    name: string;
}

export interface TopologyNode {
    id: number;
    name: string;
    network_id: number;
    status: string;
    online: boolean;
    needs_upgrade: boolean;
    last_heartbeat_at?: string;
    instance_name?: string;
}

export interface TopologyBridge {
    id: number;
    organization_id: number;
    name: string;
    enabled: boolean;
    is_default: boolean;
    effective_default: boolean;
    tun: boolean;
    ready: boolean;
    problem?: string;
    hops: BridgeHop[];
    reach: number[];
}

export interface TopologyNetwork {
    id: number;
    key: string;
    kind: NetworkKind;
    name?: string;
    cidr?: string;
    organization_id?: number | null;
    owner_host_id?: number | null;
    hosts: number;
    resources: number;
    plan: RoutePlan;
}

export interface TopologyHost {
    id: number;
    key: string;
    kind: HostKind;
    network_id: number;
    attached_network_ids?: number[];
    local_network_id?: number;
    cdn?: string;
    source_host_id?: number | null;
    assets: number;
}

/** 拓扑中的资源；foothold 表示可作为跳板进入更深网络平面。 */
export interface TopologyResource {
    id: number;
    organization_id: number;
    kind: ResourceKind;
    label: string;
    address?: string;
    username?: string;
    status: string;
    network_id?: number | null;
    host_id?: number | null;
    route?: BridgeHop[];
    source_host_id?: number | null;
    source_resource_id?: number | null;
    source_method?: string;
    summary?: string;
    foothold?: boolean;
}

export interface TopologyAsset {
    id: number;
    host_id: number;
    kind: AssetKind;
    label: string;
    detail?: string;
    protocol?: string;
    status: string;
}

export interface TopologyFinding {
    id: number;
    organization_id: number;
    title: string;
    severity: string;
    category: string;
    status: string;
    asset_ids?: number[];
    host_ids?: number[];
}

/** 拓扑快照；unlocated_resources 为有地址但未确定平面的资源总数。 */
export interface TopologyView {
    organization_id: number;
    organization?: TopologyOrg;
    effective_bridge_id?: number;
    nodes: TopologyNode[];
    bridges: TopologyBridge[];
    networks: TopologyNetwork[];
    hosts: TopologyHost[];
    resources: TopologyResource[];
    assets: TopologyAsset[];
    findings: TopologyFinding[];
    unlocated_resources: number;
}

export interface ResourceValue extends Resource {
    password: string;
}

export type AssetKind = "endpoint" | "site";

export type HostKind = "ip" | "domain";

export type HostSource = "registered" | "derived";

export type CDNKind = "cdn" | "waf" | "cloud";

export type RelationKind = "a" | "aaaa" | "cname" | "cert" | "origin";

export interface Asset {
    kind: AssetKind;
    id: number;
    key?: string;
    host_id: number;
    network_id?: number;
    network_key?: string;
    host: string;
    ip?: string;
    hostname?: string;
    port: number;
    transport: string;
    protocol?: string;
    security: string;
    status: string;
    remark?: string;
    raw_banner?: string;
    banner_sha256?: string;
    http_status_code?: number;
    http_title?: string;
    http_headers?: string;
    body_sha256?: string;
    headers_sha256?: string;
    icon_hash?: number;
    icon_md5?: string;
    icon_sha256?: string;
    certificate_sha256?: string;
    certificate_subject?: string;
    certificate_issuer?: string;
    certificate_not_before?: string;
    certificate_not_after?: string;
    certificate_sans?: string[];
    certificate_serial?: string;
    tls_version?: string;
    tls_cipher?: string;
    technologies: string[];
    country?: string;
    asn?: number;
    asn_name?: string;
    os?: string;
    first_seen_at: string;
    last_seen_at: string;
    created_at: string;
    updated_at: string;
}

/** 资产台账的一行：资产与其主机的成员组织。 */
export interface AssetRow extends Asset {
    organizations: number[];
}

export interface AssetRef {
    id: number;
    kind: AssetKind;
    host: string;
    port: number;
    transport: string;
    label: string;
}

export interface HostRelation {
    kind: RelationKind;
    direction: "out" | "in";
    host_id: number;
    host: string;
    first_seen_at: string;
    last_seen_at: string;
}

export interface HostMembership {
    source: HostSource;
    sources: string[];
    created_by_kind: string;
    created_by_id: string;
    remark?: string;
    created_at: string;
}

export interface HostRow {
    id: number;
    network_id?: number;
    network_key?: string;
    key: string;
    kind: HostKind;
    ip?: string;
    domain?: string;
    source_method?: string;
    source_host_id?: number;
    source_host?: string;
    source_survey_id?: number;
    asn?: number;
    asn_name?: string;
    country?: string;
    city?: string;
    os?: string;
    cdn?: string;
    cdn_kind?: CDNKind;
    scanned_at?: string;
    probed_at?: string;
    remark?: string;
    created_at: string;
    updated_at: string;
    assets: number;
    relations: HostRelation[];
    organizations: number[];
    membership?: HostMembership;
    survey?: { id: number; status: string; error?: string };
}

/** 派生图主机节点（包含非组织成员的来源主机）。 */
export interface DerivationHost {
    id: number;
    key: string;
    kind: HostKind;
    assets: number;
}

/** 主机进入组织的单条来路；缺省 source_host_id 表示显式登记。 */
export interface DerivationEntry {
    organization_id: number;
    host_id: number;
    source_host_id?: number;
    relations: RelationKind[];
    created_at: string;
}

export interface Derivation {
    hosts: DerivationHost[];
    entries: DerivationEntry[];
}

/** 主机登记项；origin_of 声明该 IP 作为源站对应的域名。 */
export interface HostRegisterItem {
    target: string;
    origin_of?: string;
    remark?: string;
}

export interface RegisteredRef {
    id: number;
    label: string;
    created: boolean;
}

export interface AssetRegistration {
    target: string;
    host?: HostRow;
    already_registered: boolean;
    asset?: RegisteredRef;
    path?: RegisteredRef;
    error?: string;
}

export interface HostRegistration {
    target: string;
    host?: HostRow;
    survey?: Survey;
    already_registered: boolean;
    warning?: string;
    error?: string;
}

export interface Certificate {
    sha256: string;
    serial?: string;
    subject?: string;
    issuer?: string;
    not_before?: string;
    not_after?: string;
    sans: string[];
}

export interface AssetDetail {
    protocol?: string;
    security: string;
    status: string;
    raw_banner?: string;
    banner_sha256?: string;
    http_status_code?: number;
    http_title?: string;
    http_headers?: string;
    http_body?: string;
    body_sha256?: string;
    headers_sha256?: string;
    icon_hash?: number;
    icon_md5?: string;
    icon_sha256?: string;
    tls_version?: string;
    tls_cipher?: string;
    certificate: Certificate | null;
    technologies: string[];
    first_seen_at: string;
    last_seen_at: string;
}

export interface EndpointDetail extends AssetDetail {
    id: number;
    port: number;
    transport: string;
}

export interface SiteRef {
    id: number;
    hostname: string;
    port: number;
    protocol?: string;
    security: string;
    status: string;
    http_status_code?: number;
    http_title?: string;
    technologies: string[];
    first_seen_at: string;
    last_seen_at: string;
}

export interface RelatedItem {
    kind: AssetKind;
    id: number;
    ip?: string;
    hostname?: string;
    port: number;
}

export interface Related {
    by_certificate: RelatedItem[];
    by_icon: RelatedItem[];
    by_asn: Array<{ ip: string }>;
}

export interface HostDetail {
    host: HostRow;
    networks?: HostNetwork[];
    local_network?: Network;
    local_assets?: Asset[];
    derived_hosts?: HostBrief[];
    relations: HostRelation[];
    endpoints: EndpointDetail[];
    sites: SiteRef[];
    related: Related;
}

export interface SiteIP {
    ip: string;
    asn?: number;
    asn_name?: string;
    country?: string;
    first_seen_at: string;
    last_seen_at: string;
}

export interface AssetDetailView {
    asset: AssetDetail & {
        id: number;
        kind: AssetKind;
        host_id: number;
        host: string;
        ip?: string;
        hostname?: string;
        port: number;
        transport: string;
    };
    host: HostRow;
    ips: SiteIP[];
    related: Related;
}

export interface Fingerprint {
    id: number;
    key: string;
    name: string;
    category: string;
    rule_dsl: string;
    description?: string;
    enabled: boolean;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export const FINDING_CATEGORIES = [
    "broken-access-control",
    "security-misconfiguration",
    "supply-chain-failures",
    "cryptographic-failures",
    "injection",
    "insecure-design",
    "authentication-failures",
    "integrity-failures",
    "logging-alerting-failures",
    "exceptional-conditions",
    "other",
] as const;

export type FindingCategory = (typeof FINDING_CATEGORIES)[number];

export interface Finding {
    id: number;
    key: string;
    organization_id: number;
    title: string;
    severity: string;
    status: string;
    category: FindingCategory | string;
    expkit_rule_id: string;
    summary: string;
    body_md?: string;
    boundaries?: string;
    derivation_reason?: string;
    asset_ids?: number[];
    assets?: AssetRef[];
    /** 无端口的主机级受影响目标 ID。 */
    host_ids?: number[];
    hosts?: HostBrief[];
    remark?: string;
    created_at: string;
    updated_at: string;
}

export interface FindingWrite extends Finding {
    skipped?: WriteSkip[];
}

export interface ResourceGroup {
    key: string;
    label: string;
    total: number;
    statuses: Partial<Record<"valid" | "invalid", number>>;
}

/** 按根域分组的主机统计；key 为 "none" 表示无关联域名的 IP 组。 */
export interface HostGroup {
    key: string;
    hosts: number;
    domains: number;
    ips: number;
    assets: number;
}

export interface HostFacet {
    key: string;
    label?: string;
    hosts: number;
}

export interface HostTotals {
    hosts: number;
    domains: number;
    ips: number;
    with_assets: number;
    /** 从未完成测绘的主机数 */
    unsurveyed: number;
    assets: number;
    asns: HostFacet[];
    countries: HostFacet[];
}

/** 漏洞分组统计；key 按分组维度为严重度，组织或主机（"none" 表示无受影响资产）。 */
export interface FindingGroup {
    key: string;
    label: string;
    total: number;
    severities: Partial<Record<string, number>>;
}

export interface FindingSummary {
    total: number;
    severities: Partial<Record<string, number>>;
    categories: Partial<Record<string, number>>;
    statuses: Partial<Record<string, number>>;
    open: Partial<Record<string, number>>;
    open_hosts: number;
    open_assets: number;
    open_organizations: number;
}

export interface RouteCandidate {
    host_id: number;
    host_key: string;
    network_id: number;
    network_key: string;
    network_name: string;
    cidr?: string;
}

export type RouteMode = "direct" | "bridge" | "pinned" | "computed" | "unreachable";

export interface RoutePlan {
    reachable: boolean;
    mode: RouteMode;
    bridge_id?: number;
    bridge_name?: string;
    target_host_id?: number;
    target_host?: string;
    target_address?: string;
    target_network_id: number;
    target_network: string;
    entry_node_id?: number;
    entry_node_name?: string;
    entry_network_id: number;
    entry_network: string;
    route: BridgeHop[];
    summary: string;
    reason?: string;
    candidates?: RouteCandidate[];
}

export interface Probe {
    id: number;
    key?: string;
    organization_id: number;
    resource_id: number;
    resource_label?: string;
    resource_kind: ResourceKind;
    created_by_id?: string;
    bridge_name?: string;
    route: BridgeHop[];
    assigned_node_id?: number;
    node_id?: number;
    node_name?: string;
    lease_expires_at?: string;
    attempts: number;
    progress: Record<string, unknown>;
    result: Record<string, unknown>;
    error?: string;
    started_at?: string;
    finished_at?: string;
    status: SurveyStatus;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export type ProbeRuleKind = "file_harvest" | "file_secret" | "db_table" | "bucket_object" | "host_config" | "host_fact";

export const PROBE_RULE_KINDS: ProbeRuleKind[] = [
    "file_harvest",
    "file_secret",
    "db_table",
    "bucket_object",
    "host_config",
    "host_fact",
];

export const PROBE_RULE_CATEGORIES = [
    "credential",
    "config",
    "cloud",
    "database",
    "storage",
    "proxy",
    "identity",
    "finance",
    "runtime",
    "other",
] as const;

export interface ProbeRule {
    id: number;
    key: string;
    name: string;
    kind: ProbeRuleKind;
    category: string;
    pattern?: string;
    spec: Record<string, unknown>;
    description?: string;
    enabled: boolean;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export type ExclusionKind = "cidr" | "ip_range" | "domain";
export const EXCLUSION_KINDS: readonly ExclusionKind[] = ["cidr", "ip_range", "domain"];

export type ExclusionCategory = "legal" | "infrastructure" | "custom";
export const EXCLUSION_CATEGORIES: readonly ExclusionCategory[] = ["legal", "infrastructure", "custom"];
/** 排除规则拦截范围：all 阻断全部准入与动作，survey 仅阻断测绘，probe 仅阻断探针。 */
export type ExclusionAction = "all" | "survey" | "probe";
export const EXCLUSION_ACTIONS: readonly ExclusionAction[] = ["all", "survey", "probe"];

export interface Exclusion {
    id: number;
    organization_id: number;
    kind: ExclusionKind;
    pattern: string;
    category: ExclusionCategory;
    action: ExclusionAction;
    reason: string;
    enabled: boolean;
    expires_at?: string;
    created_at: string;
    updated_at: string;
}

export interface ExclusionInput {
    organization_id?: number;
    kind?: ExclusionKind | "";
    pattern: string;
    category?: ExclusionCategory;
    action?: ExclusionAction;
    reason?: string;
    enabled?: boolean;
    expires_at?: string | null;
}

export interface ExclusionBatchItem {
    input: string;
    exclusion?: Exclusion;
    created: boolean;
    error?: string;
}

export interface ExclusionBatchResult {
    items: ExclusionBatchItem[];
    created: number;
    skipped: number;
    failed: number;
}

export interface ExclusionMatchResult {
    target: string;
    host: string;
    excluded: boolean;
    match?: {
        id: number;
        kind: ExclusionKind;
        pattern: string;
        category: ExclusionCategory;
        action: ExclusionAction;
        reason: string;
    };
}

export type AutoSurveyScope = "off" | "public" | "all";
export const AUTO_SURVEY_SCOPES: readonly AutoSurveyScope[] = ["off", "public", "all"];

export interface ProbeSettings {
    organization_id: number;
    auto_probe: boolean;
    auto_kinds: string[];
    auto_survey_scope: AutoSurveyScope;
    max_keys: number;
    updated_at: string;
}

export interface ProbeSettingsInput {
    auto_probe: boolean;
    auto_kinds: string[];
    auto_survey_scope: AutoSurveyScope;
    max_keys: number;
}

export interface OrganizationProbeSettings {
    organization_id: number;
    inherited: boolean;
    effective: ProbeSettings;
    global: ProbeSettings;
    custom?: ProbeSettings;
}

export interface SurveyDerivation {
    organization_id: number;
    auto_scope: AutoSurveyScope;
    max_depth: number;
    updated_at: string;
}

export interface SurveyDerivationInput {
    auto_scope: AutoSurveyScope;
    max_depth: number;
}

export interface OrganizationSurveyDerivation {
    organization_id: number;
    inherited: boolean;
    effective: SurveyDerivation;
    global: SurveyDerivation;
    custom?: SurveyDerivation;
}

export interface ExpkitEntry {
    id: string;
    name: string;
    description: string;
    builtin?: boolean;
    severity?: string;
    category?: string;
    tags?: string[];
    fingerprint?: string;
    has_payload: boolean;
    payload_required?: boolean;
    schemes: string[];
    image: string;
    image_ready: boolean;
    timeout: number;
}

export interface ExpkitTarget {
    type: string;
    description: string;
    literal?: string;
    schemes?: string[];
}

export interface ExpkitPayload {
    description: string;
    required?: boolean;
    schema?: Record<string, unknown>;
}

export interface ExpkitEnvSpec {
    name: string;
    required: boolean;
    default?: string | null;
}

export interface ExpkitPort {
    name: string;
    protocol: string;
    port?: number | null;
}

export interface ExpkitDetail extends ExpkitEntry {
    entrypoint: string[];
    target: ExpkitTarget;
    payload?: ExpkitPayload;
    env?: ExpkitEnvSpec[];
    ports: ExpkitPort[];
}

export interface ExpkitBrokenEntry {
    id: string;
    error: string;
}

export interface ExpkitPage {
    items: ExpkitEntry[];
    total: number;
    broken?: ExpkitBrokenEntry[];
}

export type ExpkitIntakeStatus = "pending" | "authoring" | "installed" | "rejected";

export interface ExpkitIntake {
    id: number;
    expkit_rule_id: string;
    title: string;
    rationale: string;
    vulnerability: string;
    fingerprint_hint: string;
    reproduction_md: string;
    target_hint: string;
    source_organization_id: number;
    source_session_id: number;
    source_finding_id: number;
    /** 来源漏洞的标题（漏洞已删除时仍在）。 */
    source_finding_title?: string;
    source_asset_ids: number[];
    status: ExpkitIntakeStatus;
    form_session_id: number;
    /** 批准时给编写者的意见。 */
    review_note: string;
    /** 驳回或安装时的说明。 */
    decision_note?: string;
    installed_sha256: string;
    created_at: string;
    updated_at: string;
}

/** 关键词命中的录入在各状态下的数量。 */
export type ExpkitIntakeCounts = Record<ExpkitIntakeStatus, number>;

export interface ExpkitCreateIntakeInput {
    expkit_rule_id: string;
    title: string;
    vulnerability: string;
    rationale?: string;
    fingerprint_hint?: string;
    reproduction_md?: string;
    target_hint?: string;
    source_organization_id?: number;
    source_finding_id?: number;
}

export interface ExpkitDraftFile {
    path: string;
    content: string;
    executable?: boolean;
}

export interface ExpkitDraft {
    id: string;
    profile_yaml: string;
    files: ExpkitDraftFile[];
    notes?: string;
}

export interface ExpkitDraftWarning {
    code: string;
    message: string;
    path?: string;
}

export interface ExpkitExistingRuleSource {
    id: string;
    builtin: boolean;
    image: string;
    profile_yaml: string;
    files: ExpkitDraftFile[];
}

export interface ExpkitDraftValidation {
    valid: boolean;
    entry: ExpkitEntry;
    detail: ExpkitDetail;
    content_sha256: string;
    existing?: ExpkitExistingRuleSource;
    warnings?: ExpkitDraftWarning[];
    matched_assets?: number;
}

/** 录入终审快照；第二道闸门审阅 items 末项并按 sha256 锁定安装。 */
export interface IntakeSnapshot<D, V> {
    sha256: string;
    items: IntakeSnapshotItem<D, V>[];
}

export interface IntakeSnapshotItem<D, V> {
    draft: D;
    validation?: V;
    error?: string;
}

export type ExpkitIntakeSnapshot = IntakeSnapshot<ExpkitDraft, ExpkitDraftValidation>;

export interface ExpkitInstallResult {
    detail: ExpkitDetail;
    content_sha256: string;
    overrode: boolean;
    intake?: ExpkitIntake;
}

export type FingerprintIntakeStatus = "pending" | "authoring" | "installed" | "rejected";

export interface FingerprintIntake {
    id: number;
    fingerprint_key: string;
    name: string;
    category: string;
    rationale: string;
    evidence_md: string;
    dsl_hint: string;
    source_organization_id: number;
    source_session_id: number;
    source_asset_ids: number[];
    status: FingerprintIntakeStatus;
    form_session_id: number;
    /** 批准时给编写者的意见。 */
    review_note: string;
    /** 驳回或安装时的说明。 */
    decision_note?: string;
    installed_fingerprint_id: number;
    installed_sha256?: string;
    created_at: string;
    updated_at: string;
}

/** 关键词命中的录入在各状态下的数量。 */
export type FingerprintIntakeCounts = Record<FingerprintIntakeStatus, number>;

export interface FingerprintCreateIntakeInput {
    name: string;
    category?: string;
    rationale: string;
    evidence_md?: string;
    dsl_hint?: string;
    source_organization_id?: number;
    source_asset_ids?: number[];
}

export interface FingerprintDraft {
    name: string;
    category: string;
    rule_dsl: string;
    description?: string;
    enabled?: boolean;
    notes?: string;
}

export interface FingerprintDraftWarning {
    code: string;
    message: string;
}

export interface FingerprintDraftValidation {
    valid: boolean;
    normalized: Fingerprint;
    existing?: Fingerprint;
    warnings?: FingerprintDraftWarning[];
    matched_assets?: number;
    sample_assets?: Asset[];
}

export type FingerprintIntakeSnapshot = IntakeSnapshot<FingerprintDraft, FingerprintDraftValidation>;

export interface FingerprintInstallResult {
    fingerprint: Fingerprint;
    overrode: boolean;
    intake?: FingerprintIntake;
}

export interface DockerStatus {
    socket: string;
    available: boolean;
    server_version?: string;
    os?: string;
    arch?: string;
    containers_running: number;
    containers_total: number;
    images_total: number;
    error?: string;
}

export interface DockerImageRow {
    id: string;
    repo_tags: string[];
    size: number;
    created: number;
    containers: number;
}

export interface DockerContainerRow {
    id: string;
    names: string[];
    image: string;
    state: string;
    status: string;
    created: number;
}

export interface DockerSnapshot {
    status: DockerStatus;
    images: DockerImageRow[];
    containers: DockerContainerRow[];
}

export type SurveyStatus = "queued" | "running" | "succeeded" | "failed";

export interface Survey {
    id: number;
    organization_id?: number;
    host_id: number;
    host: string;
    port?: number;
    depth?: number;
    source_survey_id?: number;
    created_by_kind: string;
    created_by_id: string;
    status: SurveyStatus;
    error?: string;
    summary: {
        ips?: number;
        cdn_ips?: number;
        derived?: number;
        assets?: number;
    };
    tasks: {
        total: number;
        queued: number;
        running: number;
        succeeded: number;
        failed: number;
    };
    started_at?: string;
    finished_at?: string;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export type NodeTaskKind = "ip" | "domain";

export interface NodeTask {
    id: number;
    key: string;
    kind: NodeTaskKind;
    payload: { domain?: string; ip?: string; port?: number; ports?: number[] };
    status: SurveyStatus;
    node_id?: number;
    node_name?: string;
    /** 指定的执行节点（路线起点）；为空时由目标平面任意在线节点领取。 */
    assigned_node_id?: number;
    route?: { kind: string; host?: string; address?: string }[];
    attempts: number;
    lease_expires_at?: string;
    progress: Record<string, unknown>;
    result: Record<string, unknown>;
    error?: string;
    started_at?: string;
    finished_at?: string;
    created_at: string;
    updated_at: string;
}

export interface SurveyDetail {
    survey: Survey;
    tasks: NodeTask[];
}

/** 节点状态；online 表示令牌有效且近一分钟内有心跳，needs_upgrade 表示协议版本不匹配。 */
export interface Node {
    id: number;
    network_id?: number;
    name: string;
    instance_id?: string;
    instance_name?: string;
    version?: string;
    protocol: number;
    capacity: number;
    running: number;
    last_heartbeat_at?: string;
    online: boolean;
    needs_upgrade: boolean;
    status: "active" | "revoked";
    remark?: string;
    created_at: string;
    updated_at: string;
}

export interface NodeCreated {
    node: Node;
    token: string;
}

export interface MCPToken {
    id: number;
    organization_id: number;
    name: string;
    created_at: string;
}

export interface MCPTokenCreated {
    mcp_token: MCPToken;
    token: string;
}

export type NotificationKind = "telegram";

export type NotificationEvent = "finding_found" | "finding_changed" | "goal_met" | "work_stopped";

/** 漏洞通知的最低等级，low 即所有等级。 */
export type NotificationScope = "low" | "medium" | "high" | "critical";

export const NOTIFICATION_SCOPES: NotificationScope[] = ["low", "medium", "high", "critical"];

/** 通知渠道的可编辑字段；settings 为各通知服务自己的接收配置。 */
export interface NotificationChannelFields {
    name: string;
    kind: NotificationKind;
    settings: Record<string, string>;
    /** 消息语言。 */
    locale: "en" | "zh-CN";
    enabled: boolean;
    events: NotificationEvent[];
    min_severity: NotificationScope;
}

/** 全局通知渠道；服务凭据只写不读。 */
export interface NotificationChannel extends NotificationChannelFields {
    id: number;
    last_sent_at: string | null;
    last_error: string;
    created_at: string;
}

/** 已有渠道的 secret 留空表示沿用已存凭据。 */
export type NotificationChannelInput = NotificationChannelFields & { secret: string };

export type BrowserSessionStatus = "active" | "hibernated" | "closed";

export interface BrowserViewportSize {
    width: number;
    height: number;
}

export interface BrowserContextOptions {
    viewport?: BrowserViewportSize;
    user_agent?: string;
    locale?: string;
    timezone_id?: string;
}

export interface BrowserSession {
    id: number;
    key?: string;
    organization_id: number;
    name?: string;
    origin: string;
    bridge_name?: string;
    context_options?: BrowserContextOptions;
    cookie_names: string[];
    current_url?: string;
    active_tab_id?: string;
    ttl_sec: number;
    last_active_at: string;
    expires_at?: string;
    status: BrowserSessionStatus;
    /** 控制方为 "operator" 时携带 lease_holder 与 lease_expires_at。 */
    controller: "session" | "operator";
    lease_holder?: string;
    lease_expires_at?: string;
    remark?: string;
    created_at: string;
    updated_at: string;
}

export interface BrowserHealth {
    available: boolean;
    error?: string;
    containers: number;
    max_containers: number;
    active_sessions: number;
}

export interface BrowserTabMeta {
    tab_id: string;
    url: string;
    active: boolean;
}

export interface BrowserScreenFrame {
    tab_id: string;
    url: string;
    title: string;
    width: number;
    height: number;
    mime_type: string;
    data_base64: string;
    tabs: BrowserTabMeta[];
    /** 仅在单帧查询与交互响应帧中返回。 */
    cookie_names?: string[];
    state_dirty?: boolean;
}

export interface BrowserTakeoverInput {
    kind:
        | "click"
        | "move"
        | "down"
        | "up"
        | "wheel"
        | "type"
        | "key"
        | "navigate"
        | "back"
        | "forward"
        | "reload"
        | "tab_switch"
        | "tab_new"
        | "tab_close";
    tab_id?: string;
    target_tab_id?: string;
    x?: number;
    y?: number;
    dx?: number;
    dy?: number;
    button?: "left" | "right" | "middle";
    double?: boolean;
    text?: string;
    key?: string;
    url?: string;
    quality?: number;
}

// ---- 变更种类与读数映射 ----

const READ = {
    overview: "/api/v1/overview",
    organizations: "/api/v1/organizations",
    deletePreview: "/api/v1/organizations/*/delete-preview",
    organizationProbeSettings: "/api/v1/organizations/*/probe-settings",
    organizationSurveyDerivation: "/api/v1/organizations/*/survey-derivation",
    mcpTokens: "/api/v1/organizations/*/mcp-tokens",
    networks: "/api/v1/networks",
    bridges: "/api/v1/bridges",
    assets: "/api/v1/assets",
    paths: "/api/v1/paths",
    hosts: "/api/v1/hosts",
    surveys: "/api/v1/surveys",
    exclusions: "/api/v1/exclusions",
    fingerprints: "/api/v1/fingerprints",
    fingerprintIntakes: "/api/v1/fingerprints/intakes",
    resources: "/api/v1/resources",
    findings: "/api/v1/findings",
    graph: "/api/v1/graph",
    probes: "/api/v1/probes",
    probeRules: "/api/v1/probe-rules",
    notificationChannels: "/api/v1/notification-channels",
    probeSettings: "/api/v1/probe-settings",
    surveyDerivation: "/api/v1/survey-derivation",
    expkit: "/api/v1/expkit",
    expkitIntakes: "/api/v1/expkit/intakes",
    browserSessions: "/api/v1/browser-sessions",
    nodes: "/api/v1/nodes",
} as const;

/** 组织变更或未识别种类时的全量重取列表（节点由心跳轮询刷新）。 */
export const OCELLUS_READS: readonly string[] = [
    READ.overview,
    READ.organizations,
    READ.networks,
    READ.bridges,
    READ.assets,
    READ.paths,
    READ.hosts,
    READ.surveys,
    READ.exclusions,
    READ.fingerprints,
    READ.resources,
    READ.findings,
    READ.graph,
    READ.probes,
    READ.probeRules,
    READ.probeSettings,
    READ.surveyDerivation,
    READ.expkit,
    READ.browserSessions,
];

/** 流水实体种类（internal/journal Kind）到受影响读取 URL 前缀的映射。 */
export const KIND_READS: Readonly<Record<string, readonly string[]>> = {
    organization: OCELLUS_READS,
    exclusion: [READ.exclusions, READ.hosts, READ.probes, READ.deletePreview],
    mcp_token: [READ.mcpTokens],
    network: [
        READ.networks,
        READ.hosts,
        READ.assets,
        READ.bridges,
        READ.nodes,
        READ.surveys,
        READ.probes,
        READ.resources,
        READ.graph,
        READ.deletePreview,
    ],
    host: [
        READ.hosts,
        READ.networks,
        READ.assets,
        READ.paths,
        READ.resources,
        READ.findings,
        READ.surveys,
        READ.graph,
        READ.overview,
        READ.deletePreview,
    ],
    asset: [READ.assets, READ.hosts, READ.findings, READ.paths, READ.graph, READ.overview],
    path: [READ.paths, READ.assets, READ.hosts, READ.overview, READ.deletePreview],
    fingerprint: [READ.fingerprints, READ.assets, READ.hosts, READ.expkit, READ.overview],
    fingerprint_intake: [READ.fingerprintIntakes, READ.overview],
    survey: [READ.surveys, READ.hosts, READ.nodes, READ.overview, READ.deletePreview],
    survey_derivation: [READ.surveyDerivation, READ.organizationSurveyDerivation],
    node: [READ.nodes, READ.bridges, READ.surveys, READ.probes, READ.graph, READ.deletePreview],
    probe: [READ.probes, READ.resources, READ.nodes, READ.overview, READ.deletePreview],
    probe_rule: [READ.probeRules],
    notification_channel: [READ.notificationChannels],
    probe_settings: [READ.probeSettings, READ.organizationProbeSettings],
    bridge: [
        READ.bridges,
        READ.networks,
        READ.resources,
        READ.probes,
        READ.graph,
        READ.browserSessions,
        READ.overview,
        READ.deletePreview,
    ],
    resource: [READ.resources, READ.probes, READ.bridges, READ.hosts, READ.graph, READ.overview, READ.deletePreview],
    finding: [READ.findings, READ.assets, READ.hosts, READ.graph, READ.overview, READ.deletePreview],
    expkit_rule: [READ.expkit, READ.findings, READ.overview],
    expkit_intake: [READ.expkitIntakes, READ.overview],
    browser_session: [READ.browserSessions, READ.overview],
};

export function readsOf(kinds: readonly string[] | undefined): readonly string[] {
    if (!kinds?.length || kinds.some((k) => !Object.hasOwn(KIND_READS, k))) return OCELLUS_READS;
    return [...new Set(kinds.flatMap((k) => KIND_READS[k]))];
}

/** 组织活动读数；running_jobs 仅统计执行中的测绘与探针。 */
export interface OrganizationActivity {
    organization_id: number;
    running_jobs: number;
    last_activity_at?: string;
}
