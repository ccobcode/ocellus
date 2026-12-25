import { Badge, CategoryTag, type SearchOption, type Status, StatusBadge, WidestOf } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import {
    AlertTriangle,
    ArrowLeftRight,
    Asterisk,
    Cable,
    CalendarX,
    CircleDot,
    CloudCog,
    Eye,
    Fingerprint,
    GitCommitVertical,
    GitFork,
    Globe,
    KeyRound,
    Lock,
    LockOpen,
    Network,
    Pin,
    Radio,
    Route,
    ScanSearch,
    Server,
    ShieldHalf,
    Tag,
    Terminal,
    Waypoints,
    Workflow,
    type LucideIcon,
} from "lucide-react";
import { type MessageKey, type T, useT } from "@/i18n";
import {
    type Bridge,
    type BridgeHop,
    type Node,
    PROBE_RULE_CATEGORIES,
    PROBE_RULE_KINDS,
    RESOURCE_KINDS,
    type RoutePlan,
} from "@/ocellus/lib/client";

export { StatusBadge };

/** 业务状态到视觉态的映射：run 仅用于进行中作业，活跃/开启态归为 done。 */
export function statusToVisual(status: string): Status {
    switch (status) {
        case "running":
        case "authoring":
        case "compiling":
        case "retesting":
            return "run";
        case "pending":
        case "queued":
        case "draft":
            return "pause";
        case "open":
        case "active":
        case "met":
        case "valid":
        case "done":
        case "completed":
        case "succeeded":
        case "ready":
        case "fixed":
        case "installed":
            return "done";
        case "failed":
            return "fail";
        // 已确认的漏洞是待处置的事项，不是失败：红色只留给严重度与故障
        case "confirmed":
            return "todo";
        case "abandoned":
        case "invalid":
        case "accepted":
        case "false_positive":
        case "archived":
        case "exited":
        case "closed":
        case "rejected":
            return "stop";
        default:
            return "idle";
    }
}

export function browserStatusVisual(status: string): Status {
    switch (status) {
        case "active":
            return "done";
        case "hibernated":
            return "pause";
        default:
            return "stop";
    }
}

/** 运行中容器按开启态（done）渲染，其余同 statusToVisual。 */
export const containerStatusVisual = (state: string): Status => (state === "running" ? "done" : statusToVisual(state));

export type NodeState = "online" | "offline" | "waiting" | "upgrade" | "revoked";

export function nodeState(n: {
    status: string;
    needs_upgrade: boolean;
    last_heartbeat_at?: string | null;
    online: boolean;
}): NodeState {
    if (n.status === "revoked") return "revoked";
    if (n.needs_upgrade) return "upgrade";
    if (!n.last_heartbeat_at) return "waiting";
    return n.online ? "online" : "offline";
}

export const NODE_VISUAL: Record<NodeState, Status> = {
    online: "done",
    offline: "idle",
    waiting: "pause",
    upgrade: "fail",
    revoked: "stop",
};

export const nodeNeedsAttention = (n: Node) => {
    const state = nodeState(n);
    return state === "offline" || state === "waiting" || state === "upgrade";
};

export function HttpMethodBadge({ method }: { method: string }) {
    return (
        <Badge size="sm" variant="outline" icon={Route} className="font-mono uppercase">
            {method}
        </Badge>
    );
}

export function ProtocolBadge({ protocol, security }: { protocol?: string; security?: string }) {
    if (!protocol && security !== "tls") return <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;
    const tls = security === "tls";
    return (
        <Badge size="sm" variant="neutral" icon={tls ? Lock : Network} className="max-w-full font-mono">
            <span className="truncate">{protocol || "tls"}</span>
        </Badge>
    );
}

export function TransportBadge({ transport }: { transport: string }) {
    return (
        <Badge size="sm" variant="outline" icon={Cable} className="font-mono uppercase">
            {transport}
        </Badge>
    );
}

export function CertExpiredBadge({ label }: { label: string }) {
    return (
        <Badge size="sm" variant="danger" icon={CalendarX}>
            {label}
        </Badge>
    );
}

export function CertSANTag({ value }: { value: string }) {
    return (
        <Badge size="sm" variant="neutral" icon={Globe} className="font-mono font-normal">
            {value}
        </Badge>
    );
}

