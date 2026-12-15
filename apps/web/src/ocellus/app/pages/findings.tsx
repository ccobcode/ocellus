import {
    ActionsCell,
    Button,
    CategoryTag,
    type Column,
    ConfirmDialog,
    CountBadge,
    cn,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FilterSelect,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    ListEmpty,
    ListLine,
    ListLineRow,
    Segmented,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SeverityBadge,
    TableCell,
    Textarea,
    TextCell,
    TimeCell,
    TitleCell,
    textLink,
} from "@ocellus/design";
import { Pencil, Plus, ShieldAlert, Trash2 } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { toast } from "sonner";
import { Link, useSearchParam } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { OrganizationCell } from "@/ocellus/app/cells";
import { withinOrganization } from "@/ocellus/app/places";
import { hostHref } from "@/ocellus/components/asset-kit";
import { LedgerLayout } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import { warnSkipped } from "@/ocellus/components/write-skips";
import { StatusBadge, statusToVisual } from "@/ocellus/components/status";
import {
    type AssetRef,
    createFinding,
    deleteFinding,
    FINDING_CATEGORIES,
    FINDING_CLOSED_STATUSES,
    FINDING_OPEN_STATUSES,
    type Finding,
    type FindingCategory,
    type HostBrief,
    updateFinding,
    useFinding,
    useFindingSummary,
    useFindingsList,
} from "@/ocellus/lib/client";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";

const parseAssetRefs = (raw: string) =>
    raw
        .split(/[\n,]/)
        .map((s) => s.trim())
        .filter(Boolean);

/** 受影响目标: 主机级目标在前, 资产在后, 至多展示两项. */
function TargetRefsCell({
    hosts,
    assets,
    organizationID,
}: {
    hosts?: HostBrief[];
    assets?: AssetRef[];
    organizationID?: number;
}) {
    const list = [
        ...(hosts ?? []).map((h) => ({
            key: `host:${h.id}`,
            label: h.key,
            href: withinOrganization(organizationID, hostHref(h.key)),
        })),
        ...(assets ?? []).map((a) => ({
            key: `asset:${a.id}`,
            label: a.label,
            href: withinOrganization(organizationID, `/assets/${a.id}`),
        })),
    ];
    if (list.length === 0) return <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>;
    return (
        <div className="flex min-w-0 items-center gap-1.5" title={list.map((r) => r.label).join("\n")}>
            {/* 只展开首个目标, 其余计入 +N (悬浮列出全部), 避免两段都被截成碎片 */}
            {list.slice(0, 1).map((r) => (
                <Link
                    key={r.key}
                    href={r.href}
                    onClick={(e) => e.stopPropagation()}
                    className={cn("min-w-0 truncate font-mono text-xs", textLink)}
                >
                    {r.label}
                </Link>
            ))}
            {list.length > 1 ? <CountBadge size="sm">+{list.length - 1}</CountBadge> : null}
        </div>
    );
}

export function AffectedFindings({ items, organizationID }: { items: Finding[]; organizationID?: number }) {
    const t = useT();
    return (
        <ListLine>
            {items.map((f) => (
                <ListLineRow
                    key={f.id}
                    href={withinOrganization(organizationID, `/findings/${f.id}`)}
                    triggerClassName="py-2"
                    lead={<SeverityBadge size="sm" even severity={f.severity} />}
                    title={<span className="block truncate font-normal">{f.title}</span>}
                    meta={
                        <StatusBadge
                            size="sm"
                            status={statusToVisual(f.status)}
                            label={findingStatusLabel(t, f.status)}
                        />
                    }
                />
            ))}
        </ListLine>
    );
}

export const findingStatusLabel = (t: ReturnType<typeof useT>, status: string) =>
    t(`findings.status.${status}` as "findings.status.fixed");

export const findingCategoryLabel = (t: ReturnType<typeof useT>, category: string) =>
    (FINDING_CATEGORIES as readonly string[]).includes(category)
        ? t(`findings.cat.${category}` as "findings.cat.other")
        : category || EMPTY_TEXT;

