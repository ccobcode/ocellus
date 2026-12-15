import {
    Band,
    BandAside,
    Bands,
    CategoryTag,
    cn,
    ConfirmDialog,
    CopyButton,
    EnabledBadge,
    formatRelative,
    formatTimeTZ,
    HeaderAction,
    HeaderMenu,
    InlineError,
    ListLine,
    ListLineRow,
    pageScroll,
    SkeletonLines,
    useNow,
} from "@ocellus/design";
import { Fingerprint as FingerprintIcon, Pencil, RefreshCw, Search, Trash2 } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import { useRouter } from "@/navigation";
import { FingerprintFormDialog, fingerprintCategoryLabel } from "@/ocellus/app/pages/fingerprints";
import { targetOf } from "@/ocellus/components/asset-kit";
import { HighlightedCodeBlock } from "@/ocellus/components/code-view";
import {
    DetailFacts,
    DetailHeader,
    DetailMark,
    DetailPaper,
    DetailUnavailable,
    Fact,
    Prose,
} from "@/ocellus/components/detail";
import { AssetKindBadge, ProtocolBadge } from "@/ocellus/components/status";
import { deleteFingerprint, useAssetMatchPreview, useFingerprintDetail } from "@/ocellus/lib/client";

export function FingerprintDetailPage({ fingerprintID }: { fingerprintID: number }) {
    const t = useT();
    const router = useRouter();
    const now = useNow();
    const detailRes = useFingerprintDetail(fingerprintID);
    const fp = detailRes.data;
    const preview = useAssetMatchPreview(fp?.rule_dsl ?? "");

    const [editOpen, setEditOpen] = React.useState(false);
    const [confirmDelete, setConfirmDelete] = React.useState(false);

    const reloadAll = React.useCallback(() => {
        detailRes.reload();
        preview.reload();
    }, [detailRes, preview]);

    if (!fp && !detailRes.loading) {
        return (
            <DetailUnavailable
                failure={detailRes.failure}
                error={detailRes.error}
                onRetry={detailRes.reload}
                noun={t("fingerprints.missing")}
                id={fingerprintID}
                list={{ href: "/fingerprints", label: t("fingerprints.title"), icon: FingerprintIcon }}
            />
        );
    }

    return (
        <div className={cn(pageScroll, "@container")} data-fingerprint-detail={fingerprintID}>
            <DetailHeader
                back="/fingerprints"
                backLabel={t("nav.fingerprints")}
                title={fp?.name}
                mark={fp ? <DetailMark icon={FingerprintIcon} quiet={!fp.enabled} /> : null}
                actions={
                    <>
                        <HeaderAction icon={RefreshCw} spin={detailRes.loading || preview.loading} onClick={reloadAll}>
                            {t("common.refresh")}
                        </HeaderAction>
                        {fp ? (
                            <>
                                <HeaderAction icon={Pencil} onClick={() => setEditOpen(true)}>
                                    {t("common.edit")}
                                </HeaderAction>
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
                                    icon={Search}
                                    primary
                                    href={`/assets?q=${encodeURIComponent(fp.rule_dsl)}`}
                                >
                                    {t("fingerprints.matchAssets")}
                                </HeaderAction>
                            </>
                        ) : null}
                    </>
                }
            />

            {detailRes.error && fp ? <InlineError message={detailRes.error} onRetry={detailRes.reload} /> : null}

            {!fp ? (
                <SkeletonLines lines={6} />
            ) : (
                <>
                    <DetailFacts>
                        <Fact label={t("fingerprints.detail.key")}>
                            <span className="font-mono">{fp.key}</span>
                        </Fact>
                        <Fact label={t("fingerprints.col.category")}>
                            <CategoryTag icon={FingerprintIcon}>{fingerprintCategoryLabel(t, fp.category)}</CategoryTag>
                        </Fact>
                        <Fact label={t("fingerprints.col.status")}>
                            <EnabledBadge on={fp.enabled} size="sm" />
                        </Fact>
                        <Fact label={t("fingerprints.col.updated")} title={formatTimeTZ(fp.updated_at)}>
                            {formatRelative(t, fp.updated_at, now)}
                        </Fact>
                    </DetailFacts>
                    <DetailPaper>
                        {fp.description ? (
                            <p className="text-sm leading-relaxed text-muted-foreground select-text">
                                {fp.description}
                            </p>
                        ) : null}

                        <Bands>
                            <Band title={t("fingerprints.detail.dsl")} actions={<CopyButton value={fp.rule_dsl} />}>
                                <div
                                    data-fingerprint-dsl=""
                                    className="overflow-hidden rounded-lg border border-border"
                                >
                                    <HighlightedCodeBlock value={fp.rule_dsl} lang="js" />
                                </div>
                            </Band>

                            {fp.remark ? (
                                <Band title={t("fingerprints.detail.remark")}>
                                    <Prose text={fp.remark} />
                                </Band>
                            ) : null}

                            <Band
                                title={t("fingerprints.preview.title")}
                                aside={preview.data ? <BandAside>{preview.data.total}</BandAside> : undefined}
                                href={`/assets?q=${encodeURIComponent(fp.rule_dsl)}`}
                            >
                                {preview.loading && !preview.data ? (
                                    <SkeletonLines lines={3} />
                                ) : preview.error ? (
                                    <InlineError message={preview.error} onRetry={preview.reload} />
                                ) : preview.data && preview.data.items.length > 0 ? (
                                    <ListLine>
                                        {preview.data.items.map((row) => {
                                            const target = targetOf(row);
                                            return (
                                                <ListLineRow
                                                    key={`${row.kind}-${row.id}`}
                                                    href={`/assets/${row.id}`}
                                                    triggerClassName="py-2"
                                                    lead={<AssetKindBadge kind={row.kind} even />}
                                                    title={
                                                        <span className="flex min-w-0 items-center gap-2">
                                                            <span className="shrink-0 font-mono text-xs text-foreground">
                                                                {target.label}
                                                            </span>
                                                            {row.protocol ? (
                                                                <ProtocolBadge
                                                                    protocol={row.protocol}
                                                                    security={row.security}
                                                                />
                                                            ) : null}
                                                            {row.http_title ? (
                                                                <span
                                                                    className="min-w-0 truncate text-xs text-muted-foreground"
                                                                    title={row.http_title}
                                                                >
                                                                    {row.http_title}
                                                                </span>
                                                            ) : null}
                                                        </span>
                                                    }
                                                />
                                            );
                                        })}
                                    </ListLine>
                                ) : (
                                    <p className="text-xs text-muted-foreground">{t("fingerprints.preview.none")}</p>
                                )}
                            </Band>
                        </Bands>
                    </DetailPaper>
                </>
            )}

            {fp ? (
                <FingerprintFormDialog
                    open={editOpen}
                    onOpenChange={setEditOpen}
                    editing={fp}
                    onSaved={() => reloadAll()}
                />
            ) : null}

            <ConfirmDialog
                open={confirmDelete}
                onOpenChange={setConfirmDelete}
                title={t("fingerprints.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!fp) return false;
                    const res = await deleteFingerprint(fp.id);
                    if (!res.ok) return res.message;
                    router.replace("/fingerprints");
                    return undefined;
                }}
            >
                {fp ? t("fingerprints.delete.desc", { name: fp.name }) : null}
            </ConfirmDialog>
        </div>
    );
}
