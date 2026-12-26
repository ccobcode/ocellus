import {
    Button,
    CategoryTag,
    CodeFrame,
    CopyButton,
    DataRow,
    Field,
    FormDialog,
    Input,
    SeverityBadge,
    SourceTag,
    TableCell,
    Textarea,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import { Tag } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { FileIcon } from "@/components/file-icon";
import { useT } from "@/i18n";
import { Link, useRouter } from "@/navigation";
import { findingCategoryLabel } from "@/ocellus/app/pages/findings";
import { recordHref } from "@/ocellus/app/places";
import { computeLineDiff, HighlightedCodeBlock, HighlightedDiffBlock } from "@/ocellus/components/code-view";
import {
    IntakeActionCell,
    IntakeDiffToggle,
    IntakeLedger,
    IntakeReviewDialog,
    IntakeSourceCell,
    IntakeStatusCell,
    useIntakeReview,
} from "@/ocellus/components/intake";
import { AssetMatchTag, DraftDigestTag, ExecutableTag } from "@/ocellus/components/status";
import {
    approveExpkitIntake,
    installExpkitIntake,
    type ExpkitIntake,
    type ExpkitIntakeSnapshot,
    createExpkitIntake,
    rejectExpkitIntake,
    useExpkitAuthorForm,
    useExpkitIntake,
    useExpkitIntakeCounts,
    useExpkitIntakesList,
} from "@/ocellus/lib/client";

const findingName = (r: ExpkitIntake) => r.source_finding_title || `#${r.source_finding_id}`;

export function ExpkitIntakesPage() {
    const t = useT();
    const router = useRouter();
    const ruleHref = (ruleID: string) => `/expkit/${encodeURIComponent(ruleID)}`;

    return (
        <IntakeLedger
            kind="expkit"
            useIntakes={useExpkitIntakesList}
            useCounts={useExpkitIntakeCounts}
            useIntake={useExpkitIntake}
            columns={[
                { key: "expkit_rule_id", header: t("expkit.intake.col.ruleId"), width: 200 },
                { key: "title", header: t("expkit.intake.col.title") },
                { key: "status", header: t("expkit.intake.col.status"), width: 155 },
                { key: "source", header: t("expkit.intake.col.source"), width: 140 },
                { key: "finding", header: t("expkit.intake.col.finding"), width: 190 },
                { key: "updated", header: t("expkit.intake.col.updated"), width: 120 },
                { key: "action", header: t("common.actions"), width: 124, align: "right" },
            ]}
            row={(r, onReview) => (
                <DataRow key={r.id} data-intake-row={r.id}>
                    <TitleCell
                        title={<span className="font-mono text-xs font-medium">{r.expkit_rule_id}</span>}
                        hint={`#${r.id}`}
                        onOpen={onReview}
                    />
                    <TextCell hint={r.vulnerability}>{r.title}</TextCell>
                    <IntakeStatusCell kind="expkit" status={r.status} />
                    <IntakeSourceCell kind="expkit" organizationID={r.source_organization_id} />
                    <TableCell className="max-w-0">
                        {r.source_finding_id > 0 ? (
                            <Link
                                href={recordHref("finding", r.source_finding_id, r.source_organization_id)}
                                title={findingName(r)}
                                className="block truncate text-xs text-muted-foreground hover:text-foreground hover:underline"
                            >
                                {findingName(r)}
                            </Link>
                        ) : (
                            <span className="text-xs text-muted-foreground">{EMPTY_TEXT}</span>
                        )}
                    </TableCell>
                    <TimeCell at={r.updated_at} />
                    <IntakeActionCell
                        kind="expkit"
                        status={r.status}
                        onReview={onReview}
                        installedHref={ruleHref(r.expkit_rule_id)}
                    />
                </DataRow>
            )}
            review={(intake, onClose) => (
                <ExpkitIntakeReviewDialog
                    intake={intake}
                    onOpenChange={(open) => {
                        if (!open) onClose();
                    }}
                    onOpenRule={(ruleID) => {
                        onClose();
                        router.push(ruleHref(ruleID));
                    }}
                />
            )}
            create={(open, onOpenChange) => <CreateExpkitIntakeDialog open={open} onOpenChange={onOpenChange} />}
        />
    );
}

export function CreateExpkitIntakeDialog({
    open,
    onOpenChange,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onCreated?: () => void;
}) {
    const t = useT();
    const [ruleID, setRuleID] = React.useState("");
    const [title, setTitle] = React.useState("");
    const [vulnerability, setVulnerability] = React.useState("");
    const [rationale, setRationale] = React.useState("");
    const [fingerprintHint, setFingerprintHint] = React.useState("");
    const [reproductionMD, setReproductionMD] = React.useState("");
    const [targetHint, setTargetHint] = React.useState("");

    const ruleIdInput = React.useId();
    const titleInput = React.useId();
    const vulnInput = React.useId();
    const rationaleInput = React.useId();
    const fpInput = React.useId();
    const reproInput = React.useId();
    const targetInput = React.useId();

    const reset = () => {
        setRuleID("");
        setTitle("");
        setVulnerability("");
        setRationale("");
        setFingerprintHint("");
        setReproductionMD("");
        setTargetHint("");
    };

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            size="lg"
            title={t("expkit.intake.createTitle")}
            description={t("expkit.intake.createDesc")}
            submitText={t("expkit.intake.createSubmit")}
            resetKey={open}
            onSubmit={async () => {
                const res = await createExpkitIntake({
                    expkit_rule_id: ruleID.trim(),
                    title: title.trim(),
                    vulnerability: vulnerability.trim(),
                    rationale: rationale.trim() || undefined,
                    fingerprint_hint: fingerprintHint.trim() || undefined,
                    reproduction_md: reproductionMD.trim() || undefined,
                    target_hint: targetHint.trim() || undefined,
                });
                if (!res.ok) return res.message;
                if (res.data) {
                    toast.success(
                        t("expkit.intake.createdNotice", { id: res.data.id, ruleId: res.data.expkit_rule_id }),
                    );
                }
                reset();
                onCreated?.();
                return undefined;
            }}
        >
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field
                    label={t("expkit.intake.field.ruleId")}
                    htmlFor={ruleIdInput}
                    hint={t("expkit.intake.field.ruleIdHint")}
                    required
                >
                    <Input
                        id={ruleIdInput}
                        value={ruleID}
                        onChange={(e) => setRuleID(e.target.value)}
                        placeholder="cve-2026-1234"
                        className="font-mono text-xs"
                        required
                    />
                </Field>
                <Field label={t("expkit.intake.field.title")} htmlFor={titleInput} required>
                    <Input
                        id={titleInput}
                        value={title}
                        onChange={(e) => setTitle(e.target.value)}
                        placeholder={t("expkit.intake.field.titlePlaceholder")}
                        required
                    />
                </Field>
            </div>
            <Field label={t("expkit.intake.field.vulnerability")} htmlFor={vulnInput} required>
                <Textarea
                    id={vulnInput}
                    rows={3}
                    value={vulnerability}
                    onChange={(e) => setVulnerability(e.target.value)}
                    placeholder={t("expkit.intake.field.vulnerabilityPlaceholder")}
                    required
                />
            </Field>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label={t("expkit.intake.field.fingerprintHint")} htmlFor={fpInput}>
                    <Input
                        id={fpInput}
                        value={fingerprintHint}
                        onChange={(e) => setFingerprintHint(e.target.value)}
                        placeholder={t("expkit.intake.field.fingerprintHintPlaceholder")}
                        className="font-mono text-xs"
                    />
                </Field>
                <Field label={t("expkit.intake.field.targetHint")} htmlFor={targetInput}>
                    <Input
                        id={targetInput}
                        value={targetHint}
                        onChange={(e) => setTargetHint(e.target.value)}
                        placeholder={t("expkit.intake.field.targetHintPlaceholder")}
                        className="font-mono text-xs"
                    />
                </Field>
            </div>
            <Field label={t("expkit.intake.field.rationale")} htmlFor={rationaleInput}>
                <Textarea
                    id={rationaleInput}
                    rows={2}
                    value={rationale}
                    onChange={(e) => setRationale(e.target.value)}
                    placeholder={t("expkit.intake.field.rationalePlaceholder")}
                />
            </Field>
            <Field label={t("expkit.intake.field.reproductionMd")} htmlFor={reproInput}>
                <Textarea
                    id={reproInput}
                    rows={4}
                    value={reproductionMD}
                    onChange={(e) => setReproductionMD(e.target.value)}
                    placeholder={t("expkit.intake.field.reproductionMdPlaceholder")}
                    className="font-mono text-xs"
                />
            </Field>
        </FormDialog>
    );
}

