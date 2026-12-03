import {
    CodeFrame,
    Band,
    BandAside,
    BandColumns,
    Bands,
    CategoryTag,
    cn,
    CopyButton,
    HeaderAction,
    InlineError,
    ListEmpty,
    pageScroll,
    SeverityBadge,
    SkeletonLines,
    SourceTag,
} from "@ocellus/design";
import { FlaskConical, RefreshCw, Search, Tag, Trash2 } from "lucide-react";
import * as React from "react";
import { FileIcon } from "@/components/file-icon";
import { useT } from "@/i18n";
import { isNotFound } from "@/lib/use-fetch";
import { useRouter } from "@/navigation";
import { findingCategoryLabel } from "@/ocellus/app/pages/findings";
import { ExpkitDeleteDialog } from "@/ocellus/app/pages/expkit";
import { KeyValueGrid } from "@/ocellus/components/asset-kit";
import { HighlightedCodeBlock } from "@/ocellus/components/code-view";
import { DetailFacts, DetailHeader, DetailMark, DetailPaper, Fact } from "@/ocellus/components/detail";
import {
    ExecutableTag,
    PortSpecTag,
    RequirementBadge,
    RuleTag,
    SchemeTag,
    StatusBadge,
} from "@/ocellus/components/status";
import { useExpkitDetail, useExpkitRuleSource } from "@/ocellus/lib/client";

function countLines(text: string): number {
    if (!text) return 0;
    return text.replace(/\r\n?/g, "\n").replace(/\n$/, "").split("\n").length;
}

