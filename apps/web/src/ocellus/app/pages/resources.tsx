import {
    ActionsCell,
    Button,
    Checkbox,
    ConfirmDialog,
    DataRow,
    DataTable,
    Dialog,
    DialogBody,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogPane,
    DialogTitle,
    Field,
    FilterBar,
    FilterSelect,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    ListEmpty,
    ListLineRow,
    SearchSelect,
    Segmented,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SkeletonLines,
    Textarea,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { CircleCheck, CircleSlash, KeyRound, Plus, Radar, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { errText } from "@/lib/use-fetch";
import { useSearchParam } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { OrganizationCell } from "@/ocellus/app/cells";
import { withinOrganization } from "@/ocellus/app/places";
import { LedgerLayout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import { warnSkipped } from "@/ocellus/components/write-skips";
import {
    bridgeOption,
    RouteModeTag,
    RouteTag,
    routePointText,
    StatusBadge,
    statusToVisual,
    ResourceKindTag,
    resourceKindLabel,
} from "@/ocellus/components/status";
import {
    RESOURCE_KINDS,
    createResource,
    type Resource,
    type ResourceKind,
    deleteResource,
    fetchResourceValue,
    isProbeableResourceKind,
    setResourceRoute,
    triggerProbe,
    triggerProbes,
    updateResource,
    useBridgeOptions,
    useNetworkOptions,
    useBridgesList,
    useResourceGroups,
    useResourcesList,
    useHostOptions,
    useHostsList,
    useProbeRoutePreviews,
} from "@/ocellus/lib/client";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";

type ResourceStatusFilter = "all" | "valid" | "invalid";

const EMPTY_SELECTION: ReadonlyMap<number, Resource> = new Map();

export function resourceLabel(c: Resource): string {
    if (c.title?.trim()) return c.title.trim();
    if (c.username && c.address) return `${c.username}@${c.address}`;
    if (c.address) return c.address;
    if (c.username) return c.username;
    return `#${c.id}`;
}

export function ResourcesPage({
    organizations,
    organizationID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const [orgFilter, setOrgFilter] = useSearchParam("organization_id");
    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [status, setStatus] = React.useState<ResourceStatusFilter>("all");
    const [resourceKind, setResourceKind] = React.useState("");
    const [createOpen, setCreateOpen] = React.useState(false);

    const [revealed, setRevealed] = React.useState<RevealedSecret | null>(null);
    const [pendingDelete, setPendingDelete] = React.useState<Resource | null>(null);
    const [probing, setProbing] = React.useState<{ items: Resource[]; clearSelection: boolean }>({
        items: [],
        clearSelection: false,
    });

    const scoped = organizationID > 0;
    const orgID = scoped ? organizationID : Number(orgFilter) || 0;
    const [selState, setSelState] = React.useState<{ orgID: number; map: ReadonlyMap<number, Resource> }>({
        orgID,
        map: EMPTY_SELECTION,
    });
    const selected = selState.orgID === orgID ? selState.map : EMPTY_SELECTION;
    const updateSelected = (fn: (prev: ReadonlyMap<number, Resource>) => ReadonlyMap<number, Resource>) =>
        setSelState((prev) => ({ orgID, map: fn(prev.orgID === orgID ? prev.map : EMPTY_SELECTION) }));
    const clearSelected = () => setSelState({ orgID, map: EMPTY_SELECTION });

    const list = useResourcesList({ organizationID: orgID, kind: resourceKind, status, query });
    const byStatus = useResourceGroups({ organizationID: orgID, kind: resourceKind, query }, "status").data?.items;
    const statusCount = (key?: string) =>
        byStatus?.reduce((n, g) => (key === undefined || g.key === key ? n + g.total : n), 0);
    const orgNames = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);
    const hasFilter = query.trim() !== "" || status !== "all" || resourceKind !== "" || orgFilter !== "";

    const probeableItems = React.useMemo(() => list.items.filter((c) => isProbeableResourceKind(c.kind)), [list.items]);
    const selectedOnPage = probeableItems.filter((c) => selected.has(c.id)).length;
    const headerChecked: boolean | "indeterminate" =
        probeableItems.length === 0 || selectedOnPage === 0
            ? false
            : selectedOnPage === probeableItems.length
              ? true
              : "indeterminate";

    const togglePageSelection = () => {
        const selectAll = selectedOnPage !== probeableItems.length;
        updateSelected((prev) => {
            const next = new Map(prev);
            for (const item of probeableItems) {
                if (selectAll) next.set(item.id, item);
                else next.delete(item.id);
            }
            return next;
        });
    };

    const toggleRowSelection = (c: Resource) => {
        updateSelected((prev) => {
            const next = new Map(prev);
            if (next.has(c.id)) next.delete(c.id);
            else next.set(c.id, c);
            return next;
        });
    };

    const openCreate = () => setCreateOpen(true);
    const search = (
        <FilterBar
            placeholder={t("resources.searchPlaceholder")}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={setQuery}
        />
    );
    const create = (
        <HeaderAction icon={Plus} primary onClick={openCreate}>
            {t("resources.create")}
        </HeaderAction>
    );

    const emptyView = hasFilter ? (
        <ListEmpty
            kind="filtered"
            query={[
                query.trim(),
                status !== "all" ? t(`resources.status.${status}`) : "",
                resourceKind,
                orgFilter ? (orgNames.get(Number(orgFilter)) ?? `#${orgFilter}`) : "",
            ]
                .filter(Boolean)
                .join(" / ")}
            onClear={() => {
                setDraft("");
                setQuery("");
                setStatus("all");
                setResourceKind("");
                setOrgFilter("");
            }}
        />
    ) : (
        <ListEmpty
            kind="never"
            icon={KeyRound}
            noun={t("resources.noun")}
            action={
                organizations.length > 0 ? (
                    <Button size="sm" onClick={openCreate}>
                        <Plus className="size-3.5" />
                        {t("resources.create")}
                    </Button>
                ) : undefined
            }
        />
    );

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("resources.title")}
            description={t("resources.subtitle")}
            search={search}
            refresh={list}
            graph={<AssetGraphButton organizationID={orgID} scoped={scoped} />}
            create={create}
            tabs={
                <Segmented
                    value={status}
                    onChange={setStatus}
                    ariaLabel={t("resources.filter.status")}
                    options={[
                        { value: "all", label: t("common.all"), count: statusCount() },
                        { value: "valid", label: t("resources.status.valid"), count: statusCount("valid") },
                        { value: "invalid", label: t("resources.status.invalid"), count: statusCount("invalid") },
                    ]}
                />
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter
                        label={t("resources.filter.organization")}
                        value={orgFilter}
                        onChange={setOrgFilter}
                    />
                )
            }
            filters={
                <FilterSelect
                    label={t("resources.filter.kind")}
                    value={resourceKind}
                    onChange={setResourceKind}
                    options={RESOURCE_KINDS.map((tp) => ({ key: tp, label: resourceKindLabel(t, tp) }))}
                />
            }
            selection={
                selected.size > 0 ? (
                    <>
                        <Button
                            size="sm"
                            onClick={() => setProbing({ items: [...selected.values()], clearSelection: true })}
                        >
                            <Radar className="size-3.5" />
                            {t("resources.batchProbe", { count: selected.size })}
                        </Button>
                        <Button variant="ghost" size="sm" onClick={clearSelected}>
                            {t("resources.clearSelection")}
                        </Button>
                    </>
                ) : null
            }
        >
            {list.error && list.items.length > 0 ? <InlineError message={list.error} onRetry={list.reload} /> : null}

            <DataTable
                columns={[
                    {
                        key: "username",
                        width: 180,
                        header: (
                            <span className="flex items-center gap-3">
                                <Checkbox
                                    aria-label={t("resources.selectAll")}
                                    disabled={probeableItems.length === 0}
                                    checked={headerChecked}
                                    onCheckedChange={togglePageSelection}
                                />
                                <span>{t("resources.col.username")}</span>
                            </span>
                        ),
                    },
                    { key: "kind", header: t("resources.col.kind"), width: 130 },
                    { key: "address", header: t("resources.col.address") },
                    { key: "title", header: t("resources.col.title") },
                    ...(scoped ? [] : [{ key: "org", header: t("resources.col.organization"), width: 140 }]),
                    { key: "status", header: t("resources.col.status"), width: 100 },
                    { key: "updated", header: t("resources.col.updated"), width: 110, sort: "updated_at" },
                    { key: "actions", header: t("common.actions"), width: 124, align: "right" },
                ]}
                list={list}
                empty={emptyView}
            >
                {list.items.map((c) => {
                    const href = scoped
                        ? withinOrganization(organizationID, `/resources/${c.id}`)
                        : `/resources/${c.id}`;
                    const probeable = isProbeableResourceKind(c.kind);
                    return (
                        <DataRow key={c.id}>
                            <TitleCell
                                lead={
                                    <Checkbox
                                        aria-label={t("resources.selectRow", { label: resourceLabel(c) })}
                                        disabled={!probeable}
                                        checked={selected.has(c.id)}
                                        onCheckedChange={() => toggleRowSelection(c)}
                                        onClick={(e) => e.stopPropagation()}
                                    />
                                }
                                title={<span className="font-mono">{c.username || EMPTY_TEXT}</span>}
                                hint={c.username}
                                href={href}
                            />
                            <TextCell>
                                <ResourceKindTag kind={c.kind} />
                            </TextCell>
                            <TextCell
                                className="font-mono"
                                hint={
                                    c.network_key && c.network_key !== "public"
                                        ? `${c.address || EMPTY_TEXT} (${c.network_key})`
                                        : c.address
                                }
                            >
                                {c.address || EMPTY_TEXT}
                            </TextCell>
                            <TextCell className="text-subtle-foreground" hint={c.title}>
                                {c.title || EMPTY_TEXT}
                            </TextCell>
                            {scoped ? null : (
                                <OrganizationCell
                                    id={c.organization_id}
                                    name={orgNames.get(c.organization_id)}
                                    tab="resources"
                                />
                            )}
                            <TextCell>
                                <StatusBadge
                                    size="sm"
                                    status={statusToVisual(c.status)}
                                    label={t(`resources.status.${c.status}`)}
                                />
                            </TextCell>
                            <TimeCell at={c.updated_at} />
                            <ActionsCell
                                primary={
                                    c.has_secret && {
                                        label: t("resources.reveal"),
                                        onSelect: () => void revealSecret(c).then((r) => r && setRevealed(r)),
                                    }
                                }
                                more={[
                                    probeable && {
                                        label: t("resources.probe"),
                                        icon: Radar,
                                        onSelect: () => setProbing({ items: [c], clearSelection: false }),
                                    },
                                    {
                                        label: t(c.status === "valid" ? "resource.markInvalid" : "resource.markValid"),
                                        icon: c.status === "valid" ? CircleSlash : CircleCheck,
                                        onSelect: () => toggleStatusWithUndo(t, c),
                                    },
                                    {
                                        label: t("common.delete"),
                                        icon: Trash2,
                                        danger: true,
                                        onSelect: () => setPendingDelete(c),
                                    },
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <ResourceCreateDialog
                open={createOpen}
                onOpenChange={setCreateOpen}
                organizations={organizations}
                organizationID={orgID}
            />
            <ResourceDeleteDialog
                resource={pendingDelete}
                onClose={() => setPendingDelete(null)}
                onDeleted={(id) =>
                    updateSelected((prev) => {
                        if (!prev.has(id)) return prev;
                        const next = new Map(prev);
                        next.delete(id);
                        return next;
                    })
                }
            />
            <ResourceSecretDialog revealed={revealed} onClose={() => setRevealed(null)} />
            <ProbeTriggerDialog
                resources={probing.items}
                open={probing.items.length > 0}
                onOpenChange={(open) => {
                    if (!open) setProbing({ items: [], clearSelection: false });
                }}
                onSubmitted={() => {
                    if (probing.clearSelection) clearSelected();
                }}
            />
        </LedgerLayout>
    );
}

export function ResourceCreateDialog({
    open,
    onOpenChange,
    organizations,
    organizationID,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizations: Organization[];
    organizationID: number;
}) {
    const t = useT();
    const [formOrgID, setFormOrgID] = React.useState("");
    const [formHostID, setFormHostID] = React.useState("0");
    const [formBridgeID, setFormBridgeID] = React.useState("0");
    const [formNetworkID, setFormNetworkID] = React.useState("0");
    const [formKind, setFormKind] = React.useState<ResourceKind>("ssh");
    const [formTitle, setFormTitle] = React.useState("");
    const [formAddress, setFormAddress] = React.useState("");
    const [formUsername, setFormUsername] = React.useState("");
    const [formPassword, setFormPassword] = React.useState("");
    const [formSource, setFormSource] = React.useState("");
    const [formSummary, setFormSummary] = React.useState("");
    const firstOrg = organizations[0]?.id ?? 0;
    const selectedOrg = Number(formOrgID) || 0;
    const hostsRes = useHostsList(selectedOrg, "", "all", "", "", 1, 0, open);
    const hostOptions = useHostOptions(selectedOrg, formHostID, open);
    const bridgeQuery = {
        organizationID: selectedOrg > 0 ? selectedOrg : undefined,
        includeGlobal: selectedOrg > 0,
        status: "active",
    };
    const bridgesRes = useBridgesList(bridgeQuery, 1, open);
    const bridgeOptions = useBridgeOptions(bridgeQuery, formBridgeID, (b) => bridgeOption(t, b), "id", open);
    // 未指定时由主机与地址推导网络平面; 无法推导时需手动补齐才可探测
    const { many: _manyNetworks, ...networkOptions } = useNetworkOptions(selectedOrg, {
        value: formNetworkID,
        enabled: open,
    });
    React.useEffect(() => {
        if (!open) return;
        const org = organizationID || firstOrg;
        setFormOrgID(org ? String(org) : "");
        setFormHostID("0");
        setFormBridgeID("0");
        setFormNetworkID("0");
        setFormKind("ssh");
        setFormTitle("");
        setFormAddress("");
        setFormUsername("");
        setFormPassword("");
        setFormSource("");
        setFormSummary("");
    }, [open, organizationID, firstOrg]);
    const titleID = React.useId();
    const addrID = React.useId();
    const userID = React.useId();
    const passID = React.useId();
    const srcID = React.useId();
    const sumID = React.useId();
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("resources.form.title")}
            description={t("resources.form.desc")}
            submitText={t("common.confirm")}
            canSubmit={Boolean(Number(formOrgID) > 0)}
            onSubmit={async () => {
                const hid = Number(formHostID) || 0;
                const bid = Number(formBridgeID) || 0;
                const nid = Number(formNetworkID) || 0;
                const res = await createResource({
                    organization_id: Number(formOrgID),
                    ...(hid > 0 ? { host_id: hid } : {}),
                    ...(nid > 0 ? { network_id: nid } : {}),
                    kind: formKind,
                    title: formTitle.trim(),
                    address: formAddress.trim(),
                    username: formUsername.trim(),
                    password: formPassword,
                    source: formSource.trim(),
                    summary: formSummary.trim(),
                });
                if (!res.ok) return res.message;
                // 仅对尚无路由的资源钉定网桥路由; 钉定失败保留弹窗以便幂等重提交
                const keepsRoute = !res.created && (res.data?.route?.length ?? 0) > 0;
                if (bid > 0 && res.data?.id && !keepsRoute) {
                    const rr = await setResourceRoute(res.data.id, { via_bridge_id: bid });
                    if (!rr.ok) return rr.message;
                }
                // 同身份资源已存在时服务端幂等返回原记录
                if (!res.created && res.data)
                    toast.info(t("resources.form.exists", { label: resourceLabel(res.data) }));
                if (bid > 0 && keepsRoute) toast.info(t("resources.form.routeKept"));
                warnSkipped(t, res.data?.skipped);
                return undefined;
            }}
        >
            <Field label={t("resources.filter.organization")} required>
                <WorkspaceSelect
                    label={t("resources.filter.organization")}
                    value={formOrgID}
                    onChange={(v) => {
                        setFormOrgID(v);
                        setFormHostID("0");
                        setFormBridgeID("0");
                        setFormNetworkID("0");
                    }}
                />
            </Field>
            {hostsRes.items.length > 0 ? (
                <Field label={t("resources.form.host")} hint={t("resources.form.hostHint")}>
                    <SearchSelect
                        label={t("resources.form.host")}
                        value={formHostID}
                        onChange={setFormHostID}
                        leading={[{ key: "0", label: t("resources.form.noHost") }]}
                        {...hostOptions}
                    />
                </Field>
            ) : null}
            {selectedOrg > 0 ? (
                <Field label={t("resources.form.network")} hint={t("resources.form.networkHint")}>
                    <SearchSelect
                        label={t("resources.form.network")}
                        value={formNetworkID}
                        onChange={setFormNetworkID}
                        leading={[{ key: "0", label: t("resources.form.inferNetwork") }]}
                        {...networkOptions}
                    />
                </Field>
            ) : null}
            {selectedOrg > 0 && bridgesRes.items.length > 0 ? (
                <Field label={t("resources.form.route")} hint={t("resources.form.routeHint")}>
                    <SearchSelect
                        label={t("resources.form.route")}
                        value={formBridgeID}
                        onChange={setFormBridgeID}
                        leading={[{ key: "0", label: t("resources.form.noRoute") }]}
                        {...bridgeOptions}
                    />
                </Field>
            ) : null}
            <Field label={t("resources.form.kind")} required>
                <Select value={formKind} onValueChange={(v) => setFormKind(v as ResourceKind)}>
                    <SelectTrigger aria-label={t("resources.form.kind")}>
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {RESOURCE_KINDS.map((tp) => (
                            <SelectItem key={tp} value={tp}>
                                {resourceKindLabel(t, tp)}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </Field>
            <Field label={t("resources.form.label")} htmlFor={titleID}>
                <Input id={titleID} value={formTitle} onChange={(e) => setFormTitle(e.target.value)} />
            </Field>
            <Field label={t("resources.form.address")} htmlFor={addrID}>
                <Input id={addrID} value={formAddress} onChange={(e) => setFormAddress(e.target.value)} />
            </Field>
            <Field label={t("resources.form.username")} htmlFor={userID}>
                <Input id={userID} value={formUsername} onChange={(e) => setFormUsername(e.target.value)} />
            </Field>
            <Field label={t("resources.form.password")} htmlFor={passID}>
                <Textarea
                    id={passID}
                    rows={3}
                    className="font-mono"
                    value={formPassword}
                    onChange={(e) => setFormPassword(e.target.value)}
                />
            </Field>
            <Field label={t("resources.form.source")} htmlFor={srcID}>
                <Input id={srcID} value={formSource} onChange={(e) => setFormSource(e.target.value)} />
            </Field>
            <Field label={t("resources.form.summary")} htmlFor={sumID}>
                <Input id={sumID} value={formSummary} onChange={(e) => setFormSummary(e.target.value)} />
            </Field>
        </FormDialog>
    );
}

export function ResourceDeleteDialog({
    resource,
    onClose,
    onDeleted,
}: {
    resource: Resource | null;
    onClose: () => void;
    onDeleted?: (id: number) => void;
}) {
    const t = useT();
    return (
        <ConfirmDialog
            open={resource !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("resources.delete.title")}
            confirmText={t("common.delete")}
            onConfirm={async () => {
                if (!resource) return false;
                const res = await deleteResource(resource.id);
                if (!res.ok) return res.message;
                onDeleted?.(resource.id);
                return undefined;
            }}
        >
            {resource ? t("resources.delete.desc", { label: resourceLabel(resource) }) : null}
        </ConfirmDialog>
    );
}

export function ProbeTriggerDialog({
    resources,
    open,
    onOpenChange,
    onSubmitted,
}: {
    resources: readonly Resource[];
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onSubmitted?: () => void;
}) {
    const t = useT();
    const [bridgeID, setBridgeID] = React.useState("0");
    const [remark, setRemark] = React.useState("");
    const remarkID = React.useId();

    const firstOrgID = resources[0]?.organization_id ?? 0;
    const sameOrg = resources.every((c) => c.organization_id === firstOrgID);
    const bridgeOptions = useBridgeOptions(
        {
            organizationID: sameOrg && firstOrgID > 0 ? firstOrgID : undefined,
            includeGlobal: sameOrg && firstOrgID > 0,
            status: "active",
        },
        bridgeID,
        (b) => bridgeOption(t, b),
        "id",
        open,
    );
    const selectedBridgeID = Number(bridgeID) || 0;
    const ids = React.useMemo(() => (open ? resources.map((c) => c.id) : []), [open, resources]);
    const previews = useProbeRoutePreviews(ids, selectedBridgeID);

    React.useEffect(() => {
        if (open) {
            setBridgeID("0");
            setRemark("");
        }
    }, [open]);

    const single = resources.length === 1 ? resources[0] : null;
    const singlePlan = single ? previews.data[0] : null;
    const reachableResources = resources.filter((_, i) => previews.data[i]?.reachable);
    const canSubmit = single ? Boolean(singlePlan?.reachable) : !previews.loading && reachableResources.length > 0;

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t(single ? "resource.probeDialog.title" : "resources.batchProbe.title")}
            description={single ? resourceLabel(single) : t("resources.batchProbe.desc", { count: resources.length })}
            submitText={
                single
                    ? t("resource.runProbe")
                    : t("resources.batchProbe", { count: reachableResources.length || resources.length })
            }
            canSubmit={canSubmit}
            onSubmit={async () => {
                if (single) {
                    const res = await triggerProbe(single.id, remark.trim(), selectedBridgeID);
                    if (!res.ok) return res.message;
                    toast.success(t("resource.probeQueued"));
                    onSubmitted?.();
                    return undefined;
                }
                const { queued, failed } = await triggerProbes(
                    reachableResources.map((c) => c.id),
                    remark.trim(),
                    selectedBridgeID,
                );
                if (queued === 0) return failed[0] ?? t("probes.route.unreachable");
                const skipped = resources.length - queued;
                toast.success(
                    skipped > 0
                        ? t("resources.batchProbePartial", { queued, skipped })
                        : t("resources.batchProbeQueued", { count: queued }),
                );
                onSubmitted?.();
                return undefined;
            }}
        >
            {sameOrg && firstOrgID > 0 ? (
                <Field label={t("bridges.select.label")}>
                    <SearchSelect
                        label={t("bridges.select.label")}
                        value={bridgeID}
                        onChange={setBridgeID}
                        leading={[
                            {
                                key: "0",
                                label: single?.route?.length
                                    ? t("bridges.select.autoPinned")
                                    : t("bridges.select.auto"),
                            },
                        ]}
                        {...bridgeOptions}
                    />
                </Field>
            ) : null}
            <DialogPane className={single ? "h-36" : "h-60"}>
                {previews.loading && previews.data.every((p) => p === null) ? (
                    <SkeletonLines lines={3} />
                ) : previews.error && previews.data.every((p) => p === null) ? (
                    <InlineError message={previews.error} onRetry={previews.reload} />
                ) : single && singlePlan ? (
                    <>
                        <div className="flex items-center justify-between gap-2">
                            <span className="font-medium text-foreground">{t("probes.route.title")}</span>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(singlePlan.reachable ? "succeeded" : "failed")}
                                label={t(singlePlan.reachable ? "probes.route.reachable" : "probes.route.unreachable")}
                            />
                        </div>
                        {singlePlan.reachable ? (
                            <dl className="grid grid-cols-[6rem_minmax(0,1fr)] gap-x-3 gap-y-1">
                                <dt className="text-muted-foreground">{t("probes.route.targetNet")}</dt>
                                <dd className="truncate font-mono text-foreground">{singlePlan.target_network}</dd>
                                {singlePlan.mode === "bridge" ||
                                singlePlan.mode === "pinned" ||
                                singlePlan.mode === "computed" ? (
                                    <>
                                        <dt className="text-muted-foreground">{t("probes.route.via")}</dt>
                                        <dd className="min-w-0">
                                            <RouteModeTag plan={singlePlan} />
                                        </dd>
                                    </>
                                ) : null}
                                <dt className="text-muted-foreground">{t("probes.route.entryNode")}</dt>
                                <dd className="truncate font-mono text-foreground">
                                    {singlePlan.entry_node_name || singlePlan.entry_network}
                                </dd>
                                <dt className="text-muted-foreground">{t("probes.route.hops")}</dt>
                                <dd className="font-mono text-foreground">
                                    {singlePlan.route.length === 0 ? (
                                        <RouteTag route={singlePlan.route} />
                                    ) : (
                                        singlePlan.route.map(routePointText).join(" -> ")
                                    )}
                                </dd>
                            </dl>
                        ) : (
                            <p className="text-danger">{singlePlan.reason || singlePlan.summary}</p>
                        )}
                    </>
                ) : !single && resources.length > 0 ? (
                    <>
                        <div className="flex items-center justify-between gap-2">
                            <span className="font-medium text-foreground">{t("probes.route.title")}</span>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(reachableResources.length > 0 ? "succeeded" : "failed")}
                                label={t("resources.batchProbe.reachableCount", {
                                    reachable: reachableResources.length,
                                    total: resources.length,
                                })}
                            />
                        </div>
                        <div className="flex min-h-0 flex-1 flex-col divide-y divide-border-subtle overflow-y-auto">
                            {resources.map((c, idx) => {
                                const plan = previews.data[idx];
                                return (
                                    <div key={c.id} className="flex items-center justify-between gap-3 py-1.5">
                                        <span className="flex min-w-0 items-center gap-2">
                                            <span className="min-w-0 truncate font-mono text-foreground">
                                                {resourceLabel(c)}
                                            </span>
                                            <ResourceKindTag kind={c.kind} />
                                        </span>
                                        {!plan ? (
                                            <span className="shrink-0 text-muted-foreground">...</span>
                                        ) : plan.reachable ? (
                                            <RouteTag route={plan.route} />
                                        ) : (
                                            <StatusBadge
                                                size="sm"
                                                status="fail"
                                                label={t("probes.route.unreachable")}
                                                title={plan.reason || plan.summary}
                                            />
                                        )}
                                    </div>
                                );
                            })}
                        </div>
                    </>
                ) : null}
            </DialogPane>
            <Field label={t("resource.sec.remark")} htmlFor={remarkID}>
                <Input
                    id={remarkID}
                    value={remark}
                    onChange={(e) => setRemark(e.target.value)}
                    placeholder={t("resource.probeDialog.remarkPlaceholder")}
                />
            </Field>
        </FormDialog>
    );
}

export function toggleStatusWithUndo(t: ReturnType<typeof useT>, c: Resource) {
    const next = c.status === "valid" ? "invalid" : "valid";
    saveWithUndo(
        t,
        () => toggleResourceStatus(c),
        () => updateResource(c.id, { status: c.status as "valid" | "invalid" }),
        t("common.toggled", { label: resourceLabel(c), status: t(`resources.status.${next}`) }),
    );
}

export interface RevealedSecret {
    item: Resource;
    secret: string;
}

export async function revealSecret(c: Resource): Promise<RevealedSecret | null> {
    try {
        const val = await fetchResourceValue(c.id);
        return { item: c, secret: val?.password ?? "" };
    } catch (err) {
        toast.error(errText(err));
        return null;
    }
}

export const toggleResourceStatus = (c: Resource) =>
    updateResource(c.id, { status: c.status === "valid" ? "invalid" : "valid" });

/** 查看敏感值: 只读展示, 主按钮复制; 不是表单, 不提示提交快捷键. */
export function ResourceSecretDialog({ revealed, onClose }: { revealed: RevealedSecret | null; onClose: () => void }) {
    const t = useT();
    const [copied, setCopied] = React.useState(false);

    React.useEffect(() => {
        if (revealed) setCopied(false);
    }, [revealed]);

    return (
        <Dialog
            open={revealed !== null}
            onOpenChange={(open) => {
                if (!open) onClose();
            }}
        >
            <DialogContent>
                <DialogHeader>
                    <DialogTitle>{t("resources.secret.title")}</DialogTitle>
                    <DialogDescription>{revealed ? resourceLabel(revealed.item) : ""}</DialogDescription>
                </DialogHeader>
                <DialogBody>
                    <DialogPane className="h-32 font-mono text-sm break-all whitespace-pre-wrap text-foreground select-all">
                        {revealed?.secret || (
                            <span className="m-auto font-sans text-subtle-foreground">
                                {t("resources.secret.empty")}
                            </span>
                        )}
                    </DialogPane>
                </DialogBody>
                <DialogFooter>
                    <Button type="button" variant="secondary" onClick={onClose}>
                        {t("common.close")}
                    </Button>
                    <Button
                        type="button"
                        disabled={!revealed?.secret}
                        onClick={async () => {
                            if (!revealed?.secret) return;
                            await navigator.clipboard.writeText(revealed.secret);
                            setCopied(true);
                        }}
                    >
                        {copied ? t("common.copied") : t("common.copy")}
                    </Button>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}

export function ResourceLine({ resource: c, href }: { resource: Resource; href?: string }) {
    const t = useT();
    return (
        <ListLineRow
            href={href ?? `/resources/${c.id}`}
            triggerClassName="py-2"
            title={<span className="block truncate font-normal">{resourceLabel(c)}</span>}
            meta={
                <>
                    <ResourceKindTag kind={c.kind} />
                    <StatusBadge
                        size="sm"
                        status={statusToVisual(c.status)}
                        label={t(`resources.status.${c.status}`)}
                    />
                </>
            }
        />
    );
}
