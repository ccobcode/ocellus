import { Copy, Pencil, Pin, Star, Users, Workflow, Zap } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { CategoryTag, cn, SourceTag } from "@ocellus/design";
import { EMPTY_TEXT, EmptyState, ListEmpty } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { LedgerLayout } from "@ocellus/design";
import { Button } from "@ocellus/design";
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
import {
    PaneDelete,
    PaneDetail,
    PaneHeader,
    PaneItem,
    PaneList,
    PaneSkeleton,
    Panes,
    paneBody,
    panePage,
} from "../panes";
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
            className={panePage}
            title={t("settings.teams.title")}
            description={t("settings.teams.description")}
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
            ) : list.length === 0 ? (
                <ListEmpty kind="never" icon={Users} noun={t("settings.teams.nouns")} />
            ) : (
                <Panes>
                    <PaneList label={t("settings.teams.title")} alone={!developer}>
                        {list.map((tpl, i) => (
                            <PaneItem
                                key={tpl.id}
                                title={tpl.label}
                                tag={
                                    i === 0 ? (
                                        <CategoryTag icon={Star}>{t("settings.teams.default")}</CategoryTag>
                                    ) : null
                                }
                                note={tpl.description || EMPTY_TEXT}
                                meta={t("settings.teams.experts", { count: tpl.roles.length })}
                                selected={developer && tpl.id === current?.id}
                                onSelect={developer ? () => setSelected(tpl.id) : undefined}
                            />
                        ))}
                    </PaneList>
                    {developer ? (
                        <PaneDetail label={t("settings.teams.details")}>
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
                        </PaneDetail>
                    ) : null}
                </Panes>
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
        <>
            <PaneHeader
                title={tpl.label}
                actions={
                    <>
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
                                <PaneDelete label={t("settings.teams.delete")} onClick={onDelete} />
                            </>
                        ) : null}
                    </>
                }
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
                note={tpl.description}
            />
            <div className={cn(paneBody, "flex flex-col gap-6 pt-2")}>
                <table className="w-full text-sm">
                    <thead>
                        <tr className="border-b border-border text-left text-xs text-subtle-foreground">
                            <th className="w-px py-1.5 pr-4 font-medium whitespace-nowrap">
                                {t("settings.teams.expert")}
                            </th>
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
                                <td className="max-w-0 truncate py-2 text-xs text-muted-foreground select-text">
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
        </>
    );
}
