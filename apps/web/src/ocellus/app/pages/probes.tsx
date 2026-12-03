import {
    ActionsCell,
    CategoryTag,
    type Column,
    DataRow,
    DataTable,
    FilterBar,
    FilterSelect,
    HeaderAction,
    InlineError,
    ListEmpty,
    Segmented,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { CircleStop, KeyRound, Radar, SlidersHorizontal } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useSearchParams } from "@/navigation";
import { OrganizationCell } from "@/ocellus/app/cells";
import { CancelJobDialog, type JobToCancel } from "@/ocellus/app/job-cancel";
import { organizationHref, withinOrganization } from "@/ocellus/app/places";
import { LedgerLayout } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { ProbeSettingsDialog } from "@/ocellus/components/probe-settings-dialog";
import { RouteTag, StatusBadge, statusToVisual } from "@/ocellus/components/status";
import {
    RESOURCE_KINDS,
    isProbeableResourceKind,
    type Probe,
    surveyActive,
    triggerProbe,
    useProbesList,
} from "@/ocellus/lib/client";
import { WorkspaceFilter } from "@/window/workspace-filter";

type ProbeStageFilter = "all" | "queued" | "running" | "succeeded" | "failed";

function reprobe(t: ReturnType<typeof useT>, p: Probe) {
    void triggerProbe(p.resource_id).then((res) => {
        if (res.ok) toast.success(t("resource.probeQueued"));
        else toast.error(res.message);
    });
}

export function formatProbeSummary(probe: Probe): string {
    if (probe.resource_label) return probe.resource_label;
    return `${probe.resource_kind} #${probe.resource_id}`;
}

function probeOutcomeFacts(p: Probe): string[] {
    const out: string[] = [`#${p.id}`];
    if (p.error) return out;
    const summary = p.result?.summary;
    if (typeof summary === "string" && summary) out.push(summary);
    const inv = p.result?.invalid_error;
    if (typeof inv === "string" && inv) out.push(inv);
    return out;
}

