import {
    ConfirmDialog,
    TableCell,
    pageScroll,
    cn,
    type Column,
    DataRow,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    TimeCell,
    InlineError,
    ListEmpty,
    ListLine,
    ListLineRow,
    SimpleTable,
    SkeletonLines,
    TextCell,
    useNow,
} from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { Globe, Radio, RefreshCw, Trash2 } from "lucide-react";
import * as React from "react";
import { isNotFound } from "@/lib/use-fetch";
import { useRouter } from "@/navigation";
import {
    asnText,
    BannerBlock,
    CopyValue,
    HttpBlock,
    HttpStatus,
    hasHTTPDetail,
    hasTLS,
    hostHref,
    hostPort,
    RelatedBlock,
    StatusDot,
    TechList,
    TlsBlock,
} from "@/ocellus/components/asset-kit";
import {
    AssetKindBadge,
    CurrentResolutionBadge,
    HttpMethodBadge,
    NetworkKeyTag,
    ProtocolBadge,
    TransportBadge,
} from "@/ocellus/components/status";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { AffectedFindings } from "@/ocellus/app/pages/findings";
import { detailBackHref, detailBackLabel, withinOrganization } from "@/ocellus/app/places";
import {
    DetailFacts,
    DetailHeader,
    DetailMark,
    type DetailSection,
    DetailSections,
    Fact,
    FactLink,
} from "@/ocellus/components/detail";
import { useT } from "@/i18n";
import { deleteAsset, useAssetDetail, useFindingsList, usePathsList } from "@/ocellus/lib/client";

