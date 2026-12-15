import {
    Band,
    BandAside,
    BandEmpty,
    Bands,
    type Column,
    cn,
    formatDuration,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    InlineError,
    pageScroll,
    SimpleTable,
    SkeletonLines,
    TableCell,
    TableRow,
    TextCell,
    useNow,
} from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { CircleStop, Compass, Server } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { CancelJobDialog, type JobToCancel } from "@/ocellus/app/job-cancel";
import { SurveyStatus, surveyHostHref } from "@/ocellus/app/pages/surveys";
import { sessionHref } from "@/lib/console";
import { detailBackHref, detailBackLabel, organizationHref, withinOrganization } from "@/ocellus/app/places";
import { hostPort, KeyValueGrid } from "@/ocellus/components/asset-kit";
import {
    DetailFacts,
    DetailHeader,
    DetailMark,
    DetailPaper,
    DetailUnavailable,
    Fact,
    FactLink,
    Prose,
} from "@/ocellus/components/detail";
import { NodeTaskKindBadge } from "@/ocellus/components/status";
import { type NodeTask, surveyActive, useSurveyDetail } from "@/ocellus/lib/client";

function taskTarget(task: NodeTask): string {
    const p = task.payload ?? {};
    const host = p.domain ?? p.ip ?? task.key;
    if (p.ports?.length) return `${host} :${p.ports.join(",")}`;
    return p.port ? hostPort(host, p.port) : host;
}

function taskRoute(task: NodeTask): string {
    return (task.route ?? []).map((h) => h.host || h.address || h.kind).join(" → ");
}

