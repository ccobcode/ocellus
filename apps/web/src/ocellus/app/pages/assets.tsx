import {
    ActionsCell,
    type Column,
    ConfirmDialog,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FilterSearchSelect,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    ListEmpty,
    Segmented,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    TableCell,
    Textarea,
    TimeCell,
} from "@ocellus/design";
import { Compass, Globe, HardDrive, ListPlus, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { OrganizationCell } from "@/ocellus/app/cells";
import {
    CopyValue,
    HttpStatus,
    hostHref,
    KindIcon,
    TechList,
    targetOf,
    webURLOf,
} from "@/ocellus/components/asset-kit";
import { ProtocolBadge, TransportBadge } from "@/ocellus/components/status";
import { DSLHelpPopover } from "@/ocellus/components/dsl-reference";
import { LedgerLayout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { useT } from "@/i18n";
import {
    type Asset,
    type AssetKind,
    deleteAsset,
    registerAssets,
    upsertAsset,
    useActiveSurveys,
    useAssetsList,
    useNetworkOptions,
} from "@/ocellus/lib/client";
import type { Organization } from "@/lib/types";
import { Link, usePathname, useRouter, useSearchParams } from "@/navigation";
import { organizationHref, withinOrganization } from "@/ocellus/app/places";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";
import { useSectionTabs } from "@/ocellus/app/section-tabs";
import { parseTargets } from "@/ocellus/app/pages/hosts";

type KindFilter = "all" | AssetKind;

const EMPTY_ASSET_FORM = {
    organization_id: "",
    host: "",
    port: "",
    transport: "tcp",
    protocol: "",
};

const isIP = (host: string) => /^[\d.]+$/.test(host) || host.includes(":");

export function AssetsPage({
    organizations,
    organizationID: scopedID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const sections = useSectionTabs("assets", scopedID);
    const scoped = scopedID > 0;
    const router = useRouter();
    const pathname = usePathname();
    const params = useSearchParams();

    const applied = params.get("q") ?? "";
    const rawKind = params.get("kind");
    const kind: KindFilter = rawKind === "endpoint" || rawKind === "site" ? rawKind : "all";
    const orgFilter = params.get("organization_id") ?? "";
    const netFilter = params.get("network_id") ?? "";
    const organizationID = scoped ? scopedID : Number(orgFilter) || 0;
    const networkID = Number(netFilter) || 0;

    const [draft, setDraft] = React.useState(applied);
    React.useEffect(() => {
        setDraft(applied);
    }, [applied]);

    const { many: severalNetworks, ...networkOptions } = useNetworkOptions(organizationID, { value: netFilter });
    const activeSurveys = useActiveSurveys(organizationID);
    const activeCount = activeSurveys.running + activeSurveys.queued;
    const hasActiveSurvey = activeCount > 0;
    const list = useAssetsList(organizationID, applied, kind, hasActiveSurvey, networkID);

    const navigate = (q: string, nextKind: KindFilter, nextOrg: string, nextNet = netFilter) => {
        const sp = new URLSearchParams();
        if (q) sp.set("q", q);
        if (nextKind !== "all") sp.set("kind", nextKind);
        if (nextOrg) sp.set("organization_id", nextOrg);
        if (nextNet) sp.set("network_id", nextNet);
        const qs = sp.toString();
        if (q === applied && nextKind === kind && nextOrg === orgFilter && nextNet === netFilter) {
            list.reload();
            return;
        }
        router.replace(qs ? `${pathname}?${qs}` : pathname);
    };

    const [addOpen, setAddOpen] = React.useState(false);
    const [registerOpen, setRegisterOpen] = React.useState(false);
    const [form, setForm] = React.useState(EMPTY_ASSET_FORM);
    const [pendingDelete, setPendingDelete] = React.useState<Asset | null>(null);

    const openAdd = () => {
        setForm({
            ...EMPTY_ASSET_FORM,
            organization_id: scoped
                ? String(scopedID)
                : orgFilter || (organizations[0] ? String(organizations[0].id) : ""),
        });
        setAddOpen(true);
    };

    const port = Number(form.port);
    const portValid = Number.isInteger(port) && port >= 1 && port <= 65535;
    const hasFilter = applied !== "" || kind !== "all" || orgFilter !== "" || netFilter !== "";
    const nameOf = (id: number) => organizations.find((o) => o.id === id)?.name ?? `#${id}`;
    const orgName = organizations.find((o) => o.id === organizationID)?.name ?? orgFilter;
    const columns: Column[] = [
        { key: "target", header: t("assets.col.target") },
        ...(scoped ? [] : [{ key: "org", header: t("assets.col.organization"), width: 170 }]),
        { key: "transport", header: t("assets.col.transport"), width: 90 },
        { key: "protocol", header: t("assets.col.protocol"), width: 110 },
        { key: "ip", header: t("assets.col.ip"), width: 130 },
        { key: "code", header: t("detail.kv.statusCode"), width: 90 },
        { key: "title", header: t("assets.col.title") },
        { key: "tech", header: t("assets.col.tech"), width: 170 },
        { key: "seen", header: t("detail.kv.lastSeen"), width: 110, sort: "last_seen_at" },
        { key: "ops", header: t("common.actions"), width: 124, align: "right" },
    ];

    const hostID = React.useId();
    const portID = React.useId();
    const protocolID = React.useId();

    const search = (
        <FilterBar
            placeholder={t("assets.searchPlaceholder")}
            value={applied}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={(q) => navigate(q, kind, orgFilter)}
            mono
            trailing={
                <DSLHelpPopover
                    onInsert={(field) => {
                        const term = `${field}=`;
                        setDraft((prev) => (prev ? `${prev} && ${term}` : term));
                    }}
                />
            }
        />
    );
    const add = (
        <>
            <HeaderAction icon={ListPlus} onClick={() => setRegisterOpen(true)}>
                {t("assets.register.action")}
            </HeaderAction>
            <HeaderAction icon={Plus} primary onClick={openAdd}>
                {t("assets.add")}
            </HeaderAction>
        </>
    );
    const at = (href: string) => withinOrganization(scopedID, href);

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("assets.title")}
            description={t("assets.subtitle")}
            sections={sections}
            search={search}
            refresh={list}
            graph={<AssetGraphButton organizationID={organizationID} scoped={scoped} />}
            create={add}
            notice={
                hasActiveSurvey ? (
                    <div className="flex shrink-0 items-center justify-between gap-3 rounded-md border border-border-subtle bg-sidebar px-3 py-2 text-xs">
                        <div className="flex min-w-0 items-center gap-2 text-foreground">
                            <Compass className="size-3.5 shrink-0 animate-spin text-muted-foreground" aria-hidden />
                            <span className="truncate">
                                {t("surveys.activeBanner", {
                                    count: activeCount,
                                    targets: activeSurveys.items.map((s) => s.host).join(t("common.listSeparator")),
                                })}
                            </span>
                        </div>
                        <Link
                            href={scoped ? organizationHref(scopedID, "surveys") : "/surveys"}
                            className="shrink-0 font-medium text-foreground underline underline-offset-2"
                        >
                            {t("surveys.title")}
                        </Link>
                    </div>
                ) : null
            }
            tabs={
                <Segmented
                    value={kind}
                    ariaLabel={t("assets.filter.kind")}
                    onChange={(next) => navigate(applied, next, orgFilter)}
                    options={[
                        { value: "all", label: t("common.all") },
                        { value: "endpoint", label: t("assets.kind.endpoint") },
                        { value: "site", label: t("assets.kind.site") },
                    ]}
                />
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter
                        label={t("assets.filter.organization")}
                        value={orgFilter}
                        onChange={(v) => navigate(applied, kind, v, "")}
                    />
                )
            }
            filters={
                severalNetworks ? (
                    <FilterSearchSelect
                        label={t("hosts.filter.network")}
                        value={netFilter}
                        onChange={(v) => navigate(applied, kind, orgFilter, v)}
                        {...networkOptions}
                    />
                ) : null
            }
        >
            {list.error && list.items.length > 0 ? <InlineError message={list.error} onRetry={list.reload} /> : null}

            <DataTable
                columns={columns}
                list={list}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[applied, kind !== "all" ? t(`assets.kind.${kind}`) : "", orgFilter ? orgName : ""]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setDraft("");
                                navigate("", "all", "", "");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={Globe}
                            noun={t("assets.noun")}
                            hint={t("assets.hint")}
                            action={
                                <HeaderAction
                                    icon={HardDrive}
                                    primary
                                    href={scoped ? organizationHref(scopedID, "hosts") : "/hosts"}
                                >
                                    {t("hosts.add")}
                                </HeaderAction>
                            }
                        />
                    )
                }
            >
                {list.items.map((row) => {
                    const target = targetOf(row);
                    const webURL = webURLOf(row);
                    return (
                        <DataRow key={`${row.kind}-${row.id}`}>
                            <TableCell className="max-w-0">
                                <div className="flex min-w-0 items-center gap-1.5">
                                    <KindIcon kind={row.kind} />
                                    <CopyValue
                                        value={target.label}
                                        href={at(target.href)}
                                        asTitle
                                        className="font-mono text-xs"
                                    />
                                </div>
                            </TableCell>
                            {scoped ? null : (
                                <OrganizationCell
                                    id={row.organizations[0]}
                                    name={row.organizations[0] ? nameOf(row.organizations[0]) : undefined}
                                    tab="assets"
                                    others={row.organizations.slice(1).map(nameOf)}
                                />
                            )}
                            <TableCell>
                                {row.kind === "endpoint" ? (
                                    <TransportBadge transport={row.transport} />
                                ) : (
                                    <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>
                                )}
                            </TableCell>
                            <TableCell>
                                <ProtocolBadge protocol={row.protocol} security={row.security} />
                            </TableCell>
                            <TableCell className="max-w-0">
                                {row.kind === "site" && row.ip ? (
                                    <CopyValue
                                        value={row.ip}
                                        href={at(hostHref(row.ip))}
                                        className="font-mono text-xs"
                                    />
                                ) : (
                                    <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>
                                )}
                            </TableCell>
                            <TableCell>
                                <HttpStatus code={row.http_status_code} />
                            </TableCell>
                            <TableCell className="max-w-0">
                                <span className="block truncate text-xs" title={row.http_title || row.raw_banner}>
                                    {row.http_title || (
                                        <span className="font-mono text-muted-foreground">
                                            {row.raw_banner || EMPTY_TEXT}
                                        </span>
                                    )}
                                </span>
                            </TableCell>
                            <TableCell className="max-w-0">
                                <TechList items={row.technologies} at={at} />
                            </TableCell>
                            <TimeCell at={row.last_seen_at} />
                            <ActionsCell
                                primary={webURL ? { label: t("common.visit"), href: webURL } : undefined}
                                more={[
                                    {
                                        label: t("common.delete"),
                                        icon: Trash2,
                                        danger: true,
                                        onSelect: () => setPendingDelete(row),
                                    },
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <FormDialog
                open={addOpen}
                onOpenChange={setAddOpen}
                title={t("assets.form.title")}
                description={t("assets.form.desc")}
                submitText={t("common.confirm")}
                canSubmit={Boolean(Number(form.organization_id) > 0 && form.host.trim() && portValid)}
                onSubmit={async () => {
                    const host = form.host.trim();
                    const res = await upsertAsset({
                        organization_id: Number(form.organization_id),
                        ...(isIP(host) ? { ip: host, transport: form.transport } : { hostname: host }),
                        port,
                        protocol: form.protocol.trim() || undefined,
                    });
                    if (!res.ok) return res.message;
                    toast.success(t("assets.registeredNotice", { target: `${host}:${port}` }));
                    return undefined;
                }}
            >
                {scoped ? null : (
                    <Field label={t("assets.form.organization")} required>
                        <WorkspaceSelect
                            label={t("assets.form.organization")}
                            value={form.organization_id}
                            onChange={(v) => setForm({ ...form, organization_id: v })}
                        />
                    </Field>
                )}
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,1fr)_7rem_7rem]">
                    <Field label={t("assets.form.host")} htmlFor={hostID} required hint={t("assets.form.hostHint")}>
                        <Input
                            id={hostID}
                            placeholder="192.0.2.10"
                            value={form.host}
                            onChange={(e) => setForm({ ...form, host: e.target.value })}
                            className="font-mono"
                            autoFocus
                        />
                    </Field>
                    <Field label={t("detail.col.port")} htmlFor={portID} required>
                        <Input
                            id={portID}
                            inputMode="numeric"
                            placeholder="443"
                            value={form.port}
                            onChange={(e) => setForm({ ...form, port: e.target.value })}
                            className="font-mono"
                        />
                    </Field>
                    <Field label={t("assets.form.transport")}>
                        <Select value={form.transport} onValueChange={(v) => setForm({ ...form, transport: v })}>
                            <SelectTrigger aria-label={t("assets.form.transport")}>
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                <SelectItem value="tcp">TCP</SelectItem>
                                <SelectItem value="udp">UDP</SelectItem>
                            </SelectContent>
                        </Select>
                    </Field>
                </div>
                <Field label={t("assets.col.protocol")} htmlFor={protocolID}>
                    <Input
                        id={protocolID}
                        placeholder="https"
                        value={form.protocol}
                        onChange={(e) => setForm({ ...form, protocol: e.target.value })}
                        className="font-mono"
                    />
                </Field>
            </FormDialog>

            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("assets.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteAsset(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("assets.delete.desc", { target: targetOf(pendingDelete).label }) : null}
            </ConfirmDialog>
            <AssetRegisterDialog
                open={registerOpen}
                onOpenChange={setRegisterOpen}
                organizationID={scoped ? scopedID : Number(orgFilter) || 0}
                pickOrganization={!scoped}
            />
        </LedgerLayout>
    );
}

/** 批量登记资产（每行 IP，域名，主机：端口或 URL），供全局台账，组织资产与组织概览共用。 */
export function AssetRegisterDialog({
    open,
    onOpenChange,
    organizationID,
    pickOrganization,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    pickOrganization: boolean;
}) {
    const t = useT();
    const [orgID, setOrgID] = React.useState("");
    const [text, setText] = React.useState("");
    React.useEffect(() => {
        if (!open) return;
        setOrgID(organizationID > 0 ? String(organizationID) : "");
        setText("");
    }, [open, organizationID]);
    const targets = React.useMemo(() => parseTargets(text), [text]);
    const targetsID = React.useId();
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("assets.register.title")}
            description={t("assets.register.desc")}
            submitText={t("common.confirm")}
            canSubmit={targets.length > 0 && Number(orgID) > 0}
            onSubmit={async () => {
                const res = await registerAssets(Number(orgID), targets);
                if (!res.ok) return res.message;
                const items = res.data?.items ?? [];
                const failed = items.filter((r) => Boolean(r.error));
                if (failed.length === items.length && failed[0]?.error) {
                    return t("list.saveFailed", { message: failed[0].error });
                }
                toast.success(
                    t("assets.register.done", {
                        hosts: items.filter((r) => r.host && !r.already_registered).length,
                        assets: items.filter((r) => r.asset?.created).length,
                        paths: items.filter((r) => r.path?.created).length,
                    }),
                );
                const first = failed[0];
                if (first?.error) {
                    toast.warning(
                        t("assets.register.failed", {
                            count: failed.length,
                            target: first.target,
                            message: first.error,
                        }),
                    );
                }
                return undefined;
            }}
        >
            {pickOrganization ? (
                <Field label={t("hosts.form.organization")} required>
                    <WorkspaceSelect label={t("hosts.form.organization")} value={orgID} onChange={setOrgID} />
                </Field>
            ) : null}
            <Field
                label={t("assets.register.targets")}
                htmlFor={targetsID}
                required
                hint={t("assets.register.targetsHint")}
            >
                <Textarea
                    id={targetsID}
                    rows={6}
                    placeholder={
                        "https://www.example.com\nhttps://www.example.com/index.php\n203.0.113.10\n203.0.113.10:443"
                    }
                    value={text}
                    onChange={(e) => setText(e.target.value)}
                    className="font-mono text-xs"
                    autoFocus
                />
            </Field>
        </FormDialog>
    );
}
