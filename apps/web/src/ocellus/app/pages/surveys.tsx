import {
    ActionsCell,
    Button,
    type Column,
    CountBadge,
    DataRow,
    DataTable,
    Field,
    FilterBar,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    ListEmpty,
    Segmented,
    TableCell,
    Textarea,
    TextCell,
    TimeCell,
} from "@ocellus/design";
import { CircleStop, Compass, GitFork, Layers, Plus, Server, ShieldHalf, SlidersHorizontal } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useSearchParams } from "@/navigation";
import { OrganizationCell } from "@/ocellus/app/cells";
import { CancelJobDialog, type JobToCancel } from "@/ocellus/app/job-cancel";
import { organizationHref, withinOrganization } from "@/ocellus/app/places";
import { parseTargets } from "@/ocellus/app/pages/hosts";
import { CopyValue, hostHref, hostPort } from "@/ocellus/components/asset-kit";
import { LedgerLayout } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { StatusBadge, statusToVisual, TallyTags } from "@/ocellus/components/status";
import { SurveyDerivationDialog } from "@/ocellus/components/survey-derivation-dialog";
import { createSurveys, type HostRegisterItem, surveyActive, useSurveysList } from "@/ocellus/lib/client";
import { WorkspaceFilter, WorkspaceSelect } from "@/window/workspace-filter";

type SurveyStage = "all" | "queued" | "running" | "succeeded" | "failed";

const EMPTY_SURVEY_FORM = { organization_id: "0", target: "", origin_of: "", remark: "" };

/** 生成测绘目标主机链接: 组织内留在组织前缀下, 全局台账附加 ?organization_id= 携带归属来历. */
export const surveyHostHref = (host: string, organizationID: number, within: boolean) =>
    within
        ? withinOrganization(organizationID, hostHref(host))
        : organizationID > 0
          ? `${hostHref(host)}?organization_id=${organizationID}`
          : hostHref(host);

export function SurveyStatus({ status, title }: { status: string; title?: string }) {
    const t = useT();
    return (
        <StatusBadge
            size="sm"
            status={statusToVisual(status)}
            label={t(`surveys.status.${status}` as "surveys.status.queued")}
            title={title}
        />
    );
}

