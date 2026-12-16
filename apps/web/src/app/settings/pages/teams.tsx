import { Copy, Pencil, Pin, Star, Trash2, Users, Workflow, Zap } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { CategoryTag, CopyTitle, itemHover, pane, paneHead, paneList, SourceTag } from "@ocellus/design";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { LedgerLayout } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { PaneSkeleton } from "@ocellus/design";
import { FilterSearchSelect } from "@ocellus/design";
import { useT } from "@/i18n";
import { roleLabel } from "@/agent/lib/meta";
import {
    copyTemplate,
    deleteTemplate,
    lifecycleText,
    type PlannerText,
    type TeamFunction,
    type TeamTemplate,
    type TemplateDraft,
    updateTemplate,
    useAutomatorList,
    useAutomatorOptions,
    useAutomatorTemplate,
    useAutomatorTemplates,
} from "@/agent/lib/team";
import { useDeveloper } from "@/window/lib/user";
import { cn } from "@ocellus/design";
import { PaneFacts } from "../pane-facts";
import { TeamEditor } from "../team-editor";

type Editing = { id: string; draft: TemplateDraft };

export default function TeamsPage() {
    const t = useT();
    const automators = useAutomatorList();
    const teams = (automators.data ?? []).filter((a) => a.team);
    const [picked, setPicked] = React.useState<string | null>(null);
    const automator = teams.find((a) => a.id === picked) ?? teams[0];
    const automatorOptions = useAutomatorOptions(automator?.id ?? "", { team: true });
    const templates = useAutomatorTemplates(automator?.id);
    const list = templates.data?.templates ?? [];
    const [selected, setSelected] = React.useState<string | null>(null);
    const current = list.find((tpl) => tpl.id === selected) ?? list[0] ?? null;
    const [editing, setEditing] = React.useState<Editing | null>(null);
    const [deleting, setDeleting] = React.useState<TeamTemplate | null>(null);
    const functions = templates.data?.functions ?? [];
    const developer = useDeveloper();

    const copy = async (tpl: TeamTemplate) => {
        if (!automator) return;
        const res = await copyTemplate(automator.id, tpl.id);
        if (!res.ok) return void toast.error(t("settings.teams.copyFailed", { message: res.message ?? "" }));
        if (res.data) setSelected(res.data.id);
    };
    const save = async (draft: TemplateDraft) => {
        if (!automator || !editing) return t("settings.teams.noAutomator");
        const res = await updateTemplate(automator.id, editing.id, draft);
        if (!res.ok) return res.message;
        if (res.data) setSelected(res.data.id);
        setEditing(null);
    };
    const remove = async () => {
        if (!automator || !deleting) return;
        const res = await deleteTemplate(automator.id, deleting.id);
        if (!res.ok) return res.message;
        setSelected(null);
    };

    return (
        <LedgerLayout
            title={t("settings.teams.title")}
            filters={
                teams.length > 1 ? (
                    <FilterSearchSelect
                        label={t("settings.automators")}
                        value={automator?.id ?? ""}
                        onChange={(id) => {
                            setPicked(id);
                            setSelected(null);
                        }}
                        noAll
                        {...automatorOptions}
                    />
                ) : null
            }
        >
            {automators.error && !automators.data ? (
                <ListEmpty kind="error" message={automators.error} onRetry={automators.reload} />
            ) : templates.error && !templates.data ? (
                <ListEmpty kind="error" message={templates.error} onRetry={templates.reload} />
            ) : (automators.loading && !automators.data) || (templates.loading && !templates.data) ? (
                <PaneSkeleton />
            ) : !automator ? (
                <EmptyState icon={Users} title={t("settings.teams.noTeamAutomator")} />
            ) : (
                <div className="flex min-h-0 flex-1 @max-3xl:flex-col">
                    <section
                        aria-label={t("settings.teams.title")}
                        className={developer ? paneList : cn(pane, "min-w-0 flex-1")}
                    >
                        <div className={paneHead}>
                            <span>{t("settings.teams.title")}</span>
                            <span className="tabular-nums">{list.length}</span>
                        </div>
                        {list.length === 0 ? (
                            <ListEmpty kind="never" size="sm" icon={Users} noun={t("settings.teams.nouns")} />
                        ) : null}
                        <ul className="min-h-0 flex-1 overflow-y-auto">
                            {list.map((tpl, i) => (
                                <li key={tpl.id}>
                                    <button
                                        type="button"
                                        disabled={!developer}
                                        aria-current={developer && tpl.id === current?.id ? "true" : undefined}
                                        onClick={() => setSelected(tpl.id)}
                                        className={cn(
                                            "flex w-full flex-col gap-0.5 border-b border-border px-3 py-2.5 text-left outline-none transition-colors focus-ring focus-visible:ring-inset",
                                            !developer
                                                ? "cursor-default"
                                                : tpl.id === current?.id
                                                  ? "bg-fill-strong"
                                                  : itemHover,
                                        )}
                                    >
                                        <span className="flex min-w-0 items-center gap-2">
                                            <span className="min-w-0 truncate text-sm font-medium text-foreground">
                                                {tpl.label}
                                            </span>
                                            {i === 0 ? (
                                                <CategoryTag icon={Star}>{t("settings.teams.default")}</CategoryTag>
                                            ) : null}
                                            <span className="ml-auto shrink-0 text-xs tabular-nums text-muted-foreground">
                                                {t("settings.teams.experts", { count: tpl.roles.length })}
                                            </span>
                                        </span>
                                        {tpl.description ? (
                                            <span className="truncate text-xs text-muted-foreground">
                                                {tpl.description}
                                            </span>
                                        ) : null}
                                    </button>
                                </li>
                            ))}
                        </ul>
                    </section>
                    {developer ? (
                        <section
                            aria-label={t("settings.teams.details")}
                            className={cn(pane, "min-w-0 flex-1 overflow-y-auto")}
                        >
                            {editing ? (
                                <TeamEditor
                                    key={editing.id}
                                    initial={editing.draft}
                                    functions={functions}
                                    onSave={save}
                                    onCancel={() => setEditing(null)}
                                />
                            ) : current ? (
                                <TemplateDetail
                                    key={current.id}
                                    automator={automator.id}
                                    template={current}
                                    functions={functions}
                                    onCopy={() => void copy(current)}
                                    onEdit={(texts) =>
                                        setEditing({
                                            id: current.id,
                                            draft: {
                                                label: current.label,
                                                description: current.description,
                                                roles: current.roles,
                                                planner_texts: texts,
                                            },
                                        })
                                    }
                                    onDelete={() => setDeleting(current)}
                                />
                            ) : null}
                        </section>
                    ) : null}
                </div>
            )}

            <ConfirmDialog
                open={deleting !== null}
                onOpenChange={(o) => !o && setDeleting(null)}
                title={t("settings.teams.deleteTitle")}
                confirmText={t("settings.teams.delete")}
                onConfirm={remove}
            >
                <code>{deleting?.label}</code> {t("settings.teams.deleteBody")}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

function TemplateDetail({
    automator,
    template: tpl,
    functions,
    onCopy,
    onEdit,
    onDelete,
}: {
    automator: string;
    template: TeamTemplate;
    functions: TeamFunction[];
    onCopy: () => void;
    onEdit: (texts?: PlannerText[]) => void;
    onDelete: () => void;
}) {
    const t = useT();
    const mine = tpl.source === "user";
    const full = useAutomatorTemplate(automator, tpl.id).data?.template;
    const usedBy = (mine && tpl.used_by) || [];
    const texts = full?.planner_texts ?? [];
    const order = new Map(functions.map((f, i) => [f.id, i]));
    const label = new Map(functions.map((f) => [f.id, f.label]));
    const roster = [...tpl.roles].sort((a, b) => (order.get(a.function) ?? 99) - (order.get(b.function) ?? 99));
    return (
        <div className="flex flex-col gap-5 px-5 py-4">
            <header className="flex flex-col gap-3">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <h2 className="flex min-w-0 text-md font-medium text-foreground">
                        <CopyTitle text={tpl.label} />
                    </h2>
                    <span className="ml-auto flex items-center gap-1.5">
                        <Button size="xs" variant="outline" onClick={onCopy}>
                            <Copy />
                            {t("settings.teams.copy")}
                        </Button>
                        {mine ? (
                            <>
                                <Button size="xs" variant="outline" onClick={() => onEdit(full?.planner_texts)}>
                                    <Pencil />
                                    {t("settings.teams.edit")}
                                </Button>
                                <Button
                                    size="xs"
                                    variant="ghost"
                                    className="text-danger hover:bg-danger-subtle hover:text-danger"
                                    onClick={onDelete}
                                >
                                    <Trash2 />
                                    {t("settings.teams.delete")}
                                </Button>
                            </>
                        ) : null}
                    </span>
                </div>
                <PaneFacts
                    facts={[
                        {
                            label: t("settings.teams.source"),
                            value: <SourceTag source={mine ? "user" : "builtin"} />,
                        },
                        usedBy.length > 0 && {
                            label: t("settings.teams.usedBy"),
                            value: t("settings.teams.workspaces", { count: usedBy.length }),
                        },
                    ]}
                />
                {tpl.description ? (
                    <p className="text-sm text-muted-foreground select-text">{tpl.description}</p>
                ) : null}
            </header>
            <table className="w-full text-sm">
                <thead>
                    <tr className="border-b border-border text-left text-xs text-subtle-foreground">
                        <th className="w-px py-1.5 pr-4 font-medium whitespace-nowrap">{t("settings.teams.expert")}</th>
                        <th className="w-px py-1.5 pr-4 font-medium whitespace-nowrap">
                            {t("settings.teams.function")}
                        </th>
                        <th className="w-px py-1.5 pr-4 font-medium whitespace-nowrap">
                            {t("settings.teams.lifecycle")}
                        </th>
                        <th className="py-1.5 font-medium">{t("settings.teams.notes")}</th>
                    </tr>
                </thead>
                <tbody>
                    {roster.map((r) => (
                        <tr key={r.name} className="border-b border-border-subtle">
                            <td
                                className="py-2 pr-4 font-mono text-xs font-medium whitespace-nowrap text-foreground select-text"
                                title={r.name}
                            >
                                {roleLabel(r.name)}
                            </td>
                            <td className="py-2 pr-4 whitespace-nowrap">
                                <CategoryTag icon={Workflow}>{label.get(r.function) ?? r.function}</CategoryTag>
                            </td>
                            <td className="py-2 pr-4 whitespace-nowrap">
                                <CategoryTag icon={r.lifecycle === "resident" ? Pin : Zap}>
                                    {lifecycleText(t, r.lifecycle)}
                                </CategoryTag>
                            </td>
                            <td
                                className="max-w-0 truncate py-2 text-xs text-muted-foreground select-text"
                                title={r.description}
                            >
                                {r.description}
                            </td>
                        </tr>
                    ))}
                </tbody>
            </table>
            {texts.length ? (
                <table className="w-full text-sm">
                    <thead>
                        <tr className="border-b border-border text-left text-xs text-subtle-foreground">
                            <th className="w-px py-1.5 pr-4 font-medium whitespace-nowrap">
                                {t("settings.teams.plannerPush")}
                            </th>
                            <th className="w-px py-1.5 pr-4 font-medium whitespace-nowrap">
                                {t("settings.teams.source")}
                            </th>
                            <th className="py-1.5 font-medium">{t("settings.teams.pushBody")}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {texts.map((p) => (
                            <tr key={p.kind} className="border-b border-border-subtle align-top">
                                <td
                                    className="py-2 pr-4 font-mono text-xs font-medium whitespace-nowrap text-foreground"
                                    title={p.hint ? `${p.kind}\n${p.hint}` : p.kind}
                                >
                                    {p.kind}
                                </td>
                                <td className="py-2 pr-4 whitespace-nowrap">
                                    <SourceTag source={p.text ? "user" : "builtin"} />
                                </td>
                                <td className="py-2 text-xs whitespace-pre-wrap text-muted-foreground select-text">
                                    {p.text || p.default}
                                </td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            ) : null}
            {tpl.skills?.length ? (
                <p className="text-xs text-muted-foreground">
                    {t("settings.teams.skills")}{" "}
                    <span className="font-mono text-foreground">{tpl.skills.join(", ")}</span>
                </p>
            ) : null}
        </div>
    );
}
