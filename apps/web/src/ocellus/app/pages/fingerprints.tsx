import {
    ActionsCell,
    Button,
    CategoryTag,
    type Column,
    ConfirmDialog,
    CountBadge,
    DataRow,
    DataTable,
    DialogPane,
    EnabledBadge,
    Field,
    FilterBar,
    FilterSelect,
    FormDialog,
    HeaderAction,
    InlineError,
    Input,
    LedgerLayout,
    ListEmpty,
    Segmented,
    SwitchField,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    TableCell,
    Textarea,
    TimeCell,
    TitleCell,
} from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design";
import {
    CircleCheck,
    CircleSlash,
    Fingerprint as FingerprintIcon,
    GitPullRequestDraft,
    Pencil,
    Plus,
    Trash2,
} from "lucide-react";
import * as React from "react";
import { type TKey, useT } from "@/i18n";
import { useDebounced } from "@/lib/use-debounced";
import { KindIcon, targetOf } from "@/ocellus/components/asset-kit";
import { DSLHelpPopover } from "@/ocellus/components/dsl-reference";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import { ProtocolBadge } from "@/ocellus/components/status";
import {
    deleteFingerprint,
    type Fingerprint,
    saveFingerprint,
    useAssetMatchPreview,
    useFingerprintsList,
} from "@/ocellus/lib/client";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

export const FP_CATEGORY_KEYS: Array<{ key: string; labelKey: TKey }> = [
    { key: "protocol", labelKey: "fingerprints.cat.protocol" },
    { key: "service", labelKey: "fingerprints.cat.service" },
    { key: "server", labelKey: "fingerprints.cat.server" },
    { key: "database", labelKey: "fingerprints.cat.database" },
    { key: "middleware", labelKey: "fingerprints.cat.middleware" },
    { key: "framework", labelKey: "fingerprints.cat.framework" },
    { key: "cms", labelKey: "fingerprints.cat.cms" },
    { key: "devops", labelKey: "fingerprints.cat.devops" },
    { key: "network", labelKey: "fingerprints.cat.network" },
    { key: "app", labelKey: "fingerprints.cat.app" },
    { key: "other", labelKey: "fingerprints.cat.other" },
];

export function fingerprintCategoryLabel(t: ReturnType<typeof useT>, cat: string): string {
    const hit = FP_CATEGORY_KEYS.find((c) => c.key === cat);
    return hit ? t(hit.labelKey) : cat;
}

function toggleFingerprint(t: ReturnType<typeof useT>, fp: Fingerprint) {
    const body = {
        name: fp.name,
        category: fp.category,
        rule_dsl: fp.rule_dsl,
        description: fp.description ?? "",
        enabled: !fp.enabled,
    };
    saveWithUndo(
        t,
        () => saveFingerprint(fp.id, body),
        () => saveFingerprint(fp.id, { ...body, enabled: fp.enabled }),
        t("common.toggled", { label: fp.name, status: t(body.enabled ? "common.enabled" : "common.disabled") }),
    );
}

const EMPTY_FP_FORM = {
    name: "",
    category: "framework",
    rule_dsl: 'http.header="X-Application-Context" || http.body.content="Whitelabel Error Page"',
    description: "",
    enabled: true,
};

type EnabledFilter = "all" | "enabled" | "disabled";

