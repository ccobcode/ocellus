import {
    BackButton,
    CategoryTag,
    chromeSurface,
    cn,
    GraphFrame,
    GraphHead,
    GraphHeadRow,
    GraphScene,
    GraphStage,
    GraphToolButton,
    GraphTools,
    type GraphView,
    graphCard,
    graphStageMessage,
    HeaderAction,
    ListEmpty,
    Popover,
    PopoverContent,
    PopoverTrigger,
    SeverityBadge,
    Skeleton,
    StatusBadge,
    textLink,
} from "@ocellus/design";
import { ArrowRight, Info, KeyRound, Maximize2, ShieldAlert, Waypoints, ZoomIn, ZoomOut } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { errText } from "@/lib/use-fetch";
import { Link, useRouter } from "@/navigation";
import { findingCategoryLabel, findingStatusLabel } from "@/ocellus/app/pages/findings";
import { graphHref, organizationHref, withinOrganization } from "@/ocellus/app/places";
import { hostHref, StatusDot } from "@/ocellus/components/asset-kit";
import { backPillLabel, MobileNavButton, OwnTab } from "@/ocellus/components/page-header";
import {
    AssetKindBadge,
    BridgeHopBadge,
    HostKindBadge,
    NetworkKindBadge,
    RouteModeTag,
    RouteTag,
    sourceMethodText,
    statusToVisual,
} from "@/ocellus/components/status";
import {
    assetGraphConfig,
    type ExpandableGroup,
    GRAPH_KINDS,
    highlightTopology,
    isRingKey,
    readableBox,
    ringKeyOf,
    type TopologyItem,
    type TopologyLabels,
    type TopologyScene,
    topologyScene,
    unlocatedResource,
} from "@/ocellus/graph/model";
import {
    type AssetGraphKind,
    type AssetGraphNode,
    type BridgeHop,
    fetchAssetGraphPage,
    isProbeableResourceKind,
    type RoutePlan,
    type TopologyView,
    useAssetTopology,
    useProbeRoutePreview,
} from "@/ocellus/lib/client";
import { defineTabKind, keyOfTab, useOpenInWorkspace, type WorkspaceTab } from "@/window";
import { wantTab } from "@/window/lib/places";
import type { TabOf } from "@/window/tab-host";
import { WorkspaceFilter } from "@/window/workspace-filter";

declare module "@/window/tab-host" {
    interface WorkspaceTabMap {
        /** 组织内资产拓扑 Graph 标签 (每组织复用单标签并更新聚焦节点). */
        "asset-graph": { organization: number; node: string };
    }
}

export function AssetGraphButton({
    organizationID,
    scoped,
    focus,
}: {
    organizationID: number;
    scoped: boolean;
    focus?: string;
}) {
    const t = useT();
    const node = focus ?? (organizationID > 0 ? `organization:${organizationID}` : "all:0");
    return (
        <HeaderAction icon={Waypoints} href={graphHref(scoped ? organizationID : undefined, node)}>
            {t("graph.open")}
        </HeaderAction>
    );
}

export function KindGlyph({
    kind,
    solid = true,
    className,
}: {
    kind: AssetGraphKind | "group";
    solid?: boolean;
    className?: string;
}) {
    const shape = {
        all: <circle cx="7" cy="7" r="5.6" />,
        organization: <circle cx="7" cy="7" r="5.6" />,
        node: <rect x="2.2" y="2.2" width="9.6" height="9.6" rx="1.6" />,
        bridge: <path d="M7 1.6 12.6 11.8H1.4z" />,
        network: <path d="M7 1.2 12.8 7 7 12.8 1.2 7z" />,
        host: <path d="M4.2 1.8h5.6L12.6 7l-2.8 5.2H4.2L1.4 7z" />,
        asset: <rect x="3.6" y="3.2" width="6.8" height="7.6" rx="1.6" />,
        resource: <rect x="4.4" y="1.4" width="5.2" height="11.2" rx="2.6" />,
        finding: <path d="M7 1.4 12.6 5.4 10.5 12.2H3.5L1.4 5.4z" />,
        group: <circle cx="7" cy="7" r="4.4" strokeWidth={2} />,
    }[kind];
    return (
        <svg
            aria-hidden
            viewBox="0 0 14 14"
            className={cn("size-3.5 shrink-0", className)}
            fill={solid && kind !== "group" ? "currentColor" : "none"}
            stroke="currentColor"
            strokeWidth={1.4}
            strokeLinejoin="round"
        >
            {shape}
        </svg>
    );
}

const TONE_TEXT: Record<string, string> = {
    muted: "text-muted-foreground",
    success: "text-success",
    warning: "text-warning",
    danger: "text-danger",
    critical: "text-sev-critical",
    high: "text-sev-high",
    medium: "text-sev-medium",
    low: "text-sev-low",
};

function ItemGlyph({ item, className }: { item: Pick<TopologyItem, "kind" | "tone" | "solid">; className?: string }) {
    return (
        <KindGlyph
            kind={item.kind}
            solid={item.solid}
            className={cn(TONE_TEXT[item.tone] ?? "text-foreground", className)}
        />
    );
}

function hrefOf(item: TopologyItem, organizationID: number) {
    const at = (href: string) => withinOrganization(organizationID || undefined, href);
    switch (item.kind) {
        case "node":
            return "/nodes";
        case "bridge":
            return organizationID ? organizationHref(organizationID, "bridges") : "/bridges";
        case "network":
            return organizationID
                ? `${organizationHref(organizationID, "hosts")}?network_id=${item.id}`
                : `/hosts?network_id=${item.id}`;
        case "host":
            return at(hostHref(item.title));
        case "asset":
            return at(`/assets/${item.id}`);
        case "resource":
            return at(`/resources/${item.id}`);
        case "finding":
            return at(`/findings/${item.id}`);
    }
}

