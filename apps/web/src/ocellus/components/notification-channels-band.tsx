import {
    Band,
    Button,
    ConfirmDialog,
    cn,
    EnabledBadge,
    Field,
    FormDialog,
    formatTime,
    InlineError,
    Input,
    ListEmpty,
    ListLine,
    ListLineAction,
    ListLineFacts,
    ListLineRow,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SkeletonLines,
    SwitchField,
} from "@ocellus/design";
import { CircleCheck, CircleSlash, type LucideIcon, Pencil, Plus, Send, Trash2 } from "lucide-react";
import * as React from "react";
import { type MessageKey, useLocale, useT } from "@/i18n";
import { saveWithUndo } from "@/ocellus/components/save-with-undo";
import {
    deleteNotificationChannel,
    NOTIFICATION_SCOPES,
    type NotificationChannel,
    type NotificationChannelInput,
    type NotificationEvent,
    type NotificationKind,
    type NotificationScope,
    saveNotificationChannel,
    testNotificationChannel,
    useNotificationChannels,
} from "@/ocellus/lib/client";

interface ServiceField {
    key: string;
    label: MessageKey;
    hint?: MessageKey;
    placeholder?: string;
    required?: boolean;
}

/** 各通知服务的表单：凭据一项，接收配置若干项；address 为列表中显示的接收地址。 */
const SERVICES: Record<
    NotificationKind,
    {
        label: string;
        icon: LucideIcon;
        secret: Omit<ServiceField, "key">;
        fields: ServiceField[];
        address: string;
        /** 收得到消息的前提，写在测试按钮旁。 */
        setup: MessageKey;
    }
> = {
    telegram: {
        label: "Telegram",
        icon: Send,
        secret: {
            label: "notifications.telegram.token",
            hint: "notifications.telegram.tokenHint",
            placeholder: "123456789:AAE...",
        },
        fields: [
            {
                key: "chat_id",
                label: "notifications.telegram.chat",
                hint: "notifications.telegram.chatHint",
                placeholder: "-1001234567890",
                required: true,
            },
            { key: "topic_id", label: "notifications.telegram.topic", hint: "notifications.telegram.topicHint" },
        ],
        address: "chat_id",
        setup: "notifications.telegram.setup",
    },
};

const KINDS = Object.keys(SERVICES) as NotificationKind[];

const EVENTS: NotificationEvent[] = ["finding_changed", "goal_met", "work_stopped"];

/** 渠道的可编辑字段；凭据不随渠道返回，留空即沿用。 */
const formOf = (c: NotificationChannel): NotificationChannelInput => ({
    name: c.name,
    kind: c.kind,
    settings: c.settings,
    secret: "",
    locale: c.locale,
    enabled: c.enabled,
    events: c.events,
    min_severity: c.min_severity,
});

/** 全局通知渠道：把漏洞、目标与工作停止的消息发往外部服务。 */
export function NotificationChannelsBand() {
    const t = useT();
    const channels = useNotificationChannels();
    const [editing, setEditing] = React.useState<NotificationChannel | "new" | null>(null);
    const [pendingDelete, setPendingDelete] = React.useState<NotificationChannel | null>(null);
    const items = channels.data?.items ?? [];

    const toggle = (c: NotificationChannel) => {
        const enabled = !c.enabled;
        saveWithUndo(
            t,
            () => saveNotificationChannel(c.id, { ...formOf(c), enabled }),
            () => saveNotificationChannel(c.id, formOf(c)),
            t("common.toggled", { label: c.name, status: t(enabled ? "common.enabled" : "common.disabled") }),
        );
    };

    return (
        <>
            <Band
                title={t("notifications.channels")}
                note={t("notifications.channels.note")}
                actions={
                    <Button type="button" variant="outline" size="xs" onClick={() => setEditing("new")}>
                        <Plus className="size-3.5" />
                        {t("notifications.create")}
                    </Button>
                }
            >
                {channels.error && !channels.data ? (
                    <ListEmpty kind="error" size="sm" message={channels.error} onRetry={channels.reload} />
                ) : !channels.data ? (
                    <SkeletonLines lines={2} />
                ) : items.length > 0 ? (
                    <ListLine topBorder>
                        {items.map((c) => (
                            <ChannelRow
                                key={c.id}
                                channel={c}
                                onEdit={() => setEditing(c)}
                                onToggle={() => toggle(c)}
                                onDelete={() => setPendingDelete(c)}
                            />
                        ))}
                    </ListLine>
                ) : null}
            </Band>
            <ChannelDialog target={editing} onClose={() => setEditing(null)} />
            <ConfirmDialog
                open={pendingDelete !== null}
                onOpenChange={(o) => !o && setPendingDelete(null)}
                title={t("notifications.delete.title")}
                confirmText={t("common.delete")}
                onConfirm={async () => {
                    if (!pendingDelete) return false;
                    const res = await deleteNotificationChannel(pendingDelete.id);
                    return res.ok ? undefined : res.message;
                }}
            >
                {pendingDelete ? t("notifications.delete.desc", { name: pendingDelete.name }) : null}
            </ConfirmDialog>
        </>
    );
}

