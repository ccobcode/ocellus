import {
    ActionsCell,
    Band,
    BandAside,
    BandColumns,
    BandEmpty,
    Bands,
    Button,
    CategoryTag,
    ClosedEye,
    ConfirmDialog,
    cn,
    DataRow,
    DataTable,
    FilterBar,
    formatAgo,
    formatNumber,
    HeaderAction,
    InlineError,
    LedgerLayout,
    initialTile,
    ListEmpty,
    ListLine,
    ListLineFacts,
    ListLineRow,
    LiveEye,
    page,
    PageHeader,
    Readout,
    SeverityBar,
    SeverityLegend,
    SkeletonLines,
    TableCell,
    TextCell,
    TimeCell,
    TitleCell,
    useLocalList,
    useNow,
} from "@ocellus/design";
import { searchKeywords } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import {
    AlertTriangle,
    Boxes,
    Building2,
    History,
    KeyRound,
    ListPlus,
    Pencil,
    Plus,
    Radar,
    Server,
    ShieldAlert,
    Sparkles,
    Split,
    Trash2,
} from "lucide-react";
import * as React from "react";
import type { AgentSession } from "@/agent/lib/types";
import { PluginAction } from "@/agent/plugin-port";
import { UsageView } from "@/agent/usage/usage-view";
import { DirectoryBand } from "@/agent/workspace/directory-band";
import { WorkspaceAlerts } from "@/agent/workspace/overview-header";
import { SkillsBand } from "@/agent/workspace/skills-band";
import { TeamBand } from "@/agent/workspace/team-models-band";
import { MCPTokensBand } from "@/ocellus/components/mcp-tokens-band";
import { TaskConcurrencyForm } from "@/ocellus/components/task-concurrency-band";
import { WorkspaceEnvironmentBand, WorkspaceProfileBand } from "@/agent/workspace/workspace-settings";
import { settingsColumn } from "@/app/settings/settings-layout";
import { useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import type { Organization } from "@/lib/types";
import { useLiveSearch, useRouter } from "@/navigation";
import { PluginBand } from "@/plugins/plugin-panes";
import { organizationSectionIcon, organizationSectionLabel } from "@/ocellus/app/section-tabs";
import { type OrganizationSection, organizationHref, recordHref, withinOrganization } from "@/ocellus/app/places";
import { AssetRegisterDialog, AssetsPage } from "@/ocellus/app/pages/assets";
import { OrganizationDescribeDialog } from "@/ocellus/app/pages/organization-describe";
import { BridgesPage } from "@/ocellus/app/pages/bridges";
import { BrowserSessionsPage } from "@/ocellus/app/pages/browser-sessions";
import { ResourcesPage } from "@/ocellus/app/pages/resources";
import { ExclusionsPage } from "@/ocellus/app/pages/exclusions";
import { FindingsPage } from "@/ocellus/app/pages/findings";
import { HostsPage } from "@/ocellus/app/pages/hosts";
import { NetworksPage } from "@/ocellus/app/pages/networks";
import { PathsPage } from "@/ocellus/app/pages/paths";
import { OrganizationProfile } from "@/ocellus/app/pages/organization-profile";
import { ProbesPage } from "@/ocellus/app/pages/probes";
import { type Recon, ReconAction, ReconBand } from "@/ocellus/app/pages/recon";
import { SurveyStatus, SurveysPage } from "@/ocellus/app/pages/surveys";
import { hostHref } from "@/ocellus/components/asset-kit";
import { CapNotice } from "@/ocellus/components/cap-notice";
import { RiskBand } from "@/ocellus/components/risk-band";
import {
    CDNBadge,
    HostKindBadge,
    HostSourceBadge,
    NetworkKeyTag,
    StatusBadge,
    statusToVisual,
} from "@/ocellus/components/status";
import { useOrganizationWork, WorkingStatus } from "@/ocellus/components/working-status";
import {
    type Resource,
    deleteOrganization,
    type HostRow,
    type OrganizationDeleteCount,
    surveyActive,
    useActiveSurveys,
    useFindingSummary,
    useOrganizationAssetCounts,
    useResourceGroups,
    useResourcesList,
    useFindingGroups,
    useOrganizationDeletePreview,
    useOrganizationHosts,
    useOrganizationSurveys,
    useRecon,
    useSurveysList,
} from "@/ocellus/lib/client";
import { WorkspaceMark } from "@/window";

function resourceLabel(c: Resource): string {
    if (c.title?.trim()) return c.title.trim();
    if (c.username && c.address) return `${c.username}@${c.address}`;
    if (c.address) return c.address;
    if (c.username) return c.username;
    return `#${c.id}`;
}

export function OrganizationsPage({
    organizations,
    total,
    loading,
    error,
    onReload,
    onOpenCreate,
}: {
    organizations: Organization[];
    /** 服务端的组织总数；大于 organizations 时台账只列出前一页。 */
    total: number;
    loading: boolean;
    error: string | null;
    onReload: () => void;
    onOpenCreate: () => void;
}) {
    const t = useT();
    const [query, setQuery] = useLiveSearch();
    const [deleting, setDeleting] = React.useState<Organization | null>(null);
    const [describing, setDescribing] = React.useState<Organization | null>(null);
    const findingsRes = useFindingGroups({ status: "open" }, "organization");
    const postureByOrg = React.useMemo(
        () => new Map((findingsRes.data?.items ?? []).map((g) => [Number(g.key), g])),
        [findingsRes.data],
    );

    const work = useOrganizationWork();
    const stateByOrg = work.byOrganization;
    const lastActivityAt = React.useCallback(
        (o: Organization) => {
            const at = stateByOrg.get(o.id)?.lastActivity;
            return at ? Date.parse(at) : undefined;
        },
        [stateByOrg],
    );

    // 沿用组织目录顺序（与切换范围的列表一致），工作态与最近活动只更新单元格不重排行；按最近活动排序由用户点列头选择。
    const filtered = React.useMemo(
        () => searchKeywords(organizations, query, (o) => [o.name, o.key, o.description]),
        [query, organizations],
    );

    const reloadWork = work.reload;
    const handleReload = React.useCallback(() => {
        onReload();
        findingsRes.reload();
        reloadWork();
    }, [onReload, findingsRes, reloadWork]);

    const paged = useLocalList(filtered, query, {
        sorts: { last_activity: lastActivityAt },
    });
    const listState = {
        ...paged,
        loading: loading && organizations.length === 0,
        error,
        reload: handleReload,
    };

    return (
        <LedgerLayout
            title={t("organizations.title")}
            description={t("organizations.subtitle")}
            search={
                <FilterBar
                    placeholder={t("organizations.searchPlaceholder")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                />
            }
            refresh={{
                loading: loading || findingsRes.loading || work.loading,
                reload: handleReload,
            }}
            create={
                <HeaderAction icon={Plus} primary onClick={onOpenCreate}>
                    {t("organizations.create")}
                </HeaderAction>
            }
        >
            {error && organizations.length > 0 ? <InlineError message={error} onRetry={handleReload} /> : null}
            {total > organizations.length ? (
                <CapNotice>{t("organizations.capped", { shown: organizations.length, total })}</CapNotice>
            ) : null}

            <DataTable
                columns={[
                    { key: "name", header: t("organizations.col.name"), width: 260 },
                    { key: "desc", header: t("organizations.col.desc") },
                    { key: "status", header: t("organizations.col.status"), width: 120 },
                    {
                        key: "posture",
                        header: t("organizations.col.posture"),
                        width: 200,
                    },
                    {
                        key: "activity",
                        header: t("organizations.col.activity"),
                        width: 140,
                        sort: "last_activity",
                    },
                    {
                        key: "actions",
                        header: t("common.actions"),
                        width: 124,
                        align: "right",
                    },
                ]}
                list={listState}
                empty={
                    query.trim() ? (
                        <ListEmpty kind="filtered" query={query} onClear={() => setQuery("")} />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={Building2}
                            noun={t("organizations.noun")}
                            hint={t("overview.emptyOrganizations.hint")}
                            action={
                                <Button size="sm" onClick={onOpenCreate}>
                                    <Plus className="size-3.5" />
                                    {t("organizations.create")}
                                </Button>
                            }
                        />
                    )
                }
            >
                {paged.items.map((organization) => {
                    const href = `/organizations/${organization.id}`;
                    const posture = postureByOrg.get(organization.id);
                    const state = stateByOrg.get(organization.id);
                    return (
                        <DataRow key={organization.id}>
                            <TitleCell
                                lead={
                                    <span className={initialTile}>
                                        <WorkspaceMark name={organization.name} />
                                    </span>
                                }
                                title={organization.name}
                                href={href}
                            />
                            {organization.description ? (
                                <TextCell hint={organization.description}>{organization.description}</TextCell>
                            ) : (
                                <TableCell>
                                    <Button
                                        variant="ghost"
                                        size="xs"
                                        className="-ml-2"
                                        data-organization-describe=""
                                        onClick={() => setDescribing(organization)}
                                    >
                                        <Sparkles />
                                        {t("organization.describe.action")}
                                    </Button>
                                </TableCell>
                            )}
                            <TableCell data-organization-status={state?.working ? "working" : "idle"}>
                                <WorkingStatus working={Boolean(state?.working)} />
                            </TableCell>
                            <TableCell className="max-w-0">
                                <div
                                    className="flex flex-col gap-1"
                                    title={
                                        posture
                                            ? t("organizations.posture.open", { count: posture.total })
                                            : t("organizations.posture.clean")
                                    }
                                >
                                    <SeverityBar counts={posture?.severities ?? {}} />
                                    {posture ? (
                                        <SeverityLegend counts={posture.severities} />
                                    ) : (
                                        <span className="sr-only">{t("organizations.posture.clean")}</span>
                                    )}
                                </div>
                            </TableCell>
                            {state?.lastActivity ? (
                                <TimeCell at={state.lastActivity} />
                            ) : (
                                <TextCell className="text-muted-foreground">{EMPTY_TEXT}</TextCell>
                            )}
                            <ActionsCell
                                primary={{ label: t("nav.sessions"), href: sessionHref(0, organization.id) }}
                                more={[
                                    {
                                        label: t("common.edit"),
                                        icon: Pencil,
                                        href: organizationHref(organization.id, "settings"),
                                    },
                                    {
                                        label: t("common.delete"),
                                        icon: Trash2,
                                        danger: true,
                                        onSelect: () => setDeleting(organization),
                                    },
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <OrganizationDeleteDialog
                organization={deleting}
                onClose={() => setDeleting(null)}
                onDeleted={handleReload}
            />
            <OrganizationDescribeDialog
                organization={describing}
                onClose={() => setDescribing(null)}
                onSaved={handleReload}
            />
        </LedgerLayout>
    );
}

/** 删除组织确认弹窗，展示服务端返回的级联删除影响预览。 */
function OrganizationDeleteDialog({
    organization,
    onClose,
    onDeleted,
}: {
    organization: Organization | null;
    onClose: () => void;
    onDeleted: () => void;
}) {
    const t = useT();
    return (
        <ConfirmDialog
            open={organization !== null}
            onOpenChange={(o) => !o && onClose()}
            title={t("organization.delete.title")}
            confirmText={t("common.delete")}
            onConfirm={async () => {
                if (!organization) return false;
                const res = await deleteOrganization(organization.id);
                if (!res.ok) return res.message;
                onDeleted();
                return undefined;
            }}
        >
            {organization ? (
                <div className="flex flex-col gap-4">
                    <p className="wrap-anywhere">{t("organization.delete.desc", { name: organization.name })}</p>
                    <OrganizationDeletePreviewBlock organizationID={organization.id} />
                </div>
            ) : null}
        </ConfirmDialog>
    );
}

/** 影响预览的一节：小标题与内容，相邻两节以细线分隔。*/
function DeletePreviewSection({ name, title, children }: { name: string; title: string; children: React.ReactNode }) {
    return (
        <section data-delete-preview-group={name} className="flex flex-col gap-2.5 p-3.5">
            <h3 className="font-medium text-foreground">{title}</h3>
            {children}
        </section>
    );
}

/** 保留但受影响的实体清单：说明一行、其下逐个列出。*/
function DeletePreviewStays({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div className="flex min-w-0 flex-col gap-1.5">
            <span className="text-muted-foreground">{label}</span>
            {children}
        </div>
    );
}

function OrganizationDeletePreviewBlock({ organizationID }: { organizationID: number }) {
    const t = useT();
    const { data, loading, error, reload } = useOrganizationDeletePreview(organizationID);
    if (!data && !loading) return error ? <InlineError message={error} onRetry={reload} /> : null;
    const panel = "rounded-md border border-border bg-muted/30 text-xs";
    // 骨架取常见结果（两行计数加保留一节）的高度，读数到达时弹窗的高度变化小于一行
    if (!data) return <SkeletonLines lines={4} className={cn(panel, "h-64 p-3.5")} />;
    const networks = data.items.ownerless_networks ?? [];
    const nodes = data.items.ownerless_nodes ?? [];
    const bridges = data.items.unavailable_global_bridges ?? [];
    const counted: { key: string; title: string; items: [OrganizationDeleteCount, string][] }[] = [
        {
            key: "removed",
            title: t("organization.delete.removed"),
            items: [
                ["resources", t("organization.delete.resources")],
                ["findings", t("organization.delete.findings")],
                ["paths", t("organization.delete.paths")],
                ["memberships", t("organization.delete.memberships")],
                ["exclusions", t("organization.delete.exclusions")],
                ["bridges", t("organization.delete.bridges")],
                ["probe_settings", t("organization.delete.probeSettings")],
                ["survey_derivation", t("organization.delete.surveyDerivation")],
            ],
        },
        {
            key: "cancelled",
            title: t("organization.delete.cancelled"),
            items: [
                ["surveys_cancelled", t("organization.delete.surveys")],
                ["probes_cancelled", t("organization.delete.probes")],
            ],
        },
    ];
    return (
        <div data-delete-preview="" className={cn(panel, "divide-y divide-border-subtle")}>
            {counted.map((group) => {
                const items = group.items.filter(([key]) => (data.counts[key] ?? 0) > 0);
                if (items.length === 0) return null;
                return (
                    <DeletePreviewSection key={group.key} name={group.key} title={group.title}>
                        <dl className="grid grid-cols-3 gap-x-4 gap-y-3">
                            {items.map(([key, label]) => (
                                <div key={key} className="flex min-w-0 flex-col gap-0.5">
                                    <dt className="text-muted-foreground">{label}</dt>
                                    <dd className="text-lg leading-6 font-medium tabular-nums text-foreground">
                                        {formatNumber(data.counts[key])}
                                    </dd>
                                </div>
                            ))}
                        </dl>
                    </DeletePreviewSection>
                );
            })}
            <DeletePreviewSection name="stays" title={t("organization.delete.stays")}>
                <p className="text-muted-foreground">{t("organization.delete.globalStays")}</p>
                {networks.length > 0 ? (
                    <DeletePreviewStays label={t("organization.delete.ownerlessNetworks")}>
                        {networks.map((n) => (
                            <div key={n.id} className="flex items-center justify-between gap-2">
                                <NetworkKeyTag networkKey={n.key} kind={n.kind} />
                                <span className="shrink-0 tabular-nums text-muted-foreground">
                                    {t("organization.delete.networkHosts", { count: n.hosts })}
                                </span>
                            </div>
                        ))}
                    </DeletePreviewStays>
                ) : null}
                {nodes.length > 0 ? (
                    <DeletePreviewStays label={t("organization.delete.ownerlessNodes")}>
                        {nodes.map((n) => (
                            <div key={n.id} className="truncate text-foreground">
                                {n.name}
                            </div>
                        ))}
                    </DeletePreviewStays>
                ) : null}
                {bridges.length > 0 ? (
                    <DeletePreviewStays label={t("organization.delete.globalBridges")}>
                        {bridges.map((b) => (
                            <div key={b.id} className="flex min-w-0 items-center gap-1.5 text-foreground">
                                <span className="truncate">{b.name}</span>
                                {b.is_default ? (
                                    <CategoryTag
                                        icon={AlertTriangle}
                                        title={t("organization.delete.defaultBridgeHint")}
                                    >
                                        {t("bridges.flag.default")}
                                    </CategoryTag>
                                ) : null}
                            </div>
                        ))}
                    </DeletePreviewStays>
                ) : null}
            </DeletePreviewSection>
        </div>
    );
}

const BAND_ROWS = 6;

export function OrganizationOverviewPane({
    detail,
    sessions,
    teamSessions,
    onChanged,
}: {
    detail: Organization;
    sessions: AgentSession[];
    teamSessions: AgentSession[];
    onChanged: () => void;
}) {
    const t = useT();
    const id = detail.id;
    const [registering, setRegistering] = React.useState(false);
    return (
        <div data-organization-tab="overview" className={cn(page, "gap-5")}>
            <div className="flex min-w-0 flex-wrap items-start justify-between gap-4">
                <OrganizationProfile organizationID={id} organization={detail} />
                <div className="ml-auto flex shrink-0 items-center gap-2">
                    <HeaderAction
                        icon={organizationSectionIcon("recon")}
                        href={organizationHref(id, "recon")}
                        data-overview-recon=""
                    >
                        {organizationSectionLabel(t, "recon")}
                    </HeaderAction>
                    <HeaderAction icon={ListPlus} onClick={() => setRegistering(true)} data-overview-register="">
                        {t("assets.register.overview")}
                    </HeaderAction>
                    <PluginAction plugin="motive" name="goal-new" workspaceID={id} />
                </div>
            </div>
            <AssetRegisterDialog
                open={registering}
                onOpenChange={setRegistering}
                organizationID={id}
                pickOrganization={false}
            />
            <WorkspaceAlerts detail={detail} sessions={sessions} teamSessions={teamSessions} onChanged={onChanged} />
            <OrganizationOverviewBands organizationID={id} />
        </div>
    );
}

export function OrganizationSectionPane({
    organizationID,
    organization,
    tab,
    organizations,
    onChanged,
    onReload,
}: {
    organizationID: number;
    organization?: Organization;
    tab: OrganizationSection;
    organizations: Organization[];
    onChanged?: () => void;
    onReload?: () => void;
}) {
    const t = useT();
    const name = organization?.name ?? `#${organizationID}`;
    const recon = useRecon(tab === "recon" ? organizationID : 0);

    if (tab === "recon" || tab === "settings")
        return (
            <div data-organization-tab={tab} className={cn(page, tab === "settings" && settingsColumn)}>
                <PageHeader
                    title={organizationSectionLabel(t, tab)}
                    description={t(`organization.${tab}.subtitle`)}
                    actions={tab === "recon" ? <ReconAction recon={recon} organizationName={name} /> : undefined}
                />
                {tab === "recon" ? (
                    <OrganizationReconBody organizationID={organizationID} name={name} recon={recon} />
                ) : (
                    <OrganizationSettingsBody
                        organizationID={organizationID}
                        organization={organization}
                        onChanged={onChanged}
                        onReload={onReload}
                    />
                )}
            </div>
        );
    const ledger: Record<Exclude<OrganizationSection, "recon" | "settings">, React.ReactNode> = {
        findings: <FindingsPage organizationID={organizationID} organizations={organizations} />,
        usage: <UsageView workspaceID={organizationID} />,
        networks: <NetworksPage organizationID={organizationID} organizations={organizations} />,
        hosts: <HostsPage organizationID={organizationID} organizations={organizations} />,
        assets: <AssetsPage organizationID={organizationID} organizations={organizations} />,
        paths: <PathsPage organizationID={organizationID} organizations={organizations} />,
        resources: <ResourcesPage organizationID={organizationID} organizations={organizations} />,
        surveys: <SurveysPage organizationID={organizationID} organizations={organizations} />,
        probes: <ProbesPage organizationID={organizationID} organizations={organizations} />,
        exclusions: <ExclusionsPage organizationID={organizationID} />,
        bridges: <BridgesPage organizationID={organizationID} organizations={organizations} />,
        "browser-sessions": <BrowserSessionsPage organizationID={organizationID} organizations={organizations} />,
    };
    return (
        <div data-organization-tab={tab} className="flex min-h-0 min-w-0 flex-1 flex-col">
            {ledger[tab]}
        </div>
    );
}

function OrganizationSettingsBody({
    organizationID,
    organization,
    onChanged,
    onReload,
}: {
    organizationID: number;
    organization?: Organization;
    onChanged?: () => void;
    onReload?: () => void;
}) {
    const t = useT();
    const router = useRouter();
    const [confirmDelete, setConfirmDelete] = React.useState(false);

    return (
        <>
            {/* 与全局设置同一套：居中的单列，说明在左，控件贴同一条右缘；改动在段尾保存 */}
            <div className="flex flex-col gap-10">
                {organization ? <WorkspaceProfileBand detail={organization} onSaved={onChanged} /> : null}
                <WorkspaceEnvironmentBand workspaceID={organizationID} />
                <DirectoryBand workspaceID={organizationID} />
                <TeamBand workspaceID={organizationID}>
                    <TaskConcurrencyForm workspaceID={organizationID} />
                </TeamBand>
                <SkillsBand workspaceID={organizationID} />
                <MCPTokensBand organizationID={organizationID} />
                {organization ? (
                    <Band
                        title={t("organization.delete.title")}
                        note={t("organization.delete.note")}
                        actions={
                            <Button
                                type="button"
                                variant="destructive"
                                size="xs"
                                onClick={() => setConfirmDelete(true)}
                            >
                                <Trash2 />
                                {t("common.delete")}
                            </Button>
                        }
                    />
                ) : null}
            </div>

            <OrganizationDeleteDialog
                organization={confirmDelete ? (organization ?? null) : null}
                onClose={() => setConfirmDelete(false)}
                onDeleted={() => {
                    onReload?.();
                    router.replace("/organizations");
                }}
            />
        </>
    );
}

function OrganizationOverviewBands({ organizationID }: { organizationID: number }) {
    const t = useT();
    const orgHosts = useOrganizationHosts(organizationID);
    const resources = useResourcesList({ organizationID }, BAND_ROWS);
    const at = (href: string) => withinOrganization(organizationID, href);

    return (
        <Bands variant="cards">
            <OrganizationReadouts organizationID={organizationID} orgHosts={orgHosts} />

            <PluginBand plugin="motive" name="goals" workspaceID={organizationID} />

            <RiskBand
                findingHref={(f) => recordHref("finding", f.id, f.organization_id)}
                organizationID={organizationID}
                latestHref={organizationHref(organizationID, "findings")}
            />

            <BandColumns cols={2}>
                <Band
                    title={t("hosts.title")}
                    href={organizationHref(organizationID, "hosts")}
                    aside={orgHosts.total ? <BandAside>{orgHosts.total}</BandAside> : null}
                >
                    {orgHosts.loading ? (
                        <BandEmpty loading />
                    ) : orgHosts.hosts.length === 0 ? (
                        <ListEmpty size="line" kind="never" noun={t("hosts.noun")} />
                    ) : (
                        <ListLine>
                            {orgHosts.hosts.slice(0, BAND_ROWS).map((h) => (
                                <OrganizationHostRow key={h.id} host={h} organizationID={organizationID} />
                            ))}
                        </ListLine>
                    )}
                </Band>
                <Band
                    title={t("resources.title")}
                    href={organizationHref(organizationID, "resources")}
                    aside={resources.total > 0 ? <BandAside>{resources.total}</BandAside> : null}
                >
                    {resources.loading && resources.items.length === 0 ? (
                        <BandEmpty loading />
                    ) : resources.items.length === 0 ? (
                        <ListEmpty size="line" kind="never" noun={t("resources.noun")} />
                    ) : (
                        <ListLine>
                            {resources.items.map((c) => (
                                <ListLineRow
                                    key={c.id}
                                    href={at(`/resources/${c.id}`)}
                                    triggerClassName="py-2"
                                    title={<span className="block truncate font-normal">{resourceLabel(c)}</span>}
                                    meta={
                                        <StatusBadge
                                            size="sm"
                                            status={statusToVisual(c.status)}
                                            label={t(`resources.status.${c.status}`)}
                                        />
                                    }
                                />
                            ))}
                        </ListLine>
                    )}
                </Band>
            </BandColumns>
        </Bands>
    );
}

const RECON_ROWS = 10;

function OrganizationReconBody({
    organizationID,
    name,
    recon,
}: {
    organizationID: number;
    name: string;
    recon: Recon;
}) {
    const t = useT();
    const now = useNow();
    const orgHosts = useOrganizationHosts(organizationID);
    const surveys = useOrganizationSurveys(organizationID);
    const surveyList = useSurveysList(organizationID, "", "");
    const surveying = surveys.active;

    return (
        <Bands variant="cards">
            <BandColumns cols={4} narrow={2}>
                <Readout
                    icon={Server}
                    label={t("hosts.readout.hosts")}
                    value={orgHosts.total}
                    empty={!orgHosts.total}
                    sub={<HostsSub domains={orgHosts.domains} ips={orgHosts.ips} />}
                    loading={orgHosts.loading}
                />
                <Readout
                    icon={Split}
                    label={t("organization.recon.derived")}
                    value={orgHosts.derivedIPs}
                    empty={!orgHosts.derivedIPs}
                    sub={t("organization.recon.derivedSub")}
                    loading={orgHosts.loading}
                />
                <Readout
                    icon={Radar}
                    label={t("organization.readout.surveying")}
                    value={surveying}
                    empty={!surveying}
                    glyph={surveying ? <LiveEye size={22} /> : <ClosedEye className="size-5" />}
                    sub={<SurveyingSub running={surveys.running} queued={surveys.queued} />}
                    loading={surveys.loading}
                />
                <Readout
                    icon={History}
                    label={t("organization.recon.surveys")}
                    value={surveyList.error && surveyList.total === 0 ? undefined : surveyList.total}
                    empty={surveyList.total === 0}
                    sub={
                        surveys.latest
                            ? t("organization.recon.lastSurvey", {
                                  ago: formatAgo(t, surveys.latest.created_at, now),
                              })
                            : ""
                    }
                    href={organizationHref(organizationID, "surveys")}
                    loading={surveyList.loading && surveyList.items.length === 0}
                />
            </BandColumns>
            <ReconBand organizationID={organizationID} organizationName={name} recon={recon} hosts={orgHosts.hosts} />
            <Band
                title={t("organization.recon.hosts")}
                href={organizationHref(organizationID, "hosts")}
                aside={orgHosts.total ? <BandAside>{orgHosts.total}</BandAside> : null}
            >
                {orgHosts.loading ? (
                    <BandEmpty loading />
                ) : orgHosts.hosts.length === 0 ? (
                    <ListEmpty size="line" kind="never" noun={t("hosts.noun")} />
                ) : (
                    <ListLine>
                        {orgHosts.hosts.slice(0, RECON_ROWS).map((h) => (
                            <OrganizationHostRow key={h.id} host={h} organizationID={organizationID} />
                        ))}
                    </ListLine>
                )}
            </Band>
        </Bands>
    );
}

/** 顶部四项按审计的次序：范围多大、暴露了什么、波及多少主机、手里有哪些可用的访问。漏洞按严重度的数在下方的风险带。 */
function OrganizationReadouts({
    organizationID,
    orgHosts,
}: {
    organizationID: number;
    orgHosts: ReturnType<typeof useOrganizationHosts>;
}) {
    const t = useT();
    const surveys = useActiveSurveys(organizationID);
    const assets = useOrganizationAssetCounts(organizationID);
    const findings = useFindingSummary({ organizationID });
    const resources = useResourceGroups({ organizationID }, "status");
    const surveying = surveys.running + surveys.queued;
    // 读取失败的项为 undefined，读数显示占位符而不是 0
    const assetTotal =
        assets.endpoints === undefined || assets.sites === undefined ? undefined : assets.endpoints + assets.sites;
    const affected = findings.data?.open_hosts;
    const resourceCount = (key: string) =>
        resources.data ? (resources.data.items.find((g) => g.key === key)?.total ?? 0) : undefined;
    const valid = resourceCount("valid");
    const invalid = resourceCount("invalid");
    return (
        <BandColumns cols={4} narrow={2}>
            <Readout
                icon={Server}
                label={t("hosts.readout.hosts")}
                value={orgHosts.total}
                empty={!orgHosts.total}
                glyph={surveying > 0 ? <LiveEye size={22} /> : null}
                sub={
                    <ListLineFacts
                        wrap
                        facts={[
                            orgHosts.domains ? t("hosts.readout.domains", { count: orgHosts.domains }) : null,
                            orgHosts.ips ? t("hosts.readout.ips", { count: orgHosts.ips }) : null,
                            orgHosts.unsurveyed
                                ? t("organization.readout.unsurveyed", { count: orgHosts.unsurveyed })
                                : null,
                            surveying ? t("organization.readout.surveyingCount", { count: surveying }) : null,
                        ]}
                    />
                }
                href={organizationHref(organizationID, "hosts")}
                loading={orgHosts.loading}
            />
            <Readout
                icon={Boxes}
                label={t("stat.assets")}
                value={assetTotal}
                empty={!assetTotal}
                sub={
                    <ListLineFacts
                        wrap
                        facts={[
                            assets.endpoints ? t("stat.assets.endpoints", { count: assets.endpoints }) : null,
                            assets.sites ? t("stat.assets.sites", { count: assets.sites }) : null,
                        ]}
                    />
                }
                href={organizationHref(organizationID, "assets")}
                loading={assets.loading}
            />
            <Readout
                icon={ShieldAlert}
                label={t("organization.readout.affectedHosts")}
                value={affected}
                empty={!affected}
                sub={
                    affected && orgHosts.total
                        ? t("organization.readout.affectedShare", {
                              percent: Math.min(100, Math.max(1, Math.round((affected / orgHosts.total) * 100))),
                          })
                        : ""
                }
                href={organizationHref(organizationID, "findings")}
                loading={(!findings.data && findings.loading) || orgHosts.loading}
            />
            <Readout
                icon={KeyRound}
                label={t("organization.readout.resourcesValid")}
                value={valid}
                empty={!valid}
                sub={invalid ? t("organization.readout.resourcesSub", { invalid }) : ""}
                href={organizationHref(organizationID, "resources")}
                loading={!resources.data && resources.loading}
            />
        </BandColumns>
    );
}

function HostsSub({ domains, ips }: { domains: number; ips: number }) {
    const t = useT();
    return (
        <ListLineFacts
            wrap
            facts={[
                domains ? t("hosts.readout.domains", { count: domains }) : null,
                ips ? t("hosts.readout.ips", { count: ips }) : null,
            ]}
        />
    );
}

function SurveyingSub({ running, queued }: { running: number; queued: number }) {
    const t = useT();
    return (
        <ListLineFacts
            wrap
            facts={[
                running ? t("organization.readout.running", { count: running }) : null,
                queued ? t("organization.readout.queued", { count: queued }) : null,
            ]}
        />
    );
}

function OrganizationHostRow({ host: h, organizationID }: { host: HostRow; organizationID: number }) {
    const t = useT();
    const source = h.membership?.source ?? "registered";
    const sources = h.membership?.sources.join(t("common.listSeparator"));
    const active = h.survey && surveyActive(h.survey) ? h.survey.status : null;
    const edge = (h.cdn_kind === "cdn" || h.cdn_kind === "waf") && h.cdn ? h.cdn_kind : null;
    return (
        <ListLineRow
            href={withinOrganization(organizationID, hostHref(h.key))}
            triggerClassName="py-2"
            lead={<HostKindBadge kind={h.kind} even />}
            body={<code className="min-w-0 flex-1 truncate font-mono text-xs text-foreground">{h.key}</code>}
            meta={
                <span className="flex items-center gap-2">
                    {active ? <SurveyStatus status={active} /> : null}
                    {edge && h.cdn ? <CDNBadge kind={edge} provider={h.cdn} /> : null}
                    <span
                        title={sources ? `${t("hosts.col.sources")}${t("common.labelSeparator")}${sources}` : undefined}
                        className="max-sm:hidden"
                    >
                        <HostSourceBadge source={source} even />
                    </span>
                    <span className="tabular-nums">
                        {t(h.kind === "ip" ? "organization.host.endpoints" : "organization.host.sites", {
                            count: h.assets,
                        })}
                    </span>
                </span>
            }
        />
    );
}
