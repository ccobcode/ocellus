import {
    BookMarked,
    BrainCircuit,
    FolderKanban,
    type LucideIcon,
    MessageSquareQuote,
    Plus,
    Save,
    Undo2,
    UserRound,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useExitGuard } from "@/lib/exit-guard";
import { toast } from "sonner";
import { Tip } from "@ocellus/design";
import { searchKeywords } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { InlineError, ListEmpty } from "@ocellus/design";
import { Field } from "@ocellus/design";
import { FilterBar, FilterPills } from "@ocellus/design";
import { FormDialog } from "@ocellus/design";
import CodeField from "@/editor/code-field";
import { Markdown } from "@ocellus/design";
import { LinkBaseContext, OpenLinkContext } from "@ocellus/design";
import { HeaderAction, LedgerLayout } from "@ocellus/design";
import { ChoiceGroup } from "@ocellus/design";
import { CategoryTag } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { useT } from "@/i18n";
import { useShortcut } from "@/keyboard";
import { deleteMemory, saveMemory, useMemories, type MemoryFile } from "@/agent/lib/memories";
import { splitFrontmatter } from "@ocellus/design";
import { useLocalList } from "@ocellus/design";
import {
    PaneDelete,
    PaneDetail,
    PaneHeader,
    PaneItem,
    PaneList,
    PaneSkeleton,
    PaneTabs,
    Panes,
    paneBody,
    panePage,
} from "../panes";
import { useLiveSearch, useSearchParam } from "@/navigation";
import { WorkspaceFilter } from "@/window/workspace-filter";

const INDEX = "MEMORY.md";
const TYPES = ["user", "feedback", "project", "reference"] as const;
type MemoryType = (typeof TYPES)[number];

const TYPE_ICON: Record<MemoryType, LucideIcon> = {
    user: UserRound,
    feedback: MessageSquareQuote,
    project: FolderKanban,
    reference: BookMarked,
};
type Draft = { file: MemoryFile; content: string };
const fileKey = (scope: number, path: string) => `${scope}:${path}`;
const isDirty = (draft?: Draft) => Boolean(draft && draft.content !== draft.file.content);