export function SurveysPage({
    organizations,
    organizationID: scopedID = 0,
}: {
    organizations: Organization[];
    organizationID?: number;
}) {
    const t = useT();
    const scoped = scopedID > 0;
    const params = useSearchParams();
    const initial = params.get("q") ?? "";
    const [draft, setDraft] = React.useState(initial);
    const [query, setQuery] = React.useState(initial);
    const urlOrg = params.get("organization_id") ?? "";
    const [orgFilter, setOrgFilter] = React.useState(urlOrg);
    const [stage, setStage] = React.useState<SurveyStage>("all");
    const [createOpen, setCreateOpen] = React.useState(false);
    const [settingsOpen, setSettingsOpen] = React.useState(false);
    const [pendingCancel, setPendingCancel] = React.useState<JobToCancel | null>(null);
    React.useEffect(() => {
        setOrgFilter(urlOrg);
    }, [urlOrg]);
    const organizationID = scoped ? scopedID : orgFilter ? Number(orgFilter) : 0;
    const list = useSurveysList(organizationID, query, stage);

    const orgNames = React.useMemo(() => new Map(organizations.map((o) => [o.id, o.name])), [organizations]);
    const waiting = list.items.some((s) => s.status === "queued");

    const columns: Column[] = (
        [
            { key: "host", header: t("surveys.col.host"), width: 240 },
            { key: "organization", header: t("surveys.col.organization"), width: 150 },
            { key: "createdBy", header: t("surveys.col.createdBy"), width: 130 },
            { key: "status", header: t("surveys.col.status"), width: 110 },
            { key: "summary", header: t("surveys.col.summary") },
            { key: "tasks", header: t("surveys.col.tasks"), width: 150 },
            { key: "created", header: t("surveys.col.created"), width: 110, sort: "created_at" },
            { key: "finished", header: t("surveys.col.finished"), width: 110, sort: "finished_at" },
            { key: "actions", header: t("common.actions"), width: 124, align: "right" },
        ] satisfies Column[]
    ).filter((c) => !(scoped && c.key === "organization"));

    const hasFilter = query.trim() !== "" || stage !== "all" || orgFilter !== "";

    const search = (
        <FilterBar
            placeholder={t("surveys.searchPlaceholder")}
            draft={draft}
            onDraftChange={setDraft}
            onSearch={setQuery}
            mono
        />
    );
    const create = (
        <HeaderAction icon={Plus} primary onClick={() => setCreateOpen(true)}>
            {t("surveys.create")}
        </HeaderAction>
    );

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("surveys.title")}
            description={t("surveys.subtitle")}
            search={search}
            refresh={list}
            actions={
                <HeaderAction icon={SlidersHorizontal} onClick={() => setSettingsOpen(true)}>
                    {t("surveys.derivation.action")}
                </HeaderAction>
            }
            create={create}
            tabs={
                <Segmented
                    value={stage}
                    onChange={setStage}
                    ariaLabel={t("surveys.col.status")}
                    options={[
                        { value: "all", label: t("common.all") },
                        { value: "queued", label: t("surveys.status.queued") },
                        { value: "running", label: t("surveys.status.running") },
                        { value: "succeeded", label: t("surveys.status.succeeded") },
                        { value: "failed", label: t("surveys.status.failed") },
                    ]}
                />
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter label={t("surveys.col.organization")} value={orgFilter} onChange={setOrgFilter} />
                )
            }
        >
            {waiting ? <p className="shrink-0 text-xs text-muted-foreground">{t("surveys.queuedHint")}</p> : null}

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
                                orgFilter ? (orgNames.get(Number(orgFilter)) ?? orgFilter) : "",
                                stage !== "all" ? t(`surveys.status.${stage}`) : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setDraft("");
                                setQuery("");
                                setOrgFilter("");
                                setStage("all");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={Compass}
                            noun={t("surveys.noun")}
                            hint={t("surveys.hint")}
                            action={
                                <Button size="sm" onClick={() => setCreateOpen(true)}>
                                    <Plus className="size-3.5" />
                                    {t("surveys.create")}
                                </Button>
                            }
                        />
                    )
                }
            >
                {list.items.map((item) => {
                    const orgID = item.organization_id ?? 0;
                    const { ips, cdn_ips, derived, assets } = item.summary;
                    return (
                        <DataRow key={item.id}>
                            <TableCell className="max-w-0">
                                <CopyValue
                                    value={item.port ? hostPort(item.host, item.port) : item.host}
                                    href={withinOrganization(scopedID, `/surveys/${item.id}`)}
                                    asTitle
                                    facts={[item.remark]}
                                    className="font-mono text-xs"
                                />
                            </TableCell>
                            {scoped ? null : (
                                <OrganizationCell
                                    id={orgID || null}
                                    name={orgID ? orgNames.get(orgID) : undefined}
                                    tab="surveys"
                                />
                            )}
                            <TextCell className="font-mono">
                                {t(
                                    item.created_by_kind === "session"
                                        ? "surveys.createdBy.session"
                                        : "surveys.createdBy.user",
                                    {
                                        id: item.created_by_id,
                                    },
                                )}
                            </TextCell>
                            <TableCell>
                                <SurveyStatus status={item.status} title={item.error || undefined} />
                            </TableCell>
                            <TableCell className="max-w-0">
                                <TallyTags
                                    items={[
                                        {
                                            key: "ips",
                                            icon: Server,
                                            count: ips,
                                            label: t("surveys.summary.ips", { count: ips ?? 0 }),
                                        },
                                        {
                                            key: "cdn",
                                            icon: ShieldHalf,
                                            count: cdn_ips,
                                            label: t("surveys.summary.cdn", { count: cdn_ips ?? 0 }),
                                        },
                                        {
                                            key: "derived",
                                            icon: GitFork,
                                            count: derived,
                                            label: t("surveys.summary.derived", { count: derived ?? 0 }),
                                        },
                                        {
                                            key: "assets",
                                            icon: Layers,
                                            count: assets,
                                            label: t("surveys.summary.assets", { count: assets ?? 0 }),
                                        },
                                    ]}
                                />
                            </TableCell>
                            <TableCell>
                                <span className="inline-flex items-center gap-1" title={t("surveys.tasks.title")}>
                                    <CountBadge size="sm" variant="outline">
                                        {item.tasks.succeeded}/{item.tasks.total}
                                    </CountBadge>
                                    {item.tasks.running > 0 ? (
                                        <StatusBadge size="sm" status="run" label={String(item.tasks.running)} />
                                    ) : null}
                                    {item.tasks.failed > 0 ? (
                                        <StatusBadge size="sm" status="fail" label={String(item.tasks.failed)} />
                                    ) : null}
                                </span>
                            </TableCell>
                            <TimeCell at={item.created_at} />
                            {item.finished_at ? <TimeCell at={item.finished_at} /> : <TextCell>-</TextCell>}
                            <ActionsCell
                                primary={{
                                    label: t("surveys.detail.openHost"),
                                    href: surveyHostHref(item.host, orgID, scoped),
                                }}
                                more={[
                                    surveyActive(item) && {
                                        label: t("surveys.cancel.action"),
                                        icon: CircleStop,
                                        danger: true,
                                        onSelect: () =>
                                            setPendingCancel({
                                                kind: "survey",
                                                id: item.id,
                                                label: item.port ? hostPort(item.host, item.port) : item.host,
                                            }),
                                    },
                                ]}
                            />
                        </DataRow>
                    );
                })}
            </DataTable>

            <CancelJobDialog job={pendingCancel} onClose={() => setPendingCancel(null)} />
            <SurveyCreateDialog
                open={createOpen}
                onOpenChange={setCreateOpen}
                organizationID={organizationID}
                lockOrganization={scoped}
            />
            <SurveyDerivationDialog
                open={settingsOpen}
                onOpenChange={setSettingsOpen}
                organizationID={scoped ? scopedID : 0}
                organizationName={scoped ? orgNames.get(scopedID) : undefined}
                exclusionsHref={scoped ? organizationHref(scopedID, "exclusions") : "/exclusions"}
            />
        </LedgerLayout>
    );
}