function openLinkLabel(kind: TopologyItem["kind"]) {
    switch (kind) {
        case "network":
            return "graph.openHosts";
        case "bridge":
            return "graph.openBridges";
        case "node":
            return "graph.openNodes";
        default:
            return "graph.openDetail";
    }
}

function NodeTypeTag({ item }: { item: TopologyItem }) {
    switch (item.kind) {
        case "network":
            return item.type === "public" || item.type === "private" || item.type === "local" ? (
                <NetworkKindBadge kind={item.type} networkKey={item.title} />
            ) : null;
        case "host":
            return item.type === "ip" || item.type === "domain" ? <HostKindBadge kind={item.type} /> : null;
        case "asset":
            return item.type === "endpoint" || item.type === "site" ? <AssetKindBadge kind={item.type} /> : null;
        case "resource":
            return item.type ? <CategoryTag icon={KeyRound}>{item.type}</CategoryTag> : null;
        default:
            return null;
    }
}

function HopChain({
    hops,
    scene,
    onPick,
}: {
    hops: readonly BridgeHop[];
    scene: TopologyScene;
    onPick: (key: string) => void;
}) {
    if (hops.length === 0) return null;
    return (
        <div className="flex flex-wrap items-center gap-1">
            {hops.map((hop, idx) => {
                const key =
                    hop.kind === "node" && hop.node_id
                        ? `node:${hop.node_id}`
                        : hop.kind === "resource" && hop.resource_id
                          ? `resource:${hop.resource_id}`
                          : null;
                const clickable = Boolean(key && scene.items.has(key));
                return (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 点链的次序就是身份
                    <React.Fragment key={idx}>
                        {idx > 0 ? <ArrowRight className="size-3 shrink-0 text-muted-foreground" aria-hidden /> : null}
                        {clickable && key ? (
                            <button
                                type="button"
                                onClick={() => onPick(key)}
                                className="rounded-md outline-none transition-opacity hover:opacity-80 focus-ring"
                            >
                                <BridgeHopBadge hop={hop} />
                            </button>
                        ) : (
                            <BridgeHopBadge hop={hop} />
                        )}
                    </React.Fragment>
                );
            })}
        </div>
    );
}

function LineSample({ dashed = false }: { dashed?: boolean }) {
    return (
        <svg aria-hidden viewBox="0 0 28 8" className="h-2 w-7 shrink-0 text-muted-foreground">
            <path d="M1 4H22" stroke="currentColor" strokeWidth="1.5" strokeDasharray={dashed ? "3 2.5" : undefined} />
            <path d="M21 1.25 27 4l-6 2.75z" fill="currentColor" />
        </svg>
    );
}

function Legend() {
    const t = useT();
    const row = "flex items-center gap-2";
    return (
        <Popover>
            <PopoverTrigger asChild>
                <HeaderAction icon={Info}>{t("graph.legend")}</HeaderAction>
            </PopoverTrigger>
            <PopoverContent align="end" className="flex w-80 flex-col gap-3 rounded-xl px-4 py-3.5 text-xs">
                <section className="flex flex-col gap-1.5">
                    <h4 className="font-medium">{t("graph.legend.shapes")}</h4>
                    {GRAPH_KINDS.map((kind) => (
                        <span key={kind} className={row}>
                            <KindGlyph kind={kind} />
                            {t(`graph.kind.${kind}`)}
                        </span>
                    ))}
                    <span className={row}>
                        <KindGlyph kind="group" className="text-muted-foreground" />
                        {t("graph.legend.ring")}
                    </span>
                </section>
                <section className="flex flex-col gap-1.5">
                    <h4 className="font-medium">{t("graph.legend.colors")}</h4>
                    <span className={row}>
                        <KindGlyph kind="node" className="text-success" />
                        {t("graph.legend.online")}
                    </span>
                    <span className={row}>
                        <KindGlyph kind="resource" className="text-warning" />
                        {t("graph.legend.valid")}
                    </span>
                    <span className={row}>
                        <KindGlyph kind="finding" className="text-sev-high" />
                        {t("graph.legend.severity")}
                    </span>
                    <span className={row}>
                        <KindGlyph kind="network" solid={false} className="text-danger" />
                        {t("graph.legend.warning")}
                    </span>
                    <span className={row}>
                        <KindGlyph kind="asset" solid={false} className="text-muted-foreground" />
                        {t("graph.legend.down")}
                    </span>
                </section>
                <section className="flex flex-col gap-1.5">
                    <h4 className="font-medium">{t("graph.legend.lines")}</h4>
                    <span className={row}>
                        <LineSample />
                        {t("graph.legend.solid")}
                    </span>
                    <span className={row}>
                        <LineSample dashed />
                        {t("graph.legend.dashed")}
                    </span>
                </section>
            </PopoverContent>
        </Popover>
    );
}

