import { BarChart3, BookOpen, FilePlus2, Plus, Save, Trash2 } from "lucide-react";
import { Link, useLiveSearch, useSearchParam, useSearchParams } from "@/navigation";

import * as React from "react";
import { CopyTitle, itemHover, pane, paneHead, paneList, panePage, textLink } from "@ocellus/design";
import { searchKeywords } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { EmptyState, ListEmpty } from "@ocellus/design";
import { Field } from "@ocellus/design";
import { FormDialog } from "@ocellus/design";
import CodeField from "@/editor/code-field";
import { FileIcon } from "@/components/file-icon";
import { Markdown } from "@ocellus/design";
import { FilterBar } from "@ocellus/design";
import { HeaderAction, LedgerLayout } from "@ocellus/design";
import { PaneSkeleton } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { SourceTag } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { CodeFrame, Skeleton } from "@ocellus/design";
import { TablePagination } from "@ocellus/design";
import { useT } from "@/i18n";
import { PaneFacts } from "../pane-facts";
import { useShortcut } from "@/keyboard";
import {
    createSkill,
    deleteSkill,
    deleteSkillFile,
    useSkillFile,
    useSkillFiles,
    useSkills,
    writeSkillFile,
} from "@/agent/lib/client";
import { roleLabel } from "@/agent/lib/meta";
import type { AgentSkill } from "@/agent/lib/types";
import { useLocalList } from "@ocellus/design";
import { cn } from "@ocellus/design";

type Filter = "all" | "external" | "plugin";

const SKILL_MD = "SKILL.md";

