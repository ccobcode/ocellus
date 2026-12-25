import {
    ActionsCell,
    Button,
    card,
    CategoryTag,
    cn,
    CodeBlock,
    ConfirmDialog,
    CopyButton,
    DataRow,
    DataTable,
    DialogPane,
    Field,
    FilterBar,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    InputGroup,
    InputGroupAddon,
    InputGroupButton,
    InputGroupDivider,
    InputGroupInput,
    ListEmpty,
    SearchSelect,
    Segmented,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SkeletonLines,
    SwitchField,
    TableCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import {
    ArrowDown,
    ArrowRight,
    ArrowUp,
    Cable,
    Globe,
    KeyRound,
    Lock,
    Pencil,
    Pin,
    Play,
    Plus,
    Power,
    RefreshCw,
    RotateCcw,
    Trash2,
    Waypoints,
    X,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useRouter, useSearchParam, useSearchQuery } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { OrganizationCell } from "@/ocellus/app/cells";
import { resourceLabel } from "@/ocellus/app/pages/resources";
import { graphHref } from "@/ocellus/app/places";
import { LedgerLayout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import { BridgeHopBadge, BridgeStatusBadge, NetworkKeyTag, nodeState, StatusBadge } from "@/ocellus/components/status";
import {
    BRIDGE_HOP_KINDS,
    type Bridge,
    type BridgeHop,
    type BridgeHopKind,
    type BridgeTestResult,
    type BridgeTokenView,
    createBridge,
    deleteBridge,
    fetchBridgeToken,
    rotateBridgeToken,
    testBridge,
    updateBridge,
    useBridgeHealth,
    useBridgesList,
    useResourceOptions,
    useEffectiveBridge,
    useNodeOptions,
} from "@/ocellus/lib/client";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";

type EnabledFilter = "all" | "enabled" | "disabled";

/** 跳板行（InputGroup）里的一段：高度同框内，不带自己的边框。 */
const hopSegment = "h-7.5 min-h-0 rounded-sm border-0 bg-transparent focus-ring focus-visible:ring-inset";

function HopNodeSelect({
    value,
    onChange,
    publicOnly,
}: {
    value: string;
    onChange: (v: string) => void;
    publicOnly: boolean;
}) {
    const t = useT();
    const options = useNodeOptions({ status: "active", networkID: publicOnly ? 1 : 0 }, value, (n) => ({
        key: String(n.id),
        label: n.name,
        notes: [t(`nodes.state.${nodeState(n)}`)],
    }));
    return (
        <SearchSelect
            label={t("bridges.hop.selectNode")}
            placeholder={t("bridges.hop.selectNode")}
            className={hopSegment}
            value={value}
            onChange={onChange}
            {...options}
        />
    );
}

function HopResourceSelect({
    value,
    onChange,
    organizationID,
    orgNameByID,
}: {
    value: string;
    onChange: (v: string) => void;
    organizationID: number;
    orgNameByID: ReadonlyMap<number, string>;
}) {
    const t = useT();
    const options = useResourceOptions(
        { organizationID: organizationID || undefined, kind: "ssh", status: "valid" },
        value,
        (c) => ({
            key: String(c.id),
            label: resourceLabel(c),
            notes: [
                organizationID === 0 &&
                    c.organization_id > 0 &&
                    (orgNameByID.get(c.organization_id) ?? `#${c.organization_id}`),
            ],
        }),
    );
    return (
        <SearchSelect
            label={t("bridges.hop.selectResource")}
            placeholder={t("bridges.hop.selectResource")}
            className={hopSegment}
            value={value}
            onChange={onChange}
            {...options}
        />
    );
}

/** 跳板链跳数上限（与服务端 bridge.MaxHops 一致）。 */
const MAX_HOPS = 8;

export function BridgesPage({
    organizations = [],
    organizationID = 0,
}: {
    organizations?: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const router = useRouter();
    const scoped = organizationID > 0;
    const [orgFilter, setOrgFilter] = useSearchParam("organization_id");
    const [enabledFilter, setEnabledFilter] = useSearchParam<EnabledFilter>("enabled", "all");
    const { draft, setDraft, query, setQuery } = useSearchQuery();

    const [formOpen, setFormOpen] = React.useState(false);
    const [editing, setEditing] = React.useState<Bridge | null>(null);
    const [tokenTarget, setTokenTarget] = React.useState<Bridge | null>(null);
    const [testTarget, setTestTarget] = React.useState<Bridge | null>(null);
    const [pendingDelete, setPendingDelete] = React.useState<Bridge | null>(null);

    const effectiveOrg = scoped ? organizationID : Number(orgFilter) || 0;
    const list = useBridgesList({
        organizationID: effectiveOrg || undefined,
        includeGlobal: scoped,
        enabled: enabledFilter === "all" ? undefined : enabledFilter === "enabled",
        query: query || undefined,
    });
    const healthRes = useBridgeHealth();
    const effectiveRes = useEffectiveBridge(scoped ? organizationID : 0);

    const orgByID = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);
    const hasFilter = enabledFilter !== "all" || query.trim() !== "" || (!scoped && orgFilter !== "");

    const openCreate = () => {
        setEditing(null);
        setFormOpen(true);
    };

    const openEdit = (b: Bridge) => {
        setEditing(b);
        setFormOpen(true);
    };

    const toggleEnabled = (b: Bridge) => {
        const next = !b.enabled;
        saveWithUndo(
            t,
            () => updateBridge(b.id, { enabled: next }),
            () => updateBridge(b.id, { enabled: b.enabled }),
            t("common.toggled", { label: b.name, status: t(next ? "common.enabled" : "common.disabled") }),
        );
    };

    const setAsDefault = async (b: Bridge) => {
        const res = await updateBridge(b.id, { is_default: true });
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        toast.success(t("bridges.setDefaultNotice", { name: b.name }));
    };

    const resetWorkspaceDefault = async (b: Bridge) => {
        const res = await updateBridge(b.id, { is_default: false });
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        toast.success(t(scoped ? "bridges.effective.resetNotice" : "bridges.effective.clearGlobalNotice"));
    };

    const search = (
        <FilterBar
            placeholder={t("bridges.searchPlaceholder")}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={setQuery}
            mono
        />
    );

    const createAction = (
        <HeaderAction icon={Plus} primary onClick={openCreate}>
            {t("bridges.create")}
        </HeaderAction>
    );

    const statusTabs = (
        <Segmented
            value={enabledFilter}
            onChange={setEnabledFilter}
            ariaLabel={t("bridges.col.status")}
            options={[
                { value: "all", label: t("common.all") },
                { value: "enabled", label: t("common.enabled") },
                { value: "disabled", label: t("common.disabled") },
            ]}
        />
    );

    const health = healthRes.data;
    const eff = effectiveRes.data;
    const notice =
        health || eff ? (
            <div
                className={cn(
                    card,
                    "flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs text-muted-foreground",
                )}
            >
                <div className="flex flex-wrap items-center gap-3">
                    {eff ? (
                        <span className="inline-flex items-center gap-1.5 text-foreground">
                            <Pin className="size-3.5 shrink-0" aria-hidden />
                            <span className="font-medium">
                                {eff.effective
                                    ? scoped
                                        ? t(
                                              eff.inherited
                                                  ? "bridges.effective.inherited"
                                                  : "bridges.effective.custom",
                                              {
                                                  name: eff.effective.name,
                                              },
                                          )
                                        : t("bridges.effective.global", { name: eff.effective.name })
                                    : t(scoped ? "bridges.effective.inheritedDirect" : "bridges.effective.direct")}
                            </span>
                            {eff.effective?.strict ? (
                                <CategoryTag icon={Lock}>{t("bridges.flag.strict")}</CategoryTag>
                            ) : null}
                        </span>
                    ) : null}
                    {health ? (
                        <span className="inline-flex items-center gap-1.5">
                            <Cable className="size-3.5 shrink-0 text-foreground" aria-hidden />
                            {health.listening && health.listen_addr
                                ? t("bridges.gatewayNotice", {
                                      addr: health.listen_addr,
                                      nodes: health.connected_nodes,
                                  })
                                : t("bridges.gatewayDisabled")}
                        </span>
                    ) : null}
                </div>
                {scoped && eff && !eff.inherited && eff.custom ? (
                    <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        onClick={() => {
                            if (eff.custom) void resetWorkspaceDefault(eff.custom);
                        }}
                    >
                        <RotateCcw className="size-3" />
                        {t("bridges.effective.resetToGlobal")}
                    </Button>
                ) : !scoped && eff?.global ? (
                    <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        onClick={() => {
                            if (eff.global) void resetWorkspaceDefault(eff.global);
                        }}
                    >
                        <RotateCcw className="size-3" />
                        {t("bridges.effective.clearGlobal")}
                    </Button>
                ) : null}
            </div>
        ) : null;

    return (
        <LedgerLayout
            title={t("nav.bridges")}
            description={t("bridges.subtitle")}
            search={search}
            graph={<AssetGraphButton organizationID={scoped ? organizationID : 0} scoped={scoped} />}
            refresh={{ loading: list.loading, reload: list.reload }}
            create={createAction}
            notice={notice}
            tabs={statusTabs}
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter label={t("bridges.col.organization")} value={orgFilter} onChange={setOrgFilter} />
                )
            }
        >
            {list.error && list.items.length > 0 ? <InlineError message={list.error} onRetry={list.reload} /> : null}

            <DataTable
                columns={[
                    { key: "name", header: t("bridges.col.name"), width: 220 },
                    ...(scoped ? [] : [{ key: "org", header: t("bridges.col.organization"), width: 160 }]),
                    { key: "target", header: t("bridges.col.target"), width: 170 },
                    { key: "chain", header: t("bridges.col.chain") },
                    { key: "status", header: t("bridges.col.status"), width: 120 },
                    { key: "updated", header: t("bridges.col.updated"), width: 120, sort: "updated_at" },
                    { key: "actions", header: t("common.actions"), width: 72, align: "right" as const },
                ]}
                list={list}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                enabledFilter !== "all"
                                    ? t(enabledFilter === "enabled" ? "common.enabled" : "common.disabled")
                                    : "",
                                query.trim(),
                                orgByID.get(Number(orgFilter)) ?? "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setEnabledFilter("all");
                                setDraft("");
                                setQuery("");
                                if (!scoped) setOrgFilter("");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={Cable}
                            noun={t("bridges.noun")}
                            action={
                                <Button size="sm" onClick={openCreate}>
                                    <Plus className="size-3.5" />
                                    {t("bridges.create")}
                                </Button>
                            }
                        />
                    )
                }
            >
                {list.items.map((b) => {
                    const isGlobal = b.organization_id === 0;
                    const canMutate = !scoped || b.organization_id === organizationID;
                    const isEffective = eff?.effective?.id === b.id;
                    return (
                        <DataRow key={b.id}>
                            <TitleCell
                                title={<span className="font-mono text-xs">{b.name}</span>}
                                hint={b.name}
                                onOpen={canMutate ? () => openEdit(b) : undefined}
                                facts={[
                                    b.remark,
                                    isGlobal && t("bridges.flag.global"),
                                    (b.is_default || isEffective) && t("bridges.flag.default"),
                                    b.strict && t("bridges.flag.strict"),
                                    b.expose && t("bridges.flag.exposed"),
                                ]}
                            />
                            {scoped ? null : isGlobal ? (
                                <TableCell>
                                    <CategoryTag icon={Globe}>{t("bridges.scope.globalShort")}</CategoryTag>
                                </TableCell>
                            ) : (
                                <OrganizationCell
                                    id={b.organization_id}
                                    name={orgByID.get(b.organization_id)}
                                    tab="bridges"
                                />
                            )}
                            <TableCell>
                                <div
                                    className="flex min-w-0 items-center gap-1 overflow-hidden"
                                    title={b.reach_networks.map((net) => net.key).join("\n") || undefined}
                                >
                                    {b.reach_networks.length > 0 ? (
                                        b.reach_networks.map((net) => (
                                            <NetworkKeyTag key={net.id} networkKey={net.key} />
                                        ))
                                    ) : (
                                        <span className="text-muted-foreground">{EMPTY_TEXT}</span>
                                    )}
                                </div>
                            </TableCell>
                            <TableCell className="max-w-0">
                                <div className="flex min-w-0 items-center gap-1 overflow-hidden">
                                    {b.hops
                                        .map((hop, pos) => ({
                                            hop,
                                            isFirst: pos === 0,
                                            hopKey: `${b.id}-${hop.kind}-${hop.node_id ?? ""}-${hop.resource_id ?? ""}-${hop.proxy_url ?? ""}-${hop.label ?? ""}-${pos}`,
                                        }))
                                        .map(({ hop, isFirst, hopKey }) => (
                                            <React.Fragment key={hopKey}>
                                                {!isFirst ? (
                                                    <ArrowRight
                                                        className="size-3 shrink-0 text-muted-foreground"
                                                        aria-hidden
                                                    />
                                                ) : null}
                                                <BridgeHopBadge hop={hop} />
                                            </React.Fragment>
                                        ))}
                                </div>
                            </TableCell>
                            <TableCell>
                                <BridgeStatusBadge bridge={b} />
                            </TableCell>
                            <TimeCell at={b.updated_at} />
                            <ActionsCell
                                more={[
                                    canMutate && {
                                        label: t("common.edit"),
                                        icon: Pencil,
                                        onSelect: () => openEdit(b),
                                    },
                                    canMutate &&
                                        b.enabled &&
                                        !b.is_default && {
                                            label: t("bridges.action.setDefault"),
                                            icon: Pin,
                                            onSelect: () => {
                                                void setAsDefault(b);
                                            },
                                        },
                                    {
                                        label: t("graph.view"),
                                        icon: Waypoints,
                                        onSelect: () =>
                                            router.push(
                                                graphHref(scoped ? organizationID : undefined, `bridge:${b.id}`),
                                            ),
                                    },
                                    {
                                        label: t("bridges.action.test"),
                                        icon: Play,
                                        onSelect: () => setTestTarget(b),
                                    },
                                    {
                                        label: t("bridges.action.token"),
                                        icon: KeyRound,
                                        onSelect: () => setTokenTarget(b),
                                    },
                                    canMutate && {
                                        label: t(b.enabled ? "common.disable" : "common.enable"),
                                        icon: Power,
                                        onSelect: () => toggleEnabled(b),
                                    },
                                    canMutate && {
                                        label: t("common.delete"),
                                        icon: Trash2,
                                        danger: true,
                                        onSelect: () => setPendingDelete(b),
                                    },
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <BridgeFormDialog
                open={formOpen}
                onOpenChange={setFormOpen}
                editing={editing}
                fixedOrganizationID={scoped ? organizationID : 0}
                defaultOrganizationID={scoped ? organizationID : effectiveOrg}
                organizations={organizations}
            />

            <BridgeTokenDialog bridge={tokenTarget} onClose={() => setTokenTarget(null)} />

            <BridgeTestDialog bridge={testTarget} onClose={() => setTestTarget(null)} />

            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("bridges.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteBridge(pendingDelete.id);
                    if (!res.ok) return res.message;
                    toast.success(t("bridges.deletedNotice", { name: pendingDelete.name }));
                    return undefined;
                }}
            >
                {pendingDelete ? t("bridges.delete.desc", { name: pendingDelete.name }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

interface HopDraft {
    uid: number;
    kind: BridgeHopKind;
    node_id: string;
    resource_id: string;
    address: string;
    proxy_url: string;
}

let hopUIDSeq = 1;
const makeHopDraft = (hop?: BridgeHop): HopDraft => ({
    uid: hopUIDSeq++,
    kind: hop?.kind ?? "proxy",
    node_id: hop?.node_id ? String(hop.node_id) : "",
    resource_id: hop?.resource_id ? String(hop.resource_id) : "",
    address: hop?.address ?? "",
    proxy_url: hop?.proxy_url ?? "",
});

function BridgeFormDialog({
    open,
    onOpenChange,
    editing,
    fixedOrganizationID,
    defaultOrganizationID = 0,
    organizations,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    editing: Bridge | null;
    fixedOrganizationID: number;
    defaultOrganizationID?: number;
    organizations: Organization[];
}) {
    const t = useT();
    const isEdit = editing !== null;
    const [orgID, setOrgID] = React.useState("0");
    const [name, setName] = React.useState("");
    const [hops, setHops] = React.useState<HopDraft[]>([makeHopDraft({ kind: "proxy" })]);
    const [isDefault, setIsDefault] = React.useState(false);
    const [strict, setStrict] = React.useState(false);
    const [expose, setExpose] = React.useState(false);
    const [remark, setRemark] = React.useState("");

    const nameID = React.useId();
    const remarkID = React.useId();

    React.useEffect(() => {
        if (!open) return;
        if (editing) {
            setOrgID(String(editing.organization_id));
            setName(editing.name);
            setHops(editing.hops.length > 0 ? editing.hops.map(makeHopDraft) : [makeHopDraft({ kind: "proxy" })]);
            setIsDefault(editing.is_default);
            setStrict(editing.strict);
            setExpose(editing.expose);
            setRemark(editing.remark ?? "");
        } else {
            const initialOrg = fixedOrganizationID || defaultOrganizationID || 0;
            setOrgID(String(initialOrg));
            setName("");
            setHops([makeHopDraft({ kind: "proxy" })]);
            setIsDefault(false);
            setStrict(false);
            setExpose(false);
            setRemark("");
        }
    }, [open, editing, fixedOrganizationID, defaultOrganizationID]);

    const selectedOrgID = fixedOrganizationID || Number(orgID) || 0;
    const isGlobalScope = selectedOrgID === 0;
    const orgNameByID = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);

    const handleScopeChange = (next: string) => {
        setOrgID(next);
    };

    const updateHop = (uid: number, patch: Partial<HopDraft>) => {
        setHops((prev) => prev.map((h) => (h.uid === uid ? { ...h, ...patch } : h)));
    };

    // 节点只能是首跳，换位不能把它挤到后面
    const canMoveHop = (idx: number, delta: -1 | 1) => {
        const nextIdx = idx + delta;
        return nextIdx >= 0 && nextIdx < hops.length && !(Math.min(idx, nextIdx) === 0 && hops[0].kind === "node");
    };

    const moveHop = (idx: number, delta: -1 | 1) => {
        const nextIdx = idx + delta;
        if (!canMoveHop(idx, delta)) return;
        setHops((prev) => {
            const copy = [...prev];
            [copy[idx], copy[nextIdx]] = [copy[nextIdx], copy[idx]];
            return copy;
        });
    };

    const removeHop = (uid: number) => {
        setHops((prev) => (prev.length > 1 ? prev.filter((h) => h.uid !== uid) : prev));
    };

    const addHop = () => {
        if (hops.length >= MAX_HOPS) return;
        setHops((prev) => [...prev, makeHopDraft({ kind: "proxy" })]);
    };

    // 每个组织用各自的 SOCKS 用户名，Tor 据此为组织隔离电路；已选的节点首跳保留（Tor 装在该节点上）
    const fillTor = () => {
        setHops((prev) => [
            ...prev.slice(0, 1).filter((h) => h.kind === "node"),
            makeHopDraft({ kind: "proxy", proxy_url: `socks5h://org${selectedOrgID}:x@127.0.0.1:9050` }),
        ]);
        setName((prev) => prev || "tor");
        setIsDefault(true);
        setStrict(true);
    };

    const buildPayloadHops = (): BridgeHop[] =>
        hops.map((h) => {
            if (h.kind === "node") return { kind: "node", node_id: Number(h.node_id) || 0 };
            if (h.kind === "resource") {
                return {
                    kind: "resource",
                    resource_id: Number(h.resource_id) || 0,
                    address: h.address.trim() || undefined,
                };
            }
            return { kind: "proxy", proxy_url: h.proxy_url.trim() };
        });

    const canSubmit = Boolean(name.trim() && hops.length > 0);

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t(isEdit ? "bridges.form.editTitle" : "bridges.form.createTitle")}
            submitText={t("common.confirm")}
            canSubmit={canSubmit}
            onSubmit={async () => {
                const payloadHops = buildPayloadHops();
                if (editing) {
                    const res = await updateBridge(editing.id, {
                        name: name.trim(),
                        hops: payloadHops,
                        is_default: isDefault,
                        strict,
                        expose,
                        remark: remark.trim(),
                    });
                    if (!res.ok) return res.message;
                    toast.success(t("bridges.updatedNotice", { name: res.data?.name ?? name.trim() }));
                    return undefined;
                }
                const res = await createBridge({
                    organization_id: selectedOrgID,
                    name: name.trim(),
                    hops: payloadHops,
                    is_default: isDefault,
                    strict,
                    expose,
                    remark: remark.trim(),
                });
                if (!res.ok) return res.message;
                toast.success(t("bridges.createdNotice", { name: res.data?.name ?? name.trim() }));
                return undefined;
            }}
        >
            {!fixedOrganizationID && !isEdit ? (
                <Field label={t("bridges.form.scope")} required>
                    <WorkspaceSelect
                        label={t("bridges.form.scope")}
                        value={orgID}
                        onChange={handleScopeChange}
                        leading={[{ key: "0", label: t("bridges.scope.global") }]}
                        placeholder={t("bridges.form.organizationPlaceholder")}
                    />
                </Field>
            ) : null}

            <Field label={t("bridges.form.name")} htmlFor={nameID} hint={t("bridges.form.nameHint")} required>
                <Input
                    id={nameID}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder={t("bridges.form.namePlaceholder")}
                    className="font-mono"
                />
            </Field>

            <Field label={t("bridges.form.hops")} hint={t("bridges.form.hopsHint")} required>
                <div className="flex flex-col gap-2">
                    {/* 一跳一行：序号、类型、内容、操作各占一列，内容占满余下的宽度；窄屏时内容折到第二行 */}
                    <ol className="flex flex-col gap-1.5">
                        {hops.map((hop, idx) => (
                            <li key={hop.uid}>
                                <InputGroup data-bridge-hop="" className="max-sm:h-auto max-sm:flex-wrap">
                                    <span className="w-8 shrink-0 text-center text-xs text-muted-foreground tabular-nums">
                                        {idx + 1}
                                    </span>
                                    <InputGroupDivider />
                                    <Select
                                        value={hop.kind}
                                        onValueChange={(v) =>
                                            updateHop(hop.uid, {
                                                kind: v as BridgeHopKind,
                                                node_id: "",
                                                resource_id: "",
                                                address: "",
                                                proxy_url: "",
                                            })
                                        }
                                    >
                                        <SelectTrigger
                                            aria-label={t("bridges.form.hops")}
                                            className={cn(hopSegment, "w-40 shrink-0")}
                                        >
                                            <SelectValue />
                                        </SelectTrigger>
                                        <SelectContent>
                                            {BRIDGE_HOP_KINDS.filter((k) => idx === 0 || k !== "node").map((k) => (
                                                <SelectItem key={k} value={k}>
                                                    {t(`bridges.hop.${k}`)}
                                                </SelectItem>
                                            ))}
                                        </SelectContent>
                                    </Select>
                                    <InputGroupDivider className="max-sm:hidden" />
                                    <div
                                        data-bridge-hop-value=""
                                        className="flex h-7.5 min-w-0 flex-1 items-center max-sm:order-last max-sm:basis-full max-sm:border-t max-sm:border-border"
                                    >
                                        {hop.kind === "node" ? (
                                            <HopNodeSelect
                                                value={hop.node_id}
                                                onChange={(v) => updateHop(hop.uid, { node_id: v })}
                                                publicOnly={isGlobalScope}
                                            />
                                        ) : hop.kind === "resource" ? (
                                            <>
                                                <HopResourceSelect
                                                    value={hop.resource_id}
                                                    onChange={(v) => updateHop(hop.uid, { resource_id: v })}
                                                    organizationID={selectedOrgID}
                                                    orgNameByID={orgNameByID}
                                                />
                                                <InputGroupDivider />
                                                <InputGroupInput
                                                    value={hop.address}
                                                    onChange={(e) => updateHop(hop.uid, { address: e.target.value })}
                                                    aria-label={t("bridges.hop.overrideAddr")}
                                                    title={t("bridges.hop.overrideAddr")}
                                                    placeholder={t("bridges.hop.overridePlaceholder")}
                                                    className="w-40 flex-none font-mono"
                                                />
                                            </>
                                        ) : (
                                            <InputGroupInput
                                                value={hop.proxy_url}
                                                onChange={(e) => updateHop(hop.uid, { proxy_url: e.target.value })}
                                                aria-label={t("bridges.hop.proxy")}
                                                placeholder={t("bridges.hop.proxyPlaceholder")}
                                                className="font-mono"
                                            />
                                        )}
                                    </div>
                                    {hops.length > 1 ? (
                                        <>
                                            <InputGroupDivider className="max-sm:hidden" />
                                            <InputGroupAddon className="h-7.5 max-sm:ml-auto">
                                                <InputGroupButton
                                                    disabled={!canMoveHop(idx, -1)}
                                                    aria-label={t("bridges.hop.moveUp")}
                                                    title={t("bridges.hop.moveUp")}
                                                    onClick={() => moveHop(idx, -1)}
                                                >
                                                    <ArrowUp />
                                                </InputGroupButton>
                                                <InputGroupButton
                                                    disabled={!canMoveHop(idx, 1)}
                                                    aria-label={t("bridges.hop.moveDown")}
                                                    title={t("bridges.hop.moveDown")}
                                                    onClick={() => moveHop(idx, 1)}
                                                >
                                                    <ArrowDown />
                                                </InputGroupButton>
                                                <InputGroupButton
                                                    aria-label={t("bridges.hop.remove")}
                                                    title={t("bridges.hop.remove")}
                                                    onClick={() => removeHop(hop.uid)}
                                                >
                                                    <X />
                                                </InputGroupButton>
                                            </InputGroupAddon>
                                        </>
                                    ) : null}
                                </InputGroup>
                            </li>
                        ))}
                    </ol>

                    <div className="flex flex-wrap items-center gap-2">
                        {hops.length < MAX_HOPS ? (
                            <Button type="button" variant="outline" size="xs" onClick={addHop}>
                                <Plus className="size-3.5" />
                                {t("bridges.hop.add")}
                            </Button>
                        ) : null}
                        {!isGlobalScope && !isEdit ? (
                            <Button
                                type="button"
                                variant="outline"
                                size="xs"
                                title={t("bridges.hop.torHint")}
                                onClick={fillTor}
                            >
                                <Globe className="size-3.5" />
                                {t("bridges.hop.tor")}
                            </Button>
                        ) : null}
                    </div>
                </div>
            </Field>

            <div className="flex flex-col gap-2.5 pt-1">
                <SwitchField
                    label={t(isGlobalScope ? "bridges.form.isGlobalDefault" : "bridges.form.isDefault")}
                    hint={t(isGlobalScope ? "bridges.form.isGlobalDefaultHint" : "bridges.form.isDefaultHint")}
                    checked={isDefault}
                    onCheckedChange={setIsDefault}
                />
                <SwitchField
                    label={t("bridges.form.strict")}
                    hint={t("bridges.form.strictHint")}
                    checked={strict}
                    onCheckedChange={setStrict}
                />
                <SwitchField
                    label={t("bridges.form.expose")}
                    hint={t("bridges.form.exposeHint")}
                    checked={expose}
                    onCheckedChange={setExpose}
                />
            </div>

            <Field label={t("bridges.form.remark")} htmlFor={remarkID}>
                <Input
                    id={remarkID}
                    value={remark}
                    onChange={(e) => setRemark(e.target.value)}
                    placeholder={t("bridges.form.remarkPlaceholder")}
                />
            </Field>
        </FormDialog>
    );
}

function BridgeTokenDialog({ bridge, onClose }: { bridge: Bridge | null; onClose: () => void }) {
    const t = useT();
    const [loading, setLoading] = React.useState(false);
    const [rotating, setRotating] = React.useState(false);
    const [error, setError] = React.useState<string | null>(null);
    const [tokenView, setTokenView] = React.useState<BridgeTokenView | null>(null);

    React.useEffect(() => {
        if (!bridge) {
            setTokenView(null);
            setError(null);
            return;
        }
        let cancelled = false;
        setLoading(true);
        setError(null);
        void fetchBridgeToken(bridge.id)
            .then((data) => {
                if (cancelled) return;
                setLoading(false);
                setTokenView(data);
            })
            .catch((err: unknown) => {
                if (cancelled) return;
                setLoading(false);
                setError(err instanceof Error ? err.message : String(err));
            });
        return () => {
            cancelled = true;
        };
    }, [bridge]);

    const handleRotate = async () => {
        if (!bridge) return;
        setRotating(true);
        const res = await rotateBridgeToken(bridge.id);
        setRotating(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        if (res.data) setTokenView(res.data);
        toast.success(t("bridges.token.rotatedNotice", { name: bridge.name }));
    };

    const containerCmd = bridge ? `curl -x socks5h://${bridge.name}@127.0.0.1:1080 https://ifconfig.me` : "";

    return (
        <FormDialog
            open={bridge !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("bridges.token.title")}
            description={bridge ? t("bridges.token.desc", { name: bridge.name }) : ""}
            submitText={t("common.confirm")}
            onSubmit={async () => undefined}
        >
            {loading ? (
                <SkeletonLines lines={4} />
            ) : error ? (
                <InlineError message={error} />
            ) : tokenView ? (
                <div className="flex flex-col gap-3">
                    {!tokenView.expose ? <p className="text-xs text-warning">{t("bridges.token.notExposed")}</p> : null}

                    <Field label={t("bridges.token.gatewayUser")}>
                        <div className="flex items-center gap-1">
                            <Input readOnly value={tokenView.gateway_user} className="font-mono" />
                            <CopyButton value={tokenView.gateway_user} />
                        </div>
                    </Field>

                    <Field label={t("bridges.token.authToken")}>
                        <div className="flex items-center gap-1">
                            <Input readOnly value={tokenView.auth_token} className="font-mono" />
                            <CopyButton value={tokenView.auth_token} />
                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                disabled={rotating}
                                onClick={() => void handleRotate()}
                            >
                                <RefreshCw className={cn("size-3.5", rotating && "animate-spin")} />
                                {t("bridges.token.rotate")}
                            </Button>
                        </div>
                    </Field>

                    {tokenView.socks5_url ? (
                        <Field label={t("bridges.token.socks5")}>
                            <div className="flex items-center gap-1">
                                <Input readOnly value={tokenView.socks5_url} className="font-mono" />
                                <CopyButton value={tokenView.socks5_url} />
                            </div>
                        </Field>
                    ) : null}

                    {tokenView.http_url ? (
                        <Field label={t("bridges.token.http")}>
                            <div className="flex items-center gap-1">
                                <Input readOnly value={tokenView.http_url} className="font-mono" />
                                <CopyButton value={tokenView.http_url} />
                            </div>
                        </Field>
                    ) : null}

                    <Field label={t("bridges.token.container")}>
                        <CodeBlock value={containerCmd} lang="sh" />
                    </Field>
                </div>
            ) : null}
        </FormDialog>
    );
}

function BridgeTestDialog({ bridge, onClose }: { bridge: Bridge | null; onClose: () => void }) {
    const t = useT();
    const [target, setTarget] = React.useState("");
    const [tor, setTor] = React.useState(false);
    const [result, setResult] = React.useState<BridgeTestResult | null>(null);
    const [errMsg, setErrMsg] = React.useState<string | null>(null);
    const targetID = React.useId();
    const exitHop = bridge?.hops.at(-1);

    React.useEffect(() => {
        if (bridge) {
            setTarget("");
            // 9050 与 9150 是 Tor 与 Tor Browser 的 SOCKS 端口
            setTor(/:9[01]50\b/.test(bridge.hops.at(-1)?.proxy_url ?? ""));
            setResult(null);
            setErrMsg(null);
        }
    }, [bridge]);

    // 测试结果展示在弹窗内，保持打开以便更换目标重测
    const runTest = async () => {
        if (!bridge) return;
        setErrMsg(null);
        const res = await testBridge(bridge.id, target, tor);
        if (!res.ok) {
            setResult(null);
            setErrMsg(res.message);
            return;
        }
        setResult(res.data ?? null);
    };

    return (
        <FormDialog
            open={bridge !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("bridges.test.title")}
            description={bridge ? t("bridges.test.desc", { name: bridge.name }) : ""}
            submitText={t("bridges.test.run")}
            onSubmit={async () => {
                await runTest();
                return false;
            }}
        >
            <Field label={t("bridges.test.target")} htmlFor={targetID}>
                <Input
                    id={targetID}
                    value={target}
                    onChange={(e) => setTarget(e.target.value)}
                    placeholder={t("bridges.test.targetPlaceholder")}
                    className="font-mono"
                />
            </Field>

            <SwitchField
                label={t("bridges.test.tor")}
                hint={t("bridges.test.torHint")}
                checked={tor}
                onCheckedChange={setTor}
            />

            <DialogPane className="h-20" placeholder={t("bridges.test.idle")}>
                {errMsg ? (
                    <InlineError message={errMsg} />
                ) : result ? (
                    <>
                        <div className="flex items-center gap-2">
                            <StatusBadge
                                size="sm"
                                status={result.ok ? "done" : "fail"}
                                label={t(result.ok ? "bridges.test.passed" : "bridges.test.failed")}
                            />
                            <span className="text-muted-foreground tabular-nums">
                                {t("bridges.test.latency", { ms: result.latency_ms })}
                            </span>
                            {result.ok && exitHop ? (
                                <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground">
                                    {t("bridges.test.exit")}
                                    <BridgeHopBadge hop={exitHop} />
                                </span>
                            ) : null}
                            {result.tor?.is_tor ? (
                                <span className="truncate font-mono text-muted-foreground">
                                    {t("bridges.test.torExit", { ip: result.tor.ip })}
                                </span>
                            ) : null}
                        </div>
                        {result.error ? <p className="font-mono text-danger">{result.error}</p> : null}
                    </>
                ) : null}
            </DialogPane>
        </FormDialog>
    );
}