export function CurrentResolutionBadge({ label }: { label: string }) {
    return (
        <Badge size="sm" variant="outline" icon={Eye}>
            {label}
        </Badge>
    );
}

export function HostKindBadge({ kind, even = false }: { kind: "ip" | "domain"; even?: boolean }) {
    const t = useT();
    const label = t(`hosts.kind.${kind}`);
    return (
        <Badge size="sm" variant="outline" icon={kind === "ip" ? Server : Globe}>
            {even ? <WidestOf of={[t("hosts.kind.ip"), t("hosts.kind.domain")]}>{label}</WidestOf> : label}
        </Badge>
    );
}

export function HostSourceBadge({ source, even = false }: { source: "registered" | "derived"; even?: boolean }) {
    const t = useT();
    const label = t(`hosts.source.${source}`);
    return (
        <Badge
            size="sm"
            variant={source === "registered" ? "neutral" : "outline"}
            icon={source === "registered" ? Pin : GitFork}
        >
            {even ? <WidestOf of={[t("hosts.source.registered"), t("hosts.source.derived")]}>{label}</WidestOf> : label}
        </Badge>
    );
}

export function HostProvenanceBadge({ side, even = false }: { side: "source" | "derived"; even?: boolean }) {
    const t = useT();
    const label = t(side === "source" ? "hosts.provenance.source" : "hosts.source.derived");
    return (
        <Badge size="sm" variant="outline" icon={side === "source" ? GitCommitVertical : GitFork}>
            {even ? <WidestOf of={[t("hosts.provenance.source"), t("hosts.source.derived")]}>{label}</WidestOf> : label}
        </Badge>
    );
}

export function AssetKindBadge({ kind, even = false }: { kind: "endpoint" | "site"; even?: boolean }) {
    const t = useT();
    const label = t(kind === "site" ? "assets.kind.site" : "assets.kind.endpoint");
    return (
        <Badge size="sm" variant="outline" icon={kind === "site" ? Globe : Radio}>
            {even ? <WidestOf of={[t("assets.kind.endpoint"), t("assets.kind.site")]}>{label}</WidestOf> : label}
        </Badge>
    );
}

/** 网桥跳数：首跳为执行节点本身，不计入。 */
export const routeHops = (route: readonly BridgeHop[]) => route.length - (route[0]?.kind === "node" ? 1 : 0);

export function RouteTag({ route }: { route: readonly BridgeHop[] }) {
    const t = useT();
    const hops = routeHops(route);
    return (
        <CategoryTag icon={Route}>
            {hops === 0 ? t("probes.route.direct") : t("probes.hopsCount", { count: hops })}
        </CategoryTag>
    );
}

export function RouteModeTag({ plan }: { plan: Pick<RoutePlan, "mode" | "bridge_name"> }) {
    const t = useT();
    switch (plan.mode) {
        case "bridge":
            return plan.bridge_name ? (
                <CategoryTag icon={Waypoints} className="font-mono">
                    {plan.bridge_name}
                </CategoryTag>
            ) : null;
        case "pinned":
            return <CategoryTag icon={Pin}>{t("resource.route.title")}</CategoryTag>;
        case "computed":
            return <CategoryTag icon={Route}>{t("probes.route.computed")}</CategoryTag>;
        default:
            return null;
    }
}

export function routePointText(point: BridgeHop): string {
    return (
        point.label ||
        (point.kind === "node"
            ? `#${point.node_id ?? ""}`
            : point.kind === "resource"
              ? point.address || `#${point.resource_id ?? ""}`
              : point.proxy_url || "")
    );
}

// 系统写入的派生/提取方法键（hosts.source_method、resources.source_method）；会话写入的自由文本原样显示。
const SOURCE_METHODS: Readonly<Record<string, MessageKey>> = {
    dns: "sourceMethod.dns",
    cname: "sourceMethod.cname",
    cert: "sourceMethod.cert",
    origin: "sourceMethod.origin",
    proxy_config: "sourceMethod.proxyConfig",
    hosts_file: "sourceMethod.hostsFile",
    config_file: "sourceMethod.configFile",
    process_env: "sourceMethod.processEnv",
    shell_history: "sourceMethod.shellHistory",
    container_env: "sourceMethod.containerEnv",
    expkit_draft: "sourceMethod.expkitDraft",
};

