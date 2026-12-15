import {
    ChoiceGroup,
    Button,
    ConfirmDialog,
    CopyButton,
    card,
    cn,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    HeaderMenu,
    InlineError,
    ListLine,
    ListLineFacts,
    ListLineRow,
    pageScroll,
    SearchSelect,
    SkeletonLines,
    textLink,
    useNow,
    WidestOf,
} from "@ocellus/design";
import {
    ArrowRight,
    CircleCheck,
    CircleSlash,
    Copy,
    Eye,
    EyeOff,
    KeyRound,
    Radar,
    Trash2,
    Waypoints,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { errText } from "@/lib/use-fetch";
import { Link, useRouter } from "@/navigation";
import { ResourceLine, resourceLabel, ProbeTriggerDialog, toggleStatusWithUndo } from "@/ocellus/app/pages/resources";
import { detailBackHref, detailBackLabel, graphHref, organizationHref, withinOrganization } from "@/ocellus/app/places";
import { hostHref } from "@/ocellus/components/asset-kit";
import {
    DetailFacts,
    DetailHeader,
    DetailMark,
    type DetailSection,
    DetailSections,
    DetailUnavailable,
    Fact,
    FactLink,
    Prose,
} from "@/ocellus/components/detail";
import {
    BridgeHopBadge,
    NetworkKeyTag,
    RouteModeTag,
    RouteTag,
    routeHops,
    routePointText,
    StatusBadge,
    bridgeOption,
    sourceMethodText,
    statusToVisual,
    ResourceKindTag,
} from "@/ocellus/components/status";
import {
    type BridgeHop,
    type Resource,
    clearResourceRoute,
    deleteResource,
    fetchResourceValue,
    isProbeableResourceKind,
    type Probe,
    setResourceRoute,
    updateResource,
    useBridgeOptions,
    useNetworkOptions,
    useResource,
    useResourceProbes,
    useProbeRoutePreview,
    useRelatedResources,
} from "@/ocellus/lib/client";

const extraText = (value: unknown) => (typeof value === "string" ? value : JSON.stringify(value));

async function fetchSecret(c: Resource): Promise<string | null> {
    try {
        return (await fetchResourceValue(c.id))?.password ?? "";
    } catch (err) {
        toast.error(errText(err));
        return null;
    }
}

function probeResultSummary(p: Probe): string {
    if (p.error) return p.error;
    const summary = p.result?.summary;
    if (typeof summary === "string" && summary) return summary;
    const inv = p.result?.invalid_error;
    if (typeof inv === "string" && inv) return inv;
    return "";
}

const PROBE_STAGES = ["queued", "running", "succeeded", "failed"] as const;

export function ResourceDetailPage({
    resourceID,
    organizationID,
    organizations,
}: {
    resourceID: number;
    organizationID?: number;
    organizations: Organization[];
}) {
    const t = useT();
    const listHref = detailBackHref("resource", organizationID);
    const router = useRouter();
    const now = useNow();
    const { data: c, loading, error, failure, reload } = useResource(resourceID);
    const probesRes = useResourceProbes(resourceID);
    const probes = probesRes.data?.items ?? [];
    const derivedResourcesRes = useRelatedResources({ sourceResourceID: resourceID }, resourceID > 0);
    const derivedResources = derivedResourcesRes.data?.items ?? [];
    const [confirmDelete, setConfirmDelete] = React.useState(false);
    const [probeOpen, setProbeOpen] = React.useState(false);

    if (!c && !loading) {
        return (
            <DetailUnavailable
                failure={failure}
                error={error}
                onRetry={reload}
                noun={t("resource.missing")}
                id={resourceID}
                list={{ href: listHref, label: t("resources.title"), icon: KeyRound }}
            />
        );
    }

    const organization = c ? organizations.find((o) => o.id === c.organization_id) : undefined;
    const copySecret = async () => {
        if (!c) return;
        const secret = await fetchSecret(c);
        if (secret === null) return;
        await navigator.clipboard.writeText(secret);
        toast.success(t("resource.secretCopied"));
    };

    const sections: DetailSection[] = c
        ? [
              { key: "access", label: t("resource.sec.access"), body: <AccessCard resource={c} /> },
              ...(isProbeableResourceKind(c.kind)
                  ? [
                        {
                            key: "reachability",
                            label: t("resource.sec.reachability"),
                            body: (
                                <ReachabilityCard
                                    resource={c}
                                    organizationID={organizationID}
                                    onBound={() => reload()}
                                />
                            ),
                        },
                    ]
                  : []),
              ...(c.summary
                  ? [{ key: "scope", label: t("resource.sec.scope"), body: <Prose text={c.summary} /> }]
                  : []),
              {
                  key: "probes",
                  label: t("resource.sec.probes"),
                  count: probes.length,
                  body: (
                      <ListLine>
                          {probes.map((p) => (
                              <ListLineRow
                                  key={p.id}
                                  href={withinOrganization(organizationID, `/probes/${p.id}`)}
                                  triggerClassName="py-2"
                                  lead={
                                      <StatusBadge
                                          size="sm"
                                          status={statusToVisual(p.status)}
                                          label={
                                              <WidestOf of={PROBE_STAGES.map((s) => t(`probes.stage.${s}`))}>
                                                  {t(`probes.stage.${p.status}`)}
                                              </WidestOf>
                                          }
                                      />
                                  }
                                  title={
                                      <span className="block truncate font-normal text-foreground">
                                          {probeResultSummary(p)}
                                      </span>
                                  }
                                  meta={
                                      <ListLineFacts
                                          inline
                                          facts={[
                                              routeHops(p.route) > 0 &&
                                                  t("probes.hopsCount", { count: routeHops(p.route) }),
                                              formatRelative(t, p.created_at, now),
                                          ]}
                                      />
                                  }
                              />
                          ))}
                      </ListLine>
                  ),
              },
              ...(c.source || derivedResources.length > 0
                  ? [
                        {
                            key: "source",
                            label: t("resource.sec.source"),
                            body: (
                                <>
                                    {c.source ? <Prose text={c.source} /> : null}
                                    {derivedResources.length > 0 ? (
                                        <div className="flex flex-col gap-1.5">
                                            <span className="text-xs text-muted-foreground">
                                                {t("resource.fact.derivedResources")}
                                            </span>
                                            <ListLine>
                                                {derivedResources.map((dc) => (
                                                    <ResourceLine
                                                        key={dc.id}
                                                        resource={dc}
                                                        href={withinOrganization(organizationID, `/resources/${dc.id}`)}
                                                    />
                                                ))}
                                            </ListLine>
                                        </div>
                                    ) : null}
                                </>
                            ),
                        },
                    ]
                  : []),
              ...(c.remark
                  ? [{ key: "remark", label: t("resource.sec.remark"), body: <Prose text={c.remark} /> }]
                  : []),
          ]
        : [];

    const menuItems = c
        ? [
              ...(isProbeableResourceKind(c.kind)
                  ? [
                        {
                            icon: Radar,
                            label: t("resource.runProbe"),
                            onSelect: () => setProbeOpen(true),
                        },
                    ]
                  : []),
              {
                  icon: Waypoints,
                  label: t("graph.view"),
                  onSelect: () => router.push(graphHref(organizationID, `resource:${c.id}`)),
              },
              {
                  icon: c.status === "valid" ? CircleSlash : CircleCheck,
                  label: t(c.status === "valid" ? "resource.markInvalid" : "resource.markValid"),
                  onSelect: () => toggleStatusWithUndo(t, c),
              },
              {
                  icon: Trash2,
                  label: t("common.delete"),
                  danger: true,
                  onSelect: () => setConfirmDelete(true),
              },
          ]
        : [];

    return (
        <div className={cn(pageScroll, "@container")}>
            <DetailHeader
                back={listHref}
                backLabel={t(detailBackLabel("resource"))}
                title={c ? resourceLabel(c) : undefined}
                mark={c ? <DetailMark icon={KeyRound} quiet={c.status !== "valid"} /> : null}
                actions={
                    c ? (
                        <>
                            <HeaderMenu items={menuItems} />
                            {c.has_secret ? (
                                <HeaderAction icon={Copy} primary onClick={() => void copySecret()}>
                                    {t("resource.copySecret")}
                                </HeaderAction>
                            ) : null}
                        </>
                    ) : null
                }
            />

            {error && c ? <InlineError message={error} onRetry={reload} /> : null}

            {!c ? (
                <SkeletonLines lines={6} />
            ) : (
                <>
                    <DetailFacts>
                        <Fact label={t("resources.col.status")}>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(c.status)}
                                label={t(`resources.status.${c.status}`)}
                            />
                        </Fact>
                        <Fact label={t("resources.col.kind")}>
                            <ResourceKindTag kind={c.kind} />
                        </Fact>
                        <Fact label={t("resources.col.organization")}>
                            <FactLink href={organizationHref(c.organization_id)}>
                                {organization?.name ?? `#${c.organization_id}`}
                            </FactLink>
                        </Fact>
                        {c.host_id && c.host_key ? (
                            <Fact label={t("hosts.col.host")}>
                                <FactLink href={withinOrganization(organizationID, hostHref(c.host_key))}>
                                    <span className="font-mono">{c.host_key}</span>
                                </FactLink>
                            </Fact>
                        ) : null}
                        <Fact label={t("hosts.filter.network")}>
                            {c.network_key ? (
                                <NetworkKeyTag networkKey={c.network_key} />
                            ) : (
                                <span className="text-muted-foreground">{t("resource.fact.networkUnknown")}</span>
                            )}
                        </Fact>
                        {c.route && c.route.length > 0 ? (
                            <Fact label={t("resource.fact.route")}>
                                <RouteChain hops={c.route} />
                            </Fact>
                        ) : null}
                        {c.source_method ? (
                            <Fact label={t("detail.kv.sourceMethod")}>
                                <span>{sourceMethodText(t, c.source_method)}</span>
                            </Fact>
                        ) : null}
                        {c.source_host_key ? (
                            <Fact label={t("detail.kv.sourceHost")}>
                                <FactLink href={withinOrganization(organizationID, hostHref(c.source_host_key))}>
                                    <span className="font-mono">{c.source_host_key}</span>
                                </FactLink>
                            </Fact>
                        ) : null}
                        {c.source_resource_id ? (
                            <Fact label={t("resource.fact.parentResource")}>
                                <FactLink
                                    href={withinOrganization(organizationID, `/resources/${c.source_resource_id}`)}
                                >
                                    #{c.source_resource_id}
                                </FactLink>
                            </Fact>
                        ) : null}
                        <Fact label={t("resource.fact.created")} title={formatTimeTZ(c.created_at)}>
                            {formatRelative(t, c.created_at, now)}
                        </Fact>
                        {c.updated_at !== c.created_at ? (
                            <Fact label={t("resource.fact.updated")} title={formatTimeTZ(c.updated_at)}>
                                {formatRelative(t, c.updated_at, now)}
                            </Fact>
                        ) : null}
                    </DetailFacts>
                    <DetailSections sections={sections} label={t("detail.sections")} />

                    <ProbeTriggerDialog resources={[c]} open={probeOpen} onOpenChange={setProbeOpen} />

                    <ConfirmDialog
                        open={confirmDelete}
                        onOpenChange={setConfirmDelete}
                        title={t("resources.delete.title")}
                        confirmText={t("common.delete")}
                        onConfirm={async () => {
                            const res = await deleteResource(c.id);
                            if (!res.ok) return res.message;
                            router.replace(listHref);
                            return undefined;
                        }}
                    >
                        {t("resources.delete.desc", { label: resourceLabel(c) })}
                    </ConfirmDialog>
                </>
            )}
        </div>
    );
}

