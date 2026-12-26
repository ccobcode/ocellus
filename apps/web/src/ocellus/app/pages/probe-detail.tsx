import { WorkspaceName } from "@/agent";
import {
    Band,
    BandAside,
    Bands,
    formatDuration,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    InlineError,
    page,
    SimpleTable,
    SkeletonLines,
    TableRow,
    TextCell,
    textLink,
    useNow,
} from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { CircleStop, KeyRound, Radar } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { Link } from "@/navigation";
import { CancelJobDialog, type JobToCancel } from "@/ocellus/app/job-cancel";
import { formatProbeSummary } from "@/ocellus/app/pages/probes";
import { organizationHref, recordListHref, withinOrganization } from "@/ocellus/app/places";
import { useRecordAddress } from "@/ocellus/app/record-address";
import { KeyValueGrid } from "@/ocellus/components/asset-kit";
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
import {
    BucketExposureBadge,
    ProbeCategoryTag,
    RouteTag,
    StatusBadge,
    statusToVisual,
    ResourceKindTag,
} from "@/ocellus/components/status";
import { surveyActive, useProbe } from "@/ocellus/lib/client";

/** 节点回报的结构化结果（对应 nodeapi.ProbeResult）。 */
interface ProbeCollector {
    name: string;
    status: string;
    summary?: string;
    error?: string;
    duration_ms?: number;
    examined?: number;
    truncated?: boolean;
    budget?: string;
}
interface ProbeDBTable {
    schema?: string;
    table: string;
    est_rows?: number;
    rule_key: string;
    category?: string;
    matched_columns?: string[];
}
interface ProbeBucket {
    bucket: string;
    region?: string;
    exposure: string;
    sampled_keys?: number;
    keys_total?: number;
    sensitive_hits?: unknown[];
}

const listOf = <T,>(v: unknown): T[] => (Array.isArray(v) ? (v as T[]) : []);
const textOf = (v: unknown) => (typeof v === "string" ? v : "");
const valueText = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v));

const collectorVisual = (status: string) =>
    status === "ok" ? statusToVisual("succeeded") : status === "denied" ? "pause" : "fail";

