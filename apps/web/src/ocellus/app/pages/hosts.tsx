import {
    ActionsCell,
    Button,
    cn,
    type Column,
    ConfirmDialog,
    CountBadge,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FilterSearchSelect,
    FilterSelect,
    formatRelative,
    formatTimeTZ,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    ListEmpty,
    ListLine,
    ListLineFacts,
    ListLineRow,
    pageScroll,
    SearchSelect,
    Segmented,
    SimpleTable,
    SkeletonLines,
    TableCell,
    TableRow,
    Textarea,
    TextCell,
    textLink,
    TimeCell,
    useNow,
} from "@ocellus/design";
import { ChevronRight, Globe, HardDrive, LogOut, Plus, RefreshCw, Server } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { isNotFound } from "@/lib/use-fetch";
import { Link, useRouter, useSearchParam, useSearchParams } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { DerivationSkeleton, HostDerivation } from "@/ocellus/app/host-derivation";
import { AffectedFindings } from "@/ocellus/app/pages/findings";
import { ResourceLine } from "@/ocellus/app/pages/resources";
import { OrganizationCell } from "@/ocellus/app/cells";
import { detailBackHref, detailBackLabel, graphHref, organizationHref, withinOrganization } from "@/ocellus/app/places";
import {
    asnText,
    BannerBlock,
    CopyValue,
    HttpBlock,
    HttpStatus,
    hasHTTP,
    hasTLS,
    hostHref,
    hostPort,
    type KV,
    RelatedBlock,
    StatusDot,
    TechList,
    TlsBlock,
} from "@/ocellus/components/asset-kit";
import {
    DetailFacts,
    DetailHeader,
    DetailMark,
    type DetailSection,
    DetailSections,
    Fact,
    FactLink,
} from "@/ocellus/components/detail";
import { LedgerLayout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import {
    CDNBadge,
    HostKindBadge,
    HostProvenanceBadge,
    HostSourceBadge,
    HttpMethodBadge,
    NetworkKeyTag,
    NetworkKindBadge,
    ProtocolBadge,
    RelationKindTag,
    StatusBadge,
    sourceMethodText,
    statusToVisual,
    TransportBadge,
} from "@/ocellus/components/status";
import {
    type EndpointDetail,
    type HostKind,
    type HostSource,
    type HostRegisterItem,
    type HostRegistration,
    type HostRow,
    createSurveys,
    registerHosts,
    removeHost,
    surveyActive,
    useHostDetail,
    useHostDerivation,
    useHostTotals,
    useFindingsList,
    useHostsList,
    useNetworkOptions,
    usePathsList,
    useRelatedResources,
} from "@/ocellus/lib/client";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";

const EMPTY_REGISTER_FORM = { organization_id: "0", network_id: "1", target: "", origin_of: "", remark: "" };

/** Parse one target per line, trimmed and deduplicated (up to 500). */
export function parseTargets(raw: string): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const part of raw.split(/\n+/)) {
        const v = part.trim();
        if (!v || seen.has(v)) continue;
        seen.add(v);
        out.push(v);
        if (out.length >= 500) break;
    }
    return out;
}

const hostDetailHref = (host: string, organizationID: number) =>
    organizationID > 0 ? `${hostHref(host)}?organization_id=${organizationID}` : hostHref(host);

const dash = <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;

const relationsHint = (row: HostRow) =>
    row.relations.map((r) => `${r.kind} ${r.direction === "out" ? "→" : "←"} ${r.host}`).join("\n") || undefined;

function RelationArrow({ direction, label = false }: { direction: "in" | "out"; label?: boolean }) {
    const t = useT();
    const name = t(direction === "out" ? "hosts.rel.out" : "hosts.rel.in");
    return (
        <span
            className="w-3 shrink-0 text-center text-2xs text-muted-foreground"
            {...(label ? { role: "img", "aria-label": name, title: name } : { "aria-hidden": true })}
        >
            {direction === "out" ? "→" : "←"}
        </span>
    );
}

function RelatedHostCell({ row, hrefOf }: { row: HostRow; hrefOf: (host: string) => string }) {
    const [rel] = row.relations;
    if (!rel) return dash;
    return (
        <div className="flex min-w-0 items-center gap-1">
            <RelationArrow direction={rel.direction} />
            <Link
                href={hrefOf(rel.host)}
                onClick={(e) => e.stopPropagation()}
                className={cn("min-w-0 truncate font-mono text-xs", textLink)}
            >
                {rel.host}
            </Link>
            {row.relations.length > 1 ? <CountBadge size="sm">+{row.relations.length - 1}</CountBadge> : null}
        </div>
    );
}

function resurveyHost(t: ReturnType<typeof useT>, h: HostRow, organizationID: number) {
    void createSurveys(organizationID, [{ target: h.key }], h.network_id ?? 0).then((res) => {
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        const item = res.data?.items?.[0];
        if (item?.error) {
            toast.error(item.error);
            return;
        }
        toast.success(t("surveys.created.queued", { host: h.key }));
        if (item?.warning) toast.warning(item.warning);
    });
}

function SurveyCell({ row, surveys }: { row: HostRow; surveys: string }) {
    const t = useT();
    if (!row.survey) return <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;
    return (
        <Link
            href={`${surveys}?q=${encodeURIComponent(row.key)}`}
            onClick={(e) => e.stopPropagation()}
            className="focus-ring inline-flex rounded-full"
            title={row.survey.error || undefined}
        >
            <StatusBadge
                size="sm"
                status={statusToVisual(row.survey.status)}
                label={t(`surveys.status.${row.survey.status}` as "surveys.status.queued")}
            />
        </Link>
    );
}