function FindingsRows({
    findings,
    within,
    organizationName,
    onEdit,
    onDelete,
}: {
    findings: Finding[];
    within: number;
    organizationName?: (id: number) => string;
    onEdit: (f: Finding) => void;
    onDelete: (f: Finding) => void;
}) {
    const t = useT();
    return (
        <>
            {findings.map((f) => (
                <DataRow key={f.id}>
                    <TitleCell title={f.title} href={withinOrganization(within, `/findings/${f.id}`)} />
                    <TextCell>
                        <SeverityBadge size="sm" severity={f.severity} />
                    </TextCell>
                    <TextCell hint={findingCategoryLabel(t, f.category)}>
                        <CategoryTag icon={ShieldAlert}>{findingCategoryLabel(t, f.category)}</CategoryTag>
                    </TextCell>
                    {organizationName ? (
                        <OrganizationCell
                            id={f.organization_id}
                            name={organizationName(f.organization_id)}
                            tab="findings"
                        />
                    ) : null}
                    <TableCell className="max-w-0">
                        <TargetRefsCell hosts={f.hosts} assets={f.assets} organizationID={within} />
                    </TableCell>
                    <TextCell>
                        <StatusBadge
                            size="sm"
                            status={statusToVisual(f.status)}
                            label={findingStatusLabel(t, f.status)}
                        />
                    </TextCell>
                    <TimeCell at={f.updated_at} />
                    <ActionsCell
                        primary={
                            f.status === "draft" && { label: t("findings.confirm"), onSelect: () => confirmDraft(t, f) }
                        }
                        more={[
                            { label: t("common.edit"), icon: Pencil, onSelect: () => onEdit(f) },
                            { label: t("common.delete"), icon: Trash2, danger: true, onSelect: () => onDelete(f) },
                        ]}
                    />
                </DataRow>
            ))}
        </>
    );
}

type FindingSevFilter = "all" | "critical" | "high" | "medium" | "low";

export const FINDING_STATUSES = [
    "confirmed",
    "dispatched",
    "retesting",
    "fixed",
    "accepted",
    "false_positive",
    "draft",
] as const;

export function FindingDeleteDialog({ finding, onClose }: { finding: Finding | null; onClose: () => void }) {
    const t = useT();
    return (
        <ConfirmDialog
            open={finding !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("findings.delete.title")}
            confirmText={t("common.delete")}
            onConfirm={async () => {
                if (!finding) return false;
                const res = await deleteFinding(finding.id);
                return res.ok ? undefined : res.message;
            }}
        >
            {finding ? t("findings.delete.desc", { title: finding.title }) : null}
        </ConfirmDialog>
    );
}