export function FingerprintsPage() {
    const t = useT();
    const sections = useSectionTabs("fingerprints");
    const [name, setName] = React.useState("");
    const [category, setCategory] = React.useState("");
    const [enabledFilter, setEnabledFilter] = React.useState<EnabledFilter>("all");

    const list = useFingerprintsList(name, category, enabledFilter);

    const [formOpen, setFormOpen] = React.useState(false);
    const [editing, setEditing] = React.useState<Fingerprint | null>(null);
    const [pendingDelete, setPendingDelete] = React.useState<Fingerprint | null>(null);

    const openCreate = () => {
        setEditing(null);
        setFormOpen(true);
    };

    const openEdit = (fp: Fingerprint) => {
        setEditing(fp);
        setFormOpen(true);
    };

    const columns: Column[] = [
        { key: "name", header: t("fingerprints.col.name"), width: 200 },
        { key: "category", header: t("fingerprints.col.category"), width: 140 },
        { key: "description", header: t("fingerprints.col.description") },
        { key: "status", header: t("fingerprints.col.status"), width: 110 },
        { key: "updated", header: t("fingerprints.col.updated"), width: 130, sort: "updated_at" },
        { key: "ops", header: t("common.actions"), width: 168, align: "right" },
    ];

    const hasFilter = name !== "" || category !== "" || enabledFilter !== "all";

    return (
        <LedgerLayout
            data-fingerprints-view="rules"
            leading={<MobileNavButton />}
            title={t("fingerprints.title")}
            description={t("fingerprints.subtitle")}
            sections={sections}
            search={<FilterBar placeholder={t("fingerprints.searchPlaceholder")} value={name} onSearch={setName} />}
            refresh={list}
            actions={
                <HeaderAction icon={GitPullRequestDraft} href="/learning/fingerprints">
                    {t("fingerprints.intake.title")}
                </HeaderAction>
            }
            create={
                <HeaderAction icon={Plus} primary onClick={openCreate}>
                    {t("fingerprints.create")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={enabledFilter}
                    onChange={setEnabledFilter}
                    ariaLabel={t("fingerprints.field.status")}
                    options={[
                        { value: "all", label: t("common.all") },
                        { value: "enabled", label: t("common.enabled") },
                        { value: "disabled", label: t("common.disabled") },
                    ]}
                />
            }
            filters={
                <FilterSelect
                    label={t("fingerprints.filter.category")}
                    value={category}
                    onChange={setCategory}
                    options={FP_CATEGORY_KEYS.map((c) => ({ key: c.key, label: t(c.labelKey) }))}
                />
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
                                name,
                                category ? fingerprintCategoryLabel(t, category) : "",
                                enabledFilter !== "all"
                                    ? t(enabledFilter === "enabled" ? "common.enabled" : "common.disabled")
                                    : "",
                            ]
                                .filter(Boolean)
                                .join(" / ")}
                            onClear={() => {
                                setName("");
                                setCategory("");
                                setEnabledFilter("all");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={FingerprintIcon}
                            noun={t("fingerprints.noun")}
                            action={
                                <Button size="sm" onClick={openCreate}>
                                    <Plus className="size-3.5" />
                                    {t("fingerprints.create")}
                                </Button>
                            }
                        />
                    )
                }
            >
                {list.items.map((fp) => (
                    <DataRow key={fp.id}>
                        <TitleCell
                            title={<span className="font-mono text-xs font-medium">{fp.name}</span>}
                            href={`/fingerprints/${fp.id}`}
                        />
                        <TableCell>
                            <CategoryTag icon={FingerprintIcon} className="max-w-full">
                                <span className="truncate">{fingerprintCategoryLabel(t, fp.category)}</span>
                            </CategoryTag>
                        </TableCell>
                        <TableCell className="max-w-0 truncate text-muted-foreground" title={fp.description}>
                            {fp.description || EMPTY_TEXT}
                        </TableCell>
                        <TableCell>
                            <EnabledBadge on={fp.enabled} size="sm" />
                        </TableCell>
                        <TimeCell at={fp.updated_at} />
                        <ActionsCell
                            primary={{
                                label: t("fingerprints.matchAssets"),
                                href: `/assets?q=${encodeURIComponent(fp.rule_dsl)}`,
                            }}
                            more={[
                                { label: t("common.edit"), icon: Pencil, onSelect: () => openEdit(fp) },
                                {
                                    label: t(fp.enabled ? "common.disable" : "common.enable"),
                                    icon: fp.enabled ? CircleSlash : CircleCheck,
                                    onSelect: () => toggleFingerprint(t, fp),
                                },
                                {
                                    label: t("common.delete"),
                                    icon: Trash2,
                                    danger: true,
                                    onSelect: () => setPendingDelete(fp),
                                },
                            ]}
                        />
                    </DataRow>
                ))}
            </DataTable>

            <FingerprintFormDialog open={formOpen} onOpenChange={setFormOpen} editing={editing} />

            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("fingerprints.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteFingerprint(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("fingerprints.delete.desc", { name: pendingDelete.name }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

export function FingerprintFormDialog({
    open,
    onOpenChange,
    editing,
    onSaved,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    editing: Fingerprint | null;
    onSaved?: () => void;
}) {
    const t = useT();
    const initialForm = React.useMemo(
        () =>
            editing
                ? {
                      name: editing.name,
                      category: editing.category,
                      rule_dsl: editing.rule_dsl,
                      description: editing.description ?? "",
                      enabled: editing.enabled,
                  }
                : EMPTY_FP_FORM,
        [editing],
    );
    const [form, setForm] = React.useState(initialForm);
    React.useEffect(() => {
        if (open) setForm(initialForm);
    }, [open, initialForm]);

    const debouncedDSL = useDebounced(open ? form.rule_dsl : "", 300);

    const preview = useAssetMatchPreview(open ? debouncedDSL : "");
    const previewDebouncing = open && debouncedDSL.trim() !== form.rule_dsl.trim();

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={editing ? t("fingerprints.edit") : t("fingerprints.create")}
            resetKey={editing?.id ?? "new"}
            canSubmit={Boolean(form.name.trim() && form.rule_dsl.trim())}
            onSubmit={async () => {
                const res = await saveFingerprint(editing?.id ?? null, form);
                if (!res.ok) return res.message;
                onSaved?.();
                return undefined;
            }}
        >
            <Field label={t("fingerprints.field.name")} htmlFor="fp-name" required>
                <Input
                    id="fp-name"
                    maxLength={64}
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    className="font-mono"
                    autoFocus
                />
            </Field>
            <Field
                label={t("fingerprints.field.dsl")}
                htmlFor="fp-dsl"
                required
                right={
                    <DSLHelpPopover
                        onInsert={(field) => {
                            const term = `${field}=`;
                            setForm((prev) => ({
                                ...prev,
                                rule_dsl: prev.rule_dsl.trim() ? `${prev.rule_dsl.trim()} && ${term}` : term,
                            }));
                        }}
                    />
                }
            >
                <Textarea
                    id="fp-dsl"
                    rows={3}
                    value={form.rule_dsl}
                    onChange={(e) => setForm({ ...form, rule_dsl: e.target.value })}
                    className="font-mono text-xs"
                />
            </Field>
            <DialogPane className="h-44">
                <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-muted-foreground">{t("fingerprints.preview.title")}</span>
                    {!form.rule_dsl.trim() ? null : previewDebouncing || preview.loading ? (
                        <span className="text-muted-foreground">{t("common.loading")}</span>
                    ) : preview.data ? (
                        <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                            <CountBadge size="sm" variant={preview.data.total > 0 ? "neutral" : "outline"}>
                                {preview.data.total}
                            </CountBadge>
                            <span>{t("fingerprints.preview.matched", { count: preview.data.total })}</span>
                        </span>
                    ) : null}
                </div>
                {!form.rule_dsl.trim() ? (
                    <p className="m-auto text-subtle-foreground">{t("fingerprints.preview.idle")}</p>
                ) : !previewDebouncing && preview.error ? (
                    <InlineError message={preview.error} onRetry={preview.reload} />
                ) : !previewDebouncing && preview.data ? (
                    preview.data.items.length === 0 ? (
                        <p className="text-xs text-muted-foreground">{t("fingerprints.preview.none")}</p>
                    ) : (
                        <ul className="flex flex-col divide-y divide-border-subtle">
                            {preview.data.items.slice(0, 5).map((row) => {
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
                    )
                ) : null}
            </DialogPane>
            <Field label={t("fingerprints.field.category")}>
                <Select value={form.category} onValueChange={(v) => setForm({ ...form, category: v })}>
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
            <Field label={t("fingerprints.field.desc")} htmlFor="fp-desc">
                <Textarea
                    id="fp-desc"
                    rows={2}
                    value={form.description}
                    onChange={(e) => setForm({ ...form, description: e.target.value })}
                />
            </Field>
            <SwitchField
                label={t("common.enable")}
                checked={form.enabled}
                onCheckedChange={(enabled) => setForm({ ...form, enabled })}
            />
        </FormDialog>
    );
}