function noticeRegistered(t: ReturnType<typeof useT>, res: HostRegistration) {
    const host = res.host?.key ?? res.target;
    if (res.already_registered) {
        toast.info(t("hosts.registered.already", { host, count: res.host?.assets ?? 0 }));
    } else if (res.survey && (res.survey.status === "succeeded" || res.survey.status === "failed")) {
        toast.success(t("hosts.registered.done", { host, count: res.survey.summary.assets ?? 0 }));
    } else {
        toast.success(t("hosts.registered.queued", { host }));
    }
    if (res.warning) toast.warning(res.warning);
}

export function HostsPage({
    organizations,
    organizationID: scopedID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const [viewParam, setViewParam] = useSearchParam("view");
    const view = viewParam === "derivation" ? "derivation" : "list";
    const setView = (next: "list" | "derivation") => setViewParam(next === "derivation" ? next : "");
    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [orgFilter, setOrgFilter] = useSearchParam("organization_id");
    const [netFilter, setNetFilter] = useSearchParam("network_id");
    const [kind, setKind] = React.useState<"all" | HostKind>("all");
    const [source, setSource] = React.useState<"" | HostSource>("");

    React.useEffect(() => {
        if (!orgFilter) setSource("");
    }, [orgFilter]);

    const scoped = scopedID > 0;
    const organizationID = scoped ? scopedID : orgFilter ? Number(orgFilter) : 0;
    const { many: severalNetworks, ...networkOptions } = useNetworkOptions(organizationID, { value: netFilter });
    const detailHref = (host: string) =>
        scoped ? withinOrganization(scopedID, hostHref(host)) : hostDetailHref(host, organizationID);
    const list = useHostsList(
        organizationID,
        query,
        kind,
        organizationID > 0 ? source : "",
        "",
        undefined,
        Number(netFilter) || 0,
    );
    const totals = useHostTotals(organizationID, query, "all", organizationID > 0 ? source : "", Number(netFilter) || 0)
        .data?.totals;
    const derivation = useHostDerivation(organizationID, view === "derivation");
    const nameOf = (id: number) => organizations.find((o) => o.id === id)?.name ?? `#${id}`;
    const orgName = nameOf(organizationID);

    const [formOpen, setFormOpen] = React.useState(false);
    const [pendingRemove, setPendingRemove] = React.useState<{ host: HostRow; organizationID: number } | null>(null);
    const openRegister = () => setFormOpen(true);

    const hasFilter = query.trim() !== "" || orgFilter !== "" || netFilter !== "" || kind !== "all" || source !== "";
    // 稀疏列仅在当前页有值 (或加载中) 时显示
    const loaded = list.items.length > 0;
    const showSource = !loaded || list.items.some((h) => h.membership);
    const showSources = !loaded || list.items.some((h) => h.membership?.sources.length);
    const showCDN = !loaded || list.items.some((h) => h.cdn && h.cdn_kind);
    const showRelated = !loaded || list.items.some((h) => h.relations.length > 0);
    // 主机列按内容伸展, 关联列定宽且仅当前页有关联时显示
    const columns: Column[] = [
        { key: "host", header: t("hosts.col.host") },
        ...(scoped ? [] : [{ key: "org", header: t("hosts.col.organization"), width: 170 }]),
        { key: "kind", header: t("hosts.col.kind"), width: 100 },
        ...(showSource ? [{ key: "source", header: t("hosts.col.source"), width: 110 }] : []),
        ...(showSources ? [{ key: "sources", header: t("hosts.col.sources"), width: 150 }] : []),
        ...(showCDN ? [{ key: "cdn", header: t("hosts.col.cdn"), width: 140 }] : []),
        ...(showRelated
            ? [
                  { key: "relation", header: t("hosts.rel.kind"), width: 100 },
                  { key: "related", header: t("hosts.col.related"), width: 220 },
              ]
            : []),
        { key: "survey", header: t("hosts.col.survey"), width: 110 },
        { key: "assets", header: t("hosts.col.assets"), width: 70 },
        { key: "updated", header: t("hosts.col.updated"), width: 110, sort: "updated_at" },
        { key: "ops", header: t("common.actions"), width: 124, align: "right" },
    ];

    const search = (
        <FilterBar
            placeholder={t("hosts.searchPlaceholder")}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={setQuery}
            mono
        />
    );
    const register = (
        <HeaderAction icon={Plus} primary onClick={openRegister}>
            {t("hosts.add")}
        </HeaderAction>
    );

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("hosts.title")}
            description={t("hosts.subtitle")}
            search={search}
            refresh={view === "derivation" ? derivation : list}
            graph={<AssetGraphButton organizationID={organizationID} scoped={scoped} />}
            create={register}
            tabs={
                <>
                    <Segmented
                        value={view}
                        onChange={setView}
                        ariaLabel={t("hosts.view")}
                        options={[
                            { value: "list", label: t("hosts.view.list") },
                            { value: "derivation", label: t("hosts.view.derivation") },
                        ]}
                    />
                    {/* 派生视图按完整血缘展示, 种类筛选仅作用于列表 */}
                    {view === "list" ? (
                        <Segmented
                            value={kind}
                            onChange={setKind}
                            ariaLabel={t("hosts.col.kind")}
                            options={[
                                { value: "all", label: t("common.all"), count: totals?.hosts },
                                { value: "ip", label: t("hosts.kind.ip"), count: totals?.ips },
                                { value: "domain", label: t("hosts.kind.domain"), count: totals?.domains },
                            ]}
                        />
                    ) : null}
                </>
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter
                        label={t("hosts.filter.organization")}
                        value={orgFilter}
                        onChange={(v) => {
                            setOrgFilter(v);
                            if (!v) setSource("");
                        }}
                    />
                )
            }
            filters={
                <>
                    {organizationID > 0 && view === "list" ? (
                        <FilterSelect
                            label={t("hosts.col.source")}
                            value={source}
                            onChange={(v) => setSource(v as "" | HostSource)}
                            options={[
                                { key: "registered", label: t("hosts.source.registered") },
                                { key: "derived", label: t("hosts.source.derived") },
                            ]}
                        />
                    ) : null}
                    {severalNetworks && view === "list" ? (
                        <FilterSearchSelect
                            label={t("hosts.filter.network")}
                            value={netFilter}
                            onChange={setNetFilter}
                            {...networkOptions}
                        />
                    ) : null}
                </>
            }
        >
            {view === "list" && list.error && list.items.length > 0 ? (
                <InlineError message={list.error} onRetry={list.reload} />
            ) : null}

            {view === "derivation" ? (
                derivation.error && !derivation.data ? (
                    <ListEmpty kind="error" message={derivation.error} onRetry={derivation.reload} />
                ) : !derivation.data ? (
                    <DerivationSkeleton />
                ) : derivation.data.entries.length === 0 ? (
                    <ListEmpty kind="never" icon={HardDrive} noun={t("hosts.noun")} hint={t("hosts.hint")} />
                ) : (
                    <HostDerivation
                        data={derivation.data}
                        organizations={organizations}
                        scopedID={scopedID}
                        query={query}
                    />
                )
            ) : (
                <DataTable
                    columns={columns}
                    list={list}
                    empty={
                        hasFilter ? (
                            <ListEmpty
                                kind="filtered"
                                query={[
                                    query.trim(),
                                    orgFilter ? orgName : "",
                                    kind !== "all" ? t(`hosts.kind.${kind}`) : "",
                                    source ? t(`hosts.source.${source}`) : "",
                                ]
                                    .filter(Boolean)
                                    .join(" / ")}
                                onClear={() => {
                                    setDraft("");
                                    setQuery("");
                                    setOrgFilter("");
                                    setNetFilter("");
                                    setKind("all");
                                    setSource("");
                                }}
                            />
                        ) : (
                            <ListEmpty
                                kind="never"
                                icon={HardDrive}
                                noun={t("hosts.noun")}
                                hint={t("hosts.hint")}
                                action={
                                    <Button size="sm" onClick={openRegister}>
                                        <Plus className="size-3.5" />
                                        {t("hosts.add")}
                                    </Button>
                                }
                            />
                        )
                    }
                >
                    {list.items.map((h) => {
                        const href = detailHref(h.key);
                        return (
                            <DataRow key={h.id}>
                                <TableCell className="max-w-0">
                                    <CopyValue value={h.key} href={href} asTitle className="font-mono text-xs" />
                                </TableCell>
                                {scoped ? null : (
                                    <OrganizationCell
                                        id={h.organizations[0]}
                                        name={h.organizations[0] ? nameOf(h.organizations[0]) : undefined}
                                        tab="hosts"
                                        others={h.organizations.slice(1).map(nameOf)}
                                    />
                                )}
                                <TableCell>
                                    <HostKindBadge kind={h.kind} />
                                </TableCell>
                                {showSource ? (
                                    <TableCell>
                                        {h.membership ? <HostSourceBadge source={h.membership.source} /> : dash}
                                    </TableCell>
                                ) : null}
                                {!showSources ? null : h.membership?.sources.length ? (
                                    <TextCell className="font-mono" hint={h.membership.sources.join(", ")}>
                                        {h.membership.sources.join(", ")}
                                    </TextCell>
                                ) : (
                                    <TableCell>{dash}</TableCell>
                                )}
                                {showCDN ? (
                                    <TableCell className="max-w-0">
                                        {h.cdn && h.cdn_kind ? <CDNBadge kind={h.cdn_kind} provider={h.cdn} /> : dash}
                                    </TableCell>
                                ) : null}
                                {showRelated ? (
                                    <>
                                        <TableCell title={relationsHint(h)}>
                                            {h.relations[0] ? <RelationKindTag kind={h.relations[0].kind} /> : dash}
                                        </TableCell>
                                        <TableCell className="max-w-0" title={relationsHint(h)}>
                                            <RelatedHostCell row={h} hrefOf={detailHref} />
                                        </TableCell>
                                    </>
                                ) : null}
                                <TableCell>
                                    <SurveyCell
                                        row={h}
                                        surveys={scoped ? organizationHref(scopedID, "surveys") : "/surveys"}
                                    />
                                </TableCell>
                                <TableCell>
                                    <CountBadge size="sm" variant={h.assets > 0 ? "neutral" : "outline"}>
                                        {h.assets}
                                    </CountBadge>
                                </TableCell>
                                <TimeCell at={h.updated_at} />
                                <ActionsCell
                                    primary={
                                        !(h.survey && surveyActive(h.survey)) && {
                                            label: t("hosts.survey"),
                                            onSelect: () => resurveyHost(t, h, organizationID),
                                        }
                                    }
                                    more={
                                        organizationID > 0
                                            ? [
                                                  h.membership && {
                                                      label: t("hosts.remove"),
                                                      icon: LogOut,
                                                      danger: true,
                                                      onSelect: () => setPendingRemove({ host: h, organizationID }),
                                                  },
                                              ]
                                            : h.organizations.map((id) => ({
                                                  label: t("hosts.removeFrom", { organization: nameOf(id) }),
                                                  icon: LogOut,
                                                  danger: true,
                                                  onSelect: () => setPendingRemove({ host: h, organizationID: id }),
                                              }))
                                    }
                                />
                            </DataRow>
                        );
                    })}
                </DataTable>
            )}

            <HostRegisterDialog open={formOpen} onOpenChange={setFormOpen} organizationID={organizationID} />

            <RemoveHostDialog
                host={pendingRemove?.host ?? null}
                organizationID={pendingRemove?.organizationID ?? 0}
                organizationName={nameOf(pendingRemove?.organizationID ?? 0)}
                onClose={() => setPendingRemove(null)}
            />
        </LedgerLayout>
    );
}

