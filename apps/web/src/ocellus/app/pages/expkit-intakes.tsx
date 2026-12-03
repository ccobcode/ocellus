import {
    CodeFrame,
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
    SeverityBadge,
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
    GitCompare,
    RotateCcw,
    Tag,
    X,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { FileIcon } from "@/components/file-icon";
import { useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import { Link, useRouter } from "@/navigation";
import { findingCategoryLabel } from "@/ocellus/app/pages/findings";
import { computeLineDiff, HighlightedCodeBlock, HighlightedDiffBlock } from "@/ocellus/components/code-view";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { useSectionTabs } from "@/ocellus/app/section-tabs";
import { AssetMatchTag, DraftDigestTag, ExecutableTag, StatusBadge, statusToVisual } from "@/ocellus/components/status";
import {
    approveExpkitIntake,
    installExpkitIntake,
    type ExpkitIntake,
    type ExpkitIntakeStatus,
    createExpkitIntake,
    rejectExpkitIntake,
    useIntakeSnapshot,
    useExpkitIntakes,
    useExpkitAuthorForm,
} from "@/ocellus/lib/client";
import { useDeveloper } from "@/window";

type IntakeFilter = "open" | ExpkitIntakeStatus | "all";

export function ExpkitIntakesPage() {
    const t = useT();
    const sections = useSectionTabs("expkit-intakes");
    const router = useRouter();
    const now = useNow(30_000);
    const intakesRes = useExpkitIntakes();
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
            return [r.expkit_rule_id, r.title, r.vulnerability, r.rationale, r.fingerprint_hint, `#${r.id}`]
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
    const openRule = (ruleID: string) => router.push(`/expkit/${encodeURIComponent(ruleID)}`);

    return (
        <LedgerLayout
            data-expkit-view="intakes"
            leading={<MobileNavButton />}
            title={t("expkit.intake.title")}
            description={t("expkit.intake.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("expkit.intake.searchPlaceholder")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                    mono
                />
            }
            refresh={intakesRes}
            create={
                <HeaderAction icon={FilePlus2} primary data-intake-create-btn="" onClick={() => setCreateOpen(true)}>
                    {t("expkit.intake.create")}
                </HeaderAction>
            }
            tabs={
                <Segmented<IntakeFilter>
                    value={filter}
                    onChange={setFilter}
                    ariaLabel={t("expkit.intake.filter.label")}
                    options={[
                        {
                            value: "open",
                            label: t("expkit.intake.filter.open"),
                            count: activeCount || undefined,
                        },
                        {
                            value: "pending",
                            label: t("expkit.intake.status.pending"),
                            count: counts.pending || undefined,
                        },
                        {
                            value: "authoring",
                            label: t("expkit.intake.status.authoring"),
                            count: counts.authoring || undefined,
                        },
                        {
                            value: "installed",
                            label: t("expkit.intake.status.installed"),
                            count: counts.installed || undefined,
                        },
                        {
                            value: "rejected",
                            label: t("expkit.intake.status.rejected"),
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
                    { key: "expkit_rule_id", header: t("expkit.intake.col.ruleId"), width: 220 },
                    { key: "title", header: t("expkit.intake.col.title") },
                    { key: "status", header: t("expkit.intake.col.status"), width: 120 },
                    { key: "source", header: t("expkit.intake.col.source"), width: 120 },
                    { key: "finding", header: t("expkit.intake.col.finding"), width: 110 },
                    { key: "updated", header: t("expkit.intake.col.updated"), width: 120 },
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
                                    ? t("expkit.intake.filter.open")
                                    : filter === "all"
                                      ? t("common.all")
                                      : t(`expkit.intake.status.${filter}`))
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
                            noun={t("expkit.intake.noun")}
                            hint={t("expkit.intake.hint")}
                        />
                    )
                }
            >
                {paged.items.map((r) => (
                    <DataRow key={r.id} data-intake-row={r.id}>
                        <TitleCell
                            title={<span className="font-mono text-xs font-medium">{r.expkit_rule_id}</span>}
                            hint={`#${r.id}`}
                            onOpen={() => setReviewID(r.id)}
                        />
                        <TextCell hint={r.vulnerability}>{r.title}</TextCell>
                        <TableCell>
                            <StatusBadge
                                size="sm"
                                status={statusToVisual(r.status)}
                                label={t(`expkit.intake.status.${r.status}`)}
                            />
                        </TableCell>
                        <TableCell>
                            <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                                {r.source_organization_id > 0 ? (
                                    <Link
                                        href={`/organizations/${r.source_organization_id}`}
                                        className="hover:text-foreground hover:underline"
                                    >
                                        {t("expkit.intake.origin.org", { id: r.source_organization_id })}
                                    </Link>
                                ) : (
                                    <SourceTag source="user" name={t("expkit.intake.origin.manual")} />
                                )}
                            </div>
                        </TableCell>
                        <TableCell>
                            {r.source_finding_id > 0 ? (
                                <Link
                                    href={`/findings/${r.source_finding_id}`}
                                    className="font-mono text-xs text-muted-foreground hover:text-foreground hover:underline"
                                >
                                    {t("expkit.intake.origin.finding", { id: r.source_finding_id })}
                                </Link>
                            ) : (
                                <span className="text-xs text-muted-foreground">-</span>
                            )}
                        </TableCell>
                        <TableCell title={formatTimeTZ(r.updated_at)}>
                            <span className="text-xs tabular-nums text-muted-foreground">
                                {formatAgo(t, r.updated_at, now)}
                            </span>
                        </TableCell>
                        <ActionsCell
                            primary={
                                r.status === "pending" || r.status === "authoring"
                                    ? { label: t("expkit.intake.action.review"), onSelect: () => setReviewID(r.id) }
                                    : r.status === "installed" && {
                                          label: t("expkit.intake.review.openInstalled"),
                                          href: `/expkit/${encodeURIComponent(r.expkit_rule_id)}`,
                                      }
                            }
                        />
                    </DataRow>
                ))}
            </DataTable>

            {selectedIntake ? (
                <ExpkitIntakeReviewDialog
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

            <CreateExpkitIntakeDialog open={createOpen} onOpenChange={setCreateOpen} />
        </LedgerLayout>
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

function IntakeDetailBlock({ intake, defaultOpen }: { intake: ExpkitIntake; defaultOpen: boolean }) {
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
                aria-label={t("expkit.intake.review.toggleDetails")}
                onClick={() => setOpen((v) => !v)}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-2 text-left text-xs font-medium text-muted-foreground hover:text-foreground"
            >
                <span>{t("expkit.intake.review.details")}</span>
                {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
            </button>
            {open ? (
                <div className="flex flex-col gap-3 border-t border-border-subtle px-3 py-3 text-xs">
                    <div>
                        <div className="mb-1 font-medium text-muted-foreground">
                            {t("expkit.intake.field.vulnerability")}
                        </div>
                        <p className="whitespace-pre-wrap leading-relaxed text-foreground">{intake.vulnerability}</p>
                    </div>
                    {intake.rationale ? (
                        <div>
                            <div className="mb-1 font-medium text-muted-foreground">
                                {t("expkit.intake.field.rationale")}
                            </div>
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
                            <div className="mb-1 font-medium text-muted-foreground">
                                {t("expkit.intake.field.targetHint")}
                            </div>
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
                </div>
            ) : null}
        </div>
    );
}

function ExpkitIntakeReviewDialog({
    intake: serverIntake,
    onOpenChange,
    onInstalled,
    onOpenRule,
}: {
    intake: ExpkitIntake;
    onOpenChange: (open: boolean) => void;
    onInstalled: (ruleID: string) => void;
    onOpenRule: (ruleID: string) => void;
}) {
    const t = useT();
    const developer = useDeveloper();
    const now = useNow(1000);
    const overrideID = React.useId();
    const [optimisticIntake, setOptimisticIntake] = React.useState<ExpkitIntake | null>(null);
    const intake =
        optimisticIntake && optimisticIntake.id === serverIntake.id
            ? serverIntake.updated_at >= optimisticIntake.updated_at
                ? serverIntake
                : optimisticIntake
            : serverIntake;

    const [note, setNote] = React.useState("");
    const [busyAction, setBusyAction] = React.useState<"approve" | "reject" | "install" | null>(null);
    const [actionError, setActionError] = React.useState<string | null>(null);

    const authorForm = useExpkitAuthorForm(
        intake.status === "authoring" && intake.form_session_id > 0 ? intake.form_session_id : null,
    );
    // 审阅服务端返回的最新草稿快照, 安装时按其 sha256 锁定版本
    const snapshotRes = useIntakeSnapshot(
        "expkit",
        intake.status === "authoring" ? intake.id : null,
        authorForm.drafts.length,
    );
    const snapshot = snapshotRes.reviewed;
    const draft = snapshot?.draft ?? null;
    const validation = snapshot?.validation ?? null;
    const [allowOverride, setAllowOverride] = React.useState(false);
    const [snapshotChanged, setSnapshotChanged] = React.useState(false);
    const [selectedFile, setSelectedFile] = React.useState("profile.yaml");
    const [viewMode, setViewMode] = React.useState<"diff" | "full">("diff");

    const snapshotSHA = snapshotRes.sha256;
    const snapshotExisting = Boolean(validation?.existing);
    React.useEffect(() => {
        if (!snapshotSHA) return;
        setAllowOverride(false);
        setSelectedFile("profile.yaml");
        setViewMode(snapshotExisting ? "diff" : "full");
    }, [snapshotSHA, snapshotExisting]);

    const fileTabs = React.useMemo(() => {
        if (!draft) return [] as string[];
        const names = new Set<string>(["profile.yaml"]);
        for (const f of draft.files) names.add(f.path);
        if (validation?.existing) {
            for (const f of validation.existing.files) names.add(f.path);
        }
        return ["profile.yaml", ...[...names].filter((n) => n !== "profile.yaml").sort()];
    }, [draft, validation?.existing]);

    const currentDraftContent = !draft
        ? null
        : selectedFile === "profile.yaml"
          ? draft.profile_yaml
          : (draft.files.find((f) => f.path === selectedFile)?.content ?? null);
    const currentDraftExec =
        selectedFile !== "profile.yaml" && Boolean(draft?.files.find((f) => f.path === selectedFile)?.executable);
    const currentExistingContent = !validation?.existing
        ? null
        : selectedFile === "profile.yaml"
          ? validation.existing.profile_yaml
          : (validation.existing.files.find((f) => f.path === selectedFile)?.content ?? null);

    const diffLines = React.useMemo(() => {
        if (!validation?.existing || viewMode !== "diff") return [];
        return computeLineDiff(currentExistingContent ?? "", currentDraftContent ?? "");
    }, [validation?.existing, viewMode, currentExistingContent, currentDraftContent]);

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
        const res = await approveExpkitIntake(intake.id, note);
        setBusyAction(null);
        if (!res.ok) {
            setActionError(res.message);
            return;
        }
        if (res.data?.intake) {
            setOptimisticIntake(res.data.intake);
        }
        setNote("");
        toast.success(t("expkit.intake.review.approvedNotice", { ruleId: intake.expkit_rule_id }));
    };

    const handleReject = async () => {
        setBusyAction("reject");
        setActionError(null);
        const res = await rejectExpkitIntake(intake.id, note);
        setBusyAction(null);
        if (!res.ok) {
            setActionError(res.message);
            return;
        }
        toast.success(t("expkit.intake.review.rejectedNotice", { id: intake.id }));
        onOpenChange(false);
    };

    const handleInstall = async () => {
        if (!snapshot) return;
        setBusyAction("install");
        setActionError(null);
        setSnapshotChanged(false);
        const res = await installExpkitIntake(intake.id, snapshotSHA, allowOverride);
        setBusyAction(null);
        if (!res.ok) {
            // 审阅期间草稿变更时重新拉取快照, 要求复核后再安装
            if (res.key === "intake.snapshotChanged") {
                setSnapshotChanged(true);
                snapshotRes.reload();
                return;
            }
            setActionError(res.message);
            return;
        }
        const installedID = res.data?.detail.id ?? snapshot.draft.id;
        toast.success(t("expkit.intake.review.installedNotice", { ruleId: installedID }));
        onInstalled(installedID);
    };

    const elapsed = form
        ? formatSpan(Math.max(0, (form.ended_at ? Date.parse(form.ended_at) : now) - Date.parse(form.created_at)))
        : "";

    return (
        <Dialog open onOpenChange={onOpenChange}>
            <DialogContent size="lg" tall data-intake-review={intake.id} data-intake-status={intake.status}>
                <DialogHeader>
                    <DialogTitle className="font-mono text-sm">{draft?.id ?? intake.expkit_rule_id}</DialogTitle>
                    <DialogDescription>{intake.title}</DialogDescription>
                    <div className="mt-2 flex flex-wrap items-center gap-1.5">
                        <StatusBadge
                            size="sm"
                            status={statusToVisual(intake.status)}
                            label={t(`expkit.intake.status.${intake.status}`)}
                        />
                        {intake.source_organization_id > 0 ? (
                            <Link
                                href={`/organizations/${intake.source_organization_id}`}
                                onClick={() => onOpenChange(false)}
                                className="text-xs text-muted-foreground hover:text-foreground hover:underline"
                            >
                                {t("expkit.intake.origin.org", { id: intake.source_organization_id })}
                            </Link>
                        ) : null}
                        {intake.source_finding_id > 0 ? (
                            <Link
                                href={`/findings/${intake.source_finding_id}`}
                                onClick={() => onOpenChange(false)}
                                className="font-mono text-xs text-muted-foreground hover:text-foreground hover:underline"
                            >
                                {t("expkit.intake.origin.finding", { id: intake.source_finding_id })}
                            </Link>
                        ) : null}
                        {developer && intake.form_session_id > 0 ? (
                            <Link
                                href={sessionHref(intake.form_session_id)}
                                data-intake-session=""
                                onClick={() => onOpenChange(false)}
                                className="font-mono text-xs text-subtle-foreground hover:text-foreground hover:underline"
                            >
                                {t("expkit.intake.review.sessionId", { id: intake.form_session_id })}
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

                    <IntakeDetailBlock intake={intake} defaultOpen={!hasDraft} />

                    {intake.status === "pending" ? (
                        <Field label={t("expkit.intake.review.note")}>
                            <Textarea
                                rows={3}
                                value={note}
                                onChange={(e) => setNote(e.target.value)}
                                placeholder={t("expkit.intake.review.notePlaceholder")}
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
                                                {t("expkit.intake.review.authoringTitle")}
                                            </span>
                                            <span className="text-xs text-muted-foreground">
                                                {t("expkit.intake.review.authoringSub", { elapsed })}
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
                                        {t("expkit.intake.review.stopAuthor")}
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
                                                    ? t("expkit.intake.review.failedTitle")
                                                    : t("expkit.intake.review.stoppedTitle")}
                                            </span>
                                            {form?.error ? (
                                                <span className="text-xs text-danger select-text">{form.error}</span>
                                            ) : null}
                                        </div>
                                    </div>
                                    <Field label={t("expkit.intake.review.note")}>
                                        <Textarea
                                            rows={2}
                                            value={note}
                                            onChange={(e) => setNote(e.target.value)}
                                            placeholder={t("expkit.intake.review.notePlaceholder")}
                                        />
                                    </Field>
                                </div>
                            ) : null}

                            {draft ? (
                                <div className="flex flex-col gap-3">
                                    {draft.notes ? (
                                        <div className="rounded-md border border-border bg-muted/20 px-3 py-2 text-xs">
                                            <div className="mb-1 font-medium text-muted-foreground">
                                                {t("expkit.intake.review.authorNotes")}
                                            </div>
                                            <p className="whitespace-pre-wrap text-foreground">{draft.notes}</p>
                                        </div>
                                    ) : null}

                                    {snapshot?.error ? <InlineError message={snapshot.error} /> : null}

                                    {validation ? (
                                        <div className="flex flex-wrap items-center gap-1.5">
                                            {validation.entry.severity ? (
                                                <SeverityBadge size="sm" severity={validation.entry.severity} />
                                            ) : null}
                                            {validation.entry.category ? (
                                                <CategoryTag icon={Tag}>
                                                    {findingCategoryLabel(t, validation.entry.category)}
                                                </CategoryTag>
                                            ) : null}
                                            <DraftDigestTag sha256={validation.content_sha256} />
                                            {validation.matched_assets !== undefined ? (
                                                <AssetMatchTag
                                                    label={t("expkit.intake.review.matchedAssets", {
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
                                                {t("expkit.intake.review.warningsTitle", {
                                                    count: validation.warnings.length,
                                                })}
                                            </AlertTitle>
                                            <AlertDescription>
                                                <ul className="flex flex-col gap-0.5 text-xs">
                                                    {validation.warnings.map((w, i) => (
                                                        <li key={`${w.code}-${w.path ?? i}`}>
                                                            <code className="font-mono text-foreground">{w.code}</code>
                                                            {w.path ? (
                                                                <span className="font-mono text-muted-foreground">
                                                                    {" "}
                                                                    ({w.path})
                                                                </span>
                                                            ) : null}
                                                            : {w.message}
                                                        </li>
                                                    ))}
                                                </ul>
                                            </AlertDescription>
                                        </Alert>
                                    ) : null}

                                    {validation?.existing ? (
                                        <div
                                            data-intake-collision=""
                                            className="flex flex-col gap-3 rounded-lg border border-warning/50 bg-warning/5 px-3.5 py-3"
                                        >
                                            <div className="flex flex-wrap items-center gap-2 text-xs">
                                                <AlertTriangle className="size-4 shrink-0 text-warning" />
                                                <span className="font-medium text-foreground">
                                                    {t("expkit.intake.review.collisionTitle")}
                                                </span>
                                                <SourceTag source={validation.existing.builtin ? "builtin" : "user"} />
                                            </div>
                                            <p className="text-xs leading-relaxed text-muted-foreground">
                                                {validation.existing.builtin
                                                    ? t("expkit.intake.review.collisionBuiltin", {
                                                          id: validation.existing.id,
                                                      })
                                                    : t("expkit.intake.review.collisionUser", {
                                                          id: validation.existing.id,
                                                      })}
                                            </p>
                                            <div className="flex items-center gap-2 text-xs text-foreground">
                                                <Checkbox
                                                    id={overrideID}
                                                    data-intake-override=""
                                                    checked={allowOverride}
                                                    onCheckedChange={(v) => setAllowOverride(v === true)}
                                                />
                                                <label htmlFor={overrideID} className="cursor-pointer">
                                                    {t("expkit.intake.review.allowOverride", {
                                                        id: validation.existing.id,
                                                    })}
                                                </label>
                                            </div>
                                        </div>
                                    ) : null}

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
                                                {validation?.existing ? (
                                                    <Segmented<"diff" | "full">
                                                        value={viewMode}
                                                        onChange={setViewMode}
                                                        ariaLabel={t("expkit.intake.review.diffMode")}
                                                        options={[
                                                            {
                                                                value: "diff",
                                                                label: t("expkit.intake.review.modeDiff"),
                                                                icon: GitCompare,
                                                            },
                                                            {
                                                                value: "full",
                                                                label: t("expkit.intake.review.modeFull"),
                                                            },
                                                        ]}
                                                    />
                                                ) : null}
                                                {currentDraftContent !== null ? (
                                                    <CopyButton value={currentDraftContent} />
                                                ) : null}
                                            </>
                                        }
                                    >
                                        {validation?.existing && viewMode === "diff" ? (
                                            currentDraftContent === null ? (
                                                <div className="px-3 py-4 text-xs text-muted-foreground">
                                                    {t("expkit.intake.review.fileRemoved")}
                                                </div>
                                            ) : diffLines.length === 0 ? (
                                                <div className="px-3 py-4 text-xs text-muted-foreground">
                                                    {t("expkit.intake.review.noChanges")}
                                                </div>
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
                                            <div className="px-3 py-4 text-xs text-muted-foreground">
                                                {t("expkit.intake.review.fileRemoved")}
                                            </div>
                                        ) : (
                                            <HighlightedCodeBlock
                                                value={currentDraftContent}
                                                file={selectedFile}
                                                className="max-h-80 overflow-y-auto"
                                            />
                                        )}
                                    </CodeFrame>
                                </div>
                            ) : handedIn && snapshotRes.loading ? (
                                <SkeletonLines lines={3} />
                            ) : null}
                        </div>
                    ) : null}

                    {intake.status === "installed" ? (
                        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/20 px-3.5 py-2.5 text-xs">
                            <span className="flex min-w-0 items-center gap-2 text-muted-foreground">
                                {t("expkit.intake.review.installedInfo")}
                                {intake.installed_sha256 ? <DraftDigestTag sha256={intake.installed_sha256} /> : null}
                            </span>
                            <Button
                                type="button"
                                size="xs"
                                variant="outline"
                                onClick={() => onOpenRule(intake.expkit_rule_id)}
                            >
                                {t("expkit.intake.review.openInstalled")}
                            </Button>
                        </div>
                    ) : null}
                    {intake.status === "rejected" ? (
                        <div className="flex flex-col gap-1 rounded-lg border border-border bg-muted/20 px-3.5 py-2.5 text-xs">
                            <span className="text-muted-foreground">{t("expkit.intake.review.rejectedInfo")}</span>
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
                                data-intake-reject=""
                                busy={busyAction === "reject"}
                                disabled={busyAction !== null}
                                onClick={() => void handleReject()}
                            >
                                <X className="size-3.5" />
                                {t("expkit.intake.review.reject")}
                            </Button>
                            <Button
                                type="button"
                                data-intake-approve=""
                                busy={busyAction === "approve"}
                                disabled={busyAction !== null}
                                onClick={() => void handleApprove()}
                            >
                                <Check className="size-3.5" />
                                {t("expkit.intake.review.approve")}
                            </Button>
                        </>
                    ) : intake.status === "authoring" ? (
                        <>
                            <Button
                                type="button"
                                variant="ghost"
                                data-intake-reject=""
                                busy={busyAction === "reject"}
                                disabled={busyAction !== null}
                                onClick={() => void handleReject()}
                            >
                                <X className="size-3.5" />
                                {t("expkit.intake.review.discardReject")}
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
                                    {t("expkit.intake.review.reauthor")}
                                </Button>
                            ) : null}
                            {hasDraft ? (
                                <Button
                                    type="button"
                                    data-intake-install=""
                                    busy={busyAction === "install"}
                                    disabled={!canInstall || busyAction !== null}
                                    onClick={() => void handleInstall()}
                                >
                                    <Check className="size-3.5" />
                                    {t("expkit.intake.review.install")}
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