function ChannelRow({
    channel: c,
    onEdit,
    onToggle,
    onDelete,
}: {
    channel: NotificationChannel;
    onEdit: () => void;
    onToggle: () => void;
    onDelete: () => void;
}) {
    const t = useT();
    const service = SERVICES[c.kind];
    const Icon = service.icon;
    return (
        <ListLineRow
            lead={<Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />}
            title={<span className="block truncate">{c.name}</span>}
            sub={
                <>
                    <ListLineFacts
                        wrap
                        facts={[
                            service.label,
                            c.settings[service.address],
                            ...c.events.map((e) => t(`notifications.event.${e}`)),
                        ]}
                    />
                    <ListLineFacts
                        wrap
                        facts={[
                            c.last_error && {
                                text: t("notifications.lastError", { reason: c.last_error }),
                                className: "text-danger",
                            },
                            c.last_sent_at
                                ? t("notifications.lastSent", { time: formatTime(c.last_sent_at) })
                                : !c.last_error && t("notifications.neverSent"),
                        ]}
                    />
                </>
            }
            meta={<EnabledBadge on={c.enabled} size="sm" />}
            actions={
                <>
                    <ListLineAction icon={Pencil} label={t("common.edit")} onClick={onEdit} />
                    <ListLineAction
                        icon={c.enabled ? CircleSlash : CircleCheck}
                        label={t(c.enabled ? "common.disable" : "common.enable")}
                        onClick={onToggle}
                    />
                    <ListLineAction icon={Trash2} label={t("common.delete")} danger onClick={onDelete} />
                </>
            }
        />
    );
}

/** 表单的一组字段：组间以细线相隔，宽屏两栏，full 的字段占满一行。 */
function Section({ title, children }: { title: string; children: React.ReactNode }) {
    return (
        <section className="flex min-w-0 flex-col gap-3 border-t border-border-subtle pt-5 first:border-t-0 first:pt-0">
            <h3 className="text-sm font-medium text-foreground">{title}</h3>
            <div className="grid grid-cols-1 gap-x-4 gap-y-3 sm:grid-cols-2">{children}</div>
        </section>
    );
}

const full = "sm:col-span-2";

