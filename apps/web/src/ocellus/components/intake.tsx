// 指纹与 Expkit 录入页的共用骨架：台账、审阅对话框及其状态。两页只在词条前缀、数据接口、表格列和草稿内容上不同。
import {
    ActionsCell,
    Alert,
    AlertDescription,
    AlertTitle,
    Button,
    Checkbox,
    ClosedEye,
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
    formatSpan,
    HeaderAction,
    InlineError,
    LedgerLayout,
    LiveEye,
    Segmented,
    SkeletonLines,
    SourceTag,
    StillEye,
    TableCell,
    Textarea,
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
    X,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { SessionName, WorkspaceName } from "@/agent";
import { useT } from "@/i18n";
import { sessionHref } from "@/lib/console";
import type { Outcome, useList } from "@/lib/use-list";
import { Link, useSearchParam, useSearchQuery } from "@/navigation";
import { IntakeEmpty } from "@/ocellus/components/intake-empty";
import { StatusBadge, statusToVisual } from "@/ocellus/components/status";
import {
    type ExpkitIntake,
    type FingerprintIntake,
    type IntakeScope,
    type useExpkitAuthorForm,
    useIntakeSnapshot,
} from "@/ocellus/lib/client";
import { useDeveloper, usePageTitle } from "@/window";

/** 录入的种类：词条前缀、接口路径与页面标记都由它决定。 */
type IntakeKind = "expkit" | "fingerprints";

// 浏览器检查按这两个前缀定位元素
const MARK: Record<IntakeKind, string> = { expkit: "data-intake", fingerprints: "data-fp-intake" };

type IntakeRecord = Pick<
    ExpkitIntake & FingerprintIntake,
    "id" | "status" | "form_session_id" | "updated_at" | "source_organization_id" | "decision_note"
>;

/** 录入台账：搜索、状态分栏、列表、审阅与新建。 */
export function IntakeLedger<R extends IntakeRecord>({
    kind,
    useIntakes,
    useCounts,
    useIntake,
    columns,
    row,
    review,
    create,
}: {
    kind: IntakeKind;
    useIntakes: (scope: IntakeScope, query: string) => ReturnType<typeof useList<R>>;
    useCounts: (query: string) => Record<R["status"], number> | null | undefined;
    useIntake: (id: number | null) => R | null | undefined;
    columns: React.ComponentProps<typeof DataTable>["columns"];
    row: (intake: R, onReview: () => void) => React.ReactNode;
    review: (intake: R, onClose: () => void) => React.ReactNode;
    create: (open: boolean, onOpenChange: (open: boolean) => void) => React.ReactNode;
}) {
    const t = useT();
    // 面包屑只写“录入”，窗口标题写明是哪一种
    usePageTitle(t(`${kind}.intake.title`));
    const { draft, setDraft, query, setQuery } = useSearchQuery();
    const [filter, setFilter] = useSearchParam<IntakeScope>("scope", "open");
    const [reviewing, setReviewing] = React.useState<R | null>(null);
    const [createOpen, setCreateOpen] = React.useState(false);

    const list = useIntakes(filter, query.trim());
    const counts: Record<IntakeRecord["status"], number> | null | undefined = useCounts(query.trim());
    const total = counts ? counts.pending + counts.authoring + counts.installed + counts.rejected : undefined;
    const openCount = counts ? counts.pending + counts.authoring : undefined;

    // 审阅中的录入以编号读取最新状态，批准或驳回后不随列表翻页或筛选而消失。
    const latest = useIntake(reviewing?.id ?? null);
    const selected = reviewing && latest?.id === reviewing.id ? latest : reviewing;

    return (
        <LedgerLayout
            {...{ [`data-${kind}-view`]: "intakes" }}
            title={t(`${kind}.intake.title`)}
            description={t(`${kind}.intake.subtitle`)}
            search={
                <FilterBar
                    placeholder={t(`${kind}.intake.searchPlaceholder`)}
                    draft={draft}
                    onDraftChange={setDraft}
                    onSearch={setQuery}
                    mono
                />
            }
            refresh={list}
            create={
                <HeaderAction
                    icon={FilePlus2}
                    primary
                    {...{ [`${MARK[kind]}-create-btn`]: "" }}
                    onClick={() => setCreateOpen(true)}
                >
                    {t(`${kind}.intake.create`)}
                </HeaderAction>
            }
            tabs={
                <Segmented<IntakeScope>
                    value={filter}
                    onChange={setFilter}
                    ariaLabel={t(`${kind}.intake.filter.label`)}
                    options={[
                        { value: "open", label: t(`${kind}.intake.filter.open`), count: openCount || undefined },
                        ...(["pending", "authoring", "installed", "rejected"] as const).map((status) => ({
                            value: status,
                            label: t(`${kind}.intake.status.${status}`),
                            count: counts?.[status] || undefined,
                        })),
                        { value: "all", label: t("common.all"), count: total || undefined },
                    ]}
                />
            }
        >
            {list.error && list.items.length > 0 ? <InlineError message={list.error} onRetry={list.reload} /> : null}

            <DataTable
                columns={columns}
                list={list}
                empty={
                    <IntakeEmpty
                        total={total ?? 0}
                        open={filter === "open"}
                        query={query}
                        filterLabel={
                            filter === "open"
                                ? t(`${kind}.intake.filter.open`)
                                : filter === "all"
                                  ? t("common.all")
                                  : t(`${kind}.intake.status.${filter}`)
                        }
                        noun={t(`${kind}.intake.noun`)}
                        hint={t(`${kind}.intake.hint`)}
                        onShowAll={() => {
                            setDraft("");
                            setQuery("");
                            setFilter("all");
                        }}
                    />
                }
            >
                {list.items.map((r) => row(r, () => setReviewing(r)))}
            </DataTable>

            {selected ? (
                <React.Fragment key={selected.id}>{review(selected, () => setReviewing(null))}</React.Fragment>
            ) : null}

            {create(createOpen, setCreateOpen)}
        </LedgerLayout>
    );
}

export function IntakeStatusCell({ kind, status }: { kind: IntakeKind; status: IntakeRecord["status"] }) {
    const t = useT();
    return (
        <TableCell>
            <StatusBadge size="sm" status={statusToVisual(status)} label={t(`${kind}.intake.status.${status}`)} />
        </TableCell>
    );
}

/** 来源组织，人工提交的录入没有组织。 */
export function IntakeSourceCell({ kind, organizationID }: { kind: IntakeKind; organizationID: number }) {
    const t = useT();
    return (
        <TableCell className="max-w-0">
            <div className="truncate text-xs text-muted-foreground">
                {organizationID > 0 ? (
                    <Link href={`/organizations/${organizationID}`} className="hover:text-foreground hover:underline">
                        <WorkspaceName id={organizationID} />
                    </Link>
                ) : (
                    <SourceTag source="user" name={t(`${kind}.intake.origin.manual`)} />
                )}
            </div>
        </TableCell>
    );
}

/** 未决的录入给审阅，已安装且有规则可去的给打开规则。 */
export function IntakeActionCell({
    kind,
    status,
    onReview,
    installedHref,
}: {
    kind: IntakeKind;
    status: IntakeRecord["status"];
    onReview: () => void;
    installedHref: string | false;
}) {
    const t = useT();
    return (
        <ActionsCell
            primary={
                status === "pending" || status === "authoring"
                    ? { label: t(`${kind}.intake.action.review`), onSelect: onReview }
                    : status === "installed" &&
                      installedHref !== false && {
                          label: t(`${kind}.intake.review.openInstalled`),
                          href: installedHref,
                      }
            }
        />
    );
}

/** 审阅框里可折叠的提交内容。 */
function IntakeDetails({
    kind,
    defaultOpen,
    children,
}: {
    kind: IntakeKind;
    defaultOpen: boolean;
    children: React.ReactNode;
}) {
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
                aria-label={t(`${kind}.intake.review.toggleDetails`)}
                onClick={() => setOpen((v) => !v)}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-2 text-left text-xs font-medium text-muted-foreground hover:text-foreground"
            >
                <span>{t(`${kind}.intake.review.details`)}</span>
                {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
            </button>
            {open ? (
                <div className="flex flex-col gap-3 border-t border-border-subtle px-3 py-3 text-xs">{children}</div>
            ) : null}
        </div>
    );
}

type AuthorForm = Omit<ReturnType<typeof useExpkitAuthorForm>, "drafts"> & { drafts: unknown[] };

/** 审阅的状态与动作：批准、驳回、按快照安装。 */
export function useIntakeReview<K extends IntakeKind, R extends IntakeRecord>({
    kind,
    intake: serverIntake,
    useAuthorForm,
    noticeVars,
    approve,
    reject,
    onOpenChange,
}: {
    kind: K;
    intake: R;
    useAuthorForm: (sessionID: number | null) => AuthorForm;
    noticeVars: Record<string, string>;
    approve: (id: number, note: string) => Promise<Outcome<R | null>>;
    reject: (id: number, note: string) => Promise<Outcome<R | null>>;
    onOpenChange: (open: boolean) => void;
}) {
    const t = useT();
    const [optimisticIntake, setOptimisticIntake] = React.useState<R | null>(null);
    const intake =
        optimisticIntake && optimisticIntake.id === serverIntake.id
            ? serverIntake.updated_at >= optimisticIntake.updated_at
                ? serverIntake
                : optimisticIntake
            : serverIntake;

    const [note, setNote] = React.useState("");
    const [busyAction, setBusyAction] = React.useState<"approve" | "reject" | "install" | null>(null);
    const [actionError, setActionError] = React.useState<string | null>(null);

    const authorForm = useAuthorForm(
        intake.status === "authoring" && intake.form_session_id > 0 ? intake.form_session_id : null,
    );
    // 审阅服务端返回的最新草稿快照，安装时按其 sha256 锁定版本
    const snapshotRes = useIntakeSnapshot(
        kind,
        intake.status === "authoring" ? intake.id : null,
        authorForm.drafts.length,
    );
    const snapshot = snapshotRes.reviewed;
    const draft = snapshot?.draft ?? null;
    const validation = snapshot?.validation ?? null;
    const [allowOverride, setAllowOverride] = React.useState(false);
    const [snapshotChanged, setSnapshotChanged] = React.useState(false);

    const snapshotSHA = snapshotRes.sha256;
    const snapshotExisting = Boolean(validation?.existing);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 同名冲突出现或消失时也要重新勾选覆盖
    React.useEffect(() => {
        if (!snapshotSHA) return;
        setAllowOverride(false);
    }, [snapshotSHA, snapshotExisting]);

    const hasDraft = intake.status === "authoring" && Boolean(draft);
    const canInstall = Boolean(
        hasDraft && validation?.valid && !snapshotRes.loading && (!validation?.existing || allowOverride),
    );

    const handleApprove = async () => {
        setBusyAction("approve");
        setActionError(null);
        const res = await approve(intake.id, note);
        setBusyAction(null);
        if (!res.ok) {
            setActionError(res.message);
            return;
        }
        if (res.data) {
            setOptimisticIntake(res.data);
        }
        setNote("");
        toast.success(t(`${kind}.intake.review.approvedNotice`, noticeVars));
    };

    const handleReject = async () => {
        setBusyAction("reject");
        setActionError(null);
        const res = await reject(intake.id, note);
        setBusyAction(null);
        if (!res.ok) {
            setActionError(res.message);
            return;
        }
        toast.success(t(`${kind}.intake.review.rejectedNotice`, noticeVars));
        onOpenChange(false);
    };

    /** done 返回的文字作为错误显示。 */
    const install = async <D,>(
        request: (id: number, sha256: string, allowOverride: boolean) => Promise<Outcome<D>>,
        done: (data: D) => string | undefined,
    ) => {
        if (!snapshot) return;
        setBusyAction("install");
        setActionError(null);
        setSnapshotChanged(false);
        const res = await request(intake.id, snapshotSHA, allowOverride);
        setBusyAction(null);
        if (!res.ok) {
            // 审阅期间草稿变更时重新拉取快照，要求复核后再安装
            if (res.key === "intake.snapshotChanged") {
                setSnapshotChanged(true);
                snapshotRes.reload();
                return;
            }
            setActionError(res.message);
            return;
        }
        const error = done(res.data);
        if (error) setActionError(error);
    };

    return {
        kind,
        intake,
        onOpenChange,
        authorForm,
        snapshotRes,
        hasDraft,
        canInstall,
        note,
        setNote,
        busyAction,
        actionError,
        allowOverride,
        setAllowOverride,
        snapshotChanged,
        handleApprove,
        handleReject,
        install,
    };
}

/** 审阅对话框。状态与按钮是共用的，提交内容与草稿由各页给出。 */
export function IntakeReviewDialog({
    review,
    title,
    description,
    tags,
    links,
    details,
    intro,
    badges,
    warnings,
    collision,
    children,
    installed,
    onInstall,
}: {
    review: ReturnType<typeof useIntakeReview<IntakeKind, IntakeRecord>>;
    title: string;
    description: string;
    /** 标题下状态与来源组织之间、来源组织之后的标签和链接。 */
    tags?: React.ReactNode;
    links?: React.ReactNode;
    details: React.ReactNode;
    /** 草稿区：编写说明之前的内容、校验标签、告警条目、同名冲突，children 是冲突之后的草稿正文。 */
    intro?: React.ReactNode;
    badges: React.ReactNode;
    warnings: React.ReactNode[] | undefined;
    collision: { description: string; overrideLabel: string; source?: React.ReactNode } | null;
    children: React.ReactNode;
    installed: React.ReactNode;
    onInstall: () => void;
}) {
    const t = useT();
    const developer = useDeveloper();
    const now = useNow(1000);
    const overrideID = React.useId();
    const {
        kind,
        intake,
        onOpenChange,
        authorForm,
        snapshotRes,
        hasDraft,
        note,
        setNote,
        busyAction,
        handleApprove,
        handleReject,
    } = review;
    const draft = snapshotRes.reviewed?.draft;
    const mark = (name: string, value: string | number = "") => ({ [`${MARK[kind]}-${name}`]: value });

    const form = authorForm.form;
    const isRunning = intake.status === "authoring" && form?.status === "running";
    const handedIn = authorForm.drafts.length > 0;
    const elapsed = form
        ? formatSpan(Math.max(0, (form.ended_at ? Date.parse(form.ended_at) : now) - Date.parse(form.created_at)))
        : "";
    const rejectButton = (label: string) => (
        <Button
            type="button"
            variant="ghost"
            {...mark("reject")}
            busy={busyAction === "reject"}
            disabled={busyAction !== null}
            onClick={() => void handleReject()}
        >
            <X className="size-3.5" />
            {label}
        </Button>
    );

    return (
        <Dialog open onOpenChange={onOpenChange}>
            <DialogContent size="lg" tall {...mark("review", intake.id)} {...mark("status", intake.status)}>
                <DialogHeader>
                    <DialogTitle className="font-mono text-sm">{title}</DialogTitle>
                    <DialogDescription>{description}</DialogDescription>
                    <div className="mt-2 flex flex-wrap items-center gap-1.5">
                        <StatusBadge
                            size="sm"
                            status={statusToVisual(intake.status)}
                            label={t(`${kind}.intake.status.${intake.status}`)}
                        />
                        {tags}
                        {intake.source_organization_id > 0 ? (
                            <Link
                                href={`/organizations/${intake.source_organization_id}`}
                                onClick={() => onOpenChange(false)}
                                className="max-w-64 truncate text-xs text-muted-foreground hover:text-foreground hover:underline"
                            >
                                <WorkspaceName id={intake.source_organization_id} />
                            </Link>
                        ) : null}
                        {links}
                        {developer && intake.form_session_id > 0 ? (
                            <Link
                                href={sessionHref(intake.form_session_id)}
                                data-intake-session=""
                                onClick={() => onOpenChange(false)}
                                className="max-w-64 truncate text-xs text-subtle-foreground hover:text-foreground hover:underline"
                            >
                                <SessionName id={intake.form_session_id} />
                            </Link>
                        ) : null}
                    </div>
                </DialogHeader>

                <DialogBody className="flex flex-col gap-4">
                    {review.actionError ? <InlineError message={review.actionError} /> : null}
                    {authorForm.error ? <InlineError message={authorForm.error} onRetry={authorForm.reload} /> : null}
                    {snapshotRes.error ? (
                        <InlineError message={snapshotRes.error} onRetry={snapshotRes.reload} />
                    ) : null}
                    {review.snapshotChanged ? (
                        <Alert variant="warning" data-intake-snapshot-changed="">
                            <AlertTriangle />
                            <AlertTitle>{t("intake.review.snapshotChangedTitle")}</AlertTitle>
                            <AlertDescription>{t("intake.review.snapshotChangedDesc")}</AlertDescription>
                        </Alert>
                    ) : null}

                    <IntakeDetails kind={kind} defaultOpen={!hasDraft}>
                        {details}
                    </IntakeDetails>

                    {intake.status === "pending" ? (
                        <Field label={t(`${kind}.intake.review.note`)}>
                            <Textarea
                                rows={3}
                                value={note}
                                onChange={(e) => setNote(e.target.value)}
                                placeholder={t(`${kind}.intake.review.notePlaceholder`)}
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
                                            <span className="text-sm font-medium">
                                                {t(`${kind}.intake.review.authoringTitle`)}
                                            </span>
                                            <span className="text-xs text-muted-foreground">
                                                {t(`${kind}.intake.review.authoringSub`, { elapsed })}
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
                                        {t(`${kind}.intake.review.stopAuthor`)}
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
                                                    ? t(`${kind}.intake.review.failedTitle`)
                                                    : t(`${kind}.intake.review.stoppedTitle`)}
                                            </span>
                                            {form?.error ? (
                                                <span className="text-xs text-danger select-text">{form.error}</span>
                                            ) : null}
                                        </div>
                                    </div>
                                    <Field label={t(`${kind}.intake.review.note`)}>
                                        <Textarea
                                            rows={2}
                                            value={note}
                                            onChange={(e) => setNote(e.target.value)}
                                            placeholder={t(`${kind}.intake.review.notePlaceholder`)}
                                        />
                                    </Field>
                                </div>
                            ) : null}

                            {draft ? (
                                <div className="flex flex-col gap-3">
                                    {intro}

                                    {draft.notes ? (
                                        <div className="rounded-md border border-border bg-muted/20 px-3 py-2 text-xs">
                                            <div className="mb-1 font-medium text-muted-foreground">
                                                {t(`${kind}.intake.review.authorNotes`)}
                                            </div>
                                            <p className="whitespace-pre-wrap text-foreground">{draft.notes}</p>
                                        </div>
                                    ) : null}

                                    {snapshotRes.reviewed?.error ? (
                                        <InlineError message={snapshotRes.reviewed.error} />
                                    ) : null}

                                    {badges ? (
                                        <div className="flex flex-wrap items-center gap-1.5">{badges}</div>
                                    ) : null}

                                    {warnings && warnings.length > 0 ? (
                                        <Alert variant="warning">
                                            <AlertTriangle />
                                            <AlertTitle>
                                                {t(`${kind}.intake.review.warningsTitle`, { count: warnings.length })}
                                            </AlertTitle>
                                            <AlertDescription>
                                                <ul className="flex flex-col gap-0.5 text-xs">{warnings}</ul>
                                            </AlertDescription>
                                        </Alert>
                                    ) : null}

                                    {collision ? (
                                        <div
                                            {...mark("collision")}
                                            className="flex flex-col gap-3 rounded-lg border border-warning/50 bg-warning/5 px-3.5 py-3"
                                        >
                                            <div className="flex flex-wrap items-center gap-2 text-xs">
                                                <AlertTriangle className="size-4 shrink-0 text-warning" />
                                                <span className="font-medium text-foreground">
                                                    {t(`${kind}.intake.review.collisionTitle`)}
                                                </span>
                                                {collision.source}
                                            </div>
                                            <p className="text-xs leading-relaxed text-muted-foreground">
                                                {collision.description}
                                            </p>
                                            <div className="flex items-center gap-2 text-xs text-foreground">
                                                <Checkbox
                                                    id={overrideID}
                                                    {...mark("override")}
                                                    checked={review.allowOverride}
                                                    onCheckedChange={(v) => review.setAllowOverride(v === true)}
                                                />
                                                <label htmlFor={overrideID} className="cursor-pointer">
                                                    {collision.overrideLabel}
                                                </label>
                                            </div>
                                        </div>
                                    ) : null}

                                    {children}
                                </div>
                            ) : handedIn && snapshotRes.loading ? (
                                <SkeletonLines lines={3} />
                            ) : null}
                        </div>
                    ) : null}

                    {intake.status === "installed" ? (
                        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/20 px-3.5 py-2.5 text-xs">
                            {installed}
                        </div>
                    ) : null}
                    {intake.status === "rejected" ? (
                        <div className="flex flex-col gap-1 rounded-lg border border-border bg-muted/20 px-3.5 py-2.5 text-xs">
                            <span className="text-muted-foreground">{t(`${kind}.intake.review.rejectedInfo`)}</span>
                            {intake.decision_note ? <p className="text-foreground">{intake.decision_note}</p> : null}
                        </div>
                    ) : null}
                </DialogBody>

                <DialogFooter hint={null}>
                    {intake.status === "pending" ? (
                        <>
                            {rejectButton(t(`${kind}.intake.review.reject`))}
                            <Button
                                type="button"
                                {...mark("approve")}
                                busy={busyAction === "approve"}
                                disabled={busyAction !== null}
                                onClick={() => void handleApprove()}
                            >
                                <Check className="size-3.5" />
                                {t(`${kind}.intake.review.approve`)}
                            </Button>
                        </>
                    ) : intake.status === "authoring" ? (
                        <>
                            {rejectButton(t(`${kind}.intake.review.discardReject`))}
                            {!isRunning ? (
                                <Button
                                    type="button"
                                    variant="outline"
                                    busy={busyAction === "approve"}
                                    disabled={busyAction !== null}
                                    onClick={() => void handleApprove()}
                                >
                                    <RotateCcw className="size-3.5" />
                                    {t(`${kind}.intake.review.reauthor`)}
                                </Button>
                            ) : null}
                            {hasDraft ? (
                                <Button
                                    type="button"
                                    {...mark("install")}
                                    busy={busyAction === "install"}
                                    disabled={!review.canInstall || busyAction !== null}
                                    onClick={onInstall}
                                >
                                    <Check className="size-3.5" />
                                    {t(`${kind}.intake.review.install`)}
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

/** 草稿与现有规则同名时的对照方式。 */
export function IntakeDiffToggle({
    kind,
    value,
    onChange,
}: {
    kind: IntakeKind;
    value: "diff" | "full";
    onChange: (value: "diff" | "full") => void;
}) {
    const t = useT();
    return (
        <Segmented<"diff" | "full">
            value={value}
            onChange={onChange}
            ariaLabel={t(`${kind}.intake.review.diffMode`)}
            options={[
                { value: "diff", label: t(`${kind}.intake.review.modeDiff`), icon: GitCompare },
                { value: "full", label: t(`${kind}.intake.review.modeFull`) },
            ]}
        />
    );
}