export function ExpkitDetailPage({ ruleID }: { ruleID: string }) {
    const t = useT();
    const detailRes = useExpkitDetail(ruleID);
    const sourceRes = useExpkitRuleSource(ruleID);
    const router = useRouter();
    const [confirmDelete, setConfirmDelete] = React.useState(false);
    const [selectedFile, setSelectedFile] = React.useState("profile.yaml");

    const d = detailRes.data;
    const source = sourceRes.data;

    const reloadAll = React.useCallback(() => {
        detailRes.reload();
        sourceRes.reload();
    }, [detailRes, sourceRes]);

    const fileList = React.useMemo(
        () => (source ? ["profile.yaml", ...source.files.map((f) => f.path)] : ["profile.yaml"]),
        [source],
    );
    const activeFile = fileList.includes(selectedFile) ? selectedFile : "profile.yaml";
    const activeContent = !source
        ? ""
        : activeFile === "profile.yaml"
          ? source.profile_yaml
          : (source.files.find((f) => f.path === activeFile)?.content ?? "");
    const activeExec =
        activeFile !== "profile.yaml" && Boolean(source?.files.find((f) => f.path === activeFile)?.executable);
    const activeLineCount = countLines(activeContent);
    const payloadSchemaText = React.useMemo(
        () => (d?.payload?.schema ? JSON.stringify(d.payload.schema, null, 2) : ""),
        [d?.payload?.schema],
    );

    if (!d && !detailRes.loading) {
        return (
            <div className={cn(pageScroll, "@container")}>
                {isNotFound(detailRes.failure) ? (
                    <ListEmpty
                        kind="missing"
                        noun={t("expkit.missing")}
                        id={ruleID}
                        action={
                            <HeaderAction icon={FlaskConical} primary href="/expkit">
                                {t("expkit.title")}
                            </HeaderAction>
                        }
                    />
                ) : (
                    <ListEmpty kind="error" message={detailRes.error ?? ""} onRetry={reloadAll} />
                )}
            </div>
        );
    }

    const hasEnv = Boolean(d?.env && d.env.length > 0);
    const hasPorts = Boolean(d?.ports && d.ports.length > 0);

    const envBand =
        d?.env && d.env.length > 0 ? (
            <Band title={t("expkit.detail.env")} aside={<BandAside>{d.env.length}</BandAside>}>
                <ul className="flex flex-col divide-y divide-border-subtle rounded-md border border-border bg-muted/15 px-3.5 py-1 text-xs">
                    {d.env.map((env) => (
                        <li key={env.name} className="flex items-center justify-between gap-3 py-2">
                            <span className="font-mono text-foreground select-text">{env.name}</span>
                            {env.required ? (
                                <RequirementBadge required label={t("expkit.detail.envRequired")} />
                            ) : (
                                <span className="truncate font-mono text-muted-foreground select-text">
                                    {env.default
                                        ? t("expkit.detail.envDefault", { value: env.default })
                                        : t("expkit.detail.envDefaultEmpty")}
                                </span>
                            )}
                        </li>
                    ))}
                </ul>
            </Band>
        ) : null;

    const portsBand =
        d?.ports && d.ports.length > 0 ? (
            <Band title={t("expkit.detail.ports")} aside={<BandAside>{d.ports.length}</BandAside>}>
                <div className="flex flex-wrap gap-1.5">
                    {d.ports.map((port) => (
                        <PortSpecTag
                            key={`${port.name}-${port.protocol}`}
                            name={port.name}
                            protocol={port.protocol}
                            port={port.port ?? t("expkit.detail.portDynamic")}
                        />
                    ))}
                </div>
            </Band>
        ) : null;

    return (
        <div className={cn(pageScroll, "@container")} data-expkit-detail={ruleID}>
            <DetailHeader
                back="/expkit"
                backLabel={t("expkit.title")}
                title={d ? d.name || d.id : ruleID}
                mark={
                    d ? (
                        d.severity ? (
                            <SeverityBadge size="lg" severity={d.severity} />
                        ) : (
                            <DetailMark icon={FlaskConical} />
                        )
                    ) : null
                }
                actions={
                    <>
                        <HeaderAction
                            icon={RefreshCw}
                            spin={detailRes.loading || sourceRes.loading}
                            onClick={reloadAll}
                        >
                            {t("common.refresh")}
                        </HeaderAction>
                        {d && !d.builtin ? (
                            <HeaderAction icon={Trash2} onClick={() => setConfirmDelete(true)}>
                                {t("common.delete")}
                            </HeaderAction>
                        ) : null}
                        {d?.fingerprint ? (
                            <HeaderAction icon={Search} primary href={`/assets?q=${encodeURIComponent(d.fingerprint)}`}>
                                {t("expkit.detail.matchAssets")}
                            </HeaderAction>
                        ) : null}
                    </>
                }
            />
            <ExpkitDeleteDialog
                rule={confirmDelete && d ? { id: d.id, name: d.name } : null}
                onClose={() => setConfirmDelete(false)}
                onDeleted={(restored) => {
                    // 删除覆盖型规则后恢复内置版本则原位重载, 否则返回目录
                    if (restored) reloadAll();
                    else router.replace("/expkit");
                }}
            />

            {detailRes.error && d ? <InlineError message={detailRes.error} onRetry={detailRes.reload} /> : null}

            {!d ? (
                <SkeletonLines lines={6} />
            ) : (
                <>
                    <DetailFacts>
                        <Fact label={t("expkit.col.id")}>
                            <span className="font-mono">{d.id}</span>
                        </Fact>
                        <Fact label={t("expkit.col.source")}>
                            <SourceTag source={d.builtin ? "builtin" : "user"} />
                        </Fact>
                        {d.category ? (
                            <Fact label={t("expkit.filter.category")}>
                                <CategoryTag icon={Tag}>{findingCategoryLabel(t, d.category)}</CategoryTag>
                            </Fact>
                        ) : null}
                        <Fact label={t("expkit.col.image")}>
                            <StatusBadge
                                size="sm"
                                status={d.image_ready ? "done" : "pause"}
                                label={d.image_ready ? t("expkit.image.ready") : t("expkit.image.missing")}
                            />
                        </Fact>
                        <Fact label={t("expkit.detail.timeout")}>
                            {t("expkit.detail.timeoutSec", { seconds: d.timeout })}
                        </Fact>
                    </DetailFacts>
                    <DetailPaper>
                        {d.description || (d.tags && d.tags.length > 0) ? (
                            <div className="flex flex-col gap-2.5">
                                {d.description ? (
                                    <p className="text-sm leading-relaxed text-muted-foreground select-text">
                                        {d.description}
                                    </p>
                                ) : null}
                                {d.tags && d.tags.length > 0 ? (
                                    <div className="flex flex-wrap gap-1.5">
                                        {d.tags.map((tag) => (
                                            <RuleTag key={tag} label={tag} />
                                        ))}
                                    </div>
                                ) : null}
                            </div>
                        ) : null}

                        <Bands>
                            {d.fingerprint ? (
                                <Band
                                    title={t("expkit.detail.fingerprint")}
                                    actions={<CopyButton value={d.fingerprint} />}
                                >
                                    <div className="overflow-hidden rounded-md border border-border">
                                        <HighlightedCodeBlock value={d.fingerprint} lang="js" numbered={false} />
                                    </div>
                                </Band>
                            ) : null}

                            <Band title={t("expkit.detail.spec")}>
                                {d.target.description ? (
                                    <p className="text-sm leading-relaxed text-foreground select-text">
                                        {d.target.description}
                                    </p>
                                ) : null}
                                <KeyValueGrid
                                    className="select-text"
                                    items={[
                                        {
                                            label: t("expkit.detail.schemes"),
                                            value: (
                                                <span className="flex flex-wrap gap-1.5">
                                                    {d.schemes.map((s) => (
                                                        <SchemeTag key={s} scheme={s} />
                                                    ))}
                                                </span>
                                            ),
                                        },
                                        { label: t("expkit.detail.image"), value: d.image, mono: true },
                                        {
                                            label: t("expkit.detail.entrypoint"),
                                            value: d.entrypoint.join(" "),
                                            mono: true,
                                        },
                                        ...(d.target.literal
                                            ? [
                                                  {
                                                      label: t("expkit.detail.literal"),
                                                      value: d.target.literal,
                                                      mono: true,
                                                  },
                                              ]
                                            : []),
                                    ]}
                                />
                            </Band>

                            {d.payload ? (
                                <Band
                                    title={t("expkit.detail.payload")}
                                    actions={
                                        <RequirementBadge
                                            required={Boolean(d.payload.required)}
                                            label={
                                                d.payload.required
                                                    ? t("expkit.detail.payloadRequired")
                                                    : t("expkit.detail.payloadOptional")
                                            }
                                        />
                                    }
                                >
                                    <p className="text-sm leading-relaxed text-foreground select-text">
                                        {d.payload.description}
                                    </p>
                                    {payloadSchemaText ? (
                                        <div className="flex flex-col gap-1.5">
                                            <div className="flex items-center justify-between gap-2">
                                                <span className="text-xs text-muted-foreground">
                                                    {t("expkit.detail.payloadSchema")}
                                                </span>
                                                <CopyButton value={payloadSchemaText} />
                                            </div>
                                            <div className="overflow-hidden rounded-md border border-border">
                                                <HighlightedCodeBlock value={payloadSchemaText} lang="json" />
                                            </div>
                                        </div>
                                    ) : null}
                                </Band>
                            ) : null}

                            {hasEnv && hasPorts ? (
                                <BandColumns cols={2}>
                                    {envBand}
                                    {portsBand}
                                </BandColumns>
                            ) : (
                                <>
                                    {envBand}
                                    {portsBand}
                                </>
                            )}

                            <Band
                                title={t("expkit.detail.source")}
                                aside={source ? <BandAside>{fileList.length}</BandAside> : undefined}
                            >
                                {sourceRes.loading && !source ? (
                                    <SkeletonLines lines={6} />
                                ) : sourceRes.error && !source ? (
                                    <InlineError message={sourceRes.error} onRetry={sourceRes.reload} />
                                ) : source ? (
                                    <CodeFrame
                                        data-rule-source=""
                                        value={activeFile}
                                        onValueChange={setSelectedFile}
                                        ariaLabel={t("expkit.detail.source")}
                                        files={fileList.map((name) => ({
                                            value: name,
                                            icon: <FileIcon name={name} className="size-3.5" />,
                                        }))}
                                        toolbar={
                                            <>
                                                {activeExec ? <ExecutableTag /> : null}
                                                <span className="text-2xs tabular-nums text-subtle-foreground">
                                                    {t("expkit.detail.lines", { count: activeLineCount })}
                                                </span>
                                                <CopyButton value={activeContent} />
                                            </>
                                        }
                                    >
                                        <HighlightedCodeBlock value={activeContent} file={activeFile} />
                                    </CodeFrame>
                                ) : null}
                            </Band>
                        </Bands>
                    </DetailPaper>
                </>
            )}
        </div>
    );
}