export default function MemoriesPage() {
    const t = useT();
    const [workspace, setWorkspace] = useState(0);
    const memories = useMemories(workspace);
    const [query, setQuery] = useLiveSearch();
    const [type, setType] = useSearchParam<MemoryType | "">("type");
    const [selected, setSelected] = useState(INDEX);
    const [mode, setMode] = useState<"preview" | "edit">("preview");
    const [drafts, setDrafts] = useState<Record<string, Draft>>({});
    const [creating, setCreating] = useState(false);
    const [removing, setRemoving] = useState<MemoryFile | null>(null);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState("");
    const files = new Map((memories.data?.files ?? []).map((file) => [file.path, file]));
    for (const [key, draft] of Object.entries(drafts)) {
        if (key.startsWith(`${workspace}:`)) files.set(draft.file.path, draft.file);
    }
    const list = [...files.values()].sort(
        (a, b) => Number(b.path === INDEX) - Number(a.path === INDEX) || a.path.localeCompare(b.path),
    );
    const searched = searchKeywords(list, query, (file) => [file.name, file.path, file.description, file.content]);
    const shown = searched.filter((file) => !type || file.type === type);
    const current = shown.find((file) => file.path === selected) ?? shown[0];
    const key = current ? fileKey(workspace, current.path) : "";
    const draft = drafts[key];
    const content = draft?.content ?? current?.content ?? "";
    const dirty = isDirty(draft);
    const paged = useLocalList(shown, `${workspace}:${query}:${type}`);
    const unsaved = Object.values(drafts).some(isDirty);
    const selectedPage = Math.floor(shown.findIndex((file) => file.path === selected) / paged.pageSize) + 1;
    const setPage = paged.setPage;
    useEffect(() => {
        if (selectedPage > 0) setPage(selectedPage);
    }, [selectedPage, setPage]);
    useEffect(() => {
        if (!memories.data) return;
        setDrafts((all) => {
            const retained = Object.entries(all).filter(
                ([key, value]) => !key.startsWith(`${workspace}:`) || isDirty(value),
            );
            return retained.length === Object.keys(all).length ? all : Object.fromEntries(retained);
        });
    }, [memories.data, workspace]);

    useExitGuard(unsaved, "page");

    const refresh = () => {
        setDrafts((all) => Object.fromEntries(Object.entries(all).filter(([, value]) => isDirty(value))));
        memories.reload();
    };
    const save = async () => {
        if (!current || !draft || !dirty || saving) return;
        const savedKey = key;
        const submitted = draft.content;
        setSaving(true);
        setError("");
        try {
            const result = await saveMemory(workspace, current.path, submitted, draft.file.revision);
            if (!result.ok || !result.data) {
                setError(result.message);
                return;
            }
            const file = result.data;
            setDrafts((all) => ({
                ...all,
                [savedKey]: {
                    file,
                    content:
                        all[savedKey]?.content === submitted ? file.content : (all[savedKey]?.content ?? file.content),
                },
            }));
            memories.reload();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setSaving(false);
        }
    };
    useShortcut("save", () => void save());
    const choose = (path: string) => {
        const position = shown.findIndex((file) => file.path === path);
        if (position >= 0) setPage(Math.floor(position / paged.pageSize) + 1);
        setSelected(path);
        setError("");
    };
    const showFile = (path: string) => {
        let filename: string;
        try {
            filename = decodeURIComponent(path.replace(/^\.\//, "").split("#")[0]);
        } catch {
            return;
        }
        const target = list.find((file) => file.path === filename);
        if (!target) {
            toast.error(t("memory.missingFile", { path: filename }));
            return;
        }
        setQuery("");
        setType("");
        choose(target.path);
    };
    // 相对链接指向同作用域记忆文件并在本页切换；图片不解析（见 LinkBaseContext）
    const memoryLinkBase = (path: string, key: string) => (key === "href" ? path : undefined);
    const openMemoryLink = (href: string) => {
        if (/^[a-z][a-z\d+.-]*:/i.test(href)) return false;
        showFile(href);
        return true;
    };
    const createIndex = async () => {
        setSaving(true);
        setError("");
        try {
            const result = await saveMemory(workspace, INDEX, "# Memory\n\n", "");
            if (!result.ok || !result.data) {
                setError(result.message);
                return;
            }
            const file = result.data;
            setDrafts((all) => ({ ...all, [fileKey(workspace, INDEX)]: { file, content: file.content } }));
            setType("");
            setQuery("");
            choose(INDEX);
            setMode("edit");
            memories.reload();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setSaving(false);
        }
    };

    const indexAction = (
        <Button variant="outline" size="xs" disabled={saving} onClick={() => void createIndex()}>
            <Plus />
            {t("memory.createIndex")}
        </Button>
    );

    return (
        <LedgerLayout
            className={panePage}
            title={t("settings.memories")}
            description={t("settings.memories.description")}
            search={
                <FilterBar
                    placeholder={t("memory.search")}
                    draft={query}
                    onDraftChange={setQuery}
                    onSearch={setQuery}
                />
            }
            refresh={{ loading: memories.loading, reload: refresh }}
            create={
                <HeaderAction icon={Plus} primary onClick={() => setCreating(true)}>
                    {t("memory.new")}
                </HeaderAction>
            }
            tabs={
                <FilterPills
                    label={t("memory.type")}
                    value={type}
                    onChange={setType}
                    allCount={memories.data ? searched.length : undefined}
                    options={TYPES.map((kind) => ({
                        key: kind,
                        label: t(`memory.type.${kind}`),
                        count: memories.data ? searched.filter((file) => file.type === kind).length : undefined,
                    }))}
                />
            }
            organizationFilter={
                <WorkspaceFilter
                    label={t("memory.scope")}
                    value={String(workspace)}
                    onChange={(value) => {
                        setWorkspace(Number(value));
                        choose(INDEX);
                    }}
                    leading={[{ key: "0", label: t("memory.global") }]}
                    noAll
                    disabled={saving}
                />
            }
        >
            {memories.error && !memories.data ? (
                <ListEmpty kind="error" message={memories.error} onRetry={memories.reload} />
            ) : !memories.data ? (
                <PaneSkeleton />
            ) : (
                <>
                    {memories.error ? <InlineError message={memories.error} onRetry={memories.reload} /> : null}
                    {error ? (
                        <p role="alert" className="rounded-md bg-danger-subtle px-2.5 py-1.5 text-xs text-danger">
                            {error}
                        </p>
                    ) : null}
                    {!current ? (
                        list.length ? (
                            <ListEmpty
                                kind="filtered"
                                onClear={() => {
                                    setQuery("");
                                    setType("");
                                }}
                            />
                        ) : (
                            <ListEmpty
                                kind="never"
                                icon={BrainCircuit}
                                noun={t("memory.nouns")}
                                hint={<span className="font-mono select-text">{memories.data.directory}</span>}
                                action={indexAction}
                            />
                        )
                    ) : (
                        <Panes>
                            <PaneList
                                label={t("memory.list")}
                                paged={paged}
                                footer={files.has(INDEX) ? null : <div className="shrink-0 pb-4">{indexAction}</div>}
                            >
                                {paged.items.map((file) => (
                                    <PaneItem
                                        key={file.path}
                                        title={file.path === INDEX ? t("memory.index") : file.name || file.path}
                                        note={
                                            file.error ||
                                            (file.path === INDEX
                                                ? t("memory.indexSummary")
                                                : file.description || file.path)
                                        }
                                        danger={Boolean(file.error)}
                                        hint={file.path}
                                        meta={
                                            isDirty(drafts[fileKey(workspace, file.path)]) ? (
                                                <span
                                                    className="text-warning"
                                                    role="img"
                                                    aria-label={t("memory.unsaved")}
                                                >
                                                    •
                                                </span>
                                            ) : undefined
                                        }
                                        selected={file.path === current.path}
                                        onSelect={() => choose(file.path)}
                                    />
                                ))}
                            </PaneList>
                            <PaneDetail label={t("memory.detail")}>
                                <PaneHeader
                                    title={current.path === INDEX ? t("memory.index") : current.name || current.path}
                                    actions={
                                        <PaneDelete
                                            label={t("memory.delete")}
                                            disabled={saving}
                                            onClick={() => setRemoving(current)}
                                        />
                                    }
                                    facts={[
                                        {
                                            label: t("memory.path"),
                                            value: `${memories.data.directory}/${current.path}`,
                                            mono: true,
                                        },
                                        TYPES.includes(current.type as MemoryType) && {
                                            label: t("memory.type"),
                                            value: (
                                                <CategoryTag icon={TYPE_ICON[current.type as MemoryType]}>
                                                    {t(`memory.type.${current.type as MemoryType}`)}
                                                </CategoryTag>
                                            ),
                                        },
                                    ]}
                                    note={current.path === INDEX ? t("memory.indexHint") : current.description}
                                >
                                    {current.error ? (
                                        <p className="rounded-md bg-warning-subtle px-2.5 py-1.5 text-xs text-warning">
                                            {current.error}
                                        </p>
                                    ) : null}
                                </PaneHeader>
                                <PaneTabs
                                    value={mode}
                                    onChange={setMode}
                                    ariaLabel={t("memory.view")}
                                    tabs={[
                                        { value: "preview", label: t("memory.preview") },
                                        { value: "edit", label: t("memory.edit") },
                                    ]}
                                    toolbar={
                                        <>
                                            {dirty ? (
                                                <>
                                                    <span className="text-xs text-warning">{t("memory.unsaved")}</span>
                                                    <Tip label={t("memory.revert")}>
                                                        <Button
                                                            size="icon-xs"
                                                            variant="ghost"
                                                            aria-label={t("memory.revert")}
                                                            disabled={saving}
                                                            onClick={() =>
                                                                setDrafts((all) => {
                                                                    const { [key]: _, ...rest } = all;
                                                                    return rest;
                                                                })
                                                            }
                                                        >
                                                            <Undo2 className="size-3.5" />
                                                        </Button>
                                                    </Tip>
                                                </>
                                            ) : null}
                                            <Button
                                                size="xs"
                                                disabled={!dirty || saving}
                                                busy={saving}
                                                onClick={() => void save()}
                                            >
                                                <Save className="size-3.5" />
                                                {t("settings.skills.save")}
                                            </Button>
                                        </>
                                    }
                                >
                                    {mode === "edit" ? (
                                        <CodeField
                                            path={current.path}
                                            value={content}
                                            className="-mr-2 min-h-48 min-w-0 flex-1"
                                            onChange={(value) =>
                                                setDrafts((all) => ({
                                                    ...all,
                                                    [key]: { file: all[key]?.file ?? current, content: value },
                                                }))
                                            }
                                        />
                                    ) : (
                                        <div className={paneBody}>
                                            <LinkBaseContext.Provider value={memoryLinkBase}>
                                                <OpenLinkContext.Provider value={openMemoryLink}>
                                                    <Markdown value={splitFrontmatter(content).body} />
                                                </OpenLinkContext.Provider>
                                            </LinkBaseContext.Provider>
                                        </div>
                                    )}
                                </PaneTabs>
                            </PaneDetail>
                        </Panes>
                    )}
                </>
            )}
            <NewMemoryDialog
                key={workspace}
                open={creating}
                onOpenChange={setCreating}
                workspace={workspace}
                onCreated={(file) => {
                    setDrafts((all) => ({ ...all, [fileKey(workspace, file.path)]: { file, content: file.content } }));
                    setType("");
                    setQuery("");
                    choose(file.path);
                    setMode("preview");
                    memories.reload();
                }}
            />
            <ConfirmDialog
                open={removing !== null}
                onOpenChange={(open) => {
                    if (!open) setRemoving(null);
                }}
                title={t("memory.delete")}
                onConfirm={async () => {
                    if (!removing) return false;
                    const result = await deleteMemory(workspace, removing);
                    if (!result.ok) return result.message;
                    const deletedKey = fileKey(workspace, removing.path);
                    setDrafts((all) => {
                        const { [deletedKey]: _, ...rest } = all;
                        return rest;
                    });
                    choose(INDEX);
                    memories.reload();
                    return undefined;
                }}
            >
                <p className="mb-2 break-all font-mono text-xs">{removing?.path}</p>
                {isDirty(removing ? drafts[fileKey(workspace, removing.path)] : undefined) ? (
                    <p className="mb-2 text-warning">{t("memory.deleteDraft")}</p>
                ) : null}
                {t("memory.deleteHint")}
            </ConfirmDialog>
        </LedgerLayout>
    );
}

function NewMemoryDialog({
    open,
    onOpenChange,
    workspace,
    onCreated,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    workspace: number;
    onCreated: (file: MemoryFile) => void;
}) {
    const t = useT();
    const [filename, setFilename] = useState("");
    const [name, setName] = useState("");
    const [description, setDescription] = useState("");
    const [type, setType] = useState<MemoryType>("feedback");
    const [body, setBody] = useState("");
    useEffect(() => {
        if (open) {
            setFilename("");
            setName("");
            setDescription("");
            setType("feedback");
            setBody("");
        }
    }, [open]);
    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("memory.new")}
            size="lg"
            canSubmit={Boolean(filename.trim() && name.trim() && description.trim() && body.trim())}
            onSubmit={async () => {
                const path = filename.trim().endsWith(".md") ? filename.trim() : `${filename.trim()}.md`;
                if (path === INDEX) return t("memory.reservedIndex");
                if (path.startsWith(".") || /[/\\\r\n]/.test(path)) return t("memory.invalidFilename");
                const content = `---\nname: ${JSON.stringify(name.trim())}\ndescription: ${JSON.stringify(description.trim())}\ntype: ${type}\n---\n\n${body.trim()}\n`;
                const result = await saveMemory(workspace, path, content, "");
                if (!result.ok || !result.data) return result.message;
                onCreated(result.data);
                return undefined;
            }}
        >
            <div className="flex flex-col gap-4">
                <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
                    <Field label={t("memory.name")} htmlFor="new-memory-name" required>
                        <Input id="new-memory-name" value={name} onChange={(e) => setName(e.target.value)} />
                    </Field>
                    <Field
                        label={t("memory.filename")}
                        htmlFor="new-memory-filename"
                        required
                        hint={t("memory.filenameHint")}
                    >
                        <Input
                            id="new-memory-filename"
                            value={filename}
                            onChange={(e) => setFilename(e.target.value)}
                        />
                    </Field>
                </div>
                <Field label={t("memory.description")} htmlFor="new-memory-description" required>
                    <Input
                        id="new-memory-description"
                        value={description}
                        onChange={(e) => setDescription(e.target.value)}
                    />
                </Field>
                <Field label={t("memory.type")}>
                    <ChoiceGroup<MemoryType>
                        layout="tiles"
                        columns={2}
                        value={type}
                        onChange={setType}
                        ariaLabel={t("memory.type")}
                        options={TYPES.map((kind) => ({
                            value: kind,
                            label: t(`memory.type.${kind}`),
                            description: t(`memory.type.${kind}.hint`),
                            icon: TYPE_ICON[kind],
                        }))}
                    />
                </Field>
                <Field label={t("memory.content")} required hint={t("memory.newHint")}>
                    <div className="h-52 overflow-hidden rounded-md border border-border">
                        <CodeField
                            path="memory.md"
                            value={body}
                            onChange={setBody}
                            placeholder={t("memory.bodyPlaceholder")}
                        />
                    </div>
                </Field>
            </div>
        </FormDialog>
    );
}
