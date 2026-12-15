import {
    Band,
    BandAside,
    Bands,
    CategoryTag,
    cn,
    ConfirmDialog,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    InlineError,
    ListEmpty,
    ListLine,
    ListLineRow,
    pageScroll,
    SeverityBadge,
    SkeletonLines,
    useNow,
} from "@ocellus/design";
import { Pencil, RefreshCw, ShieldAlert, Trash2 } from "lucide-react";
import * as React from "react";
import { ArticleMarkdown } from "@/agent";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useRouter } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { FindingEditDialog, findingCategoryLabel, findingStatusLabel } from "@/ocellus/app/pages/findings";
import { detailBackHref, detailBackLabel, organizationHref, withinOrganization } from "@/ocellus/app/places";
import {
    DetailFacts,
    DetailHeader,
    DetailPaper,
    DetailUnavailable,
    Fact,
    FactLink,
    Prose,
} from "@/ocellus/components/detail";
import { hostHref } from "@/ocellus/components/asset-kit";
import { AssetKindBadge, HostKindBadge, StatusBadge, statusToVisual } from "@/ocellus/components/status";
import { deleteFinding, useFinding } from "@/ocellus/lib/client";

export function FindingDetailPage({
    findingID,
    organizationID,
    organizations,
}: {
    findingID: number;
    organizationID?: number;
    organizations: Organization[];
}) {
    const t = useT();
    const listHref = detailBackHref("finding", organizationID);
    const router = useRouter();
    const now = useNow();
    const { data: f, loading, error, failure, reload } = useFinding(findingID);
    const [edit, setEdit] = React.useState({ open: false, key: 0 });
    const [confirmDelete, setConfirmDelete] = React.useState(false);

    if (!f && !loading) {
        return (
            <DetailUnavailable
                failure={failure}
                error={error}
                onRetry={reload}
                noun={t("finding.missing")}
                id={findingID}
                list={{ href: listHref, label: t("findings.title"), icon: ShieldAlert }}
            />
        );
    }

    const organization = f ? organizations.find((o) => o.id === f.organization_id) : undefined;
    const assets = f?.assets ?? [];
    const hosts = f?.hosts ?? [];

    return (
        <div className={cn(pageScroll, "@container")}>
            <DetailHeader
                back={listHref}
                backLabel={t(detailBackLabel("finding"))}
                title={f?.title}
                mark={f ? <SeverityBadge size="lg" severity={f.severity} /> : null}
                actions={
                    <>
                        {f ? (
                            <AssetGraphButton
                                organizationID={organizationID ?? f.organization_id}
                                scoped={Boolean(organizationID)}
                                focus={`finding:${f.id}`}
                            />
                        ) : null}
                        <HeaderAction icon={RefreshCw} spin={loading} onClick={reload}>
                            {t("common.refresh")}
                        </HeaderAction>
                        {f ? (
                            <>
                                <HeaderAction icon={Trash2} onClick={() => setConfirmDelete(true)}>
                                    {t("common.delete")}
                                </HeaderAction>
                                <HeaderAction
                                    icon={Pencil}
                                    primary
                                    onClick={() => setEdit((e) => ({ open: true, key: e.key + 1 }))}
                                >
                                    {t("common.edit")}
                                </HeaderAction>
                            </>
                        ) : null}
                    </>
                }
            />

            {error && f ? <InlineError message={error} onRetry={reload} /> : null}

            {!f ? (
                <SkeletonLines lines={6} />
            ) : (
                <>
                    <DetailFacts>
                        <Fact label={t("finding.fact.organization")}>
                            <FactLink href={organizationHref(f.organization_id)}>
                                {organization?.name ?? `#${f.organization_id}`}
                            </FactLink>
                        </Fact>
                        <Fact label={t("findings.col.status")}>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(f.status)}
                                label={findingStatusLabel(t, f.status)}
                            />
                        </Fact>
                        {f.category ? (
                            <Fact label={t("findings.col.category")}>
                                <CategoryTag icon={ShieldAlert}>{findingCategoryLabel(t, f.category)}</CategoryTag>
                            </Fact>
                        ) : null}
                        {f.expkit_rule_id ? (
                            <Fact label={t("findings.col.rule")}>
                                <FactLink href={`/expkit/${encodeURIComponent(f.expkit_rule_id)}`}>
                                    <span className="font-mono">{f.expkit_rule_id}</span>
                                </FactLink>
                            </Fact>
                        ) : null}
                        <Fact label={t("finding.fact.created")} title={formatTimeTZ(f.created_at)}>
                            {formatRelative(t, f.created_at, now)}
                        </Fact>
                        {f.updated_at !== f.created_at ? (
                            <Fact label={t("finding.fact.updated")} title={formatTimeTZ(f.updated_at)}>
                                {formatRelative(t, f.updated_at, now)}
                            </Fact>
                        ) : null}
                    </DetailFacts>
                    <DetailPaper>
                        {f.summary ? (
                            <p className="text-sm leading-relaxed text-muted-foreground select-text">{f.summary}</p>
                        ) : null}

                        <Bands variant="plain">
                            <Band title={t("finding.sec.body")}>
                                {f.body_md ? (
                                    <div data-md-sections="" className="max-w-[80ch]">
                                        <ArticleMarkdown text={f.body_md} workspaceID={f.organization_id} />
                                    </div>
                                ) : (
                                    <ListEmpty size="line" kind="never" noun={t("finding.body.noun")} />
                                )}
                            </Band>
                            {f.boundaries ? (
                                <Band title={t("finding.sec.boundaries")}>
                                    <Prose text={f.boundaries} />
                                </Band>
                            ) : null}
                            {f.derivation_reason ? (
                                <Band title={t("finding.sec.derivation")}>
                                    <Prose text={f.derivation_reason} />
                                </Band>
                            ) : null}
                            {hosts.length > 0 ? (
                                <Band title={t("finding.sec.hosts")} aside={<BandAside>{hosts.length}</BandAside>}>
                                    <ListLine>
                                        {hosts.map((h) => (
                                            <ListLineRow
                                                key={h.id}
                                                href={withinOrganization(organizationID, hostHref(h.key))}
                                                triggerClassName="py-2"
                                                lead={<HostKindBadge kind={h.kind} even />}
                                                title={
                                                    <span className="block truncate font-mono font-normal">
                                                        {h.key}
                                                    </span>
                                                }
                                            />
                                        ))}
                                    </ListLine>
                                </Band>
                            ) : null}
                            {assets.length > 0 ? (
                                <Band title={t("finding.sec.assets")} aside={<BandAside>{assets.length}</BandAside>}>
                                    <ListLine>
                                        {assets.map((a) => (
                                            <ListLineRow
                                                key={a.id}
                                                href={withinOrganization(organizationID, `/assets/${a.id}`)}
                                                triggerClassName="py-2"
                                                lead={<AssetKindBadge kind={a.kind} even />}
                                                title={
                                                    <span className="block truncate font-mono font-normal">
                                                        {a.label}
                                                    </span>
                                                }
                                            />
                                        ))}
                                    </ListLine>
                                </Band>
                            ) : null}
                            {f.remark ? (
                                <Band title={t("finding.sec.remark")}>
                                    <Prose text={f.remark} />
                                </Band>
                            ) : null}
                        </Bands>
                    </DetailPaper>

                    <FindingEditDialog
                        key={edit.key}
                        finding={f}
                        open={edit.open}
                        onOpenChange={(open) => setEdit((e) => ({ ...e, open }))}
                    />
                    <ConfirmDialog
                        open={confirmDelete}
                        onOpenChange={setConfirmDelete}
                        title={t("findings.delete.title")}
                        confirmText={t("common.delete")}
                        onConfirm={async () => {
                            const res = await deleteFinding(f.id);
                            if (!res.ok) return res.message;
                            router.replace(listHref);
                            return undefined;
                        }}
                    >
                        {t("findings.delete.desc", { title: f.title })}
                    </ConfirmDialog>
                </>
            )}
        </div>
    );
}
