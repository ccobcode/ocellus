import {
    ActionsCell,
    Checkbox,
    ConfirmDialog,
    cn,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FormDialog,
    HeaderAction,
    InlineError,
    ListEmpty,
    Segmented,
    TableCell,
    TextCell,
    TimeCell,
    TitleCell,
    textLink,
} from "@ocellus/design";
import { GitMerge, Network as NetworkIcon, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { Link, useSearchParam } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { OrganizationCell } from "@/ocellus/app/cells";
import { graphHref, organizationHref } from "@/ocellus/app/places";
import { LedgerLayout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { CreatePrivateNetworkDialog, MergeNetworksDialog } from "@/ocellus/app/pages/organization-networks";
import { CapNotice } from "@/ocellus/components/cap-notice";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { NetworkKindBadge, StatusBadge } from "@/ocellus/components/status";
import {
    assignNetwork,
    deleteNetwork,
    type Network,
    networkOwnerless,
    useNetworksList,
    usePrivateNetworks,
} from "@/ocellus/lib/client";
import { useWorkspaceDetail } from "@/window/lib/workspace-list";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";

type KindFilter = "all" | "public" | "private" | "local";

export const networkDeletable = (n: { kind: string; hosts: number }) => n.kind !== "public" && n.hosts === 0;

export function NetworksPage({
    organizations = [],
    organizationID = 0,
}: {
    organizations?: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const scoped = organizationID > 0;
    const [orgParam, setOrgFilter] = useSearchParam("organization_id");
    const orgFilter = scoped ? String(organizationID) : orgParam;

    const filterOrgID = Number(orgFilter) || 0;
    const [kind, setKind] = React.useState<KindFilter>("all");
    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const rows = useNetworksList(filterOrgID, kind === "all" ? "" : kind, query.trim());
    const privates = usePrivateNetworks(filterOrgID);
    const [pendingDelete, setPendingDelete] = React.useState<Network | null>(null);
    const [pendingAssign, setPendingAssign] = React.useState<Network | null>(null);
    const [createOpen, setCreateOpen] = React.useState(false);
    const [mergeOpen, setMergeOpen] = React.useState(false);
    const [mergeAt, setMergeAt] = React.useState({ organizationID: 0, sourceID: 0 });
    const openMerge = (orgID: number, sourceID = 0) => {
        setMergeAt({ organizationID: orgID, sourceID });
        setMergeOpen(true);
    };

    // 归并入口按组织的私网数（至少两个）显示，计数取私网平面而不是当前页
    const privateCount = React.useMemo(() => {
        const count = new Map<number, number>();
        for (const n of privates.items) {
            if (n.organization_id) count.set(n.organization_id, (count.get(n.organization_id) ?? 0) + 1);
        }
        return count;
    }, [privates.items]);
    const mergeable = (orgID?: number | null) => (privateCount.get(orgID ?? 0) ?? 0) >= 2;
    const mergePrivates = React.useMemo(
        () => privates.items.filter((n) => n.organization_id === mergeAt.organizationID),
        [privates.items, mergeAt.organizationID],
    );
    const hasFilter = kind !== "all" || query.trim() !== "" || (!scoped && orgFilter !== "");
    const orgName = (id?: number) => organizations.find((o) => o.id === id)?.name;
    const hostsHref = (n: Network) =>
        scoped ? `${organizationHref(organizationID, "hosts")}?network_id=${n.id}` : `/hosts?network_id=${n.id}`;

    const search = (
        <FilterBar
            placeholder={t("networks.searchPlaceholder")}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={setQuery}
            mono
        />
    );
    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("networks.title")}
            description={t("networks.subtitle")}
            search={search}
            refresh={rows}
            graph={<AssetGraphButton organizationID={filterOrgID} scoped={scoped} />}
            menu={[
                filterOrgID > 0 &&
                    mergeable(filterOrgID) && {
                        label: t("networks.merge.action"),
                        icon: GitMerge,
                        onSelect: () => openMerge(filterOrgID),
                    },
            ]}
            create={
                scoped || organizations.length > 0 ? (
                    <HeaderAction icon={Plus} primary onClick={() => setCreateOpen(true)}>
                        {t("networks.create")}
                    </HeaderAction>
                ) : null
            }
            tabs={
                scoped ? null : (
                    <Segmented
                        value={kind}
                        onChange={setKind}
                        ariaLabel={t("networks.col.kind")}
                        options={[
                            { value: "all", label: t("common.all") },
                            { value: "public", label: t("networks.kind.public") },
                            { value: "private", label: t("networks.kind.private") },
                            { value: "local", label: t("networks.kind.local") },
                        ]}
                    />
                )
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter label={t("networks.col.organization")} value={orgFilter} onChange={setOrgFilter} />
                )
            }
        >
            {rows.error && rows.items.length > 0 ? <InlineError message={rows.error} onRetry={rows.reload} /> : null}
            {privates.total > privates.items.length ? (
                <CapNotice>{t("networks.capped", { shown: privates.items.length, total: privates.total })}</CapNotice>
            ) : null}
            <DataTable
                columns={[
                    { key: "plane", header: t("networks.col.plane") },
                    { key: "kind", header: t("networks.col.kind"), width: 150 },
                    ...(scoped ? [] : [{ key: "org", header: t("networks.col.organization"), width: 180 }]),
                    { key: "scope", header: t("networks.col.scope"), width: 200 },
                    { key: "hosts", header: t("networks.col.hosts"), width: 80, align: "right" as const },
                    { key: "bridges", header: t("networks.col.bridges"), width: 80, align: "right" as const },
                    { key: "updated", header: t("networks.col.updated"), width: 120, sort: "updated_at" },
                    { key: "actions", header: t("common.actions"), width: scoped ? 72 : 124, align: "right" as const },
                ]}
                list={rows}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                kind !== "all" ? t(`networks.kind.${kind}`) : "",
                                query.trim(),
                                orgName(Number(orgFilter)) ?? "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setKind("all");
                                setDraft("");
                                setQuery("");
                                if (!scoped) setOrgFilter("");
                            }}
                        />
                    ) : (
                        <ListEmpty kind="never" icon={NetworkIcon} noun={t("networks.noun")} />
                    )
                }
            >
                {rows.items.map((n) => (
                    <DataRow key={n.id}>
                        <TitleCell
                            title={<span className="font-mono text-xs">{n.key}</span>}
                            hint={n.key}
                            href={graphHref(scoped ? organizationID : undefined, `network:${n.id}`)}
                            facts={[n.name !== n.key ? n.name : null]}
                        />
                        <TableCell>
                            <NetworkKindBadge kind={n.kind} networkKey={n.key} />
                        </TableCell>
                        {scoped ? null : networkOwnerless(n) ? (
                            <TableCell>
                                <StatusBadge size="sm" status="pause" label={t("networks.ownerless")} />
                            </TableCell>
                        ) : (
                            <OrganizationCell id={n.organization_id} name={orgName(n.organization_id)} tab="networks" />
                        )}
                        <TextCell
                            className="font-mono"
                            hint={
                                n.cidr ||
                                (n.owner_host
                                    ? `${t("networks.ownerPrefix")}${t("common.labelSeparator")}${n.owner_host}`
                                    : undefined)
                            }
                        >
                            {n.cidr || n.owner_host || EMPTY_TEXT}
                        </TextCell>
                        <TableCell className="text-right">
                            <Link href={hostsHref(n)} className={cn("text-xs tabular-nums", textLink)}>
                                {n.hosts}
                            </Link>
                        </TableCell>
                        <TextCell className="text-right tabular-nums">{n.bridges}</TextCell>
                        <TimeCell at={n.updated_at} />
                        <ActionsCell
                            primary={
                                !scoped &&
                                networkOwnerless(n) && {
                                    label: t("networks.assign.action"),
                                    onSelect: () => setPendingAssign(n),
                                }
                            }
                            more={[
                                n.kind === "private" &&
                                    mergeable(n.organization_id) && {
                                        label: t("networks.merge.action"),
                                        icon: GitMerge,
                                        onSelect: () => openMerge(n.organization_id ?? 0, n.id),
                                    },
                                networkDeletable(n) && {
                                    label: t("common.delete"),
                                    icon: Trash2,
                                    danger: true,
                                    onSelect: () => setPendingDelete(n),
                                },
                            ]}
                        />
                    </DataRow>
                ))}
            </DataTable>
            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(open) => !open && setPendingDelete(null)}
                title={t("networks.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteNetwork(pendingDelete.id);
                    if (!res.ok) return res.message;
                    toast.success(t("networks.deletedNotice", { key: pendingDelete.key }));
                    return undefined;
                }}
            >
                {pendingDelete ? t("networks.delete.desc", { key: pendingDelete.key }) : null}
            </ConfirmDialog>
            <AssignNetworkDialog network={pendingAssign} onClose={() => setPendingAssign(null)} />
            <CreatePrivateNetworkDialog
                open={createOpen}
                onOpenChange={setCreateOpen}
                organizationID={scoped ? organizationID : 0}
                defaultOrganizationID={Number(orgFilter) || organizations[0]?.id || 0}
            />
            <MergeNetworksDialog
                open={mergeOpen}
                onOpenChange={setMergeOpen}
                organizationID={mergeAt.organizationID}
                privateNetworks={mergePrivates}
                initialSourceID={mergeAt.sourceID}
            />
        </LedgerLayout>
    );
}