function OverviewCard({
    topology,
    scene,
    onPick,
}: {
    topology: TopologyView;
    scene: TopologyScene;
    onPick: (key: string) => void;
}) {
    const t = useT();
    const org = topology.organization ?? null;
    const effBridge = topology.effective_bridge_id
        ? topology.bridges.find((b) => b.id === topology.effective_bridge_id)
        : undefined;
    const unreachableNets = topology.networks.filter((n) => !n.plan?.reachable);
    const unlocatedRes = topology.resources.filter(unlocatedResource);

    return (
        <aside
            aria-label={t("graph.details")}
            data-asset-graph-card={org ? "organization" : "all"}
            className={cn(graphCard, "w-80")}
        >
            <header className="flex shrink-0 items-start gap-2.5 px-3.5 pt-3">
                <span className="mt-0.5 flex shrink-0">
                    <KindGlyph kind={org ? "organization" : "all"} solid={Boolean(org)} className="size-4" />
                </span>
                <div className="min-w-0 flex-1">
                    <div className="truncate font-mono text-xs font-medium text-foreground">
                        {org ? org.name : t("graph.kind.all")}
                    </div>
                    <div className="mt-0.5 text-2xs text-muted-foreground">{t("graph.overview.subtitle")}</div>
                </div>
            </header>

            <div className="flex min-h-0 flex-col gap-3 overflow-y-auto px-3.5 py-3 text-xs">
                <div className="grid grid-cols-2 gap-2">
                    <div className="rounded-lg border border-border-subtle px-2.5 py-2">
                        <div className="text-2xs text-muted-foreground">{t("graph.overview.reachablePlanes")}</div>
                        <div className="mt-0.5 font-mono text-sm font-medium tabular-nums text-foreground">
                            {scene.stats.reachableNetworks}
                        </div>
                    </div>
                    <div className="rounded-lg border border-border-subtle px-2.5 py-2">
                        <div className="text-2xs text-muted-foreground">{t("graph.overview.activeNodes")}</div>
                        <div className="mt-0.5 font-mono text-sm font-medium tabular-nums text-foreground">
                            {topology.nodes.filter((n) => n.online).length}/{topology.nodes.length}
                        </div>
                    </div>
                </div>

                {effBridge ? (
                    <section className="flex flex-col gap-1">
                        <h4 className="text-2xs font-medium text-muted-foreground">
                            {t("graph.overview.defaultBridge")}
                        </h4>
                        <button
                            type="button"
                            onClick={() => onPick(`bridge:${effBridge.id}`)}
                            className="flex items-center gap-2 rounded-md px-1.5 py-1 text-left hover:bg-fill"
                        >
                            <KindGlyph
                                kind="bridge"
                                solid={effBridge.ready}
                                className={effBridge.ready ? "text-foreground" : "text-danger"}
                            />
                            <span className="min-w-0 flex-1 truncate font-mono text-foreground">{effBridge.name}</span>
                            <StatusBadge
                                size="sm"
                                status={effBridge.ready ? "done" : "pause"}
                                label={t(effBridge.ready ? "bridges.status.ready" : "bridges.status.notReady")}
                            />
                        </button>
                    </section>
                ) : null}

                {unreachableNets.length > 0 ? (
                    <section className="flex flex-col gap-1">
                        <h4 className="text-2xs font-medium text-danger">
                            {t("graph.overview.unreachablePlanes", {
                                count: unreachableNets.length,
                            })}
                        </h4>
                        {unreachableNets.map((n) => (
                            <button
                                key={n.id}
                                type="button"
                                onClick={() => onPick(`network:${n.id}`)}
                                className="flex items-center gap-2 rounded-md px-1.5 py-1 text-left hover:bg-fill"
                            >
                                <KindGlyph kind="network" solid={false} className="text-danger" />
                                <span className="min-w-0 flex-1 truncate font-mono text-foreground">{n.key}</span>
                            </button>
                        ))}
                    </section>
                ) : null}

                {topology.unlocated_resources > 0 ? (
                    <section className="flex flex-col gap-1">
                        <h4 className="text-2xs font-medium text-danger">
                            {t("graph.overview.unlocatedResources", {
                                count: topology.unlocated_resources,
                            })}
                        </h4>
                        {unlocatedRes.slice(0, 8).map((r) => (
                            <button
                                key={r.id}
                                type="button"
                                onClick={() => onPick(`resource:${r.id}`)}
                                className="flex items-center gap-2 rounded-md px-1.5 py-1 text-left hover:bg-fill"
                            >
                                <KindGlyph kind="resource" solid={false} className="text-danger" />
                                <span className="min-w-0 flex-1 truncate font-mono text-foreground">{r.label}</span>
                            </button>
                        ))}
                    </section>
                ) : null}
            </div>

            {org ? (
                <footer className="flex shrink-0 items-center gap-4 border-t border-border px-3.5 py-2.5">
                    <Link href={organizationHref(org.id)} className={cn("text-xs", textLink)}>
                        {t("graph.openDetail")}
                    </Link>
                </footer>
            ) : null}
        </aside>
    );
}