function SurveyCreateDialog({
    open,
    onOpenChange,
    organizationID,
    lockOrganization = false,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    lockOrganization?: boolean;
}) {
    const t = useT();
    const [form, setForm] = React.useState(EMPTY_SURVEY_FORM);
    React.useEffect(() => {
        if (!open) return;
        setForm({ ...EMPTY_SURVEY_FORM, organization_id: organizationID > 0 ? String(organizationID) : "0" });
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
            title={t("surveys.form.title")}
            description={t("surveys.form.desc")}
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
                const res = await createSurveys(Number(form.organization_id) || 0, items);
                if (!res.ok) return res.message;
                const results = res.data?.items ?? [];
                if (items.length === 1) {
                    const item = results[0];
                    if (item?.error) return t("list.saveFailed", { message: item.error });
                    toast.success(t("surveys.created.queued", { host: item?.host?.key ?? targets[0] }));
                    if (item?.warning) toast.warning(item.warning);
                    return undefined;
                }
                const failed = results.filter((r) => Boolean(r.error));
                if (failed.length === results.length && failed[0]?.error) {
                    return t("list.saveFailed", { message: failed[0].error });
                }
                const created = results.filter((r) => !r.error).length;
                toast.success(t("surveys.created.batch", { count: created }));
                const firstIssue = failed[0]?.error || results.find((r) => Boolean(r.warning))?.warning;
                if (firstIssue) toast.warning(firstIssue);
                return undefined;
            }}
        >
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
            {lockOrganization ? null : (
                <Field label={t("surveys.col.organization")}>
                    <WorkspaceSelect
                        label={t("surveys.col.organization")}
                        value={form.organization_id}
                        onChange={(v) => setForm({ ...form, organization_id: v })}
                        leading={[{ key: "0", label: t("assets.form.noOrganization") }]}
                    />
                </Field>
            )}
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