function IntakeDetails({ intake }: { intake: ExpkitIntake }) {
    const t = useT();
    return (
        <>
            <div>
                <div className="mb-1 font-medium text-muted-foreground">{t("expkit.intake.field.vulnerability")}</div>
                <p className="whitespace-pre-wrap leading-relaxed text-foreground">{intake.vulnerability}</p>
            </div>
            {intake.rationale ? (
                <div>
                    <div className="mb-1 font-medium text-muted-foreground">{t("expkit.intake.field.rationale")}</div>
                    <p className="whitespace-pre-wrap leading-relaxed text-foreground">{intake.rationale}</p>
                </div>
            ) : null}
            {intake.fingerprint_hint ? (
                <div>
                    <div className="mb-1 font-medium text-muted-foreground">
                        {t("expkit.intake.field.fingerprintHint")}
                    </div>
                    <pre className="overflow-x-auto rounded border border-border-subtle bg-background/70 px-2.5 py-1.5 font-mono text-xs text-foreground">
                        {intake.fingerprint_hint}
                    </pre>
                </div>
            ) : null}
            {intake.target_hint ? (
                <div>
                    <div className="mb-1 font-medium text-muted-foreground">{t("expkit.intake.field.targetHint")}</div>
                    <code className="font-mono text-foreground">{intake.target_hint}</code>
                </div>
            ) : null}
            {intake.reproduction_md ? (
                <div>
                    <div className="mb-1 font-medium text-muted-foreground">
                        {t("expkit.intake.field.reproductionMd")}
                    </div>
                    <pre className="max-h-52 overflow-auto whitespace-pre-wrap rounded border border-border-subtle bg-background/70 px-2.5 py-2 font-mono text-xs text-foreground">
                        {intake.reproduction_md}
                    </pre>
                </div>
            ) : null}
        </>
    );
}