function NodeCard({
    item,
    topology,
    scene,
    organizationID,
    livePlan,
    livePlanLoading,
    onPick,
    onExpand,
    onClearSelection,
}: {
    item: TopologyItem;
    topology: TopologyView;
    scene: TopologyScene;
    organizationID: number;
    livePlan?: RoutePlan | null;
    livePlanLoading: boolean;
    onPick: (key: string) => void;
    onExpand: (group: ExpandableGroup) => void;
    onClearSelection: () => void;
}) {
    const t = useT();
    const kindName = t(`graph.kind.${item.kind}`);
    // 无网络归属且无地址的资源 (如令牌) 不展示可达链路
    const addressless = item.kind === "resource" && item.resource?.network_id == null && !item.resource?.address;

    const activePlan: RoutePlan | null = (() => {
        if (item.kind === "resource") {
            if (livePlan) return livePlan;
            if (item.resource?.network_id) {
                return topology.networks.find((n) => n.id === item.resource?.network_id)?.plan ?? null;
            }
            return null;
        }
        if (item.kind === "network") return item.network?.plan ?? null;
        if (item.kind === "host" && item.host) {
            return topology.networks.find((n) => n.id === item.host?.network_id)?.plan ?? null;
        }
        if (item.kind === "asset" && item.asset) {
            const h = topology.hosts.find((x) => x.id === item.asset?.host_id);
            return h ? (topology.networks.find((n) => n.id === h.network_id)?.plan ?? null) : null;
        }
        if (item.kind === "finding" && item.finding?.asset_ids?.length) {
            const firstAssetID = item.finding.asset_ids[0];
            const a = topology.assets.find((x) => x.id === firstAssetID);
            const h = a ? topology.hosts.find((x) => x.id === a.host_id) : undefined;
            return h ? (topology.networks.find((n) => n.id === h.network_id)?.plan ?? null) : null;
        }
        return null;
    })();

    // 派生血缘来源 (独立于上方实时网络可达链路)
    const provenance: {
        key: string;
        label: string;
        kind: "host" | "resource";
        method?: string;
    } | null = (() => {
        if (item.kind === "resource" && item.resource) {
            if (item.resource.source_resource_id) {
                const src = topology.resources.find((x) => x.id === item.resource?.source_resource_id);
                return {
                    key: `resource:${item.resource.source_resource_id}`,
                    label: src?.label ?? `#${item.resource.source_resource_id}`,
                    kind: "resource",
                    method: item.resource.source_method,
                };
            }
            if (item.resource.source_host_id) {
                const src = topology.hosts.find((x) => x.id === item.resource?.source_host_id);
                return {
                    key: `host:${item.resource.source_host_id}`,
                    label: src?.key ?? `#${item.resource.source_host_id}`,
                    kind: "host",
                    method: item.resource.source_method,
                };
            }
        }
        if (item.kind === "host" && item.host?.source_host_id) {
            const src = topology.hosts.find((x) => x.id === item.host?.source_host_id);
            return {
                key: `host:${item.host.source_host_id}`,
                label: src?.key ?? `#${item.host.source_host_id}`,
                kind: "host",
            };
        }
        return null;
    })();

    const statusBadge = (() => {
        switch (item.kind) {
            case "node":
                return (
                    <StatusBadge
                        size="sm"
                        status={item.status === "online" ? "done" : item.status === "revoked" ? "stop" : "idle"}
                        label={t(
                            `nodes.state.${item.status === "online" ? "online" : item.status === "revoked" ? "revoked" : "offline"}`,
                        )}
                    />
                );
            case "bridge":
                if (item.bridge?.status !== "active") {
                    return <StatusBadge size="sm" status="stop" label={t("common.disabled")} />;
                }
                return (
                    <StatusBadge
                        size="sm"
                        status={item.bridge.ready ? "done" : "pause"}
                        label={t(item.bridge.ready ? "bridges.status.ready" : "bridges.status.notReady")}
                    />
                );
            case "network":
                return (
                    <StatusBadge
                        size="sm"
                        status={item.status === "unreachable" ? "fail" : "done"}
                        label={t(item.status === "unreachable" ? "probes.route.unreachable" : "probes.route.reachable")}
                    />
                );
            case "resource":
                return (
                    <StatusBadge
                        size="sm"
                        status={statusToVisual(item.status)}
                        label={t(item.status === "valid" ? "resources.status.valid" : "resources.status.invalid")}
                    />
                );
            case "finding":
                return (
                    <StatusBadge
                        size="sm"
                        status={statusToVisual(item.status)}
                        label={findingStatusLabel(t, item.status)}
                    />
                );
            default:
                return null;
        }
    })();

    const detail = item.detail && item.detail !== item.title ? item.detail : "";
    const href = hrefOf(item, organizationID);

    return (
        <aside aria-label={t("graph.details")} data-asset-graph-card={item.kind} className={cn(graphCard, "w-80")}>
            <header className="flex shrink-0 items-start gap-2.5 px-3.5 pt-3">
                <span role="img" aria-label={kindName} title={kindName} className="mt-0.5 flex shrink-0">
                    <ItemGlyph item={item} className="size-4" />
                </span>
                <span className="min-w-0 flex-1 break-all font-mono text-xs font-medium text-foreground">
                    {item.title}
                </span>
            </header>

            <div className="flex shrink-0 flex-wrap items-center gap-2 px-3.5 pt-2 text-xs text-muted-foreground">
                <NodeTypeTag item={item} />
                {item.kind === "finding" ? <SeverityBadge size="sm" severity={item.type} /> : null}
                {item.kind === "asset" ? <StatusDot status={item.status} /> : null}
                {statusBadge}
                {item.kind === "finding" && detail ? (
                    <CategoryTag icon={ShieldAlert}>{findingCategoryLabel(t, detail)}</CategoryTag>
                ) : detail ? (
                    <span className="min-w-0 break-all">{detail}</span>
                ) : null}
            </div>

            <div className="flex min-h-0 flex-col gap-3 overflow-y-auto px-3.5 py-3 text-xs">
                {item.kind === "bridge" && item.bridge ? (
                    <section className="flex flex-col gap-1.5">
                        <h4 className="text-2xs font-medium text-muted-foreground">{t("graph.section.route")}</h4>
                        <HopChain hops={item.bridge.hops} scene={scene} onPick={onPick} />
                        {item.bridge.reach.length > 0 ? (
                            <div className="mt-1 flex flex-wrap gap-1">
                                {item.bridge.reach.map((nid) => {
                                    const net = topology.networks.find((n) => n.id === nid);
                                    if (!net) return null;
                                    return (
                                        <button
                                            key={nid}
                                            type="button"
                                            onClick={() => onPick(`network:${nid}`)}
                                            className="rounded-md border border-border px-1.5 py-0.5 font-mono text-2xs text-foreground hover:bg-fill"
                                        >
                                            {net.key}
                                        </button>
                                    );
                                })}
                            </div>
                        ) : null}
                    </section>
                ) : null}

                {item.kind !== "bridge" && item.kind !== "node" && !addressless ? (
                    <section className="flex flex-col gap-1.5" data-graph-route-section="">
                        <div className="flex flex-wrap items-center justify-between gap-1.5">
                            <h4 className="text-2xs font-medium text-muted-foreground">{t("graph.section.route")}</h4>
                            {activePlan ? (
                                <div className="flex flex-wrap items-center gap-1">
                                    <StatusBadge
                                        size="sm"
                                        status={activePlan.reachable ? "done" : "fail"}
                                        label={t(
                                            activePlan.reachable
                                                ? "probes.route.reachable"
                                                : "probes.route.unreachable",
                                        )}
                                    />
                                    {activePlan.reachable ? <RouteModeTag plan={activePlan} /> : null}
                                    {activePlan.reachable ? <RouteTag route={activePlan.route} /> : null}
                                </div>
                            ) : null}
                        </div>
                        {item.kind === "resource" && item.resource && unlocatedResource(item.resource) ? (
                            <p className="text-danger">{t("graph.unlocated.hint")}</p>
                        ) : livePlanLoading && item.kind === "resource" ? (
                            <span className="text-muted-foreground">{t("common.loading")}</span>
                        ) : activePlan ? (
                            activePlan.reachable ? (
                                <>
                                    <HopChain
                                        hops={
                                            activePlan.route[0]?.kind === "node"
                                                ? activePlan.route
                                                : activePlan.entry_node_id
                                                  ? [
                                                        {
                                                            kind: "node",
                                                            node_id: activePlan.entry_node_id,
                                                            label:
                                                                activePlan.entry_node_name ||
                                                                `#${activePlan.entry_node_id}`,
                                                        },
                                                        ...activePlan.route,
                                                    ]
                                                  : activePlan.route
                                        }
                                        scene={scene}
                                        onPick={onPick}
                                    />
                                    {activePlan.bridge_id ? (
                                        <button
                                            type="button"
                                            onClick={() => onPick(`bridge:${activePlan.bridge_id}`)}
                                            className={cn("w-fit text-2xs", textLink)}
                                        >
                                            {activePlan.bridge_name || `#${activePlan.bridge_id}`}
                                        </button>
                                    ) : null}
                                    {activePlan.summary ? (
                                        <p className="text-2xs text-muted-foreground">{activePlan.summary}</p>
                                    ) : null}
                                </>
                            ) : (
                                <p className="text-danger">{activePlan.reason || t("probes.route.unreachable")}</p>
                            )
                        ) : null}
                    </section>
                ) : null}

                {provenance ? (
                    <section
                        className="flex flex-col gap-1 border-t border-border-subtle pt-2.5"
                        data-graph-provenance-section=""
                    >
                        <div className="flex items-center gap-2">
                            <h4 className="text-2xs font-medium text-muted-foreground">
                                {t("graph.section.provenance")}
                            </h4>
                            <LineSample dashed />
                        </div>
                        <p className="text-2xs text-muted-foreground">{t("graph.provenance.note")}</p>
                        <button
                            type="button"
                            disabled={!scene.items.has(provenance.key)}
                            onClick={() => onPick(provenance.key)}
                            className="flex items-center gap-2 rounded-md px-1.5 py-1 text-left enabled:hover:bg-fill disabled:cursor-default"
                        >
                            <KindGlyph kind={provenance.kind} className="text-muted-foreground" />
                            <span className="min-w-0 flex-1 truncate font-mono text-foreground">
                                {provenance.label}
                            </span>
                            {provenance.method ? (
                                <span className="text-2xs text-muted-foreground">
                                    {sourceMethodText(t, provenance.method)}
                                </span>
                            ) : null}
                        </button>
                    </section>
                ) : null}

                {item.expandable.length > 0 ? (
                    <section className="flex flex-col gap-0.5 border-t border-border-subtle pt-2.5">
                        <h4 className="pb-0.5 text-2xs font-medium text-muted-foreground">
                            {t("graph.section.expand")}
                        </h4>
                        {item.expandable.map((group) => {
                            const rest = Math.max(0, group.total - group.shown);
                            return (
                                <button
                                    key={ringKeyOf(group)}
                                    type="button"
                                    disabled={rest <= 0}
                                    onClick={() => onExpand(group)}
                                    className="flex min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left text-xs enabled:hover:bg-fill disabled:cursor-default"
                                >
                                    <KindGlyph kind={group.kind} className="text-muted-foreground" />
                                    <span className="min-w-0 flex-1 truncate text-foreground">
                                        {t(`graph.kind.${group.kind}`)}
                                    </span>
                                    <span className="tabular-nums text-muted-foreground">{group.total}</span>
                                    {rest > 0 ? (
                                        <span className="text-2xs text-muted-foreground">
                                            {t("graph.expand", { count: rest })}
                                        </span>
                                    ) : null}
                                </button>
                            );
                        })}
                    </section>
                ) : null}
            </div>

            <footer className="flex shrink-0 items-center justify-between gap-3 border-t border-border px-3.5 py-2.5">
                <Link href={href} className={cn("text-xs", textLink)}>
                    {t(openLinkLabel(item.kind))}
                </Link>
                <button
                    type="button"
                    onClick={onClearSelection}
                    className="text-xs text-muted-foreground hover:text-foreground"
                >
                    {t("graph.showAll")}
                </button>
            </footer>
        </aside>
    );
}

