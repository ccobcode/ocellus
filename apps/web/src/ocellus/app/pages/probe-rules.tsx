import {
    ActionsCell,
    Button,
    type Column,
    ConfirmDialog,
    DataRow,
    DataTable,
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
    SwitchField,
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
import { CircleCheck, CircleSlash, Plus, ScanSearch, Trash2 } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import { LedgerLayout } from "@ocellus/design";
import { MobileNavButton } from "@/ocellus/components/page-header";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import {
    ProbeCategoryTag,
    ProbeRuleKindTag,
    probeCategoryLabel,
    probeRuleKindLabel,
} from "@/ocellus/components/status";
import {
    deleteProbeRule,
    PROBE_RULE_CATEGORIES,
    PROBE_RULE_KINDS,
    type ProbeRule,
    type ProbeRuleKind,
    saveProbeRule,
    useProbeRulesList,
} from "@/ocellus/lib/client";
import { useSectionTabs } from "@/ocellus/app/section-tabs";

type EnabledFilter = "all" | "enabled" | "disabled";

const EMPTY_RULE_FORM = {
    name: "",
    kind: "db_table" as ProbeRuleKind,
    category: "database",
    pattern: "%users%",
    specText: "{}",
    description: "",
    enabled: true,
};

function toggleProbeRule(t: ReturnType<typeof useT>, r: ProbeRule) {
    const body = {
        name: r.name,
        kind: r.kind,
        category: r.category,
        pattern: r.pattern ?? "",
        spec: r.spec,
        description: r.description ?? "",
        enabled: !r.enabled,
    };
    saveWithUndo(
        t,
        () => saveProbeRule(r.id, body),
        () => saveProbeRule(r.id, { ...body, enabled: r.enabled }),
        t("common.toggled", { label: r.name, status: t(body.enabled ? "common.enabled" : "common.disabled") }),
    );
}

/** 全局探针规则台账 (/probe-rules), 变更随节点心跳同步. */
export function ProbeRulesPage() {
    const t = useT();
    const sections = useSectionTabs("probe-rules");
    const [draft, setDraft] = React.useState("");
    const [query, setQuery] = React.useState("");
    const [kind, setKind] = React.useState("");
    const [enabled, setEnabled] = React.useState<EnabledFilter>("all");
    const [formOpen, setFormOpen] = React.useState(false);
    const [editingID, setEditingID] = React.useState<number | null>(null);
    const [form, setForm] = React.useState(EMPTY_RULE_FORM);
    const [pendingDelete, setPendingDelete] = React.useState<ProbeRule | null>(null);

    const rules = useProbeRulesList(query, kind, enabled);

    const openCreate = () => {
        setEditingID(null);
        setForm(EMPTY_RULE_FORM);
        setFormOpen(true);
    };

    const openEdit = (r: ProbeRule) => {
        setEditingID(r.id);
        setForm({
            name: r.name,
            kind: r.kind,
            category: r.category,
            pattern: r.pattern ?? "",
            specText: JSON.stringify(r.spec ?? {}, null, 2),
            description: r.description ?? "",
            enabled: r.enabled,
        });
        setFormOpen(true);
    };

    const hasFilter = query.trim() !== "" || kind !== "" || enabled !== "all";

    const columns: Column[] = [
        { key: "name", header: t("probes.rules.col.name"), width: 220 },
        { key: "kind", header: t("probes.rules.col.kind"), width: 140 },
        { key: "category", header: t("probes.rules.col.category"), width: 120 },
        { key: "pattern", header: t("probes.rules.col.pattern") },
        { key: "status", header: t("probes.rules.col.status"), width: 110 },
        { key: "updated", header: t("probes.rules.col.updated"), width: 120, sort: "updated_at" },
        { key: "actions", header: t("common.actions"), width: 124, align: "right" },
    ];

    return (
        <LedgerLayout
            leading={<MobileNavButton />}
            title={t("nav.probeRules")}
            description={t("probeRules.subtitle")}
            sections={sections}
            search={
                <FilterBar
                    placeholder={t("probes.rules.searchPlaceholder")}
                    draft={draft}
                    onDraftChange={setDraft}
                    onSearch={setQuery}
                />
            }
            refresh={rules}
            create={
                <HeaderAction icon={Plus} primary onClick={openCreate}>
                    {t("probes.rules.create")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={enabled}
                    onChange={setEnabled}
                    ariaLabel={t("probes.rules.col.status")}
                    options={[
                        { value: "all", label: t("common.all") },
                        { value: "enabled", label: t("common.enabled") },
                        { value: "disabled", label: t("common.disabled") },
                    ]}
                />
            }
            filters={
                <FilterSelect
                    label={t("probes.rules.col.kind")}
                    value={kind}
                    onChange={setKind}
                    options={PROBE_RULE_KINDS.map((k) => ({ key: k, label: probeRuleKindLabel(t, k) }))}
                />
            }
        >
            {rules.error && rules.items.length > 0 ? (
                <InlineError message={rules.error} onRetry={rules.reload} />
            ) : null}
            <DataTable
                columns={columns}
                list={rules}
                empty={
                    hasFilter ? (
                        <ListEmpty
                            kind="filtered"
                            query={[
                                query.trim(),
                                kind,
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
                                setEnabled("all");
                            }}
                        />
                    ) : (
                        <ListEmpty
                            kind="never"
                            icon={ScanSearch}
                            noun={t("probes.rules.noun")}
                            action={
                                <Button size="sm" onClick={openCreate}>
                                    <Plus className="size-3.5" />
                                    {t("probes.rules.create")}
                                </Button>
                            }
                        />
                    )
                }
            >
                {rules.items.map((r) => (
                    <DataRow key={r.id}>
                        <TitleCell title={r.name} facts={[r.key, r.description]} />
                        <TextCell>
                            <ProbeRuleKindTag kind={r.kind} />
                        </TextCell>
                        <TextCell>
                            <ProbeCategoryTag category={r.category} />
                        </TextCell>
                        <TextCell className="font-mono" hint={r.pattern}>
                            {r.pattern || JSON.stringify(r.spec)}
                        </TextCell>
                        <TableCell>
                            <EnabledBadge on={r.enabled} size="sm" />
                        </TableCell>
                        <TimeCell at={r.updated_at} />
                        <ActionsCell
                            primary={{ label: t("common.edit"), onSelect: () => openEdit(r) }}
                            more={[
                                {
                                    label: t(r.enabled ? "common.disable" : "common.enable"),
                                    icon: r.enabled ? CircleSlash : CircleCheck,
                                    onSelect: () => toggleProbeRule(t, r),
                                },
                                {
                                    label: t("common.delete"),
                                    icon: Trash2,
                                    danger: true,
                                    onSelect: () => setPendingDelete(r),
                                },
                            ]}
                        />
                    </DataRow>
                ))}
            </DataTable>

            <ProbeRuleDialog
                open={formOpen}
                onOpenChange={setFormOpen}
                editingID={editingID}
                form={form}
                setForm={setForm}
            />

            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("probes.rules.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteProbeRule(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("probes.rules.delete.desc", { name: pendingDelete.name }) : null}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

function ProbeRuleDialog({
    open,
    onOpenChange,
    editingID,
    form,
    setForm,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    editingID: number | null;
    form: typeof EMPTY_RULE_FORM;
    setForm: React.Dispatch<React.SetStateAction<typeof EMPTY_RULE_FORM>>;
}) {
    const t = useT();
    const nameID = React.useId();
    const patID = React.useId();
    const specID = React.useId();
    const descID = React.useId();

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={editingID ? t("probes.rules.edit") : t("probes.rules.create")}
            submitText={t("common.confirm")}
            canSubmit={Boolean(form.name.trim())}
            onSubmit={async () => {
                let parsedSpec: Record<string, unknown> = {};
                if (form.specText.trim()) {
                    try {
                        const raw = JSON.parse(form.specText);
                        if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
                            return t("probes.rules.error.specObject");
                        }
                        parsedSpec = raw as Record<string, unknown>;
                    } catch (err) {
                        return err instanceof Error ? err.message : t("probes.rules.error.specJson");
                    }
                }
                const res = await saveProbeRule(editingID, {
                    name: form.name.trim(),
                    kind: form.kind,
                    category: form.category,
                    pattern: form.pattern.trim(),
                    spec: parsedSpec,
                    description: form.description.trim(),
                    enabled: form.enabled,
                });
                return res.ok ? undefined : res.message;
            }}
        >
            <Field label={t("probes.rules.field.name")} htmlFor={nameID} required>
                <Input
                    id={nameID}
                    value={form.name}
                    onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
                />
            </Field>
            <Field label={t("probes.rules.col.kind")} required>
                <Select value={form.kind} onValueChange={(v) => setForm((f) => ({ ...f, kind: v as ProbeRuleKind }))}>
                    <SelectTrigger aria-label={t("probes.rules.col.kind")}>
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {PROBE_RULE_KINDS.map((k) => (
                            <SelectItem key={k} value={k}>
                                {probeRuleKindLabel(t, k)}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </Field>
            <Field label={t("probes.rules.field.category")} required>
                <Select value={form.category} onValueChange={(v) => setForm((f) => ({ ...f, category: v }))}>
                    <SelectTrigger aria-label={t("probes.rules.field.category")}>
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {PROBE_RULE_CATEGORIES.map((c) => (
                            <SelectItem key={c} value={c}>
                                {probeCategoryLabel(t, c)}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            </Field>
            <Field label={t("probes.rules.col.pattern")} htmlFor={patID}>
                <Input
                    id={patID}
                    className="font-mono"
                    value={form.pattern}
                    onChange={(e) => setForm((f) => ({ ...f, pattern: e.target.value }))}
                />
            </Field>
            <Field label={t("probes.rules.field.spec")} htmlFor={specID}>
                <Textarea
                    id={specID}
                    rows={4}
                    className="font-mono"
                    value={form.specText}
                    onChange={(e) => setForm((f) => ({ ...f, specText: e.target.value }))}
                />
            </Field>
            <Field label={t("probes.rules.field.desc")} htmlFor={descID}>
                <Input
                    id={descID}
                    value={form.description}
                    onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
                />
            </Field>
            <SwitchField
                label={t("common.enable")}
                checked={form.enabled}
                onCheckedChange={(enabled) => setForm((f) => ({ ...f, enabled }))}
            />
        </FormDialog>
    );
}
