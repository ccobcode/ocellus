import {
    Band,
    BandAside,
    Bands,
    CategoryTag,
    ConfirmDialog,
    CopyAction,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    HeaderMenu,
    InlineError,
    ListEmpty,
    ListLine,
    ListLineRow,
    page,
    SeverityBadge,
    SkeletonLines,
    useNow,
} from "@ocellus/design";
import { Pencil, RefreshCw, ShieldAlert, Trash2 } from "lucide-react";
import * as React from "react";
import { ArticleMarkdown, WorkspaceName } from "@/agent";
import { type T, useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useRouter } from "@/navigation";
import { AssetGraphButton } from "@/ocellus/app/asset-graph";
import { FindingEditDialog, findingCategoryLabel, findingStatusLabel } from "@/ocellus/app/pages/findings";
import { organizationHref, recordListHref, withinOrganization } from "@/ocellus/app/places";
import { useRecordAddress } from "@/ocellus/app/record-address";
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
import { hostHref } from "@/ocellus/components/asset-kit";
import { AssetKindBadge, HostKindBadge, StatusBadge, statusToVisual } from "@/ocellus/components/status";
import { deleteFinding, type Finding, useFinding } from "@/ocellus/lib/client";

/** 漏洞全文的 Markdown：标题，摘要，正文原文与其余文字分块，次序同详情页。 */
export function findingMarkdown(t: T, f: Finding): string {
    const section = (title: string, body: string) => `## ${title}\n\n${body.trim()}`;
    const list = (items: string[]) => items.map((v) => `- \`${v}\``).join("\n");
    return [
        `# ${f.title}`,
        f.summary,
        f.body_md,
        f.boundaries && section(t("finding.sec.boundaries"), f.boundaries),
        f.derivation_reason && section(t("finding.sec.derivation"), f.derivation_reason),
        f.hosts?.length && section(t("finding.sec.hosts"), list(f.hosts.map((h) => h.key))),
        f.assets?.length && section(t("finding.sec.assets"), list(f.assets.map((a) => a.label))),
        f.remark && section(t("finding.sec.remark"), f.remark),
    ]
        .filter((part): part is string => typeof part === "string" && part.trim() !== "")
        .map((part) => part.trim())
        .join("\n\n")
        .concat("\n");
}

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
    const listHref = recordListHref("finding", organizationID);
    const router = useRouter();
    const now = useNow();
    const { data: f, loading, error, failure, reload } = useFinding(findingID);
    useRecordAddress("finding", findingID, organizationID, f?.organization_id);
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
        <div className={page}>
            <DetailHeader
                title={f?.title}
                mark={f ? <DetailMark icon={ShieldAlert} /> : null}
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
                                <CopyAction value={findingMarkdown(t, f)}>{t("finding.copy")}</CopyAction>
                                <HeaderMenu
                                    items={[
                                        {
                                            label: t("common.delete"),
                                            icon: Trash2,
                                            danger: true,
                                            onSelect: () => setConfirmDelete(true),
                                        },
                                    ]}
                                />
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
                        <Fact label={t("findings.col.severity")}>
                            <SeverityBadge size="sm" severity={f.severity} />
                        </Fact>
                        <Fact label={t("finding.fact.organization")}>
                            <FactLink href={organizationHref(f.organization_id)}>
                                <WorkspaceName id={f.organization_id} name={organization?.name} />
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
                                    <div data-md-sections="">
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
