import {
    ActionsCell,
    Alert,
    AlertDescription,
    AlertTitle,
    Button,
    CategoryTag,
    Checkbox,
    ClosedEye,
    CopyButton,
    DataRow,
    DataTable,
    Dialog,
    DialogBody,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
    EnabledBadge,
    Field,
    FilterBar,
    FormDialog,
    formatAgo,
    formatSpan,
    formatTimeTZ,
    HeaderAction,
    InlineError,
    Input,
    LedgerLayout,
    ListEmpty,
    LiveEye,
    Segmented,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SkeletonLines,
    SourceTag,
    StillEye,
    TableCell,
    Textarea,
    TextCell,
    TitleCell,
    useLocalList,
    useNow,
} from "@ocellus/design";
import {
    AlertTriangle,
    Check,
    ChevronDown,
    ChevronRight,
    CircleStop,
    FilePlus2,
    Fingerprint as FingerprintIcon,
    GitCompare,
    RotateCcw,
    X,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import { Link, useRouter } from "@/navigation";
import { FP_CATEGORY_KEYS, fingerprintCategoryLabel } from "@/ocellus/app/pages/fingerprints";
import { KindIcon, targetOf } from "@/ocellus/components/asset-kit";
import { computeLineDiff, HighlightedCodeBlock, HighlightedDiffBlock } from "@/ocellus/components/code-view";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { useSectionTabs } from "@/ocellus/app/section-tabs";
import { AssetMatchTag, ProtocolBadge, StatusBadge, statusToVisual } from "@/ocellus/components/status";
import {
    approveFingerprintIntake,
    type FingerprintIntake,
    type FingerprintIntakeStatus,
    installFingerprintIntake,
    createFingerprintIntake,
    rejectFingerprintIntake,
    useFingerprintAuthorForm,
    useIntakeSnapshot,
    useFingerprintIntakes,
} from "@/ocellus/lib/client";
import { useDeveloper } from "@/window";

type IntakeFilter = "open" | FingerprintIntakeStatus | "all";

export function FingerprintIntakesPage() {
    const t = useT();
    const sections = useSectionTabs("fingerprint-intakes");
    const router = useRouter();
    const now = useNow(30_000);
    const intakesRes = useFingerprintIntakes();
    const items = intakesRes.data?.items ?? [];
    const counts = intakesRes.data?.counts ?? { pending: 0, authoring: 0, installed: 0, rejected: 0 };
    const activeCount = (counts.pending ?? 0) + (counts.authoring ?? 0);

    const [query, setQuery] = React.useState("");
    const [filter, setFilter] = React.useState<IntakeFilter>("open");
    const [reviewID, setReviewID] = React.useState<number | null>(null);
    const [createOpen, setCreateOpen] = React.useState(false);

    const filtered = React.useMemo(() => {
        const q = query.trim().toLowerCase();
        return items.filter((r) => {
            if (filter === "open" && r.status !== "pending" && r.status !== "authoring") return false;
            if (filter !== "open" && filter !== "all" && r.status !== filter) return false;
            if (!q) return true;
            return [r.name, r.fingerprint_key, r.category, r.rationale, r.dsl_hint, `#${r.id}`]
                .join(" ")
                .toLowerCase()
                .includes(q);
        });
    }, [items, filter, query]);

    const paged = useLocalList(filtered, `${filter}|${query}`);
    const listState = {
        ...paged,
        loading: intakesRes.loading && items.length === 0,
        error: intakesRes.error,
        reload: intakesRes.reload,
    };

    const selectedIntake = React.useMemo(
        () => (reviewID !== null ? (items.find((r) => r.id === reviewID) ?? null) : null),
        [items, reviewID],
    );

    const hasFilter = query.trim() !== "" || filter !== "all";
    const openRule = (ruleID: number) => router.push(`/fingerprints/${ruleID}`);

    return (
        <LedgerLayout
            data-fingerprints-view="intakes"
            leading={<MobileNavButton />}
            title={t("fingerprints.intake.title")}
            description={t("fingerprints.intake.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("fingerprints.intake.searchPlaceholder")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                    mono
                />
            }
            refresh={intakesRes}
            create={
                <HeaderAction icon={FilePlus2} primary data-fp-intake-create-btn="" onClick={() => setCreateOpen(true)}>
                    {t("fingerprints.intake.create")}
                </HeaderAction>
            }
            tabs={
                <Segmented<IntakeFilter>
                    value={filter}
                    onChange={setFilter}
                    ariaLabel={t("fingerprints.intake.filter.label")}
                    options={[
                        {
                            value: "open",
                            label: t("fingerprints.intake.filter.open"),
                            count: activeCount || undefined,
                        },
                        {
                            value: "pending",
                            label: t("fingerprints.intake.status.pending"),
                            count: counts.pending || undefined,
                        },
                        {
                            value: "authoring",
                            label: t("fingerprints.intake.status.authoring"),
                            count: counts.authoring || undefined,
                        },
                        {
                            value: "installed",
                            label: t("fingerprints.intake.status.installed"),
                            count: counts.installed || undefined,
                        },
                        {
                            value: "rejected",
                            label: t("fingerprints.intake.status.rejected"),
                            count: counts.rejected || undefined,
                        },
                        { value: "all", label: t("common.all"), count: items.length || undefined },
                    ]}
                />
            }
        >
            {intakesRes.error && items.length > 0 ? (
                <InlineError message={intakesRes.error} onRetry={intakesRes.reload} />
            ) : null}

            <DataTable
                columns={[
                    { key: "name", header: t("fingerprints.intake.col.name"), width: 220 },
                    { key: "category", header: t("fingerprints.col.category"), width: 130 },
                    { key: "rationale", header: t("fingerprints.intake.col.rationale") },
                    { key: "status", header: t("fingerprints.intake.col.status"), width: 120 },
                    { key: "source", header: t("fingerprints.intake.col.source"), width: 120 },
                    { key: "updated", header: t("fingerprints.intake.col.updated"), width: 120 },
                    { key: "action", header: t("common.actions"), width: 124, align: "right" },
                ]}
                list={listState}
                empty={
                    hasFilter && items.length > 0 ? (
                        <ListEmpty
                            kind="filtered"
                            query={
                                query.trim() ||
                                (filter === "open"
                                    ? t("fingerprints.intake.filter.open")
                                    : filter === "all"
                                      ? t("common.all")
                                      : t(`fingerprints.intake.status.${filter}`))
                            }
                            onClear={() => {
                                setQuery("");
                                setFilter("all");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={FilePlus2}
                            noun={t("fingerprints.intake.noun")}
                            hint={t("fingerprints.intake.hint")}
                        />
                    )
                }
            >
                {paged.items.map((r) => (
                    <DataRow key={r.id} data-fp-intake-row={r.id}>
                        <TitleCell
                            title={<span className="font-mono text-xs font-medium">{r.name}</span>}
                            onOpen={() => setReviewID(r.id)}
                        />
                        <TableCell>
                            <CategoryTag icon={FingerprintIcon}>{fingerprintCategoryLabel(t, r.category)}</CategoryTag>
                        </TableCell>
                        <TextCell hint={r.rationale}>{r.rationale}</TextCell>
                        <TableCell>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(r.status)}
                                label={t(`fingerprints.intake.status.${r.status}`)}
                            />
                        </TableCell>
                        <TableCell>
                            <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                                {r.source_organization_id > 0 ? (
                                    <Link
                                        href={`/organizations/${r.source_organization_id}`}
                                        className="hover:text-foreground hover:underline"
                                    >
                                        {t("fingerprints.intake.origin.org", { id: r.source_organization_id })}
                                    </Link>
                                ) : (
                                    <SourceTag source="user" name={t("fingerprints.intake.origin.manual")} />
                                )}
                            </div>
                        </TableCell>
                        <TableCell title={formatTimeTZ(r.updated_at)}>
                            <span className="text-xs tabular-nums text-muted-foreground">
                                {formatAgo(t, r.updated_at, now)}
                            </span>
                        </TableCell>
                        <ActionsCell
                            primary={
                                r.status === "pending" || r.status === "authoring"
                                    ? {
                                          label: t("fingerprints.intake.action.review"),
                                          onSelect: () => setReviewID(r.id),
                                      }
                                    : r.status === "installed" &&
                                      r.installed_fingerprint_id > 0 && {
                                          label: t("fingerprints.intake.review.openInstalled"),
                                          href: `/fingerprints/${r.installed_fingerprint_id}`,
                                      }
                            }
                        />
                    </DataRow>
                ))}
            </DataTable>

            {selectedIntake ? (
                <FingerprintIntakeReviewDialog
                    key={selectedIntake.id}
                    intake={selectedIntake}
                    onOpenChange={(open) => {
                        if (!open) setReviewID(null);
                    }}
                    onInstalled={(ruleID) => {
                        setReviewID(null);
                        openRule(ruleID);
                    }}
                    onOpenRule={(ruleID) => {
                        setReviewID(null);
                        openRule(ruleID);
                    }}
                />
            ) : null}

            <CreateFingerprintIntakeDialog open={createOpen} onOpenChange={setCreateOpen} />
        </LedgerLayout>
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

function FingerprintIntakeDetailBlock({ intake, defaultOpen }: { intake: FingerprintIntake; defaultOpen: boolean }) {
    const t = useT();
    const [open, setOpen] = React.useState(defaultOpen);
    React.useEffect(() => {
        setOpen(defaultOpen);
    }, [defaultOpen]);

    return (
        <div className="rounded-lg border border-border bg-muted/15">
            <button
                type="button"
                aria-expanded={open}
                aria-label={t("fingerprints.intake.review.toggleDetails")}
                onClick={() => setOpen((v) => !v)}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-2 text-left text-xs font-medium text-muted-foreground hover:text-foreground"
            >
                <span>{t("fingerprints.intake.review.details")}</span>
                {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
            </button>
            {open ? (
                <div className="flex flex-col gap-3 border-t border-border-subtle px-3 py-3 text-xs">
                    <div>
                        <div className="mb-1 font-medium text-muted-foreground">
                            {t("fingerprints.intake.field.rationale")}
                        </div>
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
                </div>
            ) : null}
        </div>
    );
}

function FingerprintIntakeReviewDialog({
    intake: serverIntake,
    onOpenChange,
    onInstalled,
    onOpenRule,
}: {
    intake: FingerprintIntake;
    onOpenChange: (open: boolean) => void;
    onInstalled: (ruleID: number) => void;
    onOpenRule: (ruleID: number) => void;
}) {
    const t = useT();
    const developer = useDeveloper();
    const now = useNow(1000);
    const overrideID = React.useId();
    const [optimisticIntake, setOptimisticIntake] = React.useState<FingerprintIntake | null>(null);
    const intake =
        optimisticIntake && optimisticIntake.id === serverIntake.id
            ? serverIntake.updated_at >= optimisticIntake.updated_at
                ? serverIntake
                : optimisticIntake
            : serverIntake;

    const [note, setNote] = React.useState("");
    const [busyAction, setBusyAction] = React.useState<"approve" | "reject" | "install" | null>(null);
    const [actionError, setActionError] = React.useState<string | null>(null);

    const authorForm = useFingerprintAuthorForm(
        intake.status === "authoring" && intake.form_session_id > 0 ? intake.form_session_id : null,
    );
    // 审阅服务端返回的最新草稿快照, 安装时按其 sha256 锁定版本
    const snapshotRes = useIntakeSnapshot(
        "fingerprints",
        intake.status === "authoring" ? intake.id : null,
        authorForm.drafts.length,
    );
    const snapshot = snapshotRes.reviewed;
    const draft = snapshot?.draft ?? null;
    const validation = snapshot?.validation ?? null;
    const [allowOverride, setAllowOverride] = React.useState(false);
    const [snapshotChanged, setSnapshotChanged] = React.useState(false);
    const [viewMode, setViewMode] = React.useState<"diff" | "full">("diff");

    const snapshotSHA = snapshotRes.sha256;
    const snapshotExisting = Boolean(validation?.existing);
    React.useEffect(() => {
        if (!snapshotSHA) return;
        setAllowOverride(false);
        setViewMode(snapshotExisting ? "diff" : "full");
    }, [snapshotSHA, snapshotExisting]);

    const diffLines = React.useMemo(() => {
        if (!validation?.existing || !draft || viewMode !== "diff") return [];
        return computeLineDiff(validation.existing.rule_dsl, draft.rule_dsl);
    }, [validation?.existing, draft, viewMode]);

    const form = authorForm.form;
    const isRunning = intake.status === "authoring" && form?.status === "running";
    const handedIn = authorForm.drafts.length > 0;
    const hasDraft = intake.status === "authoring" && Boolean(draft);
    const hasCollision = Boolean(validation?.existing);
    const canInstall = Boolean(
        hasDraft && validation?.valid && !snapshotRes.loading && (!hasCollision || allowOverride),
    );

    const handleApprove = async () => {
        setBusyAction("approve");
        setActionError(null);
        const res = await approveFingerprintIntake(intake.id, note);
        setBusyAction(null);
        if (!res.ok) {
            setActionError(res.message);
            return;
        }
        if (res.data?.intake) {
            setOptimisticIntake(res.data.intake);
        }
        setNote("");
        toast.success(t("fingerprints.intake.review.approvedNotice", { name: intake.name }));
    };

    const handleReject = async () => {
        setBusyAction("reject");
        setActionError(null);
        const res = await rejectFingerprintIntake(intake.id, note);
        setBusyAction(null);
        if (!res.ok) {
            setActionError(res.message);
            return;
        }
        toast.success(t("fingerprints.intake.review.rejectedNotice", { id: intake.id }));
        onOpenChange(false);
    };

    const handleInstall = async () => {
        if (!snapshot) return;
        setBusyAction("install");
        setActionError(null);
        setSnapshotChanged(false);
        const res = await installFingerprintIntake(intake.id, snapshotSHA, allowOverride);
        setBusyAction(null);
        if (!res.ok) {
            // 审阅期间草稿变更时重新拉取快照, 要求复核后再安装
            if (res.key === "intake.snapshotChanged") {
                setSnapshotChanged(true);
                snapshotRes.reload();
                return;
            }
            setActionError(res.message || "Install failed");
            return;
        }
        if (!res.data) {
            setActionError("Install failed");
            return;
        }
        const installed = res.data.fingerprint;
        toast.success(t("fingerprints.intake.review.installedNotice", { name: installed.name }));
        onInstalled(installed.id);
    };

    const elapsed = form
        ? formatSpan(Math.max(0, (form.ended_at ? Date.parse(form.ended_at) : now) - Date.parse(form.created_at)))
        : "";

    return (
        <Dialog open onOpenChange={onOpenChange}>
            <DialogContent size="lg" tall data-fp-intake-review={intake.id} data-fp-intake-status={intake.status}>
                <DialogHeader>
                    <DialogTitle className="font-mono text-sm">{draft?.name ?? intake.name}</DialogTitle>
                    <DialogDescription>{intake.rationale}</DialogDescription>
                    <div className="mt-2 flex flex-wrap items-center gap-1.5">
                        <StatusBadge
                            size="sm"
                            status={statusToVisual(intake.status)}
                            label={t(`fingerprints.intake.status.${intake.status}`)}
                        />
                        <CategoryTag icon={FingerprintIcon}>
                            {fingerprintCategoryLabel(t, draft?.category ?? intake.category)}
                        </CategoryTag>
                        {intake.source_organization_id > 0 ? (
                            <Link
                                href={`/organizations/${intake.source_organization_id}`}
                                onClick={() => onOpenChange(false)}
                                className="text-xs text-muted-foreground hover:text-foreground hover:underline"
                            >
                                {t("fingerprints.intake.origin.org", { id: intake.source_organization_id })}
                            </Link>
                        ) : null}
                        {developer && intake.form_session_id > 0 ? (
                            <Link
                                href={sessionHref(intake.form_session_id)}
                                data-intake-session=""
                                onClick={() => onOpenChange(false)}
                                className="font-mono text-xs text-subtle-foreground hover:text-foreground hover:underline"
                            >
                                {t("fingerprints.intake.review.sessionId", { id: intake.form_session_id })}
                            </Link>
                        ) : null}
                    </div>
                </DialogHeader>

                <DialogBody className="flex flex-col gap-4">
                    {actionError ? <InlineError message={actionError} /> : null}
                    {authorForm.error ? <InlineError message={authorForm.error} onRetry={authorForm.reload} /> : null}
                    {snapshotRes.error ? (
                        <InlineError message={snapshotRes.error} onRetry={snapshotRes.reload} />
                    ) : null}
                    {snapshotChanged ? (
                        <Alert variant="warning" data-intake-snapshot-changed="">
                            <AlertTriangle />
                            <AlertTitle>{t("intake.review.snapshotChangedTitle")}</AlertTitle>
                            <AlertDescription>{t("intake.review.snapshotChangedDesc")}</AlertDescription>
                        </Alert>
                    ) : null}

                    <FingerprintIntakeDetailBlock intake={intake} defaultOpen={!hasDraft} />

                    {intake.status === "pending" ? (
                        <Field label={t("fingerprints.intake.review.note")}>
                            <Textarea
                                rows={3}
                                value={note}
                                onChange={(e) => setNote(e.target.value)}
                                placeholder={t("fingerprints.intake.review.notePlaceholder")}
                            />
                        </Field>
                    ) : null}

                    {intake.status === "authoring" ? (
                        <div className="flex flex-col gap-3">
                            {authorForm.loading && !form ? (
                                <SkeletonLines lines={3} />
                            ) : isRunning ? (
                                <div className="flex items-start justify-between gap-3 rounded-lg border border-border bg-muted/20 px-4 py-3">
                                    <div className="flex items-start gap-3">
                                        <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
                                            <LiveEye size={16} />
                                        </span>
                                        <div className="flex flex-col gap-0.5">
                                            <span className="text-sm font-medium text-live">
                                                {t("fingerprints.intake.review.authoringTitle")}
                                            </span>
                                            <span className="text-xs text-muted-foreground">
                                                {t("fingerprints.intake.review.authoringSub", { elapsed })}
                                            </span>
                                        </div>
                                    </div>
                                    <Button
                                        type="button"
                                        size="xs"
                                        variant="outline"
                                        onClick={() => void authorForm.stop()}
                                    >
                                        <CircleStop className="size-3.5" />
                                        {t("fingerprints.intake.review.stopAuthor")}
                                    </Button>
                                </div>
                            ) : !handedIn ? (
                                <div className="flex flex-col gap-3 rounded-lg border border-border bg-muted/20 px-4 py-3">
                                    <div className="flex items-start gap-3">
                                        <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
                                            {form?.status === "failed" ? (
                                                <StillEye size={16} className="text-danger" />
                                            ) : (
                                                <ClosedEye className="size-4" />
                                            )}
                                        </span>
                                        <div className="flex flex-col gap-0.5">
                                            <span className="text-sm font-medium text-foreground">
                                                {form?.status === "failed"
                                                    ? t("fingerprints.intake.review.failedTitle")
                                                    : t("fingerprints.intake.review.stoppedTitle")}
                                            </span>
                                            {form?.error ? (
                                                <span className="text-xs text-danger select-text">{form.error}</span>
                                            ) : null}
                                        </div>
                                    </div>
                                    <Field label={t("fingerprints.intake.review.note")}>
                                        <Textarea
                                            rows={2}
                                            value={note}
                                            onChange={(e) => setNote(e.target.value)}
                                            placeholder={t("fingerprints.intake.review.notePlaceholder")}
                                        />
                                    </Field>
                                </div>
                            ) : null}

                            {draft ? (
                                <div className="flex flex-col gap-3">
                                    {draft.description ? (
                                        <p className="text-xs leading-relaxed text-foreground">{draft.description}</p>
                                    ) : null}

                                    {draft.notes ? (
                                        <div className="rounded-md border border-border bg-muted/20 px-3 py-2 text-xs">
                                            <div className="mb-1 font-medium text-muted-foreground">
                                                {t("fingerprints.intake.review.authorNotes")}
                                            </div>
                                            <p className="whitespace-pre-wrap text-foreground">{draft.notes}</p>
                                        </div>
                                    ) : null}

                                    {snapshot?.error ? <InlineError message={snapshot.error} /> : null}

                                    {validation ? (
                                        <div className="flex flex-wrap items-center gap-1.5">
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
                                        </div>
                                    ) : null}

                                    {validation?.warnings && validation.warnings.length > 0 ? (
                                        <Alert variant="warning">
                                            <AlertTriangle />
                                            <AlertTitle>
                                                {t("fingerprints.intake.review.warningsTitle", {
                                                    count: validation.warnings.length,
                                                })}
                                            </AlertTitle>
                                            <AlertDescription>
                                                <ul className="flex flex-col gap-0.5 text-xs">
                                                    {validation.warnings.map((w) => (
                                                        <li key={`${w.code}-${w.message}`}>
                                                            <code className="font-mono text-foreground">{w.code}</code>:{" "}
                                                            {w.message}
                                                        </li>
                                                    ))}
                                                </ul>
                                            </AlertDescription>
                                        </Alert>
                                    ) : null}

                                    {validation?.existing ? (
                                        <div
                                            data-fp-intake-collision=""
                                            className="flex flex-col gap-3 rounded-lg border border-warning/50 bg-warning/5 px-3.5 py-3"
                                        >
                                            <div className="flex flex-wrap items-center gap-2 text-xs">
                                                <AlertTriangle className="size-4 shrink-0 text-warning" />
                                                <span className="font-medium text-foreground">
                                                    {t("fingerprints.intake.review.collisionTitle")}
                                                </span>
                                            </div>
                                            <p className="text-xs leading-relaxed text-muted-foreground">
                                                {t("fingerprints.intake.review.collisionDesc", {
                                                    name: validation.existing.name,
                                                    key: validation.existing.key,
                                                })}
                                            </p>
                                            <div className="flex items-center gap-2 text-xs text-foreground">
                                                <Checkbox
                                                    id={overrideID}
                                                    data-fp-intake-override=""
                                                    checked={allowOverride}
                                                    onCheckedChange={(v) => setAllowOverride(v === true)}
                                                />
                                                <label htmlFor={overrideID} className="cursor-pointer">
                                                    {t("fingerprints.intake.review.allowOverride", {
                                                        name: validation.existing.name,
                                                    })}
                                                </label>
                                            </div>
                                        </div>
                                    ) : null}

                                    <div className="flex flex-col overflow-hidden rounded-lg border border-border">
                                        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/30 px-2.5 py-1.5">
                                            <span className="font-mono text-xs font-medium text-foreground">
                                                {t("fingerprints.detail.dsl")}
                                            </span>
                                            <div className="flex items-center gap-2">
                                                {validation?.existing ? (
                                                    <Segmented<"diff" | "full">
                                                        value={viewMode}
                                                        onChange={setViewMode}
                                                        ariaLabel={t("fingerprints.intake.review.diffMode")}
                                                        options={[
                                                            {
                                                                value: "diff",
                                                                label: t("fingerprints.intake.review.modeDiff"),
                                                                icon: GitCompare,
                                                            },
                                                            {
                                                                value: "full",
                                                                label: t("fingerprints.intake.review.modeFull"),
                                                            },
                                                        ]}
                                                    />
                                                ) : null}
                                                <CopyButton value={draft.rule_dsl} />
                                            </div>
                                        </div>
                                        {validation?.existing && viewMode === "diff" ? (
                                            diffLines.length === 0 ? (
                                                <div className="px-3 py-4 text-xs text-muted-foreground">
                                                    {t("fingerprints.intake.review.noChanges")}
                                                </div>
                                            ) : (
                                                <HighlightedDiffBlock
                                                    before={validation.existing.rule_dsl}
                                                    after={draft.rule_dsl}
                                                    diffLines={diffLines}
                                                    file="rule.js"
                                                    className="max-h-60 overflow-y-auto"
                                                />
                                            )
                                        ) : (
                                            <HighlightedCodeBlock
                                                value={draft.rule_dsl}
                                                lang="js"
                                                className="max-h-60 overflow-y-auto"
                                            />
                                        )}
                                    </div>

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
                                                            <span className="shrink-0 font-mono text-foreground">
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
                                                                    className="min-w-0 truncate text-muted-foreground"
                                                                    title={row.http_title}
                                                                >
                                                                    {row.http_title}
                                                                </span>
                                                            ) : null}
                                                        </li>
                                                    );
                                                })}
                                            </ul>
                                        </div>
                                    ) : null}
                                </div>
                            ) : handedIn && snapshotRes.loading ? (
                                <SkeletonLines lines={3} />
                            ) : null}
                        </div>
                    ) : null}

                    {intake.status === "installed" ? (
                        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/20 px-3.5 py-2.5 text-xs">
                            <span className="text-muted-foreground">
                                {t("fingerprints.intake.review.installedInfo")}
                            </span>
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
                        </div>
                    ) : null}
                    {intake.status === "rejected" ? (
                        <div className="flex flex-col gap-1 rounded-lg border border-border bg-muted/20 px-3.5 py-2.5 text-xs">
                            <span className="text-muted-foreground">
                                {t("fingerprints.intake.review.rejectedInfo")}
                            </span>
                            {intake.decision_note ? <p className="text-foreground">{intake.decision_note}</p> : null}
                        </div>
                    ) : null}
                </DialogBody>

                <DialogFooter hint={null}>
                    {intake.status === "pending" ? (
                        <>
                            <Button
                                type="button"
                                variant="ghost"
                                data-fp-intake-reject=""
                                busy={busyAction === "reject"}
                                disabled={busyAction !== null}
                                onClick={() => void handleReject()}
                            >
                                <X className="size-3.5" />
                                {t("fingerprints.intake.review.reject")}
                            </Button>
                            <Button
                                type="button"
                                data-fp-intake-approve=""
                                busy={busyAction === "approve"}
                                disabled={busyAction !== null}
                                onClick={() => void handleApprove()}
                            >
                                <Check className="size-3.5" />
                                {t("fingerprints.intake.review.approve")}
                            </Button>
                        </>
                    ) : intake.status === "authoring" ? (
                        <>
                            <Button
                                type="button"
                                variant="ghost"
                                data-fp-intake-reject=""
                                busy={busyAction === "reject"}
                                disabled={busyAction !== null}
                                onClick={() => void handleReject()}
                            >
                                <X className="size-3.5" />
                                {t("fingerprints.intake.review.discardReject")}
                            </Button>
                            {!isRunning ? (
                                <Button
                                    type="button"
                                    variant="outline"
                                    busy={busyAction === "approve"}
                                    disabled={busyAction !== null}
                                    onClick={() => void handleApprove()}
                                >
                                    <RotateCcw className="size-3.5" />
                                    {t("fingerprints.intake.review.reauthor")}
                                </Button>
                            ) : null}
                            {hasDraft ? (
                                <Button
                                    type="button"
                                    data-fp-intake-install=""
                                    busy={busyAction === "install"}
                                    disabled={!canInstall || busyAction !== null}
                                    onClick={() => void handleInstall()}
                                >
                                    <Check className="size-3.5" />
                                    {t("fingerprints.intake.review.install")}
                                </Button>
                            ) : null}
                        </>
                    ) : (
                        <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                            {t("common.close")}
                        </Button>
                    )}
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}