function KindToggles({
    kinds,
    onToggle,
}: {
    kinds: ReadonlySet<AssetGraphKind>;
    onToggle: (kind: AssetGraphKind) => void;
}) {
    const t = useT();
    return (
        <fieldset className="m-0 inline-flex min-h-8 w-fit min-w-0 max-w-full items-center gap-0.5 overflow-x-auto rounded-full bg-muted p-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
            <legend className="sr-only">{t("graph.kinds")}</legend>
            {GRAPH_KINDS.map((kind) => (
                <button
                    key={kind}
                    type="button"
                    aria-pressed={kinds.has(kind)}
                    onClick={() => onToggle(kind)}
                    className="inline-flex h-7 shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-full px-3 text-xs font-medium text-muted-foreground outline-none transition-colors duration-150 focus-ring hover:bg-fill hover:text-foreground aria-pressed:bg-background aria-pressed:text-foreground"
                >
                    <KindGlyph kind={kind} solid={kinds.has(kind)} />
                    {t(`graph.kind.${kind}`)}
                </button>
            ))}
        </fieldset>
    );
}

function GraphCanvas({
    scene,
    view,
    scopeKey,
    focusKey,
    sceneRef,
    onSelect,
    onOpen,
}: {
    scene: TopologyScene;
    view: GraphView;
    scopeKey: string;
    focusKey: string | null;
    sceneRef: React.RefObject<GraphScene | null>;
    onSelect: (key: string | null) => void;
    onOpen: (key: string) => void;
}) {
    const t = useT();
    const hostRef = React.useRef<HTMLDivElement>(null);
    const [failure, setFailure] = React.useState<string | null>(null);
    const latest = React.useRef({ onSelect, onOpen, t });
    latest.current = { onSelect, onOpen, t };
    const framedScope = React.useRef<string | null>(null);
    const insets = React.useCallback(() => {
        const frame = hostRef.current?.closest<HTMLElement>("[data-graph-frame]");
        const head = frame ? Number.parseFloat(getComputedStyle(frame).getPropertyValue("--graph-head")) : 0;
        const card = frame?.querySelector<HTMLElement>("[data-asset-graph-card]");
        return { top: (head || 0) + 12, right: card ? card.offsetWidth + 32 : 20, bottom: 64, left: 20 };
    }, []);

    React.useEffect(() => {
        const host = hostRef.current;
        if (!host) return undefined;
        const { t } = latest.current;
        let created: GraphScene;
        try {
            created = new GraphScene(host, assetGraphConfig({ aria: t("graph.aria") }), {
                onSelect: (key) => latest.current.onSelect(key),
                onOpen: (key) => latest.current.onOpen(key),
                onError: () => setFailure(latest.current.t("graph.contextLost")),
                insets,
            });
        } catch (err) {
            setFailure(
                t("graph.sceneFailed", {
                    error: err instanceof Error ? err.message : String(err),
                }),
            );
            return undefined;
        }
        sceneRef.current = created;
        framedScope.current = null;
        return () => {
            created.dispose();
            sceneRef.current = null;
        };
    }, [sceneRef, insets]);

    // 首次进入或切换范围时自动取景, 之后镜头交由用户控制
    React.useEffect(() => {
        const s = sceneRef.current;
        const host = hostRef.current;
        if (!s || !host) return;
        s.setGraph({ nodes: scene.nodes, links: scene.links });
        if (framedScope.current !== scopeKey && scene.nodes.length > 0) {
            framedScope.current = scopeKey;
            if (focusKey && scene.items.has(focusKey)) s.focusNode(focusKey);
            else {
                const { top, right, bottom, left } = insets();
                s.frameBox(
                    readableBox(scene.bounds, {
                        w: host.clientWidth - left - right,
                        h: host.clientHeight - top - bottom,
                    }),
                    true,
                );
            }
        }
    }, [scene, scopeKey, focusKey, sceneRef, insets]);

    React.useEffect(() => {
        sceneRef.current?.setFocus(view);
    }, [view, sceneRef]);

    if (failure) {
        return (
            <div className={graphStageMessage}>
                <ListEmpty kind="error" message={failure} />
            </div>
        );
    }
    return (
        <>
            <GraphStage ref={hostRef} data-asset-graph-canvas="" />
            <GraphTools hint={t("graph.hint")}>
                <GraphToolButton label={t("graph.zoomIn")} onClick={() => sceneRef.current?.zoomBy(1.3)}>
                    <ZoomIn />
                </GraphToolButton>
                <GraphToolButton label={t("graph.zoomOut")} onClick={() => sceneRef.current?.zoomBy(1 / 1.3)}>
                    <ZoomOut />
                </GraphToolButton>
                <GraphToolButton label={t("graph.fit")} onClick={() => sceneRef.current?.fit()}>
                    <Maximize2 />
                </GraphToolButton>
            </GraphTools>
        </>
    );
}