function RouteChain({ hops }: { hops: readonly BridgeHop[] }) {
    return (
        <span className="flex min-w-0 flex-wrap items-center gap-1">
            {hops.map((hop, idx) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 点链的次序就是身份, 同一条链里没有别的键
                <React.Fragment key={idx}>
                    {idx > 0 ? <ArrowRight className="size-3 text-muted-foreground" aria-hidden /> : null}
                    <BridgeHopBadge hop={hop} />
                </React.Fragment>
            ))}
        </span>
    );
}

/** 资源可达路由配置: 展示钉定路由 (复制网桥快照, 之后独立演进) 或动态计算路由. */
function RouteRow({ resource: c, onChanged }: { resource: Resource; onChanged: () => void }) {
    const t = useT();
    const [viaID, setViaID] = React.useState("0");
    const [busy, setBusy] = React.useState(false);
    const query = { organizationID: c.organization_id, includeGlobal: true, status: "active" };
    const bridgeOptions = useBridgeOptions(query, viaID, (b) => bridgeOption(t, b));
    const pinned = (c.route?.length ?? 0) > 0;
    const pin = async (viaBridgeID: number) => {
        setBusy(true);
        const res = await setResourceRoute(c.id, { via_bridge_id: viaBridgeID });
        setBusy(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        setViaID("0");
        onChanged();
    };
    const clear = async () => {
        setBusy(true);
        const res = await clearResourceRoute(c.id);
        setBusy(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        onChanged();
    };
    return (
        <div data-resource-route="" className="flex flex-col gap-2 border-t border-border-subtle pt-2.5">
            <span className="font-medium text-foreground">{t("resource.route.title")}</span>
            {pinned && c.route ? (
                <RouteChain hops={c.route} />
            ) : (
                <span className="text-muted-foreground">{t("resource.route.computed")}</span>
            )}
            <div className="flex flex-wrap items-center gap-2">
                <div className="min-w-56">
                    <SearchSelect
                        label={t("resource.route.copyFrom")}
                        value={viaID}
                        onChange={setViaID}
                        leading={[{ key: "0", label: t("resource.route.copyFrom") }]}
                        {...bridgeOptions}
                    />
                </div>
                <Button size="xs" busy={busy} disabled={!(Number(viaID) > 0)} onClick={() => void pin(Number(viaID))}>
                    {t("resource.route.pin")}
                </Button>
                {pinned ? (
                    <Button variant="outline" size="xs" busy={busy} onClick={() => void clear()}>
                        {t("resource.route.clear")}
                    </Button>
                ) : null}
            </div>
        </div>
    );
}

function ReachabilityCard({
    resource: c,
    organizationID,
    onBound,
}: {
    resource: Resource;
    organizationID?: number;
    onBound: () => void;
}) {
    const t = useT();
    const planRes = useProbeRoutePreview(c.id);
    const plan = planRes.data;
    const candidates = plan?.candidates ?? [];
    const [selectedHostID, setSelectedHostID] = React.useState<number>(0);
    const [binding, setBinding] = React.useState(false);
    const [networkID, setNetworkID] = React.useState("0");
    const [settingNetwork, setSettingNetwork] = React.useState(false);
    const { many: _manyNetworks, ...networkOptions } = useNetworkOptions(c.organization_id, { value: networkID });

    React.useEffect(() => {
        if (candidates.length > 0 && !candidates.some((cand) => cand.host_id === selectedHostID)) {
            setSelectedHostID(candidates[0].host_id);
        }
    }, [candidates, selectedHostID]);

    if (planRes.loading && !plan) {
        return <SkeletonLines lines={2} />;
    }
    if (planRes.error && !plan) {
        return <InlineError message={planRes.error} onRetry={planRes.reload} />;
    }
    if (!plan) return null;

    const setNetwork = async () => {
        const id = Number(networkID) || 0;
        if (!id) return;
        setSettingNetwork(true);
        const res = await updateResource(c.id, { network_id: id });
        setSettingNetwork(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        planRes.reload();
        onBound();
    };

    const bindSelectedHost = async () => {
        if (!selectedHostID) return;
        setBinding(true);
        const res = await updateResource(c.id, { host_id: selectedHostID });
        setBinding(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        toast.success(t("resource.disambig.boundNotice"));
        planRes.reload();
        onBound();
    };

    // 路由不从节点起始时在队首补齐入口执行节点
    const startsAtNode = plan.route[0]?.kind === "node";
    const chainSteps: { key: string; label: string; value: string; address?: string }[] = plan.reachable
        ? [
              ...(startsAtNode
                  ? []
                  : [
                        {
                            key: "entry",
                            label: t("probes.route.entryNode"),
                            value: plan.entry_node_name || plan.entry_network,
                        },
                    ]),
              ...plan.route.map((point, idx) => ({
                  key: `point-${idx}`,
                  label: idx === 0 && startsAtNode ? t("probes.route.entryNode") : t(`bridges.hop.${point.kind}`),
                  value: routePointText(point),
                  address: point.kind === "resource" && point.label ? point.address : undefined,
              })),
              {
                  key: "target",
                  label: t("probes.route.targetNet"),
                  value: plan.target_network,
                  address: plan.target_address,
              },
          ]
        : [];

    return (
        <div data-resource-reachability="" className={cn(card, "flex flex-col gap-3 p-3.5 text-xs")}>
            <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                    <StatusBadge
                        size="sm"
                        status={statusToVisual(plan.reachable ? "succeeded" : "failed")}
                        label={t(plan.reachable ? "probes.route.reachable" : "probes.route.unreachable")}
                    />
                    {plan.reachable ? <RouteModeTag plan={plan} /> : null}
                    {plan.reachable ? <RouteTag route={plan.route} /> : null}
                </div>
                <Link
                    href={graphHref(organizationID, `resource:${c.id}`)}
                    className={cn("inline-flex items-center gap-1 text-xs", textLink)}
                >
                    <Waypoints className="size-3.5" aria-hidden />
                    {t("graph.view")}
                </Link>
            </div>

            {plan.reachable ? (
                <div className="flex flex-wrap items-center gap-2">
                    {chainSteps.map((step, idx) => (
                        <React.Fragment key={step.key}>
                            {idx > 0 ? <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden /> : null}
                            <div className="flex flex-col rounded-md border border-border-subtle bg-sidebar/50 px-2.5 py-1.5">
                                <span className="text-2xs text-muted-foreground">{step.label}</span>
                                <span className="flex items-baseline gap-1.5 font-mono text-xs">
                                    <span className="text-foreground">{step.value}</span>
                                    {step.address ? (
                                        <span className="text-muted-foreground">{step.address}</span>
                                    ) : null}
                                </span>
                            </div>
                        </React.Fragment>
                    ))}
                </div>
            ) : (
                <div className="flex flex-col gap-2.5">
                    <p className="text-danger">{plan.reason || plan.summary}</p>
                    {!c.network_id ? (
                        <div
                            data-resource-network=""
                            className="flex flex-col gap-2 border-t border-border-subtle pt-2.5"
                        >
                            <span className="font-medium text-foreground">{t("resource.network.title")}</span>
                            <div className="flex flex-wrap items-center gap-2">
                                <div className="min-w-56">
                                    <SearchSelect
                                        label={t("resource.network.title")}
                                        value={networkID}
                                        onChange={setNetworkID}
                                        {...networkOptions}
                                    />
                                </div>
                                <Button
                                    size="xs"
                                    busy={settingNetwork}
                                    disabled={!(Number(networkID) > 0)}
                                    onClick={() => void setNetwork()}
                                >
                                    {t("resource.network.set")}
                                </Button>
                            </div>
                        </div>
                    ) : null}
                    {candidates.length > 0 ? (
                        <div
                            data-resource-disambig=""
                            className="flex flex-col gap-2 border-t border-border-subtle pt-2.5"
                        >
                            <span className="font-medium text-foreground">{t("resource.disambig.title")}</span>
                            <ChoiceGroup
                                layout="list"
                                value={selectedHostID ? String(selectedHostID) : ""}
                                onChange={(v) => setSelectedHostID(Number(v))}
                                ariaLabel={t("resource.disambig.title")}
                                options={candidates.map((cand) => ({
                                    value: String(cand.host_id),
                                    label: <span className="font-mono">{cand.host_key}</span>,
                                    description: <ListLineFacts inline facts={[cand.network_name, cand.cidr]} />,
                                }))}
                            />
                            <div className="flex flex-wrap items-center gap-2 pt-0.5">
                                <Button size="xs" busy={binding} onClick={() => void bindSelectedHost()}>
                                    {t("resource.disambig.bind")}
                                </Button>
                                <Button variant="outline" size="xs" asChild>
                                    <Link href={organizationHref(c.organization_id, "networks")}>
                                        {t("networks.merge.title")}
                                    </Link>
                                </Button>
                            </div>
                        </div>
                    ) : null}
                </div>
            )}
            <RouteRow
                resource={c}
                onChanged={() => {
                    planRes.reload();
                    onBound();
                }}
            />
        </div>
    );
}

function AccessCard({ resource: c }: { resource: Resource }) {
    const t = useT();
    const [secret, setSecret] = React.useState<string | null>(null);
    const [busy, setBusy] = React.useState(false);
    const show = async () => {
        setBusy(true);
        setSecret(await fetchSecret(c));
        setBusy(false);
    };
    const extra = Object.entries(c.extra ?? {});
    return (
        <div
            data-resource-access=""
            className={cn(card, "flex min-w-0 flex-col px-4 [&>*+*]:border-t [&>*+*]:border-border-subtle")}
        >
            {c.address ? <AccessRow label={t("resources.col.address")} value={c.address} /> : null}
            {c.username ? <AccessRow label={t("resource.access.account")} value={c.username} /> : null}
            <AccessRow
                label={t("resource.access.secret")}
                value={c.has_secret ? (secret ?? "") : ""}
                masked={c.has_secret && secret === null}
                empty={c.has_secret ? undefined : t("resource.access.noSecret")}
                action={
                    c.has_secret ? (
                        <Button
                            variant="ghost"
                            size="xs"
                            busy={busy}
                            onClick={() => (secret === null ? void show() : setSecret(null))}
                            className="text-muted-foreground"
                        >
                            {secret === null ? <Eye className="size-3.5" /> : <EyeOff className="size-3.5" />}
                            {t(secret === null ? "resource.access.show" : "resource.access.hide")}
                        </Button>
                    ) : null
                }
            />
            {extra.map(([key, value]) => (
                <AccessRow key={key} label={key} value={extraText(value)} />
            ))}
        </div>
    );
}

function AccessRow({
    label,
    value,
    masked = false,
    empty,
    action,
}: {
    label: string;
    value: string;
    masked?: boolean;
    empty?: string;
    action?: React.ReactNode;
}) {
    return (
        <div className="grid min-w-0 grid-cols-[6rem_minmax(0,1fr)_auto] items-start gap-x-4 py-2.5">
            <span className="truncate pt-px text-xs text-muted-foreground" title={label}>
                {label}
            </span>
            {empty ? (
                <span className="text-xs text-subtle-foreground">{empty}</span>
            ) : masked ? (
                <span aria-hidden className="font-mono text-sm tracking-widest text-muted-foreground">
                    ••••••••••••
                </span>
            ) : (
                <span className="font-mono text-sm break-all whitespace-pre-wrap text-foreground select-text">
                    {value}
                </span>
            )}
            <span className="-my-1 flex items-center gap-1">
                {action}
                {value && !masked ? <CopyButton value={value} /> : null}
            </span>
        </div>
    );
}