export const sourceMethodText = (t: T, method: string) => {
    const key = SOURCE_METHODS[method];
    return key ? t(key) : method;
};

const known = <K extends string>(list: readonly K[], v: string): v is K => (list as readonly string[]).includes(v);

/** 资源种类，探针规则种类与类别的界面名；未知取值原样显示。 */
export const resourceKindLabel = (t: T, kind: string) =>
    known(RESOURCE_KINDS, kind) ? t(`resources.kind.${kind}`) : kind;
export const probeRuleKindLabel = (t: T, kind: string) =>
    known(PROBE_RULE_KINDS, kind) ? t(`probes.rules.kind.${kind}`) : kind;
export const probeCategoryLabel = (t: T, category: string) =>
    known(PROBE_RULE_CATEGORIES, category) ? t(`probes.rules.category.${category}`) : category;

export function ResourceKindTag({ kind }: { kind: string }) {
    const t = useT();
    return <CategoryTag icon={KeyRound}>{resourceKindLabel(t, kind)}</CategoryTag>;
}

export function ProbeRuleKindTag({ kind }: { kind: string }) {
    const t = useT();
    return <CategoryTag icon={ScanSearch}>{probeRuleKindLabel(t, kind)}</CategoryTag>;
}

export function ProbeCategoryTag({ category }: { category: string }) {
    const t = useT();
    return <CategoryTag icon={Tag}>{probeCategoryLabel(t, category)}</CategoryTag>;
}

export function BucketExposureBadge({ exposure }: { exposure: string }) {
    const variant = exposure === "public-write" ? "danger" : exposure === "public-read-list" ? "warning" : "outline";
    const icon = exposure.startsWith("public-") ? LockOpen : exposure === "private-readable-by-key" ? KeyRound : Lock;
    return (
        <Badge size="sm" variant={variant} icon={icon} className="max-w-full font-mono font-normal">
            <span className="truncate">{exposure}</span>
        </Badge>
    );
}

export function CDNBadge({ kind, provider }: { kind: "cdn" | "waf" | "cloud"; provider: string }) {
    const t = useT();
    return (
        <Badge
            size="sm"
            variant={kind === "cloud" ? "outline" : "warning"}
            icon={kind === "cloud" ? CloudCog : ShieldHalf}
            className="max-w-full"
        >
            <span className="shrink-0">{t(`hosts.cdnKind.${kind}`)}</span>
            <span className="truncate font-normal">{provider}</span>
        </Badge>
    );
}

export function RelationKindTag({ kind }: { kind: string }) {
    return (
        <Badge size="sm" variant="outline" icon={ArrowLeftRight} className="font-mono uppercase">
            {kind}
        </Badge>
    );
}

export function NodeTaskKindBadge({ kind }: { kind: string }) {
    return (
        <Badge size="sm" variant="neutral" icon={Workflow} className="font-mono">
            {kind}
        </Badge>
    );
}

export function RuleTag({ label }: { label: string }) {
    return (
        <Badge size="sm" variant="outline" icon={Tag} className="font-mono font-normal">
            {label}
        </Badge>
    );
}

export function SchemeTag({ scheme }: { scheme: string }) {
    return (
        <Badge size="sm" variant="neutral" icon={Globe} className="font-mono">
            {scheme}
        </Badge>
    );
}

export function RequirementBadge({ required, label }: { required: boolean; label: string }) {
    return (
        <Badge size="sm" variant={required ? "warning" : "outline"} icon={required ? Asterisk : CircleDot}>
            {label}
        </Badge>
    );
}

export function PortSpecTag({ name, protocol, port }: { name: string; protocol: string; port: string | number }) {
    return (
        <Badge size="sm" variant="outline" icon={Cable} className="font-mono font-normal">
            {name}
            <span className="text-muted-foreground">{protocol.toUpperCase()}</span>
            <span className="text-muted-foreground">{port}</span>
        </Badge>
    );
}