interface Expanded {
    org: number;
    pages: Map<string, AssetGraphNode[]>;
    cursors: Map<string, number>;
    done: Set<string>;
}

const emptyExpanded = (org: number): Expanded => ({ org, pages: new Map(), cursors: new Map(), done: new Set() });

const EMPTY_EXPANDED = emptyExpanded(0);

/** 网络与资产拓扑 Graph: 单击选中并高亮可达链路与派生血缘, 双击进入详情. */
export function AssetGraph({
    organizationID,
    node,
    leading,
    orgFilter,
    onCenter,
    onBackTarget,
}: {
    organizationID: number;
    node: string;
    leading?: React.ReactNode;
    orgFilter?: React.ReactNode;
    onCenter: (key: string) => void;
    onBackTarget?: (target: { href: string; label: string }) => void;
}) {
    const t = useT();
    const router = useRouter();
    const nodeFocus = node && node !== "all:0" && !node.startsWith("organization:") ? node : null;
    const [requestScope, setRequestScope] = React.useState<{
        org: number;
        focus?: string;
    }>(() => ({
        org: organizationID,
        focus: nodeFocus ?? undefined,
    }));
    const activeFocus = requestScope.org === organizationID ? requestScope.focus : (nodeFocus ?? undefined);
    const { data: topology, error, reload } = useAssetTopology(organizationID, activeFocus);
    const sceneRef = React.useRef<GraphScene | null>(null);
    const [kinds, setKinds] = React.useState<ReadonlySet<AssetGraphKind>>(() => new Set(GRAPH_KINDS));
    const [extraByOrg, setExtraByOrg] = React.useState<Expanded>(() => emptyExpanded(organizationID));
    const expanded = extraByOrg.org === organizationID ? extraByOrg : EMPTY_EXPANDED;
    const [selectedKey, setSelectedKey] = React.useState<string | null>(nodeFocus);

    React.useEffect(() => {
        setSelectedKey(nodeFocus);
    }, [nodeFocus]);

    const labels = React.useMemo<TopologyLabels>(
        () => ({
            defaultBridge: t("graph.badge.default"),
            pinned: t("graph.badge.pinned"),
            unlocated: t("graph.badge.unlocated"),
            unreachable: t("graph.badge.unreachable"),
            ringTitle: (kind, hidden) => t("graph.ring.out", { label: t(`graph.kind.${kind}`), count: hidden }),
        }),
        [t],
    );

    const scene = React.useMemo(
        () => (topology ? topologyScene(topology, kinds, labels, expanded) : null),
        [topology, kinds, labels, expanded],
    );

    // 外部聚焦节点不在当前快照中时, 附带 focus 重取一次
    React.useEffect(() => {
        if (!nodeFocus || !scene) return;
        if (!scene.items.has(nodeFocus) && activeFocus !== nodeFocus) {
            setRequestScope({ org: organizationID, focus: nodeFocus });
        }
    }, [nodeFocus, scene, activeFocus, organizationID]);

    const selectedItem = selectedKey && scene ? (scene.items.get(selectedKey) ?? null) : null;
    React.useEffect(() => {
        if (selectedItem && onBackTarget) {
            onBackTarget({ href: hrefOf(selectedItem, organizationID), label: selectedItem.title });
        }
    }, [selectedItem, organizationID, onBackTarget]);
    const previewResourceID =
        selectedItem?.kind === "resource" &&
        selectedItem.resource &&
        isProbeableResourceKind(selectedItem.resource.kind)
            ? selectedItem.resource.id
            : null;
    const livePreview = useProbeRoutePreview(previewResourceID);

    const view = React.useMemo<GraphView>(() => {
        if (!scene) return { focus: null, lit: null, edges: null, refs: [] };
        return highlightTopology(scene, selectedItem?.key ?? null, livePreview.data);
    }, [scene, selectedItem, livePreview.data]);

    // 沿游标翻页展开收起组, 跳过图上已有节点直至拿到新节点或到达末尾
    const expand = async (group: ExpandableGroup) => {
        if (!scene) return;
        const key = ringKeyOf(group);
        let cursor = expanded.cursors.get(key) ?? 0;
        let total = group.total;
        const fresh: AssetGraphNode[] = [];
        try {
            while (fresh.length === 0 && cursor < total) {
                const page = await fetchAssetGraphPage(organizationID, group.owner, group, cursor);
                if (!page || page.nodes.length === 0) break;
                total = page.total;
                cursor += page.nodes.length;
                for (const n of page.nodes) {
                    if (!scene.items.has(`${group.kind}:${n.id}`)) fresh.push(n);
                }
            }
        } catch (err) {
            toast.error(errText(err));
            return;
        }
        setExtraByOrg((prev) => {
            const base = prev.org === organizationID ? prev : emptyExpanded(organizationID);
            const pages = new Map(base.pages);
            pages.set(key, [...(pages.get(key) ?? []), ...fresh]);
            const cursors = new Map(base.cursors);
            cursors.set(key, cursor);
            const done = new Set(base.done);
            if (cursor >= total || fresh.length === 0) done.add(key);
            return { org: organizationID, pages, cursors, done };
        });
    };

    const pick = (key: string | null) => {
        if (key && isRingKey(key)) {
            const ringed = scene?.rings.get(key);
            if (ringed) void expand(ringed);
            return;
        }
        setSelectedKey(key);
        onCenter(key ?? (organizationID > 0 ? `organization:${organizationID}` : "all:0"));
    };

    const open = (key: string) => {
        const item = scene?.items.get(key);
        if (item) router.push(hrefOf(item, organizationID));
    };

    return (
        <GraphFrame data-asset-graph="">
            {error && !topology ? (
                <div className={graphStageMessage}>
                    <ListEmpty kind="error" message={error} onRetry={reload} />
                </div>
            ) : !topology || !scene ? (
                <Skeleton className="absolute inset-0 rounded-none" />
            ) : (
                <>
                    <GraphCanvas
                        scene={scene}
                        view={view}
                        scopeKey={`${organizationID}:${activeFocus ?? ""}`}
                        focusKey={nodeFocus}
                        sceneRef={sceneRef}
                        onSelect={pick}
                        onOpen={open}
                    />
                    <ul aria-label={t("graph.neighbours")} className="sr-only">
                        {scene.nodes.map((n) => (
                            <li key={n.key}>
                                <button type="button" data-graph-node={n.key} onClick={() => pick(n.key)}>
                                    {n.title}
                                </button>
                            </li>
                        ))}
                    </ul>
                    {selectedItem ? (
                        <NodeCard
                            item={selectedItem}
                            topology={topology}
                            scene={scene}
                            organizationID={organizationID}
                            livePlan={livePreview.data}
                            livePlanLoading={livePreview.loading}
                            onPick={pick}
                            onExpand={(g) => void expand(g)}
                            onClearSelection={() => pick(null)}
                        />
                    ) : (
                        <OverviewCard topology={topology} scene={scene} onPick={pick} />
                    )}
                </>
            )}
            <GraphHead>
                <GraphHeadRow
                    leading={leading}
                    title={t("graph.title")}
                    actions={<Legend />}
                    tabs={
                        <KindToggles
                            kinds={kinds}
                            onToggle={(kind) =>
                                setKinds((set) => {
                                    const next = new Set(set);
                                    if (!next.delete(kind)) next.add(kind);
                                    return next;
                                })
                            }
                        />
                    }
                    organizationFilter={orgFilter}
                />
            </GraphHead>
        </GraphFrame>
    );
}