export function AssetDetailPage({ assetID, organizationID }: { assetID: number; organizationID?: number }) {
    const t = useT();
    const listHref = detailBackHref("asset", organizationID);
    const at = (href: string) => withinOrganization(organizationID, href);
    const router = useRouter();
    const [confirmDelete, setConfirmDelete] = React.useState(false);
    const { data: detail, loading, error, failure, reload } = useAssetDetail(assetID);
    const findings = useFindingsList({ assetIDs: [assetID] }, 200);
    const now = useNow();
    const pathsRes = usePathsList(0, "", "", detail ? detail.asset.host : null);

    const a = detail?.asset;
    const assetPaths = React.useMemo(
        () => (a ? pathsRes.items.filter((p) => p.port === 0 || p.port === a.port) : []),
        [a, pathsRes.items],
    );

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
                        noun={t("detail.asset.missing")}
                        id={`#${assetID}`}
                        action={
                            <HeaderAction icon={Globe} primary href={listHref}>
                                {t("assets.title")}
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

    const relatedCount = detail
        ? detail.related.by_certificate.length + detail.related.by_icon.length + detail.related.by_asn.length
        : 0;

    const ipCols: Column[] = [
        { key: "ip", header: t("hosts.col.ip"), width: 220 },
        { key: "asn", header: t("detail.kv.asn"), width: 110 },
        { key: "owner", header: t("detail.kv.asn_name"), width: 220 },
        { key: "country", header: t("detail.kv.country"), width: 90 },
        { key: "first", header: t("detail.kv.firstSeen"), width: 170 },
        { key: "last", header: t("detail.kv.lastSeen"), width: 110 },
    ];

    const sections: DetailSection[] =
        detail && a
            ? [
                  {
                      key: "ips",
                      label: t("detail.sec.ips"),
                      count: a.kind === "site" ? detail.ips.length : 0,
                      body: (
                          <>
                              <SimpleTable columns={ipCols}>
                                  {detail.ips.map((r, i) => (
                                      <DataRow key={r.ip}>
                                          <TableCell>
                                              <span className="inline-flex items-center gap-2">
                                                  <CopyValue
                                                      value={r.ip}
                                                      href={at(hostHref(r.ip))}
                                                      className="font-mono text-xs"
                                                  />
                                                  {i === 0 ? (
                                                      <CurrentResolutionBadge label={t("detail.currentIP")} />
                                                  ) : null}
                                              </span>
                                          </TableCell>
                                          <TextCell className="font-mono">{asnText(r.asn)}</TextCell>
                                          <TextCell hint={r.asn_name}>{r.asn_name || EMPTY_TEXT}</TextCell>
                                          <TextCell>{r.country || EMPTY_TEXT}</TextCell>
                                          <TextCell className="tabular-nums">{formatTimeTZ(r.first_seen_at)}</TextCell>
                                          <TimeCell at={r.last_seen_at} />
                                      </DataRow>
                                  ))}
                              </SimpleTable>
                          </>
                      ),
                  },
                  ...(hasHTTPDetail(a) || a.raw_banner
                      ? [
                            {
                                key: "http",
                                label: t("detail.sec.http"),
                                body: (
                                    <>
                                        <div className="flex flex-col gap-4">
                                            {hasHTTPDetail(a) ? <HttpBlock o={a} headline={false} /> : null}
                                            <BannerBlock o={a} />
                                        </div>
                                    </>
                                ),
                            },
                        ]
                      : []),
                  ...(hasTLS(a)
                      ? [
                            {
                                key: "tls",
                                label: t("detail.sec.tls"),
                                body: (
                                    <>
                                        <TlsBlock o={a} />
                                    </>
                                ),
                            },
                        ]
                      : []),
                  {
                      key: "findings",
                      label: t("detail.sec.findings"),
                      count: findings.total,
                      body: (
                          <>
                              <AffectedFindings items={findings.items} organizationID={organizationID} />
                          </>
                      ),
                  },
                  {
                      key: "paths",
                      label: t("detail.sec.paths"),
                      count: assetPaths.length,
                      body: (
                          <>
                              <ListLine>
                                  {assetPaths.map((p) => (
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
                backLabel={t(detailBackLabel("asset"))}
                title={a ? hostPort(a.host, a.port) : `#${assetID}`}
                mark={a ? <DetailMark icon={a.kind === "site" ? Globe : Radio} /> : null}
                actions={
                    <>
                        {a ? (
                            <AssetGraphButton
                                organizationID={organizationID ?? 0}
                                scoped={Boolean(organizationID)}
                                focus={`asset:${a.id}`}
                            />
                        ) : null}
                        <HeaderAction icon={RefreshCw} spin={loading} onClick={reloadAll}>
                            {t("common.refresh")}
                        </HeaderAction>
                        {a ? (
                            <HeaderAction icon={Trash2} onClick={() => setConfirmDelete(true)}>
                                {t("common.delete")}
                            </HeaderAction>
                        ) : null}
                    </>
                }
            />
            <ConfirmDialog
                open={confirmDelete}
                onOpenChange={setConfirmDelete}
                title={t("assets.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    const res = await deleteAsset(assetID);
                    if (!res.ok) return res.message;
                    router.replace(listHref);
                    return undefined;
                }}
            >
                {a ? t("assets.delete.desc", { target: hostPort(a.host, a.port) }) : null}
            </ConfirmDialog>

            {error ? <InlineError message={error} onRetry={reload} /> : null}

            {!detail && loading ? (
                <SkeletonLines lines={6} />
            ) : detail && a ? (
                <>
                    <DetailFacts>
                        <Fact label={t("assets.filter.kind")}>
                            <AssetKindBadge kind={a.kind} />
                        </Fact>
                        <Fact label={t("hosts.col.host")}>
                            <FactLink href={at(hostHref(a.host))}>
                                <span className="font-mono">{a.host}</span>
                            </FactLink>
                        </Fact>
                        <Fact label={t("hosts.filter.network")}>
                            <NetworkKeyTag networkKey={detail.host.network_key || "public"} />
                        </Fact>
                        <Fact label={t("detail.kv.protocol")}>
                            <span className="inline-flex items-center gap-1.5">
                                <ProtocolBadge protocol={a.protocol} security={a.security} />
                                <TransportBadge transport={a.transport} />
                            </span>
                        </Fact>
                        <Fact label={t("detail.kv.status")}>
                            <StatusDot status={a.status} />
                        </Fact>
                        {a.http_status_code ? (
                            <Fact label={t("detail.kv.statusCode")}>
                                <HttpStatus code={a.http_status_code} />
                            </Fact>
                        ) : null}
                        {a.http_title ? (
                            <Fact label={t("detail.kv.title")} title={a.http_title}>
                                {a.http_title}
                            </Fact>
                        ) : null}
                        {a.technologies.length ? (
                            <Fact label={t("detail.kv.tech")}>
                                <TechList items={a.technologies} at={at} />
                            </Fact>
                        ) : null}
                        <Fact label={t("detail.kv.firstSeen")} title={formatTimeTZ(a.first_seen_at)}>
                            {formatRelative(t, a.first_seen_at, now)}
                        </Fact>
                        <Fact label={t("detail.kv.lastSeen")} title={formatTimeTZ(a.last_seen_at)}>
                            {formatRelative(t, a.last_seen_at, now)}
                        </Fact>
                    </DetailFacts>
                    <DetailSections sections={sections} label={t("detail.sections")} />
                </>
            ) : null}
        </div>
    );
}