function progressText(progress: Record<string, unknown>): string {
    return Object.entries(progress ?? {})
        .map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : String(v)}`)
        .join(" ");
}

export function SurveyDetailPage({
    surveyID,
    organizationID,
    organizations,
}: {
    surveyID: number;
    organizationID?: number;
    organizations: Organization[];
}) {
    const t = useT();
    const now = useNow();
    const { data, loading, error, failure, reload } = useSurveyDetail(surveyID);
    const [pendingCancel, setPendingCancel] = React.useState<JobToCancel | null>(null);

    if (!data && !loading) {
        return (
            <DetailUnavailable
                failure={failure}
                error={error}
                onRetry={reload}
                noun={t("surveys.missing")}
                id={surveyID}
                list={{ href: detailBackHref("survey", organizationID), label: t("surveys.title"), icon: Compass }}
            />
        );
    }

    const s = data?.survey;
    const tasks = data?.tasks ?? [];
    const orgID = s?.organization_id ?? 0;
    const organization = organizations.find((o) => o.id === orgID);
    const hostLink = s ? surveyHostHref(s.host, orgID, Boolean(organizationID)) : "";
    const createdBy = s
        ? t(s.created_by_kind === "session" ? "surveys.createdBy.session" : "surveys.createdBy.user", {
              id: s.created_by_id,
          })
        : "";
    const summary = s?.summary ?? {};
    const counts = [
        { label: t("surveys.detail.ips"), value: summary.ips },
        { label: t("surveys.detail.cdn"), value: summary.cdn_ips },
        { label: t("surveys.detail.derived"), value: summary.derived },
        { label: t("surveys.detail.assets"), value: summary.assets },
    ].filter((kv) => kv.value != null);

    const taskColumns: Column[] = [
        { key: "kind", header: t("surveys.task.kind"), width: 110 },
        { key: "target", header: t("surveys.task.target") },
        { key: "route", header: t("surveys.task.route"), width: 220 },
        { key: "status", header: t("surveys.col.status"), width: 110 },
        { key: "attempts", header: t("surveys.task.attempts"), width: 80 },
        { key: "node", header: t("surveys.task.node"), width: 140 },
        { key: "lease", header: t("surveys.task.lease"), width: 170 },
        { key: "progress", header: t("surveys.task.progress"), width: 280 },
    ];

    return (
        <div className={cn(pageScroll, "@container")} data-survey-detail={surveyID}>
            <DetailHeader
                back={detailBackHref("survey", organizationID)}
                backLabel={t(detailBackLabel("survey"))}
                title={s ? (s.port ? hostPort(s.host, s.port) : s.host) : undefined}
                mark={s ? <DetailMark icon={Compass} /> : null}
                actions={
                    s ? (
                        <>
                            {surveyActive(s) ? (
                                <HeaderAction
                                    icon={CircleStop}
                                    onClick={() =>
                                        setPendingCancel({
                                            kind: "survey",
                                            id: s.id,
                                            label: s.port ? hostPort(s.host, s.port) : s.host,
                                        })
                                    }
                                >
                                    {t("surveys.cancel.action")}
                                </HeaderAction>
                            ) : null}
                            <HeaderAction icon={Server} primary href={hostLink}>
                                {t("surveys.detail.openHost")}
                            </HeaderAction>
                        </>
                    ) : null
                }
            />
            <CancelJobDialog job={pendingCancel} onClose={() => setPendingCancel(null)} />

            {error && data ? <InlineError message={error} onRetry={reload} /> : null}

            {!s ? (
                <SkeletonLines lines={6} />
            ) : (
                <>
                    <DetailFacts>
                        <Fact label={t("surveys.col.status")}>
                            <SurveyStatus status={s.status} />
                        </Fact>
                        {orgID > 0 ? (
                            <Fact label={t("surveys.col.organization")}>
                                <FactLink href={organizationHref(orgID, "surveys")}>
                                    {organization?.name ?? `#${orgID}`}
                                </FactLink>
                            </Fact>
                        ) : null}
                        <Fact label={t("surveys.col.createdBy")}>
                            {s.created_by_kind === "session" && orgID > 0 ? (
                                <FactLink href={sessionHref(Number(s.created_by_id), orgID)}>{createdBy}</FactLink>
                            ) : (
                                createdBy
                            )}
                        </Fact>
                        {s.source_survey_id ? (
                            <Fact label={t("surveys.detail.source")}>
                                <FactLink href={withinOrganization(organizationID, `/surveys/${s.source_survey_id}`)}>
                                    #{s.source_survey_id}
                                </FactLink>
                            </Fact>
                        ) : null}
                        <Fact label={t("surveys.col.created")} title={formatTimeTZ(s.created_at)}>
                            {formatRelative(t, s.created_at, now)}
                        </Fact>
                        {s.started_at && s.finished_at ? (
                            <Fact label={t("surveys.detail.duration")} title={formatTimeTZ(s.finished_at)}>
                                {formatDuration(t, Date.parse(s.finished_at) - Date.parse(s.started_at))}
                            </Fact>
                        ) : null}
                    </DetailFacts>
                    <DetailPaper>
                        {s.error ? (
                            <p className="text-sm leading-relaxed whitespace-pre-wrap text-danger select-text">
                                {s.error}
                            </p>
                        ) : null}
                        <Bands variant="plain">
                            {counts.length > 0 ? (
                                <Band title={t("surveys.col.summary")}>
                                    <KeyValueGrid items={counts} />
                                </Band>
                            ) : null}
                            <Band title={t("surveys.col.tasks")} aside={<BandAside>{tasks.length}</BandAside>}>
                                {tasks.length === 0 ? (
                                    <BandEmpty>{t("surveys.task.none")}</BandEmpty>
                                ) : (
                                    <SimpleTable columns={taskColumns}>
                                        {tasks.map((task) => (
                                            <TableRow key={task.id}>
                                                <TableCell>
                                                    <NodeTaskKindBadge kind={task.kind} />
                                                </TableCell>
                                                <TableCell className="max-w-0">
                                                    <span
                                                        className="block truncate font-mono text-xs"
                                                        title={taskTarget(task)}
                                                    >
                                                        {taskTarget(task)}
                                                    </span>
                                                </TableCell>
                                                <TextCell className="font-mono" hint={taskRoute(task)}>
                                                    {taskRoute(task) || EMPTY_TEXT}
                                                </TextCell>
                                                <TableCell title={task.error || undefined}>
                                                    <SurveyStatus status={task.status} />
                                                </TableCell>
                                                <TextCell className="tabular-nums">{task.attempts}</TextCell>
                                                <TextCell className="font-mono">
                                                    {task.node_name || (task.node_id ? `#${task.node_id}` : EMPTY_TEXT)}
                                                </TextCell>
                                                <TextCell className="tabular-nums">
                                                    {task.lease_expires_at
                                                        ? formatTimeTZ(task.lease_expires_at)
                                                        : EMPTY_TEXT}
                                                </TextCell>
                                                <TextCell className="font-mono" hint={progressText(task.progress)}>
                                                    {progressText(task.progress) || EMPTY_TEXT}
                                                </TextCell>
                                            </TableRow>
                                        ))}
                                    </SimpleTable>
                                )}
                            </Band>
                            {s.remark ? (
                                <Band title={t("hosts.form.remark")}>
                                    <Prose text={s.remark} />
                                </Band>
                            ) : null}
                        </Bands>
                    </DetailPaper>
                </>
            )}
        </div>
    );
}