export function AssetGraphPage({ node }: { node: string }) {
    const t = useT();
    const router = useRouter();
    const orgMatch = /^organization:(\d+)$/.exec(node);
    const [scopedOrg, setScopedOrg] = React.useState<number>(() => (orgMatch ? Number(orgMatch[1]) : 0));
    const [backTarget, setBackTarget] = React.useState<{ href: string; label: string } | null>(null);

    React.useEffect(() => {
        if (orgMatch) {
            setScopedOrg(Number(orgMatch[1]));
            setBackTarget(null);
        } else if (node === "all:0") {
            setScopedOrg(0);
        }
    }, [node, orgMatch?.[1]]);

    const onBackTarget = React.useCallback((target: { href: string; label: string }) => {
        setBackTarget((prev) => (prev && prev.href === target.href && prev.label === target.label ? prev : target));
    }, []);

    const back = backTarget ? backTarget.href : scopedOrg > 0 ? organizationHref(scopedOrg) : "/organizations";
    const backLabel = backTarget ? backTarget.label : t("nav.organizations");

    return (
        <div className="flex h-full min-h-0 flex-col">
            <AssetGraph
                organizationID={scopedOrg}
                node={node}
                leading={
                    <>
                        <MobileNavButton />
                        <BackButton
                            fallback={back}
                            label={backPillLabel(t, back, backLabel)}
                            className={chromeSurface}
                        />
                    </>
                }
                orgFilter={
                    <WorkspaceFilter
                        label={t("graph.kind.organization")}
                        value={scopedOrg > 0 ? String(scopedOrg) : ""}
                        onChange={(v) => {
                            const id = Number(v) || 0;
                            setScopedOrg(id);
                            setBackTarget(null);
                            router.replace(graphHref(undefined, id > 0 ? `organization:${id}` : "all:0"));
                        }}
                    />
                }
                onBackTarget={onBackTarget}
                onCenter={(key) => router.replace(graphHref(undefined, key))}
            />
        </div>
    );
}