export function ProbeDetailPage({
    probeID,
    organizationID,
    organizations,
}: {
    probeID: number;
    organizationID?: number;
    organizations: Organization[];
}) {
    const t = useT();
    const now = useNow();
    const { data: p, loading, error, failure, reload } = useProbe(probeID);
    useRecordAddress("probe", probeID, organizationID, p?.organization_id);
    const [pendingCancel, setPendingCancel] = React.useState<JobToCancel | null>(null);

    if (!p && !loading) {
        return (
            <DetailUnavailable
                failure={failure}
                error={error}
                onRetry={reload}
                noun={t("probes.missing")}
                id={probeID}
                list={{
                    href: recordListHref("probe", organizationID),
                    label: t("probes.title"),
                    icon: Radar,
                }}
            />
        );
    }

    const result = p?.result ?? {};
    const summary = textOf(result.summary);
    const invalid = textOf(result.invalid_error);
    const identity = result.identity && typeof result.identity === "object" ? Object.entries(result.identity) : [];
    const collectors = listOf<ProbeCollector>(result.collectors);
    const dbTables = listOf<ProbeDBTable>(result.db_tables);
    const buckets = listOf<ProbeBucket>(result.buckets);
    const backfill = [
        { label: t("probes.detail.networks"), value: Number(result.networks_ensured ?? 0) },
        { label: t("probes.detail.assets"), value: Number(result.assets_upserted ?? 0) },
        { label: t("probes.detail.hosts"), value: Number(result.hosts_registered ?? 0) },
        { label: t("probes.detail.resources"), value: Number(result.resources_added ?? 0) },
    ];
    const backfilled = backfill.some((kv) => kv.value > 0);
    const organization = p ? organizations.find((o) => o.id === p.organization_id) : undefined;

    return (
        <div className={page} data-probe-detail={probeID}>
            <DetailHeader
                title={p ? formatProbeSummary(p) : undefined}
                mark={p ? <DetailMark icon={Radar} /> : null}
                actions={
                    p ? (
                        <>
                            {surveyActive(p) ? (
                                <HeaderAction
                                    icon={CircleStop}
                                    onClick={() =>
                                        setPendingCancel({ kind: "probe", id: p.id, label: formatProbeSummary(p) })
                                    }
                                >
                                    {t("probes.cancel.action")}
                                </HeaderAction>
                            ) : null}
                            <HeaderAction
                                icon={KeyRound}
                                primary
                                href={withinOrganization(organizationID, `/resources/${p.resource_id}`)}
                            >
                                {t("probes.detail.openResource")}
                            </HeaderAction>
                        </>
                    ) : null
                }
            />
            <CancelJobDialog job={pendingCancel} onClose={() => setPendingCancel(null)} />

            {error && p ? <InlineError message={error} onRetry={reload} /> : null}

            {!p ? (
                <SkeletonLines lines={6} />
            ) : (
                <>
                    <DetailFacts>
                        <Fact label={t("probes.col.status")}>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(p.status)}
                                label={t(`probes.stage.${p.status}`)}
                            />
                        </Fact>
                        <Fact label={t("probes.col.kind")}>
                            <ResourceKindTag kind={p.resource_kind} />
                        </Fact>
                        <Fact label={t("probes.col.organization")}>
                            <FactLink href={organizationHref(p.organization_id, "probes")}>
                                <WorkspaceName id={p.organization_id} name={organization?.name} />
                            </FactLink>
                        </Fact>
                        {p.bridge_name ? (
                            <Fact label={t("probes.route.bridge")}>
                                <span className="font-mono">{p.bridge_name}</span>
                            </Fact>
                        ) : null}
                        <Fact label={t("probes.col.route")}>
                            <RouteTag route={p.route} />
                        </Fact>
                        {p.node_name || p.node_id ? (
                            <Fact label={t("probes.col.node")}>
                                <span className="font-mono">{p.node_name || `#${p.node_id}`}</span>
                            </Fact>
                        ) : null}
                        <Fact label={t("probes.col.created")} title={formatTimeTZ(p.created_at)}>
                            {formatRelative(t, p.created_at, now)}
                        </Fact>
                        {p.started_at && p.finished_at ? (
                            <Fact label={t("probes.detail.duration")} title={formatTimeTZ(p.finished_at)}>
                                {formatDuration(t, Date.parse(p.finished_at) - Date.parse(p.started_at))}
                            </Fact>
                        ) : null}
                    </DetailFacts>
                    <DetailPaper>
                        {p.error || invalid ? (
                            <p className="text-sm leading-relaxed whitespace-pre-wrap text-danger select-text">
                                {p.error || invalid}
                            </p>
                        ) : null}
                        {summary ? (
                            <p className="text-sm leading-relaxed text-muted-foreground select-text">{summary}</p>
                        ) : null}
                        <Bands variant="plain">
                            {identity.length > 0 ? (
                                <Band title={t("probes.detail.identity")}>
                                    <KeyValueGrid
                                        items={identity.map(([k, v]) => ({
                                            label: k,
                                            value: valueText(v),
                                            mono: true,
                                        }))}
                                    />
                                </Band>
                            ) : null}
                            {p.route.length > 0 ? (
                                <Band title={t("probes.route.hops")} aside={<BandAside>{p.route.length}</BandAside>}>
                                    <SimpleTable
                                        columns={[
                                            { key: "point", header: "#", width: 56 },
                                            { key: "kind", header: t("probes.col.kind"), width: 140 },
                                            { key: "label", header: t("probes.route.point"), width: 280 },
                                            { key: "address", header: t("probes.detail.address"), width: 220 },
                                        ]}
                                    >
                                        {p.route.map((point, idx) => (
                                            // biome-ignore lint/suspicious/noArrayIndexKey: 路线上点的次序就是身份
                                            <TableRow key={idx}>
                                                <TextCell className="tabular-nums">{idx + 1}</TextCell>
                                                <TextCell>{t(`bridges.hop.${point.kind}`)}</TextCell>
                                                <TextCell className="font-mono">
                                                    {point.kind === "resource" && point.resource_id ? (
                                                        <Link
                                                            href={withinOrganization(
                                                                organizationID,
                                                                `/resources/${point.resource_id}`,
                                                            )}
                                                            className={textLink}
                                                        >
                                                            {point.label || `#${point.resource_id}`}
                                                        </Link>
                                                    ) : (
                                                        point.label || (point.node_id ? `#${point.node_id}` : "")
                                                    )}
                                                </TextCell>
                                                <TextCell className="font-mono">
                                                    {point.kind === "proxy" ? point.proxy_url : point.address}
                                                </TextCell>
                                            </TableRow>
                                        ))}
                                    </SimpleTable>
                                </Band>
                            ) : null}
                            {collectors.length > 0 ? (
                                <Band
                                    title={t("probes.detail.collectors")}
                                    aside={<BandAside>{collectors.length}</BandAside>}
                                >
                                    <SimpleTable
                                        columns={[
                                            { key: "collector", header: t("probes.detail.collector"), width: 160 },
                                            { key: "status", header: t("probes.col.status"), width: 110 },
                                            { key: "summary", header: t("probes.detail.summary") },
                                            {
                                                key: "examined",
                                                header: t("probes.detail.examined"),
                                                width: 110,
                                                align: "right",
                                            },
                                            { key: "duration", header: t("probes.detail.duration"), width: 100 },
                                        ]}
                                    >
                                        {collectors.map((c) => (
                                            <TableRow key={c.name}>
                                                <TextCell className="font-mono">{c.name}</TextCell>
                                                <TextCell>
                                                    <StatusBadge
                                                        size="sm"
                                                        status={collectorVisual(c.status)}
                                                        label={c.status}
                                                    />
                                                </TextCell>
                                                <TextCell className="font-mono" hint={c.summary || c.error}>
                                                    {c.summary || c.error || EMPTY_TEXT}
                                                </TextCell>
                                                <TextCell className="text-right tabular-nums">
                                                    {c.examined !== undefined ? (
                                                        c.truncated ? (
                                                            <span
                                                                className="text-warning"
                                                                title={t("probes.detail.truncated")}
                                                            >
                                                                {c.examined}+
                                                            </span>
                                                        ) : (
                                                            c.examined
                                                        )
                                                    ) : (
                                                        "-"
                                                    )}
                                                </TextCell>
                                                <TextCell className="tabular-nums">
                                                    {c.duration_ms !== undefined
                                                        ? formatDuration(t, c.duration_ms, "milliseconds")
                                                        : EMPTY_TEXT}
                                                </TextCell>
                                            </TableRow>
                                        ))}
                                    </SimpleTable>
                                </Band>
                            ) : null}
                            {dbTables.length > 0 ? (
                                <Band
                                    title={t("probes.detail.dbTables")}
                                    aside={<BandAside>{dbTables.length}</BandAside>}
                                >
                                    <SimpleTable
                                        columns={[
                                            { key: "table", header: t("probes.detail.table") },
                                            { key: "rule", header: t("probes.detail.rule"), width: 200 },
                                            { key: "category", header: t("probes.rules.col.category"), width: 120 },
                                            {
                                                key: "rows",
                                                header: t("probes.detail.rows"),
                                                width: 110,
                                                align: "right",
                                            },
                                        ]}
                                    >
                                        {dbTables.map((hit) => (
                                            <TableRow key={`${hit.schema ?? ""}.${hit.table}.${hit.rule_key}`}>
                                                <TextCell className="font-mono">
                                                    {hit.schema ? `${hit.schema}.${hit.table}` : hit.table}
                                                    {hit.matched_columns && hit.matched_columns.length > 0 ? (
                                                        <span
                                                            className="ml-2 text-warning"
                                                            title={t("probes.detail.columns")}
                                                        >
                                                            {hit.matched_columns.join(", ")}
                                                        </span>
                                                    ) : null}
                                                </TextCell>
                                                <TextCell className="font-mono">{hit.rule_key}</TextCell>
                                                <TextCell>
                                                    {hit.category ? (
                                                        <ProbeCategoryTag category={hit.category} />
                                                    ) : (
                                                        EMPTY_TEXT
                                                    )}
                                                </TextCell>
                                                <TextCell className="text-right tabular-nums">
                                                    {hit.est_rows ?? EMPTY_TEXT}
                                                </TextCell>
                                            </TableRow>
                                        ))}
                                    </SimpleTable>
                                </Band>
                            ) : null}
                            {buckets.length > 0 ? (
                                <Band
                                    title={t("probes.detail.buckets")}
                                    aside={<BandAside>{buckets.length}</BandAside>}
                                >
                                    <SimpleTable
                                        columns={[
                                            { key: "bucket", header: t("probes.detail.bucket") },
                                            { key: "region", header: t("probes.detail.region"), width: 140 },
                                            { key: "exposure", header: t("probes.detail.exposure"), width: 200 },
                                            {
                                                key: "sampled",
                                                header: t("probes.detail.sampled"),
                                                width: 110,
                                                align: "right",
                                            },
                                            {
                                                key: "hits",
                                                header: t("probes.detail.hits"),
                                                width: 110,
                                                align: "right",
                                            },
                                        ]}
                                    >
                                        {buckets.map((b) => (
                                            <TableRow key={b.bucket}>
                                                <TextCell className="font-mono">{b.bucket}</TextCell>
                                                <TextCell className="font-mono">{b.region || EMPTY_TEXT}</TextCell>
                                                <TextCell>
                                                    <BucketExposureBadge exposure={b.exposure} />
                                                </TextCell>
                                                <TextCell className="text-right tabular-nums">
                                                    {b.keys_total !== undefined && b.keys_total > (b.sampled_keys ?? 0)
                                                        ? `${b.sampled_keys ?? 0}/${b.keys_total}`
                                                        : (b.sampled_keys ?? 0)}
                                                </TextCell>
                                                <TextCell className="text-right tabular-nums">
                                                    {b.sensitive_hits?.length ?? 0}
                                                </TextCell>
                                            </TableRow>
                                        ))}
                                    </SimpleTable>
                                </Band>
                            ) : null}
                            {backfilled ? (
                                <Band title={t("probes.detail.backfill")}>
                                    <KeyValueGrid items={backfill} />
                                </Band>
                            ) : null}
                            {p.remark ? (
                                <Band title={t("hosts.form.remark")}>
                                    <Prose text={p.remark} />
                                </Band>
                            ) : null}
                        </Bands>
                    </DetailPaper>
                </>
            )}
        </div>
    );
}