/** 编辑漏洞弹窗; asset_refs 仅在改动时提交并整体替换. */
export function FindingEditDialog({
    finding: f,
    open,
    onOpenChange,
}: {
    finding: Finding;
    open: boolean;
    onOpenChange: (open: boolean) => void;
}) {
    const t = useT();
    const [title, setTitle] = React.useState(f.title);
    const [severity, setSeverity] = React.useState(f.severity);
    const [status, setStatus] = React.useState(f.status);
    const [category, setCategory] = React.useState(
        (FINDING_CATEGORIES as readonly string[]).includes(f.category) ? f.category : "other",
    );
    const [summary, setSummary] = React.useState(f.summary);
    const [boundaries, setBoundaries] = React.useState(f.boundaries ?? "");
    const [body, setBody] = React.useState(f.body_md ?? "");
    const [remark, setRemark] = React.useState(f.remark ?? "");
    const initialRefs = React.useMemo(
        () => [...(f.assets ?? []).map((a) => a.label), ...(f.hosts ?? []).map((h) => h.key)].join("\n"),
        [f.assets, f.hosts],
    );
    const [assetRefs, setAssetRefs] = React.useState(initialRefs);

    const titleID = React.useId();
    const summaryID = React.useId();
    const boundariesID = React.useId();
    const bodyID = React.useId();
    const remarkID = React.useId();
    const assetsID = React.useId();

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            size="lg"
            title={t("finding.edit.title")}
            canSubmit={title.trim() !== "" && category !== ""}
            onSubmit={async () => {
                const res = await updateFinding(f.id, {
                    title: title.trim(),
                    severity,
                    status,
                    category,
                    summary: summary.trim(),
                    boundaries: boundaries.trim(),
                    body_md: body.trim(),
                    remark: remark.trim(),
                    ...(parseAssetRefs(assetRefs).join("\n") !== initialRefs
                        ? { asset_refs: parseAssetRefs(assetRefs) }
                        : {}),
                });
                if (!res.ok) return res.message;
                warnSkipped(t, res.data?.skipped);
                return undefined;
            }}
        >
            <Field label={t("findings.col.title")} htmlFor={titleID} required>
                <Input id={titleID} value={title} onChange={(e) => setTitle(e.target.value)} />
            </Field>
            <div className="grid grid-cols-2 gap-3">
                <Field label={t("findings.col.severity")} required>
                    <Select value={severity} onValueChange={setSeverity}>
                        <SelectTrigger aria-label={t("findings.col.severity")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {(["critical", "high", "medium", "low"] as const).map((s) => (
                                <SelectItem key={s} value={s}>
                                    {t(`sev.${s}`)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
                <Field label={t("findings.col.status")} required>
                    <Select value={status} onValueChange={setStatus}>
                        <SelectTrigger aria-label={t("findings.col.status")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {FINDING_STATUSES.map((s) => (
                                <SelectItem key={s} value={s}>
                                    {findingStatusLabel(t, s)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
            </div>
            <Field label={t("findings.col.category")} required>
                <Select value={category} onValueChange={setCategory}>
                    <SelectTrigger aria-label={t("findings.col.category")}>
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {FINDING_CATEGORIES.map((c) => (
                            <SelectItem key={c} value={c}>
                                {findingCategoryLabel(t, c)}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </Field>
            <Field label={t("findings.form.summary")} htmlFor={summaryID}>
                <Textarea id={summaryID} rows={2} value={summary} onChange={(e) => setSummary(e.target.value)} />
            </Field>
            <Field label={t("findings.form.assets")} htmlFor={assetsID} hint={t("findings.form.assetsHint")}>
                <Textarea
                    id={assetsID}
                    rows={2}
                    value={assetRefs}
                    onChange={(e) => setAssetRefs(e.target.value)}
                    className="font-mono text-xs"
                />
            </Field>
            <Field label={t("finding.sec.boundaries")} htmlFor={boundariesID}>
                <Textarea
                    id={boundariesID}
                    rows={2}
                    value={boundaries}
                    onChange={(e) => setBoundaries(e.target.value)}
                />
            </Field>
            <Field label={t("findings.form.body")} htmlFor={bodyID}>
                <Textarea
                    id={bodyID}
                    rows={10}
                    value={body}
                    onChange={(e) => setBody(e.target.value)}
                    className="font-mono text-xs"
                />
            </Field>
            <Field label={t("finding.sec.remark")} htmlFor={remarkID}>
                <Textarea id={remarkID} rows={2} value={remark} onChange={(e) => setRemark(e.target.value)} />
            </Field>
        </FormDialog>
    );
}

/** 拉取完整漏洞正文与边界后再打开编辑弹窗. */
function FindingEditByID({ findingID, onClose }: { findingID: number; onClose: () => void }) {
    const detail = useFinding(findingID);
    const onCloseRef = React.useRef(onClose);
    onCloseRef.current = onClose;
    // 加载失败时提示并退出编辑态, 以便再次发起编辑
    React.useEffect(() => {
        if (!detail.error) return;
        toast.error(detail.error);
        onCloseRef.current();
    }, [detail.error]);
    if (!detail.data) return null;
    return <FindingEditDialog key={findingID} finding={detail.data} open onOpenChange={(o) => !o && onClose()} />;
}

function confirmDraft(t: ReturnType<typeof useT>, f: Finding) {
    saveWithUndo(
        t,
        () => updateFinding(f.id, { status: "confirmed" }),
        () => updateFinding(f.id, { status: f.status }),
        t("findings.confirmed", { title: f.title }),
    );
}

export function FindingsPage({
    organizations,
    organizationID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const scoped = organizationID > 0;
    const [orgParam, setOrgFilter] = useSearchParam("organization_id");
    const orgFilter = scoped ? "" : orgParam;
    const orgID = scoped ? organizationID : Number(orgFilter) || 0;

    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [sev, setSev] = React.useState<FindingSevFilter>("all");
    const [category, setCategory] = React.useState("");
    const [status, setStatus] = React.useState("");
    const [createOpen, setCreateOpen] = React.useState(false);
    const [pendingDelete, setPendingDelete] = React.useState<Finding | null>(null);
    const [editingID, setEditingID] = React.useState(0);

    const filter = { organizationID: orgID, category, status, query: query.trim() };
    const list = useFindingsList({ ...filter, severity: sev });
    // 各维度汇总计数排除自身筛选条件
    const bySeverity = useFindingSummary(filter).data;
    const byStatus = useFindingSummary({ organizationID: orgID, severity: sev, category, query: query.trim() }).data;
    const byCategory = useFindingSummary({ organizationID: orgID, severity: sev, status, query: query.trim() }).data;
    const orgNames = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);
    const sevCount = (s: string) => (s === "all" ? bySeverity?.total : bySeverity?.severities[s]) || undefined;
    const catCount = (c: string) => byCategory?.categories?.[c] || undefined;
    const statusCount = (s: string) =>
        (s === "open"
            ? FINDING_OPEN_STATUSES.reduce((n, x) => n + (byStatus?.statuses[x] ?? 0), 0)
            : s === "closed"
              ? FINDING_CLOSED_STATUSES.reduce((n, x) => n + (byStatus?.statuses[x] ?? 0), 0)
              : byStatus?.statuses[s]) || undefined;

    const hasFilter = query.trim() !== "" || sev !== "all" || category !== "" || status !== "" || orgFilter !== "";
    const orgName = orgNames.get(orgID) ?? (orgFilter ? `#${orgFilter}` : "");

    const openCreate = () => setCreateOpen(true);
    const search = (
        <FilterBar
            placeholder={t("findings.searchPlaceholder")}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={setQuery}
        />
    );
    const create = (
        <HeaderAction icon={Plus} primary onClick={openCreate}>
            {t("findings.create")}
        </HeaderAction>
    );

    const columns: Column[] = [
        { key: "title", header: t("findings.col.title") },
        { key: "severity", header: t("findings.col.severity"), width: 100, sort: "severity" },
        { key: "category", header: t("findings.col.category"), width: 175 },
        ...(orgID > 0 ? [] : [{ key: "org", header: t("findings.col.organization"), width: 170 }]),
        { key: "targets", header: t("findings.col.targets"), width: 200 },
        { key: "status", header: t("findings.col.status"), width: 120 },
        { key: "updated", header: t("findings.col.updated"), width: 130, sort: "updated_at" },
        { key: "ops", header: t("common.actions"), width: 124, align: "right" },
    ];

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("findings.title")}
            description={t("findings.subtitle")}
            search={search}
            refresh={list}
            graph={<AssetGraphButton organizationID={orgID} scoped={scoped} />}
            create={create}
            tabs={
                <Segmented
                    value={sev}
                    onChange={setSev}
                    ariaLabel={t("findings.filter.severity")}
                    options={(["all", "critical", "high", "medium", "low"] as const).map((s) => ({
                        value: s,
                        label: s === "all" ? t("common.all") : t(`sev.${s}`),
                        count: sevCount(s),
                    }))}
                />
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter
                        label={t("findings.filter.organization")}
                        value={orgFilter}
                        onChange={setOrgFilter}
                    />
                )
            }
            filters={
                <>
                    <FilterSelect
                        label={t("findings.filter.category")}
                        value={category}
                        onChange={setCategory}
                        options={FINDING_CATEGORIES.map((c) => ({
                            key: c,
                            label: findingCategoryLabel(t, c),
                            count: catCount(c),
                        }))}
                    />
                    <FilterSelect
                        label={t("findings.filter.status")}
                        value={status}
                        onChange={setStatus}
                        options={[
                            { key: "open", label: t("findings.scope.open"), count: statusCount("open") },
                            { key: "closed", label: t("findings.scope.closed"), count: statusCount("closed") },
                            ...FINDING_STATUSES.map((s) => ({
                                key: s,
                                label: findingStatusLabel(t, s),
                                count: statusCount(s),
                            })),
                        ]}
                    />
                </>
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
                            query={[
                                query.trim(),
                                orgName,
                                sev !== "all" ? t(`sev.${sev}`) : "",
                                category ? findingCategoryLabel(t, category) : "",
                                status
                                    ? status === "open" || status === "closed"
                                        ? t(`findings.scope.${status}`)
                                        : findingStatusLabel(t, status)
                                    : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setDraft("");
                                setQuery("");
                                setSev("all");
                                setCategory("");
                                setStatus("");
                                setOrgFilter("");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={ShieldAlert}
                            noun={t("findings.noun")}
                            action={
                                organizations.length > 0 ? (
                                    <Button size="sm" onClick={openCreate}>
                                        <Plus className="size-3.5" />
                                        {t("findings.create")}
                                    </Button>
                                ) : undefined
                            }
                        />
                    )
                }
            >
                <FindingsRows
                    findings={list.items}
                    within={organizationID}
                    organizationName={orgID > 0 ? undefined : (id) => orgNames.get(id) ?? `#${id}`}
                    onEdit={(f) => setEditingID(f.id)}
                    onDelete={setPendingDelete}
                />
            </DataTable>

            {editingID > 0 ? <FindingEditByID findingID={editingID} onClose={() => setEditingID(0)} /> : null}
            <FindingDeleteDialog finding={pendingDelete} onClose={() => setPendingDelete(null)} />
            <FindingCreateDialog
                open={createOpen}
                onOpenChange={setCreateOpen}
                organizations={organizations}
                organizationID={orgID}
            />
        </LedgerLayout>
    );
}

export function FindingCreateDialog({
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
    const [formSeverity, setFormSeverity] = React.useState("high");
    const [formTitle, setFormTitle] = React.useState("");
    const [formCategory, setFormCategory] = React.useState<FindingCategory>("broken-access-control");
    const [formSummary, setFormSummary] = React.useState("");
    const [formBody, setFormBody] = React.useState("");
    const [formAssets, setFormAssets] = React.useState("");
    const firstOrg = organizations[0]?.id ?? 0;

    React.useEffect(() => {
        if (!open) return;
        const org = organizationID || firstOrg;
        setFormOrgID(org ? String(org) : "");
        setFormSeverity("high");
        setFormTitle("");
        setFormCategory("broken-access-control");
        setFormSummary("");
        setFormBody("");
        setFormAssets("");
    }, [open, organizationID, firstOrg]);

    const titleID = React.useId();
    const sumID = React.useId();
    const bodyID = React.useId();
    const assetsID = React.useId();

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("findings.form.title")}
            submitText={t("common.confirm")}
            canSubmit={Boolean(Number(formOrgID) > 0 && formTitle.trim() && formCategory && formSummary.trim())}
            onSubmit={async () => {
                const res = await createFinding({
                    organization_id: Number(formOrgID),
                    title: formTitle.trim(),
                    severity: formSeverity,
                    category: formCategory,
                    summary: formSummary.trim(),
                    body_md: formBody.trim(),
                    asset_refs: parseAssetRefs(formAssets),
                });
                if (!res.ok) return res.message;
                warnSkipped(t, res.data?.skipped);
                return undefined;
            }}
        >
            <Field label={t("organizations.col.name")} required>
                <WorkspaceSelect label={t("organizations.col.name")} value={formOrgID} onChange={setFormOrgID} />
            </Field>
            <div className="grid grid-cols-2 gap-3">
                <Field label={t("findings.col.severity")} required>
                    <Select value={formSeverity} onValueChange={setFormSeverity}>
                        <SelectTrigger aria-label={t("findings.col.severity")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="critical">{t("sev.critical")}</SelectItem>
                            <SelectItem value="high">{t("sev.high")}</SelectItem>
                            <SelectItem value="medium">{t("sev.medium")}</SelectItem>
                            <SelectItem value="low">{t("sev.low")}</SelectItem>
                        </SelectContent>
                    </Select>
                </Field>
                <Field label={t("findings.col.category")} required>
                    <Select value={formCategory} onValueChange={(v) => setFormCategory(v as FindingCategory)}>
                        <SelectTrigger aria-label={t("findings.col.category")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {FINDING_CATEGORIES.map((c) => (
                                <SelectItem key={c} value={c}>
                                    {findingCategoryLabel(t, c)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
            </div>
            <Field label={t("findings.col.title")} htmlFor={titleID} required>
                <Input id={titleID} value={formTitle} onChange={(e) => setFormTitle(e.target.value)} />
            </Field>
            <Field label={t("findings.form.summary")} htmlFor={sumID} required>
                <Textarea id={sumID} rows={2} value={formSummary} onChange={(e) => setFormSummary(e.target.value)} />
            </Field>
            <Field label={t("findings.form.assets")} htmlFor={assetsID} hint={t("findings.form.assetsHint")}>
                <Textarea
                    id={assetsID}
                    rows={2}
                    placeholder={"app.example.com:443\nhttps://192.0.2.10:8443/admin"}
                    value={formAssets}
                    onChange={(e) => setFormAssets(e.target.value)}
                    className="font-mono text-xs"
                />
            </Field>
            <Field label={t("findings.form.body")} htmlFor={bodyID}>
                <Textarea id={bodyID} rows={4} value={formBody} onChange={(e) => setFormBody(e.target.value)} />
            </Field>
        </FormDialog>
    );
}
