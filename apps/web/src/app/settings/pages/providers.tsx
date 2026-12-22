import {
    ArrowDownAZ,
    Check,
    CloudDownload,
    Copy,
    GripVertical,
    Loader2,
    OctagonX,
    Plug,
    Plus,
    RotateCcw,
    RotateCw,
    Server,
    SlidersHorizontal,
    Star,
    Trash2,
    Users,
    X,
} from "lucide-react";
import {
    type Announcements,
    closestCenter,
    DndContext,
    type DragEndEvent,
    KeyboardSensor,
    type Modifier,
    PointerSensor,
    type UniqueIdentifier,
    useSensor,
    useSensors,
} from "@dnd-kit/core";
import {
    arrayMove,
    SortableContext,
    sortableKeyboardCoordinates,
    useSortable,
    verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import * as React from "react";
import { toast } from "sonner";
import { CategoryTag, initialTile, StatusBadge } from "@ocellus/design";
import { ConfirmDialog } from "@ocellus/design";
import { InlineError, ListEmpty } from "@ocellus/design";
import { Field } from "@ocellus/design";
import { ListLine, ListLineAction, ListLineFacts, ListLineRow } from "@ocellus/design";
import { CardRowsSkeleton } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { EnabledBadge } from "@ocellus/design";
import { Alert, AlertTitle } from "@ocellus/design";
import { Button, HeaderAction } from "@ocellus/design";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@ocellus/design";
import {
    Input,
    InputGroup,
    InputGroupAddon,
    InputGroupButton,
    InputGroupDivider,
    InputGroupInput,
} from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@ocellus/design";
import { useLocale, useT } from "@/i18n";
import type { MessageKey } from "@/i18n";
import {
    applyProvider,
    deleteProvider,
    probeProvider,
    recoverModel,
    saveModelPriority,
    saveProvider,
    useModelPriority,
    useProviders,
} from "@/agent/lib/client";
import { ModelFaultBadge } from "@/agent/harness/workspace/model-picker";
import { type ModelChoice, modelRef, orderModels } from "@/agent/lib/model-ref";
import type { AgentModel, AgentProbeResult, AgentProvider } from "@/agent/lib/types";
import { cn, isHttpUrl, listItemAction } from "@ocellus/design";
import { SettingsHead } from "../settings-head";
import { SettingsActions } from "../settings-layout";

const KIND_LABEL: Record<string, MessageKey> = {
    anthropic: "settings.providers.kind.anthropic",
    openai: "settings.providers.kind.openai",
};
const DEFAULT_BASE: Record<string, string> = {
    anthropic: "https://api.anthropic.com",
    openai: "https://api.openai.com/v1",
};

const NEW: AgentProvider = {
    id: 0,
    name: "",
    kind: "anthropic",
    base_url: "",
    models: [],
    has_key: false,
    created_at: "",
    updated_at: "",
};

type Row = AgentModel & { key: number };
let seq = 0;

const meta = "inline-flex min-w-0 items-baseline gap-2";

export default function ProvidersPage() {
    const t = useT();
    const providers = useProviders();
    const priority = useModelPriority();
    // 新建与复制共用一张未保存的草稿卡片, 保存才落库; n 让复制另一个供应商时重新装载卡片
    const [draft, setDraft] = React.useState<{ n: number; provider: AgentProvider } | null>(null);
    const startDraft = (provider: AgentProvider) => setDraft((d) => ({ n: (d?.n ?? 0) + 1, provider }));
    // 复制全部配置 (协议, 地址, 模型及其参数), 不含 API Key
    const copyOf = (p: AgentProvider): AgentProvider => ({
        ...NEW,
        name: t("settings.providers.copyName", { name: p.name }),
        kind: p.kind,
        base_url: p.base_url,
        models: p.models.map((m) => ({ ...m })),
    });
    const adding = Boolean(draft);
    const list = providers.data ?? [];

    return (
        <section>
            <SettingsActions
                refresh={providers}
                create={
                    <HeaderAction icon={Plus} primary disabled={adding} onClick={() => startDraft(NEW)}>
                        {t("settings.providers.add")}
                    </HeaderAction>
                }
            />
            <SettingsHead note={t("settings.providers.note")} />

            <div className="mt-4">
                {providers.loading && !providers.data ? (
                    <CardRowsSkeleton rows={2} avatar />
                ) : adding || list.length > 0 ? (
                    <ListLine as="div" topBorder>
                        {draft ? (
                            <ProviderCard
                                key={`draft:${draft.n}`}
                                provider={draft.provider}
                                priority={priority}
                                isNew
                                onClose={() => setDraft(null)}
                            />
                        ) : null}
                        {list.map((p) => (
                            <ProviderCard
                                key={`${p.id}:${JSON.stringify(p)}`}
                                provider={p}
                                priority={priority}
                                onCopy={adding ? undefined : () => startDraft(copyOf(p))}
                            />
                        ))}
                    </ListLine>
                ) : null}
                {providers.error && !providers.data ? (
                    <ListEmpty kind="error" message={providers.error} onRetry={providers.reload} />
                ) : providers.error ? (
                    <InlineError message={providers.error} onRetry={providers.reload} className="py-3" />
                ) : null}
                {providers.data && !list.length && !adding ? (
                    <ListEmpty kind="never" icon={Server} noun={t("settings.providers.nouns")} />
                ) : null}
            </div>
            {list.some((p) => p.models.length) ? <ModelPriority providers={list} saved={priority} /> : null}
        </section>
    );
}

/** 模型优先级: 首项为默认模型; 模型故障时先由别名相同的模型接替, 再按此顺序选用可用模型. 拖动 (或聚焦把手后用空格与方向键) 调整, 放下即整体保存. */
function ModelPriority({ providers, saved }: { providers: AgentProvider[]; saved: readonly string[] }) {
    const t = useT();
    // 调整后先按本地顺序显示, 设置重新读回 (saved 换成新的一份) 后撤掉, 避免先闪回旧顺序
    const [pending, setPending] = React.useState<{ order: string[]; from: readonly string[] } | null>(null);
    const ordered = orderModels(providers, pending?.order ?? saved);
    const refs = ordered.map(modelRef);
    React.useEffect(() => {
        if (pending && saved !== pending.from) setPending(null);
    }, [pending, saved]);
    const sensors = useSensors(
        useSensor(PointerSensor),
        useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
    );

    const drop = async ({ active, over }: DragEndEvent) => {
        if (!over || active.id === over.id) return;
        const next = arrayMove(refs, refs.indexOf(String(active.id)), refs.indexOf(String(over.id)));
        setPending({ order: next, from: saved });
        const res = await saveModelPriority(next);
        if (!res.ok) {
            setPending(null);
            toast.error(res.message);
        }
    };

    // 读屏播报: active 的名称与 at 所在的位次
    const place = (active: UniqueIdentifier, at: UniqueIdentifier = active) => {
        const model = ordered[refs.indexOf(String(active))]?.model;
        return {
            name: model?.name || model?.id || String(active),
            position: refs.indexOf(String(at)) + 1,
            total: refs.length,
        };
    };
    const accessibility = {
        screenReaderInstructions: { draggable: t("settings.providers.reorderHelp") },
        announcements: {
            onDragStart: ({ active }) => t("settings.providers.reorderPicked", place(active.id)),
            onDragOver: ({ active, over }) => t("settings.providers.reorderMoved", place(active.id, over?.id)),
            onDragEnd: ({ active, over }) => t("settings.providers.reorderDropped", place(active.id, over?.id)),
            onDragCancel: ({ active }) => t("settings.providers.reorderCanceled", place(active.id)),
        } satisfies Announcements,
    };

    return (
        <div className="mt-8">
            <SettingsHead title={t("settings.providers.priority")} note={t("settings.providers.priorityNote")} />
            <DndContext
                accessibility={accessibility}
                sensors={sensors}
                collisionDetection={closestCenter}
                modifiers={[verticalOnly]}
                onDragEnd={(e) => void drop(e)}
            >
                <SortableContext items={refs} strategy={verticalListSortingStrategy} disabled={Boolean(pending)}>
                    <ListLine as="div" topBorder className="mt-3" data-model-priority="">
                        {ordered.map((c, i) => (
                            <PriorityRow key={refs[i]} id={refs[i]} choice={c} rank={i + 1} />
                        ))}
                    </ListLine>
                </SortableContext>
            </DndContext>
        </div>
    );
}

const verticalOnly: Modifier = ({ transform }) => ({ ...transform, x: 0 });

function PriorityRow({ id, choice: c, rank }: { id: string; choice: ModelChoice; rank: number }) {
    const t = useT();
    const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({
        id,
        attributes: { roleDescription: t("settings.providers.reorderRole") },
    });
    const fault = c.provider.faults?.[c.model.id];
    const recover = async () => {
        const res = await recoverModel(c.provider.id, c.model.id);
        if (!res.ok) toast.error(res.message);
    };
    return (
        <ListLineRow
            as="div"
            ref={setNodeRef}
            style={{ transform: transform ? `translate3d(0, ${transform.y}px, 0)` : undefined, transition }}
            className={cn(isDragging && "z-10 bg-background [&>[data-list-line-head]]:bg-fill-strong")}
            lead={
                <span className="flex items-center gap-1">
                    <button
                        type="button"
                        ref={setActivatorNodeRef}
                        {...attributes}
                        {...listeners}
                        aria-label={t("settings.providers.reorder")}
                        className={cn(listItemAction, "-ml-1 cursor-grab touch-none active:cursor-grabbing")}
                    >
                        <GripVertical className="size-3.5" />
                    </button>
                    <span className="w-5 text-center text-xs text-muted-foreground tabular-nums">{rank}</span>
                </span>
            }
            title={<span className="block truncate">{c.model.name || c.model.id}</span>}
            sub={<ListLineFacts facts={[{ text: c.model.id, className: "font-mono" }, c.provider.name]} />}
            meta={
                rank === 1 || fault ? (
                    <>
                        {fault ? <ModelFaultBadge fault={fault} /> : null}
                        {rank === 1 ? (
                            <CategoryTag icon={Star}>{t("settings.providers.defaultModel")}</CategoryTag>
                        ) : null}
                    </>
                ) : undefined
            }
            actions={
                fault ? (
                    <ListLineAction
                        icon={RotateCcw}
                        label={t("settings.providers.recover")}
                        onClick={() => void recover()}
                    />
                ) : undefined
            }
        />
    );
}

function ProviderCard({
    provider: p,
    priority,
    isNew,
    onClose,
    onCopy,
}: {
    provider: AgentProvider;
    /** 已保存的模型优先级, 由列表统一读取. */
    priority: readonly string[];
    isNew?: boolean;
    onClose?: () => void;
    /** 以此供应商的已保存配置开一张新建草稿; 已有草稿时为空 (按钮禁用). */
    onCopy?: () => void;
}) {
    const t = useT();
    const locale = useLocale();
    const draftID = React.useId();
    // 草稿卡片排在列表顶部, 从下方的供应商复制时滚到它
    React.useEffect(() => {
        if (isNew) document.getElementById(draftID)?.scrollIntoView({ block: "nearest" });
    }, [isNew, draftID]);
    const [open, setOpen] = React.useState(Boolean(isNew));
    const [name, setName] = React.useState(p.name);
    const [kind, setKind] = React.useState<"anthropic" | "openai">(p.kind);
    const [baseUrl, setBaseUrl] = React.useState(p.base_url);
    const [apiKey, setApiKey] = React.useState("");
    const [models, setModels] = React.useState<Row[]>(() =>
        p.models.length ? p.models.map((m) => ({ ...m, key: ++seq })) : [{ id: "", name: "", key: ++seq }],
    );
    const [saving, setSaving] = React.useState(false);
    const [error, setError] = React.useState("");
    const [deleting, setDeleting] = React.useState(false);
    const [applying, setApplying] = React.useState(false);

    const trimmedBase = baseUrl.trim().replace(/\/+$/, "");
    const moved = kind !== p.kind || trimmedBase !== (p.base_url ?? "");
    const creds = apiKey.trim()
        ? { provider_id: isNew ? undefined : p.id, kind, base_url: baseUrl.trim(), api_key: apiKey.trim() }
        : !isNew && p.has_key && !moved
          ? { provider_id: p.id, kind, base_url: baseUrl.trim() }
          : null;
    const credsKey = JSON.stringify(creds);
    const urlError = baseUrl.trim() && !isHttpUrl(baseUrl.trim()) ? t("settings.providers.badUrl") : "";
    const [probe, setProbe] = React.useState<{ key: string; result?: AgentProbeResult } | null>(null);
    const current = probe?.key === credsKey ? probe : null;
    const modelsWithID = models.filter((m) => m.id.trim());
    const ids = new Set(modelsWithID.map((m) => m.id.trim()));
    // 批量应用取已保存模型中优先级最高的一个, 忽略未保存编辑
    const applyTarget = orderModels([p], priority)[0]?.model;

    const applyAll = async () => {
        if (!applyTarget) return;
        const res = await applyProvider(p.id, applyTarget.id);
        if (!res.ok) return res.message;
        toast.success(
            t("settings.providers.applied", {
                model: res.data?.name || applyTarget.name || applyTarget.id,
                count: res.data?.sessions ?? 0,
            }),
        );
    };

    const runProbe = async () => {
        if (!creds || urlError) return;
        const key = credsKey;
        setProbe({ key });
        try {
            const result = await probeProvider(creds);
            setProbe((x) => (x?.key === key ? { key, result } : x));
        } catch (e) {
            setProbe((x) => (x?.key === key ? { key, result: { ok: false, message: (e as Error).message } } : x));
        }
    };

    const toggleRemote = (m: AgentModel) => {
        setModels((list) =>
            ids.has(m.id)
                ? list.filter((x) => x.id.trim() !== m.id)
                : [
                      ...list.filter((x) => x.id.trim()),
                      { ...m, name: m.name && m.name !== m.id ? m.name : m.id, key: ++seq },
                  ],
        );
    };

    const patch = (key: number, next: Partial<AgentModel>) => {
        setModels((list) => list.map((m) => (m.key === key ? { ...m, ...next } : m)));
    };

    const sortModels = () => {
        const collator = new Intl.Collator(locale, { numeric: true, sensitivity: "base" });
        const label = (m: Row) => m.name?.trim() || m.id.trim();
        setModels((list) =>
            list.toSorted((a, b) => {
                const x = label(a);
                const y = label(b);
                return Number(!x) - Number(!y) || collator.compare(x, y);
            }),
        );
    };

    const save = async () => {
        setSaving(true);
        setError("");
        const cleaned = modelsWithID.map((m) => ({
            id: m.id.trim(),
            name: m.name?.trim() || m.id.trim(),
            context_window: Number(m.context_window) || 0,
            max_tokens: Number(m.max_tokens) || 0,
            images: m.images,
            pdf: m.pdf,
            thinking_on: m.thinking_on,
            thinking_off: m.thinking_off,
        }));
        const res = await saveProvider(isNew ? 0 : p.id, {
            name: name.trim(),
            kind,
            base_url: baseUrl.trim(),
            api_key: apiKey.trim() || undefined,
            models: cleaned,
        });
        setSaving(false);
        if (!res.ok) {
            setError(res.message);
            return;
        }
        onClose?.();
    };

    const remove = async () => {
        const res = await deleteProvider(p.id);
        if (!res.ok) return res.message;
    };

    const field = "mt-1.5 w-full";
    const mono = "font-mono text-xs";

    return (
        <>
            <ListLineRow
                as="div"
                id={isNew ? draftID : undefined}
                open={open}
                onOpenChange={setOpen}
                lead={<span className={initialTile}>{(name || "?")[0].toUpperCase()}</span>}
                title={<span className="block truncate">{name || t("settings.providers.new")}</span>}
                sub={<ListLineFacts facts={[t("settings.providers.modelCount", { count: modelsWithID.length })]} />}
                meta={
                    <span className="flex items-center gap-1.5">
                        <CategoryTag icon={Plug}>{KIND_LABEL[kind] ? t(KIND_LABEL[kind]) : kind}</CategoryTag>
                        <EnabledBadge
                            size="sm"
                            on={Boolean(p.has_key || apiKey)}
                            labels={[t("settings.providers.keySet"), t("settings.providers.keyMissing")]}
                        />
                    </span>
                }
                contentClassName="pt-1 pb-4"
            >
                <div className="grid gap-4 sm:grid-cols-2">
                    <div className="text-sm font-medium">
                        <span>{t("settings.providers.name")}</span>
                        <Input
                            aria-label={t("settings.providers.name")}
                            className={field}
                            value={name}
                            onChange={(e) => setName(e.target.value)}
                            placeholder={t("settings.providers.namePlaceholder")}
                        />
                    </div>
                    <div className="text-sm font-medium">
                        <span>{t("settings.providers.protocol")}</span>
                        <Select value={kind} onValueChange={(v) => setKind(v as "anthropic" | "openai")}>
                            <SelectTrigger aria-label={t("settings.providers.protocol")} className={field}>
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                <SelectItem value="anthropic">{t(KIND_LABEL.anthropic)}</SelectItem>
                                <SelectItem value="openai">{t(KIND_LABEL.openai)}</SelectItem>
                            </SelectContent>
                        </Select>
                    </div>
                    <div className="text-sm font-medium">
                        <span>Base URL</span>
                        <Input
                            aria-label="Base URL"
                            className={cn(field, mono)}
                            value={baseUrl}
                            onChange={(e) => setBaseUrl(e.target.value)}
                            placeholder={DEFAULT_BASE[kind]}
                            aria-invalid={Boolean(urlError)}
                        />
                        <span className="mt-1.5 block text-xs font-normal text-subtle-foreground">
                            {urlError ||
                                (kind === "anthropic"
                                    ? t("settings.providers.baseHintAnthropic")
                                    : t("settings.providers.baseHintOpenai"))}
                        </span>
                    </div>
                    <div className="text-sm font-medium">
                        <span>API Key</span>
                        <Input
                            aria-label="API Key"
                            className={cn(field, mono)}
                            type="password"
                            autoComplete="off"
                            value={apiKey}
                            onChange={(e) => setApiKey(e.target.value)}
                            placeholder={
                                p.has_key ? t("settings.providers.keyKeep") : t("settings.providers.keyPlaceholder")
                            }
                        />
                        <span className="mt-1.5 block text-xs font-normal text-subtle-foreground">
                            {moved && p.has_key
                                ? t("settings.providers.keyReenter")
                                : t("settings.providers.keyEncrypted")}
                        </span>
                    </div>
                </div>

                <div className="mt-4 flex flex-wrap items-center gap-3">
                    <Button
                        variant="secondary"
                        size="sm"
                        disabled={!creds || Boolean(urlError) || Boolean(current && !current.result)}
                        onClick={() => void runProbe()}
                    >
                        {current && !current.result ? <Loader2 className="animate-spin" /> : <RotateCw />}
                        {t("settings.providers.test")}
                    </Button>
                    <ConnectionStatus
                        creds={Boolean(creds)}
                        result={current?.result}
                        running={Boolean(current && !current.result)}
                    />
                </div>

                <div className="mt-5">
                    <div className="mb-2 flex flex-wrap items-center gap-2">
                        <span className="text-sm font-medium">{t("settings.providers.models")}</span>
                        <span className="text-xs text-subtle-foreground">{t("settings.providers.modelsNote")}</span>
                        <Button
                            variant="ghost"
                            size="xs"
                            className="ml-auto text-muted-foreground"
                            disabled={modelsWithID.length < 2 || saving}
                            onClick={sortModels}
                        >
                            <ArrowDownAZ /> {t("settings.providers.sortModels")}
                        </Button>
                        <AgentModels
                            disabled={!creds || Boolean(urlError)}
                            probe={current}
                            onFetch={() => void runProbe()}
                            added={ids}
                            onToggle={toggleRemote}
                        />
                    </div>
                    <div className="flex flex-col gap-1.5">
                        {models.map((m) => (
                            <InputGroup key={m.key}>
                                <InputGroupInput
                                    aria-label={t("settings.providers.modelId")}
                                    value={m.id}
                                    onChange={(e) => patch(m.key, { id: e.target.value })}
                                    placeholder={t("settings.providers.modelIdPlaceholder")}
                                    className={cn(mono, "flex-[2]")}
                                />
                                <InputGroupDivider />
                                <InputGroupInput
                                    aria-label={t("settings.providers.alias")}
                                    value={m.name ?? ""}
                                    onChange={(e) => patch(m.key, { name: e.target.value })}
                                    placeholder={t("settings.providers.aliasPlaceholder")}
                                    className="flex-1"
                                />
                                <InputGroupDivider />
                                <InputGroupAddon>
                                    <ModelSettings model={m} kind={kind} onChange={(next) => patch(m.key, next)} />
                                    <InputGroupButton
                                        aria-label={t("settings.providers.removeModel")}
                                        title={t("settings.providers.remove")}
                                        onClick={() => setModels((list) => list.filter((x) => x.key !== m.key))}
                                    >
                                        <X />
                                    </InputGroupButton>
                                </InputGroupAddon>
                            </InputGroup>
                        ))}
                    </div>
                    <Button
                        variant="ghost"
                        size="xs"
                        className="mt-1.5 -ml-1.5 text-muted-foreground"
                        onClick={() => setModels((list) => [...list, { id: "", name: "", key: ++seq }])}
                    >
                        <Plus /> {t("settings.providers.addModel")}
                    </Button>
                </div>

                {error ? (
                    <Alert variant="destructive" className="mt-4">
                        <OctagonX />
                        <AlertTitle>{t("settings.providers.saveFailed", { error })}</AlertTitle>
                    </Alert>
                ) : null}

                <div className="mt-4 flex items-center gap-2">
                    {isNew ? (
                        <Button variant="ghost" size="sm" className="-ml-2.5" onClick={onClose}>
                            {t("settings.providers.cancel")}
                        </Button>
                    ) : (
                        <Button
                            variant="ghost"
                            size="sm"
                            className="-ml-2.5 text-danger hover:bg-danger-subtle hover:text-danger"
                            onClick={() => setDeleting(true)}
                        >
                            <Trash2 /> {t("settings.providers.delete")}
                        </Button>
                    )}
                    {!isNew && (
                        <Button
                            variant="ghost"
                            size="sm"
                            disabled={!onCopy}
                            title={t("settings.providers.copyHint")}
                            onClick={onCopy}
                        >
                            <Copy /> {t("settings.providers.copy")}
                        </Button>
                    )}
                    <div className="ml-auto flex items-center gap-2">
                        {!isNew && (
                            <Button
                                size="sm"
                                variant="secondary"
                                disabled={!p.has_key || !applyTarget}
                                title={
                                    applyTarget
                                        ? t("settings.providers.applyTitle", {
                                              model: applyTarget.name || applyTarget.id,
                                          })
                                        : t("settings.providers.noModels")
                                }
                                onClick={() => setApplying(true)}
                            >
                                <Users /> {t("settings.providers.applyAll")}
                            </Button>
                        )}
                        <Button
                            size="sm"
                            busy={saving}
                            disabled={saving || !name.trim() || Boolean(urlError) || !modelsWithID.length}
                            onClick={() => void save()}
                        >
                            {isNew ? t("settings.providers.create") : t("settings.providers.save")}
                        </Button>
                    </div>
                </div>
            </ListLineRow>

            <ConfirmDialog
                open={deleting}
                onOpenChange={setDeleting}
                title={t("settings.providers.deleteTitle", { name: p.name })}
                confirmText={t("settings.providers.deleteConfirm")}
                onConfirm={remove}
            >
                {t("settings.providers.deleteBody")}
            </ConfirmDialog>

            <ConfirmDialog
                open={applying}
                onOpenChange={setApplying}
                title={t("settings.providers.applyQuestion", {
                    model: applyTarget?.name || applyTarget?.id || t("settings.providers.thisModel"),
                })}
                confirmText={t("settings.providers.apply")}
                onConfirm={applyAll}
            >
                {t("settings.providers.applyBody")}
            </ConfirmDialog>
        </>
    );
}

type Acceptance = "auto" | "on" | "off";

function ModelSettings({
    model,
    kind,
    onChange,
}: {
    model: Row;
    kind: string;
    onChange: (next: Partial<AgentModel>) => void;
}) {
    const t = useT();
    const accepts = (field: "images" | "pdf", label: string, hint: string) => {
        const v = model[field];
        return (
            <Field label={label} hint={hint}>
                <Segmented
                    value={(v == null ? "auto" : v ? "on" : "off") as Acceptance}
                    onChange={(x) => onChange({ [field]: x === "auto" ? undefined : x === "on" })}
                    ariaLabel={label}
                    options={[
                        {
                            value: "auto",
                            label:
                                kind === "anthropic"
                                    ? t("settings.providers.acceptDefaultOn")
                                    : t("settings.providers.acceptDefaultOff"),
                        },
                        { value: "on", label: t("settings.providers.acceptOn") },
                        { value: "off", label: t("settings.providers.acceptOff") },
                    ]}
                />
            </Field>
        );
    };
    return (
        <Popover>
            <PopoverTrigger asChild>
                <InputGroupButton
                    aria-label={t("settings.providers.modelSettings")}
                    title={t("settings.providers.modelSettings")}
                    className={cn(
                        (model.context_window || model.max_tokens || model.images != null || model.pdf != null) &&
                            "text-brand-text",
                    )}
                >
                    <SlidersHorizontal />
                </InputGroupButton>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-72">
                <div className="flex flex-col gap-3">
                    <div className="text-xs font-medium">
                        <span>{t("settings.providers.contextWindowLabel")}</span>
                        <Input
                            aria-label={t("settings.providers.contextWindow")}
                            className="mt-1 h-8"
                            type="number"
                            min={0}
                            value={model.context_window || ""}
                            onChange={(e) => onChange({ context_window: Number(e.target.value) || 0 })}
                            placeholder={t("settings.providers.zeroDefault")}
                        />
                    </div>
                    <div className="text-xs font-medium">
                        <span>{t("settings.providers.maxOutputLabel")}</span>
                        <Input
                            aria-label={t("settings.providers.maxOutput")}
                            className="mt-1 h-8"
                            type="number"
                            min={0}
                            value={model.max_tokens || ""}
                            onChange={(e) => onChange({ max_tokens: Number(e.target.value) || 0 })}
                            placeholder={t("settings.providers.zeroDefault")}
                        />
                    </div>
                    {accepts("images", t("settings.providers.images"), t("settings.providers.imagesHint"))}
                    {accepts("pdf", t("settings.providers.pdf"), t("settings.providers.pdfHint"))}
                </div>
            </PopoverContent>
        </Popover>
    );
}

function ConnectionStatus({ creds, result, running }: { creds: boolean; result?: AgentProbeResult; running: boolean }) {
    const t = useT();
    if (running) return <StatusBadge status="run" label={t("settings.providers.connecting")} />;
    if (result?.ok)
        return (
            <StatusBadge
                status="done"
                label={
                    <span className={meta}>
                        <span>{t("settings.providers.connected")}</span>
                        {result.latency_ms != null ? (
                            <span className="tabular-nums">{result.latency_ms} ms</span>
                        ) : null}
                        {result.models ? (
                            <span>{t("settings.providers.modelCount", { count: result.models.length })}</span>
                        ) : null}
                    </span>
                }
            />
        );
    if (result && !result.ok)
        return (
            <StatusBadge
                status="fail"
                title={result.message}
                className="min-w-0 max-w-full shrink"
                label={<span className="truncate select-text">{result.message}</span>}
            />
        );
    return (
        <span className="text-xs text-subtle-foreground">
            {creds ? t("settings.providers.testHint") : t("settings.providers.testNeedsKey")}
        </span>
    );
}

function AgentModels({
    disabled,
    probe,
    onFetch,
    added,
    onToggle,
}: {
    disabled: boolean;
    probe: { result?: AgentProbeResult } | null;
    onFetch: () => void;
    added: Set<string>;
    onToggle: (m: AgentModel) => void;
}) {
    const t = useT();
    const result = probe?.result;
    return (
        <Popover
            onOpenChange={(open) => {
                if (open && (!probe || (result && !result.ok))) onFetch();
            }}
        >
            <PopoverTrigger asChild>
                <Button variant="ghost" size="xs" className="-mr-1.5 text-muted-foreground" disabled={disabled}>
                    <CloudDownload /> {t("settings.providers.fetch")}
                </Button>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-80 p-0">
                {!result ? (
                    <div className="flex items-center justify-center gap-2 py-10 text-sm text-muted-foreground">
                        <Loader2 className="size-4 animate-spin" /> {t("settings.providers.fetching")}
                    </div>
                ) : !result.ok ? (
                    <div className="flex flex-col items-start gap-2 p-3">
                        <p className="text-sm text-danger">{result.message}</p>
                        <Button variant="ghost" size="xs" className="text-muted-foreground" onClick={onFetch}>
                            <RotateCw /> {t("settings.providers.retry")}
                        </Button>
                    </div>
                ) : (
                    <Command className="bg-transparent">
                        <CommandInput placeholder={t("settings.providers.searchModels")} />
                        <div className="px-3 pt-2 text-xs text-subtle-foreground">
                            {t("settings.providers.fetchedCount", {
                                total: result.models?.length ?? 0,
                                added: (result.models ?? []).filter((m) => added.has(m.id)).length,
                            })}
                        </div>
                        <CommandList className="max-h-72">
                            <CommandEmpty />
                            <CommandGroup>
                                {(result.models ?? []).map((m) => (
                                    <CommandItem
                                        key={m.id}
                                        value={`${m.id} ${m.name ?? ""}`}
                                        onSelect={() => onToggle(m)}
                                    >
                                        <Check
                                            className={cn(
                                                "size-3.5",
                                                added.has(m.id) ? "text-brand-text" : "opacity-0",
                                            )}
                                        />
                                        <span className="min-w-0 flex-1 truncate font-mono text-xs">{m.id}</span>
                                        {m.name && m.name !== m.id ? (
                                            <span className="max-w-[45%] truncate text-xs text-subtle-foreground">
                                                {m.name}
                                            </span>
                                        ) : null}
                                    </CommandItem>
                                ))}
                            </CommandGroup>
                        </CommandList>
                        <button
                            type="button"
                            onClick={onFetch}
                            className="flex w-full items-center gap-1.5 border-t border-border-subtle px-3 py-2 text-xs text-muted-foreground hover:bg-fill active:bg-fill-strong"
                        >
                            <RotateCw className="size-3" /> {t("settings.providers.refetch")}
                        </button>
                    </Command>
                )}
            </PopoverContent>
        </Popover>
    );
}