function AssignNetworkDialog({ network, onClose }: { network: Network | null; onClose: () => void }) {
    const t = useT();
    const [organizationID, setOrganizationID] = React.useState("");
    const [admitHosts, setAdmitHosts] = React.useState(false);
    const admitID = React.useId();
    React.useEffect(() => {
        if (!network) return;
        setOrganizationID("");
        setAdmitHosts(false);
    }, [network]);
    const orgName = useWorkspaceDetail(Number(organizationID) || 0).data?.name ?? `#${organizationID}`;
    return (
        <FormDialog
            open={network !== null}
            onOpenChange={(open) => !open && onClose()}
            title={t("networks.assign.title")}
            description={network ? t("networks.assign.desc", { key: network.key }) : undefined}
            submitText={t("networks.assign.action")}
            canSubmit={Number(organizationID) > 0}
            onSubmit={async () => {
                if (!network) return undefined;
                const res = await assignNetwork(network.id, Number(organizationID), admitHosts);
                if (!res.ok) return res.message;
                toast.success(t("networks.assign.done", { key: network.key, organization: orgName }));
                const r = res.data;
                if (admitHosts && r && (r.admitted > 0 || r.refused > 0)) {
                    (r.refused > 0 ? toast.warning : toast.info)(
                        t("networks.assign.admitted", { admitted: r.admitted, refused: r.refused }),
                    );
                }
                return undefined;
            }}
        >
            <Field label={t("networks.col.organization")} required>
                <WorkspaceSelect
                    label={t("networks.col.organization")}
                    value={organizationID}
                    onChange={setOrganizationID}
                    placeholder={t("networks.assign.pick")}
                />
            </Field>
            {network && network.hosts > 0 ? (
                <Field label={t("networks.col.hosts")} hint={t("networks.assign.admitHint")}>
                    <label htmlFor={admitID} className="flex cursor-pointer items-center gap-2 text-xs text-foreground">
                        <Checkbox
                            id={admitID}
                            checked={admitHosts}
                            onCheckedChange={(v) => setAdmitHosts(v === true)}
                        />
                        {t("networks.assign.admitHosts", { count: network.hosts })}
                    </label>
                </Field>
            ) : null}
        </FormDialog>
    );
}