function AssetGraphTabPage({ tab }: { tab: TabOf<"asset-graph"> }) {
    const open = useOpenInWorkspace();
    return (
        <OwnTab.Provider value={true}>
            <div className="flex h-full min-h-0 flex-col">
                <AssetGraph
                    organizationID={tab.organization}
                    node={tab.node}
                    leading={<MobileNavButton />}
                    onCenter={(key) => open?.({ ...tab, node: key }, true)}
                />
            </div>
        </OwnTab.Provider>
    );
}

defineTabKind("asset-graph", {
    key: (tab) => `asset-graph:${tab.organization}`,
    shared: () => true,
    title: (_tab, t) => t("graph.title"),
    icon: () => <Waypoints className="size-4" />,
    render: (tab) => <AssetGraphTabPage tab={tab} />,
    // i18n-allow: 给模型看的屏幕文字不译
    screen: (tab) => `- 资产Graph, 聚焦: ${tab.node}`,
});

/** 组织内访问 Graph 路由时打开或聚焦组织 Graph 标签, 并将视图地址回退至 viewPath. */
export function OpenGraphTab({
    organizationID,
    node,
    viewPath,
}: {
    organizationID: number;
    node: string;
    viewPath: string;
}) {
    const open = useOpenInWorkspace();
    const router = useRouter();
    React.useEffect(() => {
        if (!open) return undefined;
        const timer = setTimeout(() => {
            const tab: WorkspaceTab = {
                kind: "asset-graph",
                organization: organizationID,
                node,
            };
            open(tab, true);
            wantTab(organizationID, keyOfTab(tab));
            router.replace(viewPath);
        });
        return () => clearTimeout(timer);
    }, [open, router, organizationID, node, viewPath]);
    return null;
}
