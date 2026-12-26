import {
    Button,
    CategoryTag,
    CopyButton,
    DataRow,
    EnabledBadge,
    Field,
    FormDialog,
    Input,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    TableCell,
    Textarea,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { Fingerprint as FingerprintIcon } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { useRouter } from "@/navigation";
import { FP_CATEGORY_KEYS, fingerprintCategoryLabel } from "@/ocellus/app/pages/fingerprints";
import { KindIcon, targetOf } from "@/ocellus/components/asset-kit";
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
import { AssetMatchTag, ProtocolBadge } from "@/ocellus/components/status";
import {
    approveFingerprintIntake,
    type FingerprintIntake,
    installFingerprintIntake,
    createFingerprintIntake,
    rejectFingerprintIntake,
    useFingerprintAuthorForm,
    useFingerprintIntake,
    useFingerprintIntakeCounts,
    useFingerprintIntakesList,
} from "@/ocellus/lib/client";

export function FingerprintIntakesPage() {
    const t = useT();
    const router = useRouter();

    return (
        <IntakeLedger
            kind="fingerprints"
            useIntakes={useFingerprintIntakesList}
            useCounts={useFingerprintIntakeCounts}
            useIntake={useFingerprintIntake}
            columns={[
                { key: "name", header: t("fingerprints.intake.col.name"), width: 220 },
                { key: "category", header: t("fingerprints.col.category"), width: 130 },
                { key: "rationale", header: t("fingerprints.intake.col.rationale") },
                { key: "status", header: t("fingerprints.intake.col.status"), width: 155 },
                { key: "source", header: t("fingerprints.intake.col.source"), width: 160 },
                { key: "updated", header: t("fingerprints.intake.col.updated"), width: 120 },
                { key: "action", header: t("common.actions"), width: 124, align: "right" },
            ]}
            row={(r, onReview) => (
                <DataRow key={r.id} data-fp-intake-row={r.id}>
                    <TitleCell
                        title={<span className="font-mono text-xs font-medium">{r.name}</span>}
                        onOpen={onReview}
                    />
                    <TableCell>
                        <CategoryTag icon={FingerprintIcon}>{fingerprintCategoryLabel(t, r.category)}</CategoryTag>
                    </TableCell>
                    <TextCell hint={r.rationale}>{r.rationale}</TextCell>
                    <IntakeStatusCell kind="fingerprints" status={r.status} />
                    <IntakeSourceCell kind="fingerprints" organizationID={r.source_organization_id} />
                    <TimeCell at={r.updated_at} />
                    <IntakeActionCell
                        kind="fingerprints"
                        status={r.status}
                        onReview={onReview}
                        installedHref={r.installed_fingerprint_id > 0 && `/fingerprints/${r.installed_fingerprint_id}`}
                    />
                </DataRow>
            )}
            review={(intake, onClose) => (
                <FingerprintIntakeReviewDialog
                    intake={intake}
                    onOpenChange={(open) => {
                        if (!open) onClose();
                    }}
                    onOpenRule={(ruleID) => {
                        onClose();
                        router.push(`/fingerprints/${ruleID}`);
                    }}
                />
            )}
            create={(open, onOpenChange) => <CreateFingerprintIntakeDialog open={open} onOpenChange={onOpenChange} />}
        />
    );
}

export function CreateFingerprintIntakeDialog({
    open,
    onOpenChange,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onCreated?: () => void;
}) {
    const t = useT();
    const [name, setName] = React.useState("");
    const [category, setCategory] = React.useState("framework");
    const [rationale, setRationale] = React.useState("");
    const [dslHint, setDSLHint] = React.useState("");
    const [evidenceMD, setEvidenceMD] = React.useState("");

    const nameInput = React.useId();
    const rationaleInput = React.useId();
    const dslInput = React.useId();
    const evidenceInput = React.useId();

    const reset = () => {
        setName("");
        setCategory("framework");
        setRationale("");
        setDSLHint("");
        setEvidenceMD("");
    };

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            size="lg"
            title={t("fingerprints.intake.createTitle")}
            description={t("fingerprints.intake.createDesc")}
            submitText={t("fingerprints.intake.createSubmit")}
            resetKey={open}
            onSubmit={async () => {
                const res = await createFingerprintIntake({
                    name: name.trim(),
                    category,
                    rationale: rationale.trim(),
                    dsl_hint: dslHint.trim() || undefined,
                    evidence_md: evidenceMD.trim() || undefined,
                });
                if (!res.ok) return res.message;
                if (res.data) {
                    toast.success(t("fingerprints.intake.createdNotice", { id: res.data.id, name: res.data.name }));
                }
                reset();
                onCreated?.();
                return undefined;
            }}
        >
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label={t("fingerprints.intake.field.name")} htmlFor={nameInput} required>
                    <Input
                        id={nameInput}
                        maxLength={64}
                        value={name}
                        onChange={(e) => setName(e.target.value)}
                        placeholder={t("fingerprints.intake.field.namePlaceholder")}
                        className="font-mono text-xs"
                        required
                    />
                </Field>
                <Field label={t("fingerprints.field.category")}>
                    <Select value={category} onValueChange={setCategory}>
                        <SelectTrigger aria-label={t("fingerprints.field.category")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {FP_CATEGORY_KEYS.map((c) => (
                                <SelectItem key={c.key} value={c.key}>
                                    {t(c.labelKey)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
            </div>
            <Field label={t("fingerprints.intake.field.rationale")} htmlFor={rationaleInput} required>
                <Textarea
                    id={rationaleInput}
                    rows={3}
                    value={rationale}
                    onChange={(e) => setRationale(e.target.value)}
                    placeholder={t("fingerprints.intake.field.rationalePlaceholder")}
                    required
                />
            </Field>
            <Field label={t("fingerprints.intake.field.dslHint")} htmlFor={dslInput}>
                <Input
                    id={dslInput}
                    value={dslHint}
                    onChange={(e) => setDSLHint(e.target.value)}
                    placeholder={t("fingerprints.intake.field.dslHintPlaceholder")}
                    className="font-mono text-xs"
                />
            </Field>
            <Field label={t("fingerprints.intake.field.evidenceMd")} htmlFor={evidenceInput}>
                <Textarea
                    id={evidenceInput}
                    rows={4}
                    value={evidenceMD}
                    onChange={(e) => setEvidenceMD(e.target.value)}
                    placeholder={t("fingerprints.intake.field.evidenceMdPlaceholder")}
                    className="font-mono text-xs"
                />
            </Field>
        </FormDialog>
    );
}

function IntakeDetails({ intake }: { intake: FingerprintIntake }) {
    const t = useT();
    return (
        <>
            <div>
                <div className="mb-1 font-medium text-muted-foreground">{t("fingerprints.intake.field.rationale")}</div>
                <p className="whitespace-pre-wrap leading-relaxed text-foreground">{intake.rationale}</p>
            </div>
            {intake.dsl_hint ? (
                <div>
                    <div className="mb-1 font-medium text-muted-foreground">
                        {t("fingerprints.intake.field.dslHint")}
                    </div>
                    <div className="overflow-hidden rounded border border-border-subtle">
                        <HighlightedCodeBlock value={intake.dsl_hint} lang="js" numbered={false} />
                    </div>
                </div>
            ) : null}
            {intake.evidence_md ? (
                <div>
                    <div className="mb-1 font-medium text-muted-foreground">
                        {t("fingerprints.intake.field.evidenceMd")}
                    </div>
                    <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded border border-border-subtle bg-background/70 px-2.5 py-2 font-mono text-xs text-foreground">
                        {intake.evidence_md}
                    </pre>
                </div>
            ) : null}
        </>
    );
}

function FingerprintIntakeReviewDialog({
    intake: serverIntake,
    onOpenChange,
    onOpenRule,
}: {
    intake: FingerprintIntake;
    onOpenChange: (open: boolean) => void;
    onOpenRule: (ruleID: number) => void;
}) {
    const t = useT();
    const review = useIntakeReview({
        kind: "fingerprints",
        intake: serverIntake,
        useAuthorForm: useFingerprintAuthorForm,
        noticeVars: { name: serverIntake.name },
        approve: approveFingerprintIntake,
        reject: rejectFingerprintIntake,
        onOpenChange,
    });
    const { intake, snapshotRes } = review;
    const draft = snapshotRes.reviewed?.draft;
    const validation = snapshotRes.reviewed?.validation;

    return (
        <IntakeReviewDialog
            review={review}
            title={draft?.name ?? intake.name}
            description={intake.rationale}
            tags={
                <CategoryTag icon={FingerprintIcon}>
                    {fingerprintCategoryLabel(t, draft?.category ?? intake.category)}
                </CategoryTag>
            }
            details={<IntakeDetails intake={intake} />}
            intro={
                draft?.description ? (
                    <p className="text-xs leading-relaxed text-foreground">{draft.description}</p>
                ) : null
            }
            badges={
                validation ? (
                    <>
                        <CategoryTag icon={FingerprintIcon}>
                            {fingerprintCategoryLabel(t, validation.normalized.category)}
                        </CategoryTag>
                        <EnabledBadge on={validation.normalized.enabled} size="sm" />
                        {validation.matched_assets !== undefined ? (
                            <AssetMatchTag
                                label={t("fingerprints.intake.review.matchedAssets", {
                                    count: validation.matched_assets,
                                })}
                            />
                        ) : null}
                    </>
                ) : null
            }
            warnings={validation?.warnings?.map((w) => (
                <li key={`${w.code}-${w.message}`}>
                    <code className="font-mono text-foreground">{w.code}</code>: {w.message}
                </li>
            ))}
            collision={
                validation?.existing
                    ? {
                          description: t("fingerprints.intake.review.collisionDesc", {
                              name: validation.existing.name,
                              key: validation.existing.key,
                          }),
                          overrideLabel: t("fingerprints.intake.review.allowOverride", {
                              name: validation.existing.name,
                          }),
                      }
                    : null
            }
            installed={
                <>
                    <span className="text-muted-foreground">{t("fingerprints.intake.review.installedInfo")}</span>
                    {intake.installed_fingerprint_id > 0 ? (
                        <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            onClick={() => onOpenRule(intake.installed_fingerprint_id)}
                        >
                            {t("fingerprints.intake.review.openInstalled")}
                        </Button>
                    ) : null}
                </>
            }
            onInstall={() =>
                void review.install(
                    async (...args) => {
                        const res = await installFingerprintIntake(...args);
                        return res.ok ? res : { ...res, message: res.message || "Install failed" };
                    },
                    (data) => {
                        if (!data) return "Install failed";
                        const installed = data.fingerprint;
                        toast.success(t("fingerprints.intake.review.installedNotice", { name: installed.name }));
                        onOpenRule(installed.id);
                        return undefined;
                    },
                )
            }
        >
            {draft ? (
                <>
                    {/* 新快照回到默认的对照方式 */}
                    <DraftRule
                        key={`${snapshotRes.sha256}:${Boolean(validation?.existing)}`}
                        rule={draft.rule_dsl}
                        existing={validation?.existing?.rule_dsl}
                    />
                    {validation?.sample_assets && validation.sample_assets.length > 0 ? (
                        <div className="flex flex-col gap-1.5 rounded-md border border-border bg-muted/15 px-3 py-2.5">
                            <span className="text-xs font-medium text-muted-foreground">
                                {t("fingerprints.preview.title")}
                            </span>
                            <ul className="flex flex-col divide-y divide-border-subtle">
                                {validation.sample_assets.map((row) => {
                                    const target = targetOf(row);
                                    return (
                                        <li
                                            key={`${row.kind}-${row.id}`}
                                            className="flex min-w-0 items-center gap-2 py-1 text-xs first:pt-0 last:pb-0"
                                        >
                                            <KindIcon kind={row.kind} />
                                            <span className="shrink-0 font-mono text-foreground">{target.label}</span>
                                            {row.protocol ? (
                                                <ProtocolBadge protocol={row.protocol} security={row.security} />
                                            ) : null}
                                            {row.http_title ? (
                                                <span className="min-w-0 truncate text-muted-foreground">
                                                    {row.http_title}
                                                </span>
                                            ) : null}
                                        </li>
                                    );
                                })}
                            </ul>
                        </div>
                    ) : null}
                </>
            ) : null}
        </IntakeReviewDialog>
    );
}

function DraftRule({ rule, existing }: { rule: string; existing: string | undefined }) {
    const t = useT();
    const [viewMode, setViewMode] = React.useState<"diff" | "full">("diff");
    const diffLines = React.useMemo(
        () => (existing === undefined || viewMode !== "diff" ? [] : computeLineDiff(existing, rule)),
        [existing, rule, viewMode],
    );

    return (
        <div className="flex flex-col overflow-hidden rounded-lg border border-border">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/30 px-2.5 py-1.5">
                <span className="font-mono text-xs font-medium text-foreground">{t("fingerprints.detail.dsl")}</span>
                <div className="flex items-center gap-2">
                    {existing !== undefined ? (
                        <IntakeDiffToggle kind="fingerprints" value={viewMode} onChange={setViewMode} />
                    ) : null}
                    <CopyButton value={rule} />
                </div>
            </div>
            {existing !== undefined && viewMode === "diff" ? (
                diffLines.length === 0 ? (
                    <div className="px-3 py-4 text-xs text-muted-foreground">
                        {t("fingerprints.intake.review.noChanges")}
                    </div>
                ) : (
                    <HighlightedDiffBlock
                        before={existing}
                        after={rule}
                        diffLines={diffLines}
                        file="rule.js"
                        className="max-h-60 overflow-y-auto"
                    />
                )
            ) : (
                <HighlightedCodeBlock value={rule} lang="js" className="max-h-60 overflow-y-auto" />
            )}
        </div>
    );
}