function ChannelDialog({ target, onClose }: { target: NotificationChannel | "new" | null; onClose: () => void }) {
    const t = useT();
    const locale = useLocale();
    const uid = React.useId();
    const channel = target === "new" ? null : target;
    const [form, setForm] = React.useState<NotificationChannelInput | null>(null);
    React.useEffect(() => {
        if (target)
            setForm(
                channel
                    ? formOf(channel)
                    : {
                          name: "",
                          kind: "telegram",
                          settings: {},
                          secret: "",
                          locale,
                          enabled: true,
                          events: EVENTS,
                          min_severity: "low",
                      },
            );
    }, [target, channel, locale]);

    if (!form) return null;
    const set = (next: Partial<NotificationChannelInput>) => setForm({ ...form, ...next });
    const service = SERVICES[form.kind];
    // 换了通知服务后已存凭据不再适用
    const stored = channel?.kind === form.kind;
    const ready =
        form.name.trim() !== "" &&
        (stored || form.secret.trim() !== "") &&
        service.fields.every((f) => !f.required || form.settings[f.key]?.trim());

    return (
        <FormDialog
            open={target !== null}
            onOpenChange={(open) => !open && onClose()}
            title={t(channel ? "notifications.edit" : "notifications.create")}
            description={t("notifications.form.desc")}
            canSubmit={ready}
            resetKey={channel?.id ?? 0}
            onSubmit={async () => {
                const res = await saveNotificationChannel(channel?.id ?? null, form);
                return res.ok ? undefined : res.message;
            }}
        >
            <Section title={t("notifications.section.channel")}>
                <Field label={t("notifications.name")} htmlFor={`${uid}-name`} required>
                    <Input
                        id={`${uid}-name`}
                        autoFocus
                        maxLength={64}
                        value={form.name}
                        onChange={(e) => set({ name: e.target.value })}
                        placeholder={t("notifications.namePlaceholder")}
                    />
                </Field>
                <Field label={t("notifications.service")}>
                    <Select
                        value={form.kind}
                        onValueChange={(v) => set({ kind: v as NotificationKind, settings: {}, secret: "" })}
                    >
                        <SelectTrigger aria-label={t("notifications.service")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {KINDS.map((k) => (
                                <SelectItem key={k} value={k}>
                                    {SERVICES[k].label}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
                <SwitchField
                    label={t("notifications.enabled")}
                    className={full}
                    checked={form.enabled}
                    onCheckedChange={(enabled) => set({ enabled })}
                />
            </Section>

            <Section title={t("notifications.section.receive")}>
                <Field
                    label={t(service.secret.label)}
                    hint={service.secret.hint && t(service.secret.hint)}
                    htmlFor={`${uid}-secret`}
                    required={!stored}
                    className={full}
                >
                    <Input
                        id={`${uid}-secret`}
                        type="password"
                        autoComplete="off"
                        className="font-mono"
                        value={form.secret}
                        onChange={(e) => set({ secret: e.target.value })}
                        placeholder={stored ? t("notifications.secretKeep") : service.secret.placeholder}
                    />
                </Field>
                {service.fields.map((f) => (
                    <Field
                        key={f.key}
                        label={t(f.label)}
                        hint={f.hint && t(f.hint)}
                        htmlFor={`${uid}-${f.key}`}
                        required={f.required}
                    >
                        <Input
                            id={`${uid}-${f.key}`}
                            className="font-mono"
                            value={form.settings[f.key] ?? ""}
                            onChange={(e) => set({ settings: { ...form.settings, [f.key]: e.target.value } })}
                            placeholder={f.placeholder ?? t("notifications.optional")}
                        />
                    </Field>
                ))}
                <SendTest id={channel?.id ?? null} form={form} disabled={!ready} setup={t(service.setup)} />
            </Section>

            <Section title={t("notifications.section.events")}>
                {EVENTS.map((key) => (
                    <SwitchField
                        key={key}
                        label={t(`notifications.event.${key}`)}
                        hint={t(`notifications.event.${key}.hint`)}
                        className={key === "finding_changed" ? full : undefined}
                        checked={form.events.includes(key)}
                        onCheckedChange={(on) =>
                            set({ events: EVENTS.filter((e) => (e === key ? on : form.events.includes(e))) })
                        }
                    />
                ))}
                <Field label={t("notifications.scope")} right={t("notifications.scope.hint")}>
                    <Select
                        value={form.min_severity}
                        disabled={!form.events.includes("finding_changed")}
                        onValueChange={(v) => set({ min_severity: v as NotificationScope })}
                    >
                        <SelectTrigger aria-label={t("notifications.scope")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {NOTIFICATION_SCOPES.map((s) => (
                                <SelectItem key={s} value={s}>
                                    {t(`notifications.scope.${s}`)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                </Field>
                <Field label={t("notifications.locale")}>
                    <Select
                        value={form.locale}
                        onValueChange={(v) => set({ locale: v as NotificationChannelInput["locale"] })}
                    >
                        <SelectTrigger aria-label={t("notifications.locale")}>
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="zh-CN">{t("notifications.locale.zh")}</SelectItem>
                            <SelectItem value="en">English</SelectItem>
                        </SelectContent>
                    </Select>
                </Field>
            </Section>
        </FormDialog>
    );
}

/** 按当前表单发送测试消息：结果顶替按钮旁的说明 setup，表单改动后换回说明。 */
function SendTest({
    id,
    form,
    disabled,
    setup,
}: {
    id: number | null;
    form: NotificationChannelInput;
    disabled: boolean;
    setup: string;
}) {
    const t = useT();
    const [busy, setBusy] = React.useState(false);
    const [result, setResult] = React.useState<{ form: NotificationChannelInput; error: string } | null>(null);
    const shown = result?.form === form ? result : null;
    return (
        <div className={cn("flex min-w-0 items-center gap-3", full)}>
            <div className="min-w-0 flex-1 text-xs text-muted-foreground">
                {shown?.error ? (
                    <InlineError message={shown.error} />
                ) : (
                    <span role="status">{shown ? t("notifications.test.sent") : setup}</span>
                )}
            </div>
            <Button
                type="button"
                variant="outline"
                size="sm"
                busy={busy}
                disabled={disabled}
                onClick={async () => {
                    setBusy(true);
                    const res = await testNotificationChannel(id, form);
                    setBusy(false);
                    setResult({ form, error: res.ok ? "" : res.message });
                }}
            >
                {t("notifications.test")}
            </Button>
        </div>
    );
}