export function ProbesPage({
    organizations,
    organizationID: scopedID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const scoped = scopedID > 0;
    const params = useSearchParams();
    const urlResourceID = Number(params.get("resource_id")) || 0;
    const urlOrg = params.get("organization_id") ?? "";

    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [stage, setStage] = React.useState<ProbeStageFilter>("all");
    const [resourceKind, setResourceKind] = React.useState("");
    const [orgFilter, setOrgFilter] = React.useState(urlOrg);
    const [resourceFilter, setResourceFilter] = React.useState(urlResourceID);
    const [pendingCancel, setPendingCancel] = React.useState<JobToCancel | null>(null);
    const [settingsOpen, setSettingsOpen] = React.useState(false);

    React.useEffect(() => {
        setResourceFilter(urlResourceID);
    }, [urlResourceID]);
    React.useEffect(() => {
        setOrgFilter(urlOrg);
    }, [urlOrg]);

    const jobs = useProbesList({
        organizationID: scoped ? scopedID : Number(orgFilter) || 0,
        resourceID: resourceFilter || undefined,
        resourceKind: resourceKind,
        status: stage,
        query,
    });
    const organizationNames = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);

    const hasFilter =
        query.trim() !== "" || stage !== "all" || resourceKind !== "" || orgFilter !== "" || resourceFilter > 0;

    const columns: Column[] = (
        [
            { key: "probe", header: t("probes.col.probe") },
            { key: "kind", header: t("probes.col.kind"), width: 130 },
            { key: "route", header: t("probes.col.route"), width: 160 },
            { key: "node", header: t("probes.col.node"), width: 130 },
            { key: "organization", header: t("probes.col.organization"), width: 150 },
            { key: "status", header: t("probes.col.status"), width: 120 },
            { key: "created", header: t("probes.col.created"), width: 120, sort: "created_at" },
            { key: "actions", header: t("common.actions"), width: 124, align: "right" },
        ] satisfies Column[]
    ).filter((c) => !(scoped && c.key === "organization"));

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("probes.title")}
            description={t("probes.subtitle")}
            search={
                <FilterBar
                    placeholder={t("probes.searchPlaceholder")}
                    draft={draft}
                    onDraftChange={setDraft}
                    onSearch={setQuery}
                />
            }
            refresh={jobs}
            actions={
                <HeaderAction icon={SlidersHorizontal} onClick={() => setSettingsOpen(true)}>
                    {t("probes.settings.action")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={stage}
                    onChange={setStage}
                    ariaLabel={t("probes.filter.status")}
                    options={[
                        { value: "all", label: t("common.all") },
                        { value: "queued", label: t("probes.stage.queued") },
                        { value: "running", label: t("probes.stage.running") },
                        { value: "succeeded", label: t("probes.stage.succeeded") },
                        { value: "failed", label: t("probes.stage.failed") },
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
                    label={t("probes.filter.kind")}
                    value={resourceKind}
                    onChange={setResourceKind}
                    options={RESOURCE_KINDS.filter(isProbeableResourceKind).map((tp) => ({
                        key: tp,
                        label: tp,
                    }))}
                />
            }
        >
            {jobs.error && jobs.items.length > 0 ? <InlineError message={jobs.error} onRetry={jobs.reload} /> : null}
            <DataTable
                columns={columns}
                list={jobs}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                query.trim(),
                                stage !== "all" ? t(`probes.stage.${stage}`) : "",
                                resourceKind,
                                orgFilter ? (organizationNames.get(Number(orgFilter)) ?? `#${orgFilter}`) : "",
                                resourceFilter ? `#${resourceFilter}` : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setDraft("");
                                setQuery("");
                                setStage("all");
                                setResourceKind("");
                                setOrgFilter("");
                                setResourceFilter(0);
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={Radar}
                            noun={t("overview.emptyProbes.noun")}
                            hint={t("probes.emptyHint")}
                        />
                    )
                }
            >
                {jobs.items.map((p) => (
                    <DataRow key={p.id}>
                        <TitleCell
                            title={formatProbeSummary(p)}
                            href={withinOrganization(scopedID, `/probes/${p.id}`)}
                            facts={probeOutcomeFacts(p)}
                        />
                        <TextCell>
                            <CategoryTag icon={KeyRound}>{p.resource_kind}</CategoryTag>
                        </TextCell>
                        <TextCell
                            className={p.bridge_name ? "font-mono" : undefined}
                            hint={
                                p.bridge_name && p.route.length > 0
                                    ? `${p.bridge_name}\n${t("probes.hopsCount", { count: p.route.length })}`
                                    : undefined
                            }
                        >
                            {p.bridge_name || <RouteTag route={p.route} />}
                        </TextCell>
                        <TextCell className="font-mono">{p.node_name || (p.node_id ? `#${p.node_id}` : "-")}</TextCell>
                        {scoped ? null : (
                            <OrganizationCell
                                id={p.organization_id}
                                name={organizationNames.get(p.organization_id)}
                                tab="probes"
                            />
                        )}
                        <TextCell>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(p.status)}
                                label={t(`probes.stage.${p.status}`)}
                                title={p.error || undefined}
                            />
                        </TextCell>
                        <TimeCell at={p.created_at} />
                        <ActionsCell
                            primary={
                                p.status === "failed" && {
                                    label: t("probes.reprobe"),
                                    onSelect: () => reprobe(t, p),
                                }
                            }
                            more={[
                                p.status === "succeeded" && {
                                    label: t("probes.reprobe"),
                                    icon: Radar,
                                    onSelect: () => reprobe(t, p),
                                },
                                {
                                    label: t("probes.detail.openResource"),
                                    icon: KeyRound,
                                    href: withinOrganization(scopedID, `/resources/${p.resource_id}`),
                                },
                                surveyActive(p) && {
                                    label: t("probes.cancel.action"),
                                    icon: CircleStop,
                                    danger: true,
                                    onSelect: () =>
                                        setPendingCancel({ kind: "probe", id: p.id, label: formatProbeSummary(p) }),
                                },
                            ]}
                        />
                    </DataRow>
                ))}
            </DataTable>

            <ProbeSettingsDialog
                open={settingsOpen}
                onOpenChange={setSettingsOpen}
                organizationID={scoped ? scopedID : 0}
                organizationName={scoped ? organizationNames.get(scopedID) : undefined}
                exclusionsHref={scoped ? organizationHref(scopedID, "exclusions") : "/exclusions"}
            />
            <CancelJobDialog job={pendingCancel} onClose={() => setPendingCancel(null)} />
        </LedgerLayout>
    );
}