export function DraftDigestTag({ sha256 }: { sha256: string }) {
    return (
        <Badge
            size="sm"
            variant="outline"
            icon={Fingerprint}
            title={`SHA-256 ${sha256}`}
            className="font-mono font-normal"
        >
            {sha256.slice(0, 12)}
        </Badge>
    );
}

export function AssetMatchTag({ label }: { label: string }) {
    return (
        <Badge size="sm" variant="neutral" icon={Server}>
            {label}
        </Badge>
    );
}

export function NetworkKindBadge({ kind, networkKey }: { kind: "public" | "local" | "private"; networkKey?: string }) {
    const t = useT();
    const pendingLan = kind === "private" && Boolean(networkKey?.startsWith("lan:"));
    const variant = pendingLan ? "warning" : kind === "private" ? "neutral" : "outline";
    const icon = kind === "public" ? Globe : kind === "local" ? Terminal : pendingLan ? AlertTriangle : Network;
    const labelKey = pendingLan ? "networks.kind.lan" : (`networks.kind.${kind}` as const);
    return (
        <Badge size="sm" variant={variant} icon={icon}>
            {t(labelKey)}
        </Badge>
    );
}

export function NetworkKeyTag({ networkKey, kind }: { networkKey: string; kind?: "public" | "local" | "private" }) {
    const pendingLan = networkKey.startsWith("lan:");
    const isLocal = kind === "local" || networkKey.startsWith("local:");
    const isPublic = kind === "public" || networkKey === "public";
    const variant = pendingLan ? "warning" : isPublic || isLocal ? "outline" : "neutral";
    const icon = isPublic ? Globe : isLocal ? Terminal : pendingLan ? AlertTriangle : Network;
    return (
        <Badge size="sm" variant={variant} icon={icon} className="max-w-full font-mono font-normal">
            <span className="truncate">{networkKey}</span>
        </Badge>
    );
}

export function ExecutableTag() {
    return (
        <Badge size="sm" variant="outline" icon={Terminal} className="font-mono font-normal">
            +x
        </Badge>
    );
}

export interface Tally {
    key: string;
    icon: LucideIcon;
    count?: number | null;
    label: string;
}

export function TallyTags({ items }: { items: Tally[] }) {
    const shown = items.filter((it) => (it.count ?? 0) > 0);
    if (shown.length === 0) return <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;
    return (
        <span
            data-tally-tags=""
            title={shown.map((it) => it.label).join("\n")}
            className="flex min-w-0 items-center gap-1 overflow-hidden"
        >
            {shown.map((it) => (
                <CategoryTag key={it.key} icon={it.icon} data-tally={it.key}>
                    {it.label}
                </CategoryTag>
            ))}
        </span>
    );
}

export const bridgeOption = (t: T, bridge: Bridge): SearchOption => ({
    key: String(bridge.id),
    label: bridge.name,
    notes: [
        bridge.organization_id === 0 && t("bridges.scope.globalShort"),
        bridge.reach_networks.map((n) => n.key).join(", "),
    ],
});

export function BridgeHopBadge({ hop }: { hop: BridgeHop }) {
    const t = useT();
    const icon = hop.kind === "node" ? Server : hop.kind === "resource" ? KeyRound : Waypoints;
    const variant = hop.kind === "node" ? "outline" : "neutral";
    const text =
        hop.label ||
        (hop.kind === "node"
            ? `#${hop.node_id ?? ""}`
            : hop.kind === "resource"
              ? hop.address || `#${hop.resource_id ?? ""}`
              : hop.proxy_url || t("bridges.hop.proxy"));
    return (
        <Badge size="sm" variant={variant} icon={icon} className="min-w-0 max-w-44 shrink font-mono font-normal">
            <span className="truncate">{text}</span>
        </Badge>
    );
}

export function BridgeStatusBadge({ bridge }: { bridge: { enabled: boolean; ready: boolean; problem?: string } }) {
    const t = useT();
    if (!bridge.enabled) return <StatusBadge size="sm" status="stop" label={t("common.disabled")} />;
    return bridge.ready ? (
        <StatusBadge size="sm" status="done" label={t("bridges.status.ready")} />
    ) : (
        <StatusBadge size="sm" status="pause" label={t("bridges.status.notReady")} title={bridge.problem} />
    );
}