export default function SkillsPage() {
    const t = useT();
    const skills = useSkills();
    const [filter, setFilter] = useSearchParam<Filter>("source", "all");
    const [query, setQuery] = useLiveSearch();
    const [selected, setSelected] = React.useState<string | null>(useSearchParams().get("name"));
    const [creating, setCreating] = React.useState(false);
    const list = skills.data ?? [];
    const external = list.filter(isExternal);
    const q = query.trim().toLowerCase();
    const shown = searchKeywords(
        list.filter((s) => filter === "all" || (filter === "external") === isExternal(s)),
        q,
        (s) => [s.name, s.description],
    );
    const current = list.find((s) => s.name === selected) ?? shown[0] ?? null;
    const paged = useLocalList(shown, `${filter}:${q}`);
    const { pageSize, setPage } = paged;
    // 深链（?name=）或新建项跨页时对齐页码
    // biome-ignore lint/correctness/useExhaustiveDependencies: 只在选中项或数据变化时对齐
    React.useEffect(() => {
        const i = shown.findIndex((s) => s.name === selected);
        if (i >= 0) setPage(Math.floor(i / pageSize) + 1);
    }, [selected, skills.data]);

    return (
        <LedgerLayout
            className={panePage}
            title={t("settings.skills")}
            description={t("settings.skills.description")}
            search={
                <FilterBar
                    placeholder={t("settings.skills.searchPlaceholder")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                />
            }
            refresh={skills}
            create={
                <HeaderAction icon={Plus} primary onClick={() => setCreating(true)}>
                    {t("settings.skills.new")}
                </HeaderAction>
            }
            tabs={
                <Segmented
                    value={filter}
                    onChange={setFilter}
                    ariaLabel={t("settings.skills.source")}
                    options={[
                        { value: "all", label: t("settings.skills.all"), count: list.length || undefined },
                        {
                            value: "external",
                            label: t("settings.skills.external"),
                            count: external.length || undefined,
                        },
                        {
                            value: "plugin",
                            label: t("settings.skills.plugin"),
                            count: list.length - external.length || undefined,
                        },
                    ]}
                />
            }
        >
            {skills.error && list.length === 0 ? (
                <ListEmpty kind="error" message={skills.error} onRetry={skills.reload} />
            ) : skills.loading && list.length === 0 ? (
                <PaneSkeleton />
            ) : (
                <div className="flex min-h-0 flex-1 @max-3xl:flex-col">
                    <section aria-label={t("settings.skills.listLabel")} className={paneList}>
                        <div className={paneHead}>
                            <span>Skill</span>
                        </div>
                        {shown.length === 0 ? (
                            list.length ? (
                                <ListEmpty
                                    kind="filtered"
                                    size="sm"
                                    onClear={() => {
                                        setQuery("");
                                        setFilter("all");
                                    }}
                                />
                            ) : (
                                <ListEmpty kind="never" size="sm" icon={BookOpen} noun={t("settings.skills.nouns")} />
                            )
                        ) : (
                            <>
                                <ul className="min-h-0 flex-1 overflow-y-auto">
                                    {paged.items.map((s) => (
                                        <SkillItem
                                            key={s.name}
                                            skill={s}
                                            selected={s.name === current?.name}
                                            onSelect={() => setSelected(s.name)}
                                        />
                                    ))}
                                </ul>
                                <TablePagination
                                    compact
                                    page={paged.page}
                                    pageSize={paged.pageSize}
                                    total={paged.total}
                                    onPageChange={paged.setPage}
                                    className="h-10 px-3"
                                />
                            </>
                        )}
                    </section>
                    <section aria-label={t("settings.skills.detailLabel")} className={cn(pane, "min-w-0 flex-1")}>
                        {current ? (
                            <SkillDetail
                                key={current.name}
                                skill={current}
                                onChanged={skills.reload}
                                onDeleted={() => {
                                    setSelected(null);
                                    skills.reload();
                                }}
                            />
                        ) : (
                            <EmptyState
                                size="sm"
                                icon={BookOpen}
                                title={t("settings.skills.detailLabel")}
                                hint={t("settings.skills.pick")}
                            />
                        )}
                    </section>
                </div>
            )}

            <NewSkillDialog
                open={creating}
                onOpenChange={setCreating}
                onCreated={(name) => {
                    setSelected(name);
                    skills.reload();
                }}
            />
        </LedgerLayout>
    );
}

function SkillItem({ skill: s, selected, onSelect }: { skill: AgentSkill; selected: boolean; onSelect: () => void }) {
    const t = useT();
    return (
        <li>
            <button
                type="button"
                aria-current={selected ? "true" : undefined}
                onClick={onSelect}
                className={cn(
                    "flex w-full flex-col gap-0.5 border-b border-border px-3 py-2.5 text-left outline-none transition-colors focus-ring focus-visible:ring-inset",
                    selected ? "bg-fill-strong" : itemHover,
                )}
            >
                <span className="flex min-w-0 items-center gap-2">
                    <span className="min-w-0 truncate font-mono text-xs font-medium text-foreground">{s.name}</span>
                    <SkillSource skill={s} className="ml-auto" />
                </span>
                <span className={cn("truncate text-xs", s.error ? "text-danger" : "text-muted-foreground")}>
                    {s.error ? t("settings.skills.invalid", { error: s.error }) : s.description}
                </span>
            </button>
        </li>
    );
}

const isExternal = (s: AgentSkill) => s.scope !== "plugin";

function SkillSource({ skill: s, className }: { skill: AgentSkill; className?: string }) {
    return isExternal(s) ? (
        <SourceTag source="external" className={className} />
    ) : (
        <SourceTag source="plugin" name={s.plugin} className={className} />
    );
}

function SkillDetail({
    skill: s,
    onChanged,
    onDeleted,
}: {
    skill: AgentSkill;
    onChanged: () => void;
    onDeleted: () => void;
}) {
    const t = useT();
    const files = useSkillFiles(s.name);
    const [path, setPath] = React.useState(SKILL_MD);
    const file = useSkillFile(s.name, path);
    const [drafts, setDrafts] = React.useState<Record<string, string>>({});
    const [saveError, setSaveError] = React.useState("");
    const [saving, setSaving] = React.useState(false);
    const [adding, setAdding] = React.useState(false);
    const [deleting, setDeleting] = React.useState<"skill" | "file" | null>(null);

    const saved = file.data?.path === path ? file.data.content : undefined;
    const content = drafts[path] ?? saved ?? "";
    const dirty = drafts[path] !== undefined && drafts[path] !== saved;
    const list = files.data ?? [];
    const ordered = [SKILL_MD, ...list.filter((f) => f !== SKILL_MD)];

    const save = async () => {
        if (!dirty || saving) return;
        setSaving(true);
        const res = await writeSkillFile(s.name, path, content);
        setSaving(false);
        if (!res.ok) {
            setSaveError(res.message);
            return;
        }
        setSaveError("");
        setDrafts(({ [path]: _, ...rest }) => rest);
        file.reload();
        if (path === SKILL_MD) onChanged();
    };
    // 仅外部 Skill 可编辑；无改动时也拦截保存快捷键
    useShortcut("save", () => (isExternal(s) ? void save() : false));

    const roles = s.error
        ? t("settings.skills.noRoles")
        : s.roles.length
          ? s.roles.map((r, i) => (
                <React.Fragment key={r}>
                    {i > 0 ? ", " : ""}
                    <Link href={`/settings/roles?name=${encodeURIComponent(r)}`} title={r} className={textLink}>
                        {roleLabel(r)}
                    </Link>
                </React.Fragment>
            ))
          : t("settings.skills.noRoles");

    return (
        <>
            <div className="flex shrink-0 flex-col gap-3 border-b border-border px-4 py-3">
                <div className="flex min-w-0 items-center gap-2">
                    <h3 className="flex min-w-0 font-mono text-sm font-medium">
                        <CopyTitle text={s.name} />
                    </h3>
                    <div className="ml-auto flex items-center gap-1">
                        <Button size="xs" variant="ghost" asChild title={t("settings.skills.statsTitle")}>
                            <Link href="/usage?view=skills">
                                <BarChart3 className="size-3.5" />
                                {t("settings.skills.stats")}
                            </Link>
                        </Button>
                        {isExternal(s) ? (
                            <Button
                                size="icon-xs"
                                variant="ghost"
                                muted
                                title={t("settings.skills.deleteSkillTitle")}
                                aria-label={t("settings.skills.deleteSkillOne", { name: s.name })}
                                className="hover:text-danger"
                                onClick={() => setDeleting("skill")}
                            >
                                <Trash2 className="size-3.5" />
                            </Button>
                        ) : null}
                    </div>
                </div>
                <PaneFacts
                    facts={[
                        { label: t("settings.skills.source"), value: <SkillSource skill={s} /> },
                        { label: t("settings.skills.referencedBy"), value: <span>{roles}</span> },
                    ]}
                />
                {s.error ? (
                    <p className="rounded-md bg-danger-subtle px-2.5 py-1.5 text-xs text-danger select-text">
                        {t("settings.skills.invalid", { error: s.error })}
                    </p>
                ) : null}
            </div>

            <CodeFrame
                flush
                value={path}
                onValueChange={(next) => {
                    setPath(next);
                    setSaveError("");
                }}
                ariaLabel={t("settings.skills.files")}
                files={ordered.map((f) => ({
                    value: f,
                    icon: <FileIcon name={f} className="size-3.5" />,
                    note: drafts[f] !== undefined ? <span className="text-warning">•</span> : undefined,
                }))}
                toolbar={
                    isExternal(s) ? (
                        <>
                            <Button
                                size="icon-xs"
                                variant="ghost"
                                muted
                                title={t("settings.skills.newFile")}
                                aria-label={t("settings.skills.newFile")}
                                onClick={() => setAdding(true)}
                            >
                                <FilePlus2 className="size-3.5" />
                            </Button>
                            {path !== SKILL_MD ? (
                                <Button
                                    size="icon-xs"
                                    variant="ghost"
                                    muted
                                    title={t("settings.skills.deleteFileOne", { path })}
                                    aria-label={t("settings.skills.deleteFileOne", { path })}
                                    className="hover:text-danger"
                                    onClick={() => setDeleting("file")}
                                >
                                    <Trash2 className="size-3.5" />
                                </Button>
                            ) : null}
                            <Button size="xs" busy={saving} disabled={!dirty} onClick={() => void save()}>
                                <Save className="size-3.5" />
                                {t("settings.skills.save")}
                            </Button>
                        </>
                    ) : undefined
                }
            >
                {saveError ? (
                    <p className="shrink-0 bg-danger-subtle px-4 py-2 text-xs text-danger">{saveError}</p>
                ) : null}
                <div className="relative flex min-h-0 flex-1">
                    {file.error && saved === undefined ? (
                        <p className="m-auto text-xs text-danger">{file.error}</p>
                    ) : saved === undefined ? (
                        <Skeleton className="m-4 h-40 flex-1 rounded-lg" />
                    ) : isExternal(s) ? (
                        <CodeField
                            path={`${s.name}/${path}`}
                            value={content}
                            onChange={(text) => setDrafts((d) => ({ ...d, [path]: text }))}
                            className="h-full w-full"
                        />
                    ) : path.endsWith(".md") ? (
                        <div className="min-h-0 flex-1 overflow-y-auto px-6 pt-3 pb-8 text-sm">
                            <Markdown value={saved} />
                        </div>
                    ) : (
                        <pre className="min-h-0 flex-1 overflow-auto px-4 py-3 font-mono text-xs leading-5 whitespace-pre-wrap select-text">
                            {saved}
                        </pre>
                    )}
                </div>
            </CodeFrame>

            <NewFileDialog
                open={adding}
                onOpenChange={setAdding}
                skill={s.name}
                onCreated={(p) => {
                    files.reload();
                    setPath(p);
                }}
            />
            <ConfirmDialog
                open={deleting !== null}
                onOpenChange={(o) => !o && setDeleting(null)}
                title={
                    deleting === "skill"
                        ? t("settings.skills.deleteSkillQuestion")
                        : t("settings.skills.deleteFileQuestion")
                }
                onConfirm={async () => {
                    if (deleting === "skill") {
                        const res = await deleteSkill(s.name);
                        if (!res.ok) return res.message;
                        onDeleted();
                        return;
                    }
                    const res = await deleteSkillFile(s.name, path);
                    if (!res.ok) return res.message;
                    setDrafts(({ [path]: _, ...rest }) => rest);
                    setPath(SKILL_MD);
                    files.reload();
                }}
            >
                {deleting === "skill" ? (
                    <>
                        {t("settings.skills.deleteSkillBefore")} <code>skills/{s.name}/</code>{" "}
                        {t("settings.skills.deleteSkillAfter")}
                    </>
                ) : (
                    <>
                        {t("settings.skills.deleteFileBefore")} <code>{path}</code>
                        {t("settings.skills.deleteFileAfter")}
                    </>
                )}
            </ConfirmDialog>
        </>
    );
}

function NewSkillDialog({
    open,
    onOpenChange,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onCreated: (name: string) => void;
}) {
    const t = useT();
    const [name, setName] = React.useState("");
    const [description, setDescription] = React.useState("");
    React.useEffect(() => {
        if (open) {
            setName("");
            setDescription("");
        }
    }, [open]);
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("settings.skills.new")}
            submitText={t("settings.skills.create")}
            canSubmit={name.trim() !== "" && description.trim() !== ""}
            onSubmit={async () => {
                const res = await createSkill(name.trim(), description);
                if (!res.ok) return res.message;
                onCreated(name.trim());
            }}
        >
            <Field label={t("settings.skills.name")} htmlFor="skill-name" required hint={t("settings.skills.nameHint")}>
                <Input
                    id="skill-name"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder={t("settings.skills.namePlaceholder")}
                    className="font-mono"
                    autoFocus
                />
            </Field>
            <Field
                label={t("settings.skills.descriptionLabel")}
                htmlFor="skill-description"
                required
                hint={t("settings.skills.descriptionHint")}
            >
                <Input
                    id="skill-description"
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder={t("settings.skills.descriptionPlaceholder")}
                />
            </Field>
        </FormDialog>
    );
}

function NewFileDialog({
    open,
    onOpenChange,
    skill,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    skill: string;
    onCreated: (path: string) => void;
}) {
    const t = useT();
    const [path, setPath] = React.useState("references/");
    React.useEffect(() => {
        if (open) setPath("references/");
    }, [open]);
    const target = path.trim();
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("settings.skills.newFile")}
            submitText={t("settings.skills.create")}
            canSubmit={target !== "" && !target.endsWith("/") && target !== SKILL_MD}
            onSubmit={async () => {
                const res = await writeSkillFile(skill, target, "");
                if (!res.ok) return res.message;
                onCreated(target);
            }}
        >
            <Field label={t("settings.skills.path")} htmlFor="skill-file" required hint={t("settings.skills.pathHint")}>
                <Input
                    id="skill-file"
                    value={path}
                    onChange={(e) => setPath(e.target.value)}
                    className="font-mono"
                    autoFocus
                />
            </Field>
        </FormDialog>
    );
}