function ExpkitIntakeReviewDialog({
    intake: serverIntake,
    onOpenChange,
    onOpenRule,
}: {
    intake: ExpkitIntake;
    onOpenChange: (open: boolean) => void;
    onOpenRule: (ruleID: string) => void;
}) {
    const t = useT();
    const review = useIntakeReview({
        kind: "expkit",
        intake: serverIntake,
        useAuthorForm: useExpkitAuthorForm,
        noticeVars: { ruleId: serverIntake.expkit_rule_id },
        approve: approveExpkitIntake,
        reject: rejectExpkitIntake,
        onOpenChange,
    });
    const { intake, snapshotRes } = review;
    const draft = snapshotRes.reviewed?.draft;
    const validation = snapshotRes.reviewed?.validation;

    return (
        <IntakeReviewDialog
            review={review}
            title={draft?.id ?? intake.expkit_rule_id}
            description={intake.title}
            links={
                intake.source_finding_id > 0 ? (
                    <Link
                        href={recordHref("finding", intake.source_finding_id, intake.source_organization_id)}
                        onClick={() => onOpenChange(false)}
                        title={findingName(intake)}
                        className="max-w-64 truncate text-xs text-muted-foreground hover:text-foreground hover:underline"
                    >
                        {findingName(intake)}
                    </Link>
                ) : null
            }
            details={<IntakeDetails intake={intake} />}
            badges={
                validation ? (
                    <>
                        {validation.entry.severity ? (
                            <SeverityBadge size="sm" severity={validation.entry.severity} />
                        ) : null}
                        {validation.entry.category ? (
                            <CategoryTag icon={Tag}>{findingCategoryLabel(t, validation.entry.category)}</CategoryTag>
                        ) : null}
                        <DraftDigestTag sha256={validation.content_sha256} />
                        {validation.matched_assets !== undefined ? (
                            <AssetMatchTag
                                label={t("expkit.intake.review.matchedAssets", {
                                    count: validation.matched_assets,
                                })}
                            />
                        ) : null}
                    </>
                ) : null
            }
            warnings={validation?.warnings?.map((w, i) => (
                <li key={`${w.code}-${w.path ?? i}`}>
                    <code className="font-mono text-foreground">{w.code}</code>
                    {w.path ? <span className="font-mono text-muted-foreground"> ({w.path})</span> : null}: {w.message}
                </li>
            ))}
            collision={
                validation?.existing
                    ? {
                          source: <SourceTag source={validation.existing.builtin ? "builtin" : "user"} />,
                          description: validation.existing.builtin
                              ? t("expkit.intake.review.collisionBuiltin", { id: validation.existing.id })
                              : t("expkit.intake.review.collisionUser", { id: validation.existing.id }),
                          overrideLabel: t("expkit.intake.review.allowOverride", { id: validation.existing.id }),
                      }
                    : null
            }
            installed={
                <>
                    <span className="flex min-w-0 items-center gap-2 text-muted-foreground">
                        {t("expkit.intake.review.installedInfo")}
                        {intake.installed_sha256 ? <DraftDigestTag sha256={intake.installed_sha256} /> : null}
                    </span>
                    <Button type="button" size="xs" variant="outline" onClick={() => onOpenRule(intake.expkit_rule_id)}>
                        {t("expkit.intake.review.openInstalled")}
                    </Button>
                </>
            }
            onInstall={() =>
                void review.install(installExpkitIntake, (data) => {
                    const installedID = data?.detail.id ?? draft?.id ?? intake.expkit_rule_id;
                    toast.success(t("expkit.intake.review.installedNotice", { ruleId: installedID }));
                    onOpenRule(installedID);
                    return undefined;
                })
            }
        >
            {draft ? (
                // 新快照换一份对照视图，回到默认文件与对照方式
                <DraftSource
                    key={`${snapshotRes.sha256}:${Boolean(validation?.existing)}`}
                    draft={draft}
                    existing={validation?.existing}
                />
            ) : null}
        </IntakeReviewDialog>
    );
}

