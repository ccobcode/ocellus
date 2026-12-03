import {
    ActionsCell,
    Button,
    CategoryTag,
    ChoiceGroup,
    type Column,
    ConfirmDialog,
    DataRow,
    DataTable,
    Dialog,
    DialogBody,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogPane,
    DialogTitle,
    EnabledBadge,
    Field,
    FilterBar,
    FilterSelect,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    ListEmpty,
    Segmented,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SwitchField,
    TableCell,
    Textarea,
    TextCell,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import {
    CircleCheck,
    CircleSlash,
    Compass,
    CopyPlus,
    FlaskConical,
    Globe,
    Network,
    Plus,
    Radar,
    ShieldAlert,
    ShieldBan,
    ShieldCheck,
    SlidersHorizontal,
    Trash2,
    Upload,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { useSearchParams } from "@/navigation";
import { LedgerLayout } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import { StatusBadge } from "@/ocellus/components/status";
import {
    batchCreateExclusions,
    cloneGlobalExclusions,
    deleteExclusion,
    EXCLUSION_ACTIONS,
    EXCLUSION_CATEGORIES,
    EXCLUSION_KINDS,
    type Exclusion,
    type ExclusionAction,
    type ExclusionCategory,
    type ExclusionKind,
    type ExclusionMatchResult,
    saveExclusion,
    testExclusion,
    useExclusionsList,
} from "@/ocellus/lib/client";
import { WorkspaceFilter } from "@/window/workspace-filter";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

type EnabledFilter = "all" | "enabled" | "disabled";

const KIND_AUTO = "__auto__";

const ACTION_ICON = { all: ShieldBan, survey: Compass, probe: Radar } as const;

interface RuleFormState {
    pattern: string;
    kind: string;
    category: ExclusionCategory;
    action: ExclusionAction;
    reason: string;
    expiresLocal: string;
    enabled: boolean;
}

const EMPTY_FORM: RuleFormState = {
    pattern: "",
    kind: KIND_AUTO,
    category: "custom",
    action: "all",
    reason: "",
    expiresLocal: "",
    enabled: true,
};

function toLocalDateTimeInput(iso?: string): string {
    if (!iso) return "";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "";
    const pad = (n: number) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function fromLocalDateTimeInput(val: string): string | null {
    const trimmed = val.trim();
    if (!trimmed) return null;
    const d = new Date(trimmed);
    return Number.isNaN(d.getTime()) ? null : d.toISOString();
}

function toggleExclusion(t: ReturnType<typeof useT>, row: Exclusion) {
    const nextEnabled = !row.enabled;
    const body = {
        kind: row.kind,
        pattern: row.pattern,
        category: row.category,
        reason: row.reason,
        expires_at: row.expires_at ?? null,
        enabled: nextEnabled,
    };
    saveWithUndo(
        t,
        () => saveExclusion(row.id, body),
        () => saveExclusion(row.id, { ...body, enabled: row.enabled }),
        t("common.toggled", { label: row.pattern, status: t(nextEnabled ? "common.enabled" : "common.disabled") }),
    );
}

/** 排除规则台账; organizationID 为 0 时支持在全局默认与各组织间切换作用域. */
export function ExclusionsPage({ organizationID: scopedID = 0 }: { organizationID?: number }) {
    const t = useT();
    const sections = useSectionTabs("exclusions", scopedID);
    const scoped = scopedID > 0;
    const params = useSearchParams();
    const urlOrgID = Number(params.get("organization_id")) || 0;
    const [pickedOrgID, setScopeOrgID] = React.useState<number>(urlOrgID);
    const scopeOrgID = scoped ? scopedID : pickedOrgID;

    React.useEffect(() => {
        setScopeOrgID(urlOrgID);
    }, [urlOrgID]);

    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [kind, setKind] = React.useState("");
    const [category, setCategory] = React.useState("");
    const [action, setAction] = React.useState("");
    const [enabled, setEnabled] = React.useState<EnabledFilter>("all");

    const [formOpen, setFormOpen] = React.useState(false);
    const [editing, setEditing] = React.useState<Exclusion | null>(null);
    const [batchOpen, setBatchOpen] = React.useState(false);
    const [testOpen, setTestOpen] = React.useState(false);
    const [pendingDelete, setPendingDelete] = React.useState<Exclusion | null>(null);
    const [cloning, setCloning] = React.useState(false);

    const list = useExclusionsList({
        organizationID: scopeOrgID,
        kind,
        category,
        action,
        enabled,
        query,
    });

    const handleCloneGlobal = async () => {
        if (scopeOrgID <= 0 || cloning) return;
        setCloning(true);
        try {
            const res = await cloneGlobalExclusions(scopeOrgID);
            if (!res.ok) {
                toast.error(res.message);
                return;
            }
            const cloned = res.data?.cloned ?? 0;
            toast.success(cloned > 0 ? t("exclusions.cloned", { count: cloned }) : t("exclusions.clonedNone"));
        } finally {
            setCloning(false);
        }
    };

    const hasFilter = query.trim() !== "" || kind !== "" || category !== "" || action !== "" || enabled !== "all";

    const columns: Column[] = [
        { key: "pattern", header: t("exclusions.col.pattern") },
        { key: "kind", header: t("exclusions.col.kind"), width: 130 },
        { key: "category", header: t("exclusions.col.category"), width: 130 },
        { key: "action", header: t("exclusions.col.action"), width: 120 },
        { key: "expires", header: t("exclusions.col.expires"), width: 130, sort: "expires_at" },
        { key: "status", header: t("exclusions.col.status"), width: 110 },
        { key: "updated", header: t("exclusions.col.updated"), width: 120, sort: "updated_at" },
        { key: "actions", header: t("common.actions"), width: 124, align: "right" },
    ];

    const openCreate = () => {
        setEditing(null);
        setFormOpen(true);
    };

    const openEdit = (row: Exclusion) => {
        setEditing(row);
        setFormOpen(true);
    };

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("exclusions.title")}
            description={t("exclusions.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("exclusions.searchPlaceholder")}
                    draft={draft}
                    onDraftChange={setDraft}
                    onSearch={setQuery}
                    mono
                />
            }
            refresh={list}
            actions={
                <HeaderAction icon={FlaskConical} onClick={() => setTestOpen(true)}>
                    {t("exclusions.test.action")}
                </HeaderAction>
            }
            menu={[
                { label: t("exclusions.batch.action"), icon: Upload, onSelect: () => setBatchOpen(true) },
                scopeOrgID > 0 && {
                    label: t("exclusions.cloneGlobal"),
                    icon: CopyPlus,
                    disabled: cloning,
                    onSelect: () => void handleCloneGlobal(),
                },
            ]}
            create={
                <HeaderAction icon={Plus} primary onClick={openCreate}>
                    {t("exclusions.create")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={enabled}
                    onChange={setEnabled}
                    ariaLabel={t("exclusions.col.status")}
                    options={[
                        { value: "all", label: t("common.all") },
                        { value: "enabled", label: t("common.enabled") },
                        { value: "disabled", label: t("common.disabled") },
                    ]}
                />
            }
            organizationFilter={
                scoped ? null : (
                    <WorkspaceFilter
                        label={t("exclusions.scopeLabel")}
                        value={String(scopeOrgID)}
                        onChange={(v) => setScopeOrgID(Number(v) || 0)}
                        leading={[{ key: "0", label: t("exclusions.scope.global") }]}
                        noAll
                    />
                )
            }
            filters={
                <>
                    <FilterSelect
                        label={t("exclusions.col.kind")}
                        value={kind}
                        onChange={setKind}
                        options={EXCLUSION_KINDS.map((k) => ({ key: k, label: t(`exclusions.kind.${k}`) }))}
                    />
                    <FilterSelect
                        label={t("exclusions.col.category")}
                        value={category}
                        onChange={setCategory}
                        options={EXCLUSION_CATEGORIES.map((c) => ({ key: c, label: t(`exclusions.category.${c}`) }))}
                    />
                    <FilterSelect
                        label={t("exclusions.col.action")}
                        value={action}
                        onChange={setAction}
                        options={EXCLUSION_ACTIONS.map((a) => ({ key: a, label: t(`exclusions.action.${a}`) }))}
                    />
                </>
            }
        >
            {list.error && list.items.length > 0 ? <InlineError message={list.error} onRetry={list.reload} /> : null}

            <DataTable
                columns={columns}
                list={list}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                query.trim(),
                                kind ? t(`exclusions.kind.${kind as ExclusionKind}`) : "",
                                category ? t(`exclusions.category.${category as ExclusionCategory}`) : "",
                                action ? t(`exclusions.action.${action as ExclusionAction}`) : "",
                                enabled !== "all"
                                    ? t(enabled === "enabled" ? "common.enabled" : "common.disabled")
                                    : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setDraft("");
                                setQuery("");
                                setKind("");
                                setCategory("");
                                setAction("");
                                setEnabled("all");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={ShieldBan}
                            noun={t("exclusions.noun")}
                            hint={t("exclusions.emptyHint")}
                            action={
                                <Button size="sm" onClick={openCreate}>
                                    <Plus className="size-3.5" />
                                    {t("exclusions.create")}
                                </Button>
                            }
                        />
                    )
                }
            >
                {list.items.map((row) => (
                    <ExclusionRow
                        key={row.id}
                        row={row}
                        onEdit={() => openEdit(row)}
                        onDelete={() => setPendingDelete(row)}
                    />
                ))}
            </DataTable>

            <ExclusionFormDialog
                open={formOpen}
                onOpenChange={setFormOpen}
                organizationID={scopeOrgID}
                editing={editing}
            />
            <ExclusionBatchDialog open={batchOpen} onOpenChange={setBatchOpen} organizationID={scopeOrgID} />
            <ExclusionTestDialog open={testOpen} onOpenChange={setTestOpen} organizationID={scopeOrgID} />

            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("exclusions.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteExclusion(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("exclusions.delete.desc", { pattern: pendingDelete.pattern }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

function ExclusionActionTag({ action }: { action: ExclusionAction }) {
    const t = useT();
    return <CategoryTag icon={ACTION_ICON[action]}>{t(`exclusions.action.${action}`)}</CategoryTag>;
}

function ExclusionActionField({ value, onChange }: { value: ExclusionAction; onChange: (v: ExclusionAction) => void }) {
    const t = useT();
    return (
        <Field label={t("exclusions.form.action")}>
            <ChoiceGroup
                layout="tiles"
                columns={3}
                value={value}
                onChange={onChange}
                ariaLabel={t("exclusions.form.action")}
                options={EXCLUSION_ACTIONS.map((a) => ({
                    value: a,
                    label: t(`exclusions.action.${a}`),
                    description: t(`exclusions.action.${a}.hint`),
                    icon: ACTION_ICON[a],
                }))}
            />
        </Field>
    );
}

function ExclusionKindTag({ kind }: { kind: Exclusion["kind"] }) {
    const t = useT();
    return <CategoryTag icon={kind === "domain" ? Globe : Network}>{t(`exclusions.kind.${kind}`)}</CategoryTag>;
}

function ExclusionRow({ row, onEdit, onDelete }: { row: Exclusion; onEdit: () => void; onDelete: () => void }) {
    const t = useT();
    const catIcon =
        row.category === "legal" ? ShieldAlert : row.category === "infrastructure" ? SlidersHorizontal : ShieldBan;
    return (
        <DataRow>
            <TitleCell
                title={<span className="font-mono">{row.pattern}</span>}
                facts={row.reason ? [row.reason] : []}
            />
            <TextCell>
                <ExclusionKindTag kind={row.kind} />
            </TextCell>
            <TextCell>
                <CategoryTag icon={catIcon}>{t(`exclusions.category.${row.category}`)}</CategoryTag>
            </TextCell>
            <TextCell>
                <ExclusionActionTag action={row.action} />
            </TextCell>
            {row.expires_at ? (
                <TimeCell at={row.expires_at} />
            ) : (
                <TextCell className="text-muted-foreground">{t("exclusions.expires.never")}</TextCell>
            )}
            <TableCell>
                <EnabledBadge on={row.enabled} labels={[t("common.enabled"), t("common.disabled")]} />
            </TableCell>
            <TimeCell at={row.updated_at} />
            <ActionsCell
                primary={{ label: t("common.edit"), onSelect: onEdit }}
                more={[
                    {
                        label: t(row.enabled ? "common.disable" : "common.enable"),
                        icon: row.enabled ? CircleSlash : CircleCheck,
                        onSelect: () => toggleExclusion(t, row),
                    },
                    {
                        label: t("common.delete"),
                        icon: Trash2,
                        danger: true,
                        onSelect: onDelete,
                    },
                ]}
            />
        </DataRow>
    );
}

function ExclusionFormDialog({
    open,
    onOpenChange,
    organizationID,
    editing,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    editing: Exclusion | null;
}) {
    const t = useT();
    const [form, setForm] = React.useState<RuleFormState>(EMPTY_FORM);
    const patternID = React.useId();
    const reasonID = React.useId();
    const expiresID = React.useId();

    React.useEffect(() => {
        if (!open) return;
        if (editing) {
            setForm({
                pattern: editing.pattern,
                kind: editing.kind,
                category: editing.category,
                action: editing.action,
                reason: editing.reason,
                expiresLocal: toLocalDateTimeInput(editing.expires_at),
                enabled: editing.enabled,
            });
        } else {
            setForm(EMPTY_FORM);
        }
    }, [open, editing]);

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={editing ? t("exclusions.form.editTitle") : t("exclusions.form.createTitle")}
            canSubmit={form.pattern.trim().length > 0}
            resetKey={editing?.id ?? "new"}
            onSubmit={async () => {
                const res = await saveExclusion(editing?.id ?? null, {
                    organization_id: editing ? undefined : organizationID,
                    kind: form.kind === KIND_AUTO ? "" : (form.kind as ExclusionKind),
                    pattern: form.pattern.trim(),
                    category: form.category,
                    action: form.action,
                    reason: form.reason.trim(),
                    enabled: form.enabled,
                    expires_at: fromLocalDateTimeInput(form.expiresLocal),
                });
                return res.ok ? undefined : res.message;
            }}
        >
            <div className="flex flex-col gap-3.5">
                <Field
                    label={t("exclusions.form.pattern")}
                    htmlFor={patternID}
                    required
                    hint={t("exclusions.form.patternHint")}
                >
                    <Input
                        id={patternID}
                        value={form.pattern}
                        onChange={(e) => setForm((prev) => ({ ...prev, pattern: e.target.value }))}
                        placeholder={t("exclusions.form.patternPlaceholder")}
                        className="font-mono"
                    />
                </Field>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <Field label={t("exclusions.form.kind")}>
                        <Select value={form.kind} onValueChange={(v) => setForm((prev) => ({ ...prev, kind: v }))}>
                            <SelectTrigger aria-label={t("exclusions.form.kind")}>
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                <SelectItem value={KIND_AUTO}>{t("exclusions.form.kindAuto")}</SelectItem>
                                {EXCLUSION_KINDS.map((k) => (
                                    <SelectItem key={k} value={k}>
                                        {t(`exclusions.kind.${k}`)}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    </Field>

                    <Field label={t("exclusions.form.category")}>
                        <Select
                            value={form.category}
                            onValueChange={(v) => setForm((prev) => ({ ...prev, category: v as ExclusionCategory }))}
                        >
                            <SelectTrigger aria-label={t("exclusions.form.category")}>
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                {EXCLUSION_CATEGORIES.map((c) => (
                                    <SelectItem key={c} value={c}>
                                        {t(`exclusions.category.${c}`)}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    </Field>
                </div>

                <ExclusionActionField
                    value={form.action}
                    onChange={(action) => setForm((prev) => ({ ...prev, action }))}
                />

                <Field label={t("exclusions.form.reason")} htmlFor={reasonID}>
                    <Input
                        id={reasonID}
                        value={form.reason}
                        onChange={(e) => setForm((prev) => ({ ...prev, reason: e.target.value }))}
                        placeholder={t("exclusions.form.reasonPlaceholder")}
                    />
                </Field>

                <Field label={t("exclusions.form.expires")} htmlFor={expiresID} hint={t("exclusions.form.expiresHint")}>
                    <Input
                        id={expiresID}
                        type="datetime-local"
                        value={form.expiresLocal}
                        onChange={(e) => setForm((prev) => ({ ...prev, expiresLocal: e.target.value }))}
                    />
                </Field>

                <SwitchField
                    label={t("exclusions.form.enabled")}
                    checked={form.enabled}
                    onCheckedChange={(enabled) => setForm((prev) => ({ ...prev, enabled }))}
                />
            </div>
        </FormDialog>
    );
}

function ExclusionBatchDialog({
    open,
    onOpenChange,
    organizationID,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
}) {
    const t = useT();
    const [text, setText] = React.useState("");
    const [category, setCategory] = React.useState<ExclusionCategory>("custom");
    const [action, setAction] = React.useState<ExclusionAction>("all");
    const [reason, setReason] = React.useState("");
    const [expiresLocal, setExpiresLocal] = React.useState("");
    const textID = React.useId();
    const reasonID = React.useId();
    const expiresID = React.useId();

    React.useEffect(() => {
        if (!open) return;
        setText("");
        setCategory("custom");
        setAction("all");
        setReason("");
        setExpiresLocal("");
    }, [open]);

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            size="lg"
            title={t("exclusions.batch.title")}
            description={t("exclusions.batch.desc")}
            canSubmit={text.trim().length > 0}
            onSubmit={async () => {
                const res = await batchCreateExclusions({
                    organization_id: organizationID,
                    text,
                    category,
                    action,
                    reason: reason.trim(),
                    expires_at: fromLocalDateTimeInput(expiresLocal),
                });
                if (!res.ok) return res.message;
                const d = res.data;
                if (!d) return undefined;
                if (d.failed > 0 && d.created === 0 && d.skipped === 0) {
                    const firstErr = d.items.find((it) => it.error)?.error;
                    return firstErr || t("errors.exclusion.invalid");
                }
                toast.success(
                    t("exclusions.batch.summary", {
                        created: d.created,
                        skipped: d.skipped,
                        failed: d.failed,
                    }),
                );
                return undefined;
            }}
        >
            <div className="flex flex-col gap-3.5">
                <Field label={t("exclusions.batch.text")} htmlFor={textID} required>
                    <Textarea
                        id={textID}
                        rows={7}
                        value={text}
                        onChange={(e) => setText(e.target.value)}
                        placeholder={t("exclusions.batch.placeholder")}
                        className="font-mono text-xs"
                    />
                </Field>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <Field label={t("exclusions.form.category")}>
                        <Select value={category} onValueChange={(v) => setCategory(v as ExclusionCategory)}>
                            <SelectTrigger aria-label={t("exclusions.form.category")}>
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                {EXCLUSION_CATEGORIES.map((c) => (
                                    <SelectItem key={c} value={c}>
                                        {t(`exclusions.category.${c}`)}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    </Field>

                    <Field label={t("exclusions.form.expires")} htmlFor={expiresID}>
                        <Input
                            id={expiresID}
                            type="datetime-local"
                            value={expiresLocal}
                            onChange={(e) => setExpiresLocal(e.target.value)}
                        />
                    </Field>
                </div>

                <ExclusionActionField value={action} onChange={setAction} />

                <Field label={t("exclusions.form.reason")} htmlFor={reasonID}>
                    <Input
                        id={reasonID}
                        value={reason}
                        onChange={(e) => setReason(e.target.value)}
                        placeholder={t("exclusions.form.reasonPlaceholder")}
                    />
                </Field>
            </div>
        </FormDialog>
    );
}

function ExclusionTestDialog({
    open,
    onOpenChange,
    organizationID,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
}) {
    const t = useT();
    const [target, setTarget] = React.useState("");
    const [busy, setBusy] = React.useState(false);
    const [error, setError] = React.useState<string | null>(null);
    const [result, setResult] = React.useState<ExclusionMatchResult | null>(null);
    const inputID = React.useId();

    React.useEffect(() => {
        if (!open) return;
        setTarget("");
        setError(null);
        setResult(null);
    }, [open]);

    const runTest = async (e: React.FormEvent) => {
        e.preventDefault();
        if (!target.trim() || busy) return;
        setBusy(true);
        setError(null);
        try {
            const res = await testExclusion(organizationID, target.trim());
            if (!res.ok) {
                setError(res.message);
                setResult(null);
                return;
            }
            setResult(res.data ?? null);
        } finally {
            setBusy(false);
        }
    };

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent size="md">
                <form onSubmit={runTest} className="flex min-h-0 flex-1 flex-col">
                    <DialogHeader>
                        <DialogTitle>{t("exclusions.test.title")}</DialogTitle>
                        <DialogDescription>{t("exclusions.test.desc")}</DialogDescription>
                    </DialogHeader>
                    <DialogBody className="flex flex-col gap-3.5">
                        <Field label={t("exclusions.test.target")} htmlFor={inputID} required>
                            <div className="flex items-center gap-2">
                                <Input
                                    id={inputID}
                                    value={target}
                                    onChange={(e) => setTarget(e.target.value)}
                                    placeholder={t("exclusions.test.placeholder")}
                                    className="font-mono"
                                />
                                <Button type="submit" size="sm" busy={busy} disabled={!target.trim()}>
                                    {t("exclusions.test.run")}
                                </Button>
                            </div>
                        </Field>

                        <DialogPane className="h-24" placeholder={t("exclusions.test.idle")}>
                            {error ? (
                                <InlineError message={error} />
                            ) : result ? (
                                <>
                                    <div className="flex items-center gap-2">
                                        {result.excluded ? (
                                            <ShieldBan className="size-4 text-danger" />
                                        ) : (
                                            <ShieldCheck className="size-4 text-success" />
                                        )}
                                        <StatusBadge
                                            size="sm"
                                            status={result.excluded ? "fail" : "done"}
                                            label={t(
                                                result.excluded
                                                    ? "exclusions.test.excluded"
                                                    : "exclusions.test.allowed",
                                            )}
                                        />
                                        <span className="font-mono text-foreground">{result.host}</span>
                                    </div>
                                    {result.excluded && result.match ? (
                                        <div className="flex flex-col gap-0.5 text-muted-foreground">
                                            <span className="flex min-w-0 items-center gap-2">
                                                <span className="min-w-0 truncate font-mono text-foreground">
                                                    {t("exclusions.test.matchedBy", { pattern: result.match.pattern })}
                                                </span>
                                                <ExclusionKindTag kind={result.match.kind} />
                                                <ExclusionActionTag action={result.match.action} />
                                            </span>
                                            {result.match.reason ? <span>{result.match.reason}</span> : null}
                                        </div>
                                    ) : (
                                        <p className="text-muted-foreground">
                                            {t("exclusions.test.allowedDesc", { host: result.host })}
                                        </p>
                                    )}
                                </>
                            ) : null}
                        </DialogPane>
                    </DialogBody>
                    <DialogFooter>
                        <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
                            {t("common.close")}
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