/** 批量登记主机对话框; 组织页预选当前组织, 新主机自动触发测绘. */
export function HostRegisterDialog({
    open,
    onOpenChange,
    organizationID,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
}) {
    const t = useT();
    const [form, setForm] = React.useState(EMPTY_REGISTER_FORM);
    const selectedOrgID = Number(form.organization_id) || 0;
    const { many: severalNets, ...netOptions } = useNetworkOptions(selectedOrgID, {
        kind: "public,private",
        value: form.network_id,
        enabled: open,
    });
    React.useEffect(() => {
        if (!open) return;
        setForm({ ...EMPTY_REGISTER_FORM, organization_id: organizationID > 0 ? String(organizationID) : "0" });
    }, [open, organizationID]);
    const targets = React.useMemo(() => parseTargets(form.target), [form.target]);
    const multiTarget = targets.length > 1;
    const targetID = React.useId();
    const originID = React.useId();
    const remarkID = React.useId();
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("hosts.form.title")}
            description={t("hosts.form.desc")}
            submitText={t("common.confirm")}
            canSubmit={targets.length > 0}
            onSubmit={async () => {
                const remark = form.remark.trim() || undefined;
                const originOf = targets.length === 1 ? form.origin_of.trim() || undefined : undefined;
                const items: HostRegisterItem[] = targets.map((target) => ({
                    target,
                    ...(originOf ? { origin_of: originOf } : {}),
                    ...(remark ? { remark } : {}),
                }));
                const res = await registerHosts(Number(form.organization_id) || 0, items, Number(form.network_id) || 1);
                if (!res.ok) return res.message;
                const results = res.data?.items ?? [];
                if (items.length === 1) {
                    const item = results[0];
                    if (item?.error) return t("list.saveFailed", { message: item.error });
                    if (item) noticeRegistered(t, item);
                    return undefined;
                }
                const failed = results.filter((r) => Boolean(r.error));
                if (failed.length === results.length && failed[0]?.error) {
                    return t("list.saveFailed", { message: failed[0].error });
                }
                const existing = results.filter((r) => !r.error && r.already_registered).length;
                const added = results.filter((r) => !r.error && !r.already_registered).length;
                toast.success(t("hosts.registered.batch", { added, existing }));
                const firstIssue = failed[0]?.error || results.find((r) => Boolean(r.warning))?.warning;
                if (firstIssue) toast.warning(firstIssue);
                return undefined;
            }}
        >
            <Field label={t("hosts.form.organization")}>
                <WorkspaceSelect
                    label={t("hosts.form.organization")}
                    value={form.organization_id}
                    onChange={(v) => setForm({ ...form, organization_id: v, network_id: "1" })}
                    leading={[{ key: "0", label: t("assets.form.noOrganization") }]}
                />
            </Field>
            {selectedOrgID > 0 && severalNets ? (
                <Field label={t("hosts.filter.network")}>
                    <SearchSelect
                        label={t("hosts.filter.network")}
                        value={form.network_id}
                        onChange={(v) => setForm({ ...form, network_id: v })}
                        {...netOptions}
                    />
                </Field>
            ) : null}
            <Field label={t("hosts.form.targets")} htmlFor={targetID} required hint={t("hosts.form.targetsHint")}>
                <Textarea
                    id={targetID}
                    rows={4}
                    placeholder={"app.example.com\napi.example.com\n203.0.113.10"}
                    value={form.target}
                    onChange={(e) => setForm({ ...form, target: e.target.value })}
                    className="font-mono text-xs"
                    autoFocus
                />
            </Field>
            <Field label={t("hosts.form.originOf")} htmlFor={originID} hint={t("hosts.form.originOfHint")}>
                <Input
                    id={originID}
                    placeholder="example.com"
                    value={form.origin_of}
                    disabled={multiTarget}
                    onChange={(e) => setForm({ ...form, origin_of: e.target.value })}
                    className="font-mono"
                />
            </Field>
            <Field label={t("hosts.form.remark")} htmlFor={remarkID}>
                <Input
                    id={remarkID}
                    value={form.remark}
                    onChange={(e) => setForm({ ...form, remark: e.target.value })}
                />
            </Field>
        </FormDialog>
    );
}