function DraftSource({
    draft,
    existing,
}: {
    draft: ExpkitIntakeSnapshot["items"][number]["draft"];
    existing: NonNullable<ExpkitIntakeSnapshot["items"][number]["validation"]>["existing"];
}) {
    const t = useT();
    const [selectedFile, setSelectedFile] = React.useState("profile.yaml");
    const [viewMode, setViewMode] = React.useState<"diff" | "full">("diff");

    const fileTabs = React.useMemo(() => {
        const names = new Set<string>(["profile.yaml"]);
        for (const f of draft.files) names.add(f.path);
        for (const f of existing?.files ?? []) names.add(f.path);
        return ["profile.yaml", ...[...names].filter((n) => n !== "profile.yaml").sort()];
    }, [draft, existing]);

    const currentDraftContent =
        selectedFile === "profile.yaml"
            ? draft.profile_yaml
            : (draft.files.find((f) => f.path === selectedFile)?.content ?? null);
    const currentDraftExec =
        selectedFile !== "profile.yaml" && Boolean(draft.files.find((f) => f.path === selectedFile)?.executable);
    const currentExistingContent = !existing
        ? null
        : selectedFile === "profile.yaml"
          ? existing.profile_yaml
          : (existing.files.find((f) => f.path === selectedFile)?.content ?? null);

    const diffLines = React.useMemo(() => {
        if (!existing || viewMode !== "diff") return [];
        return computeLineDiff(currentExistingContent ?? "", currentDraftContent ?? "");
    }, [existing, viewMode, currentExistingContent, currentDraftContent]);

    return (
        <CodeFrame
            value={selectedFile}
            onValueChange={setSelectedFile}
            ariaLabel={t("expkit.detail.source")}
            files={fileTabs.map((name) => ({
                value: name,
                icon: <FileIcon name={name} className="size-3.5" />,
            }))}
            toolbar={
                <>
                    {currentDraftExec ? <ExecutableTag /> : null}
                    {existing ? <IntakeDiffToggle kind="expkit" value={viewMode} onChange={setViewMode} /> : null}
                    {currentDraftContent !== null ? <CopyButton value={currentDraftContent} /> : null}
                </>
            }
        >
            {existing && viewMode === "diff" ? (
                currentDraftContent === null ? (
                    <div className="px-3 py-4 text-xs text-muted-foreground">
                        {t("expkit.intake.review.fileRemoved")}
                    </div>
                ) : diffLines.length === 0 ? (
                    <div className="px-3 py-4 text-xs text-muted-foreground">{t("expkit.intake.review.noChanges")}</div>
                ) : (
                    <HighlightedDiffBlock
                        before={currentExistingContent ?? ""}
                        after={currentDraftContent}
                        diffLines={diffLines}
                        file={selectedFile}
                        className="max-h-80 overflow-y-auto"
                    />
                )
            ) : currentDraftContent === null ? (
                <div className="px-3 py-4 text-xs text-muted-foreground">{t("expkit.intake.review.fileRemoved")}</div>
            ) : (
                <HighlightedCodeBlock
                    value={currentDraftContent}
                    file={selectedFile}
                    className="max-h-80 overflow-y-auto"
                />
            )}
        </CodeFrame>
    );
}