export function RemoveHostDialog({
    host,
    organizationID,
    organizationName,
    onClose,
    onRemoved,
}: {
    host: HostRow | null;
    organizationID: number;
    organizationName: string;
    onClose: () => void;
    onRemoved?: () => void;
}) {
    const t = useT();
    return (
        <ConfirmDialog
            open={host !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("hosts.remove.title")}
            confirmText={t("hosts.remove")}
            onConfirm={async () => {
                if (!host) return false;
                const res = await removeHost(organizationID, host.key);
                if (!res.ok) return res.message;
                toast.success(
                    t("hosts.removedNotice", {
                        count: (res.data as { removed?: string[] } | undefined)?.removed?.length ?? 1,
                    }),
                );
                onRemoved?.();
                return undefined;
            }}
        >
            {host ? t("hosts.remove.desc", { host: host.key, organization: organizationName }) : null}
        </ConfirmDialog>
    );
}

function EndpointExpanded({ ep }: { ep: EndpointDetail }) {
    const t = useT();
    const blocks = [
        hasHTTP(ep) && { key: "http", title: t("detail.sec.http"), node: <HttpBlock o={ep} /> },
        ep.raw_banner && { key: "banner", title: "Banner", node: <BannerBlock o={ep} /> },
        hasTLS(ep) && { key: "tls", title: t("detail.sec.tls"), node: <TlsBlock o={ep} /> },
    ].filter(Boolean) as Array<{ key: string; title: string; node: React.ReactNode }>;

    if (blocks.length === 0) {
        return <p className="text-xs text-muted-foreground">{t("detail.onlyL4")}</p>;
    }
    return (
        <div className="flex flex-col gap-4 py-2">
            {blocks.map((b) => (
                <div key={b.key} className="flex flex-col gap-2">
                    <div className="text-xs font-medium text-foreground">{b.title}</div>
                    {b.node}
                </div>
            ))}
        </div>
    );
}

/** 主机详情页; within 指定组织上下文, 否则按 ?organization_id= 加载该组织的归属来历. */
export function HostDetailPage({
    host,
    within,
    organizations,
}: {
    host: string;
    within?: number;
    organizations: Organization[];
}) {
    const t = useT();
    const params = useSearchParams();
    const router = useRouter();
    const organizationID = within ?? (Number(params.get("organization_id")) || 0);
    const listHref = detailBackHref("host", within);
    const at = (href: string) => withinOrganization(within, href);
    const hostLink = (key: string) => (within ? at(hostHref(key)) : hostDetailHref(key, organizationID));
    const { data: detail, loading, error, failure, reload } = useHostDetail(host, organizationID);
    const now = useNow();
    // host= 同时命中主机级漏洞与该主机全部资产上的漏洞
    const findings = useFindingsList(detail ? { host: detail.host.key } : null, 200);
    const pathsRes = usePathsList(organizationID, "", "", detail?.host.key ?? host);
    const hostIDNum = detail?.host.id ?? 0;
    const anchoredResourcesRes = useRelatedResources(
        { organizationID: organizationID || undefined, hostID: hostIDNum },
        hostIDNum > 0,
    );
    const extractedResourcesRes = useRelatedResources(
        { organizationID: organizationID || undefined, sourceHostID: hostIDNum },
        hostIDNum > 0,
    );
    const anchoredResources = anchoredResourcesRes.data?.items ?? [];
    const extractedResources = (extractedResourcesRes.data?.items ?? []).filter((c) => c.host_id !== hostIDNum);
    const [openState, setOpenState] = React.useState<{ host: string; ids: Set<number> }>({
        host,
        ids: new Set(),
    });
    const [pendingRemove, setPendingRemove] = React.useState<HostRow | null>(null);
    const openIDs = openState.host === host ? openState.ids : new Set<number>();
    const setOpenIDs = React.useCallback(
        (next: React.SetStateAction<Set<number>>) => {
            setOpenState((prev) => {
                const base = prev.host === host ? prev.ids : new Set<number>();
                const ids = typeof next === "function" ? next(base) : next;
                return { host, ids };
            });
        },
        [host],
    );

    const hostPaths = React.useMemo(() => {
        if (!detail) return [];
        return pathsRes.items.filter((p) => p.host === detail.host.key);
    }, [detail, pathsRes.items]);

    const reloadAll = () => {
        reload();
        pathsRes.reload();
    };

    if (!detail && !loading) {
        if (isNotFound(failure)) {
            return (
                <div className={cn(pageScroll, "@container")}>
                    <ListEmpty
                        kind="missing"
                        noun={t("detail.host.missing")}
                        id={host}
                        action={
                            <HeaderAction icon={HardDrive} primary href={listHref}>
                                {t("hosts.title")}
                            </HeaderAction>
                        }
                    />
                </div>
            );
        }
        return (
            <div className={cn(pageScroll, "@container")}>
                <ListEmpty kind="error" message={error ?? ""} onRetry={reload} />
            </div>
        );
    }

    const h = detail?.host;
    const organizationName = organizations.find((o) => o.id === organizationID)?.name ?? `#${organizationID}`;
    const relatedCount = detail
        ? detail.related.by_certificate.length + detail.related.by_icon.length + detail.related.by_asn.length
        : 0;

    const netKey = h?.network_key || "public";
    const netHref = graphHref(organizationID, `network:${h?.network_id ?? 1}`);
    const probedAt = h?.kind === "ip" ? h.scanned_at : h?.probed_at;
    const ipFacts: KV[] =
        h?.kind === "ip"
            ? [
                  { label: t("hosts.col.sources"), value: h.membership?.sources.join(", "), mono: true },
                  { label: t("detail.kv.asn"), value: h.asn ? asnText(h.asn) : undefined, mono: true },
                  { label: t("detail.kv.asn_name"), value: h.asn_name },
                  { label: t("detail.kv.loc"), value: [h.country, h.city].filter(Boolean).join(" / ") },
                  { label: t("detail.kv.os"), value: h.os },
              ].filter((kv) => kv.value)
            : [];

    const relCols: Column[] = [
        { key: "kind", header: t("hosts.rel.kind"), width: 110 },
        { key: "host", header: t("hosts.col.host"), width: 340 },
        { key: "first", header: t("detail.kv.firstSeen"), width: 170 },
        { key: "last", header: t("detail.kv.lastSeen"), width: 110 },
    ];

    const epCols: Column[] = [
        { key: "expand", width: 36 },
        { key: "port", header: t("detail.col.port"), width: 80 },
        { key: "transport", header: t("assets.col.transport"), width: 90 },
        { key: "proto", header: t("assets.col.protocol"), width: 120 },
        { key: "status", header: t("detail.kv.status"), width: 90 },
        { key: "code", header: t("detail.kv.statusCode"), width: 90 },
        { key: "title", header: t("assets.col.title") },
        { key: "tech", header: t("assets.col.tech"), width: 180 },
        { key: "seen", header: t("detail.kv.lastSeen"), width: 110 },
    ];

    const siteCols: Column[] = [
        { key: "site", header: t("assets.kind.site"), width: 260 },
        { key: "proto", header: t("assets.col.protocol"), width: 130 },
        { key: "code", header: t("detail.kv.statusCode"), width: 90 },
        { key: "title", header: t("detail.kv.title") },
        { key: "tech", header: t("assets.col.tech"), width: 200 },
        { key: "seen", header: t("detail.kv.lastSeen"), width: 110 },
    ];

    const toggle = (id: number) =>
        setOpenIDs((prev) => {
            const next = new Set(prev);
            if (next.has(id)) next.delete(id);
            else next.add(id);
            return next;
        });

    const sections: DetailSection[] =
        detail && h
            ? [
                  {
                      key: "endpoints",
                      label: t("detail.sec.endpoints"),
                      count: detail.endpoints.length,
                      body: (
                          <>
                              <SimpleTable columns={epCols}>
                                  {detail.endpoints.map((ep) => {
                                      const expanded = openIDs.has(ep.id);
                                      return (
                                          <React.Fragment key={ep.id}>
                                              <TableRow expanded={expanded} onClick={() => toggle(ep.id)}>
                                                  <TableCell className="pr-0">
                                                      <ChevronRight
                                                          className={cn(
                                                              "size-3.5 text-subtle-foreground transition-transform",
                                                              expanded && "rotate-90 text-foreground",
                                                          )}
                                                      />
                                                  </TableCell>
                                                  <TableCell>
                                                      <CopyValue
                                                          value={String(ep.port)}
                                                          href={at(`/assets/${ep.id}`)}
                                                          asTitle
                                                          className="font-mono text-xs tabular-nums"
                                                      />
                                                  </TableCell>
                                                  <TableCell>
                                                      <TransportBadge transport={ep.transport} />
                                                  </TableCell>
                                                  <TableCell>
                                                      <ProtocolBadge protocol={ep.protocol} security={ep.security} />
                                                  </TableCell>
                                                  <TableCell>
                                                      <StatusDot status={ep.status} />
                                                  </TableCell>
                                                  <TableCell>
                                                      <HttpStatus code={ep.http_status_code} />
                                                  </TableCell>
                                                  <TableCell className="max-w-0">
                                                      <span
                                                          className="block truncate text-xs"
                                                          title={ep.http_title || ep.raw_banner}
                                                      >
                                                          {ep.http_title || (
                                                              <span className="font-mono text-muted-foreground">
                                                                  {ep.raw_banner || EMPTY_TEXT}
                                                              </span>
                                                          )}
                                                      </span>
                                                  </TableCell>
                                                  <TableCell className="max-w-0">
                                                      <TechList items={ep.technologies} at={at} />
                                                  </TableCell>
                                                  <TimeCell at={ep.last_seen_at} />
                                              </TableRow>
                                              {expanded ? (
                                                  <tr className="bg-muted/25">
                                                      <td
                                                          colSpan={epCols.length}
                                                          className="border-b border-border px-4 py-3 whitespace-normal"
                                                      >
                                                          <EndpointExpanded ep={ep} />
                                                      </td>
                                                  </tr>
                                              ) : null}
                                          </React.Fragment>
                                      );
                                  })}
                              </SimpleTable>
                          </>
                      ),
                  },
                  {
                      key: "sites",
                      label: t("detail.sec.sites"),
                      count: detail.sites.length,
                      body: (
                          <>
                              <SimpleTable columns={siteCols}>
                                  {detail.sites.map((w) => (
                                      <DataRow key={w.id}>
                                          <TableCell>
                                              <CopyValue
                                                  value={hostPort(w.hostname, w.port)}
                                                  href={at(`/assets/${w.id}`)}
                                                  asTitle
                                                  className="font-mono text-xs"
                                              />
                                          </TableCell>
                                          <TableCell>
                                              <ProtocolBadge protocol={w.protocol} security={w.security} />
                                          </TableCell>
                                          <TableCell>
                                              <HttpStatus code={w.http_status_code} />
                                          </TableCell>
                                          <TableCell className="max-w-0">
                                              <span className="block truncate text-xs" title={w.http_title}>
                                                  {w.http_title || EMPTY_TEXT}
                                              </span>
                                          </TableCell>
                                          <TableCell className="max-w-0">
                                              <TechList items={w.technologies} at={at} />
                                          </TableCell>
                                          <TimeCell at={w.last_seen_at} />
                                      </DataRow>
                                  ))}
                              </SimpleTable>
                          </>
                      ),
                  },
                  {
                      key: "local",
                      label: t("hosts.sec.localServices"),
                      count: detail.local_network ? (detail.local_assets?.length ?? 0) : 0,
                      body: (
                          <>
                              <ListLine>
                                  {(detail.local_assets ?? []).map((la) => (
                                      <ListLineRow
                                          key={`${la.kind}-${la.id}`}
                                          href={at(`/assets/${la.id}`)}
                                          triggerClassName="py-2"
                                          lead={<ProtocolBadge protocol={la.protocol} security={la.security} />}
                                          title={
                                              <span className="font-mono text-xs">
                                                  {hostPort(la.ip || la.hostname || "127.0.0.1", la.port)}
                                              </span>
                                          }
                                          meta={
                                              la.http_title || la.raw_banner || la.remark ? (
                                                  <ListLineFacts
                                                      inline
                                                      facts={[la.http_title || la.raw_banner, la.remark]}
                                                  />
                                              ) : (
                                                  <TransportBadge transport={la.transport} />
                                              )
                                          }
                                      />
                                  ))}
                              </ListLine>
                          </>
                      ),
                  },
                  {
                      key: "findings",
                      label: t("detail.sec.findings"),
                      count: findings.total,
                      body: (
                          <>
                              <AffectedFindings items={findings.items} organizationID={within} />
                          </>
                      ),
                  },
                  {
                      key: "resources",
                      label: t("resources.title"),
                      count: anchoredResources.length + extractedResources.length,
                      body: (
                          <>
                              {anchoredResources.length > 0 ? (
                                  <div className="flex flex-col gap-1">
                                      <span className="text-xs text-muted-foreground">
                                          {t("hosts.resources.anchored")}
                                      </span>
                                      <ListLine>
                                          {anchoredResources.map((c) => (
                                              <ResourceLine key={c.id} resource={c} href={at(`/resources/${c.id}`)} />
                                          ))}
                                      </ListLine>
                                  </div>
                              ) : null}
                              {extractedResources.length > 0 ? (
                                  <div className="flex flex-col gap-1">
                                      <span className="text-xs text-muted-foreground">
                                          {t("hosts.resources.extracted")}
                                      </span>
                                      <ListLine>
                                          {extractedResources.map((c) => (
                                              <ResourceLine key={c.id} resource={c} href={at(`/resources/${c.id}`)} />
                                          ))}
                                      </ListLine>
                                  </div>
                              ) : null}
                          </>
                      ),
                  },
                  {
                      key: "paths",
                      label: t("detail.sec.paths"),
                      count: hostPaths.length,
                      body: (
                          <>
                              <ListLine>
                                  {hostPaths.map((p) => (
                                      <ListLineRow
                                          key={p.id}
                                          triggerClassName="py-2"
                                          lead={
                                              <span className="w-16 shrink-0">
                                                  <HttpMethodBadge method={p.method} />
                                              </span>
                                          }
                                          title={
                                              <span className="block truncate font-mono text-xs font-normal">
                                                  {(p.port > 0 ? hostPort(p.host, p.port) : p.host) + p.path}
                                              </span>
                                          }
                                          meta={
                                              p.description ? (
                                                  <span
                                                      className="max-w-xs truncate font-sans text-xs text-muted-foreground"
                                                      title={p.description}
                                                  >
                                                      {p.description}
                                                  </span>
                                              ) : undefined
                                          }
                                      />
                                  ))}
                              </ListLine>
                          </>
                      ),
                  },
                  {
                      key: "relations",
                      label: t("hosts.sec.relations"),
                      count: detail.relations.length,
                      body: (
                          <>
                              <SimpleTable columns={relCols}>
                                  {detail.relations.map((r) => (
                                      <DataRow key={`${r.kind}-${r.direction}-${r.host_id}`}>
                                          <TableCell>
                                              <RelationKindTag kind={r.kind} />
                                          </TableCell>
                                          <TableCell className="max-w-0">
                                              <span className="flex min-w-0 items-center gap-1">
                                                  <RelationArrow direction={r.direction} label />
                                                  <CopyValue
                                                      value={r.host}
                                                      href={hostLink(r.host)}
                                                      asTitle
                                                      className="font-mono text-xs"
                                                  />
                                              </span>
                                          </TableCell>
                                          <TextCell className="tabular-nums">{formatTimeTZ(r.first_seen_at)}</TextCell>
                                          <TimeCell at={r.last_seen_at} />
                                      </DataRow>
                                  ))}
                              </SimpleTable>
                          </>
                      ),
                  },
                  {
                      key: "provenance",
                      label: t("hosts.sec.provenance"),
                      count: (h.source_host ? 1 : 0) + (detail.derived_hosts?.length ?? 0),
                      body: (
                          <>
                              <ListLine>
                                  {h.source_host ? (
                                      <ListLineRow
                                          href={hostLink(h.source_host)}
                                          triggerClassName="py-2"
                                          lead={<HostProvenanceBadge side="source" even />}
                                          title={<span className="font-mono text-xs">{h.source_host}</span>}
                                          meta={h.source_method ? sourceMethodText(t, h.source_method) : undefined}
                                      />
                                  ) : null}
                                  {(detail.derived_hosts ?? []).map((dh) => (
                                      <ListLineRow
                                          key={dh.id}
                                          href={hostLink(dh.key)}
                                          triggerClassName="py-2"
                                          lead={<HostProvenanceBadge side="derived" even />}
                                          title={<span className="font-mono text-xs">{dh.key}</span>}
                                          meta={dh.source_method ? sourceMethodText(t, dh.source_method) : undefined}
                                      />
                                  ))}
                              </ListLine>
                          </>
                      ),
                  },
                  {
                      key: "networks",
                      label: t("hosts.sec.bridges"),
                      count: detail.networks?.length ?? 0,
                      body: (
                          <>
                              <ListLine>
                                  {(detail.networks ?? []).map((hn) => {
                                      const href = graphHref(
                                          hn.organization_id ?? organizationID,
                                          `network:${hn.network_id}`,
                                      );
                                      return (
                                          <ListLineRow
                                              key={hn.network_id}
                                              href={href}
                                              triggerClassName="py-2"
                                              lead={<NetworkKindBadge kind={hn.kind} networkKey={hn.network_key} />}
                                              title={<span className="font-mono text-xs">{hn.network_key}</span>}
                                              meta={<span className="font-mono">{hn.local_ip || hn.name}</span>}
                                          />
                                      );
                                  })}
                              </ListLine>
                          </>
                      ),
                  },
                  {
                      key: "related",
                      label: t("detail.sec.related"),
                      count: relatedCount,
                      body: (
                          <>
                              <RelatedBlock related={detail.related} at={at} />
                          </>
                      ),
                  },
              ]
            : [];

    return (
        <div className={cn(pageScroll, "@container")}>
            <DetailHeader
                back={listHref}
                backLabel={t(detailBackLabel("host"))}
                title={h?.key ?? host}
                mark={h ? <DetailMark icon={h.kind === "ip" ? Server : Globe} /> : null}
                actions={
                    <>
                        {h ? (
                            <AssetGraphButton
                                organizationID={organizationID}
                                scoped={Boolean(within)}
                                focus={`host:${h.id}`}
                            />
                        ) : null}
                        <HeaderAction icon={RefreshCw} spin={loading} onClick={reloadAll}>
                            {t("common.refresh")}
                        </HeaderAction>
                        {h?.membership && organizationID > 0 ? (
                            <HeaderAction icon={LogOut} onClick={() => setPendingRemove(h)}>
                                {t("hosts.remove")}
                            </HeaderAction>
                        ) : null}
                    </>
                }
            />

            {error ? <InlineError message={error} onRetry={reload} /> : null}

            {!detail && loading ? (
                <SkeletonLines lines={6} />
            ) : detail && h ? (
                <>
                    <DetailFacts>
                        <Fact label={t("hosts.filter.network")}>
                            {netHref ? (
                                <Link href={netHref} className="focus-ring inline-flex rounded-full">
                                    <NetworkKeyTag networkKey={netKey} />
                                </Link>
                            ) : (
                                <NetworkKeyTag networkKey={netKey} />
                            )}
                        </Fact>
                        {h.membership ? (
                            <Fact label={t("hosts.col.source")}>
                                <HostSourceBadge source={h.membership.source} />
                            </Fact>
                        ) : null}
                        {ipFacts.map((f) => (
                            <Fact key={f.label} label={f.label}>
                                {f.mono ? <span className="font-mono">{f.value}</span> : f.value}
                            </Fact>
                        ))}
                        {h.cdn && h.cdn_kind ? (
                            <Fact label={t("hosts.col.cdn")}>
                                <CDNBadge kind={h.cdn_kind} provider={h.cdn} />
                            </Fact>
                        ) : null}
                        {h.source_survey_id ? (
                            <Fact label={t("detail.kv.sourceSurvey")}>
                                <FactLink href={withinOrganization(within, `/surveys/${h.source_survey_id}`)}>
                                    #{h.source_survey_id}
                                </FactLink>
                            </Fact>
                        ) : null}
                        <Fact
                            label={t(h.kind === "ip" ? "detail.kv.scannedAt" : "detail.kv.probedAt")}
                            title={probedAt ? formatTimeTZ(probedAt) : undefined}
                        >
                            {probedAt ? formatRelative(t, probedAt, now) : t("detail.kv.notYet")}
                        </Fact>
                        <Fact label={t("detail.kv.firstSeen")} title={formatTimeTZ(h.created_at)}>
                            {formatRelative(t, h.created_at, now)}
                        </Fact>
                    </DetailFacts>
                    <DetailSections sections={sections} label={t("detail.sections")} />
                </>
            ) : null}

            <RemoveHostDialog
                host={pendingRemove}
                organizationID={organizationID}
                organizationName={organizationName}
                onClose={() => setPendingRemove(null)}
                onRemoved={within ? () => router.replace(listHref) : reload}
            />
        </div>
    );
}
