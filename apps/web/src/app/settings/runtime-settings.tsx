import { Loader2, RotateCcw } from "lucide-react";
import * as React from "react";
import { formatDuration, Skeleton } from "@ocellus/design";
import { Alert, AlertDescription } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@ocellus/design";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import { DockerImageSelect } from "@/agent/workspace/docker-image-select";
import { useT } from "@/i18n";
import type { MessageKey, T } from "@/i18n";
import { submitOnShortcut } from "@/keyboard";
import { patchRuntimeSettings, useRuntimeSettings } from "@/agent/lib/client";
import { cn } from "@ocellus/design";
import { SettingsHead } from "./settings-head";

/** 一节设置的值表; 时长字段为 Go duration 字符串 (如 30s, 15m). */
type Values = Record<string, string | number>;
type Settings = Record<SectionId, Values>;
interface SettingsView {
    settings: Settings;
    defaults: Settings;
}

type SectionId = "assistant" | "model" | "session" | "tool" | "shell" | "sandbox";

/** 单行定义; 双键形式为 [默认值, 上限] 一对. */
interface RowDef {
    label: MessageKey;
    hint: MessageKey;
    keys: [string] | [string, string];
    unit?: MessageKey;
    textarea?: MessageKey; // 占位提示键
    select?: Record<string, MessageKey>; // 取值 -> 界面名
    duration?: true; // Go duration 字符串, 默认值按本地时长显示
    off?: { value: string; label: MessageKey }; // 表示 "不限" 一类特殊值的取值与界面名
}

const GO_UNITS: Record<string, number> = { ns: 1e-6, us: 1e-3, µs: 1e-3, ms: 1, s: 1000, m: 60_000, h: 3_600_000 };

/** Go duration 字符串 (如 1h30m, 500ms) 换算为毫秒; 不合法时返回 null. */
function goDurationMs(value: string): number | null {
    const parts = [...value.trim().matchAll(/(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g)];
    if (!parts.length || parts.map((p) => p[0]).join("") !== value.trim()) return null;
    return parts.reduce((ms, [, n, unit]) => ms + Number(n) * GO_UNITS[unit], 0);
}

/** 设置值的界面写法: 特殊值显示其名称, 时长按本地单位, 选项显示界面名, 数量带单位. */
function shownValue(t: T, row: RowDef, value: string): string {
    if (row.off && value === row.off.value) return t(row.off.label);
    if (row.select?.[value]) return t(row.select[value]);
    if (row.duration) {
        const ms = goDurationMs(value);
        if (ms !== null) return formatDuration(t, ms, ms < 1000 ? "milliseconds" : "seconds");
    }
    return row.unit && value !== "" ? `${value} ${t(row.unit)}` : value;
}

const SECTIONS: { id: SectionId; title: MessageKey; note?: MessageKey; rows: RowDef[] }[] = [
    {
        id: "assistant",
        title: "settings.runtime.assistant.title",
        rows: [
            {
                label: "settings.runtime.assistant.name",
                hint: "settings.runtime.assistant.name.hint",
                keys: ["name"],
            },
        ],
    },
    {
        id: "model",
        title: "settings.runtime.model.title",
        rows: [
            {
                label: "settings.runtime.model.retries",
                hint: "settings.runtime.model.retries.hint",
                keys: ["max_retries"],
                unit: "settings.runtime.unit.times",
            },
            {
                label: "settings.runtime.model.requestTimeout",
                hint: "settings.runtime.model.requestTimeout.hint",
                keys: ["request_timeout"],
                duration: true,
            },
            {
                label: "settings.runtime.model.idleTimeout",
                hint: "settings.runtime.model.idleTimeout.hint",
                keys: ["idle_timeout"],
                duration: true,
            },
        ],
    },
    {
        id: "session",
        title: "settings.runtime.session.title",
        note: "settings.runtime.session.note",
        rows: [
            {
                label: "settings.runtime.session.rounds",
                hint: "settings.runtime.session.rounds.hint",
                keys: ["max_concurrent_rounds"],
                unit: "settings.runtime.unit.rounds",
            },
            {
                label: "settings.runtime.session.depth",
                hint: "settings.runtime.session.depth.hint",
                keys: ["max_depth"],
                unit: "settings.runtime.unit.levels",
            },
            {
                label: "settings.runtime.session.roundTimeout",
                hint: "settings.runtime.session.roundTimeout.hint",
                keys: ["round_timeout", "round_timeout_max"],
                duration: true,
            },
            {
                label: "settings.runtime.session.turns",
                hint: "settings.runtime.session.turns.hint",
                keys: ["max_turns", "max_turns_max"],
                unit: "settings.runtime.unit.turns",
                off: { value: "-1", label: "settings.runtime.unlimited" },
            },
            {
                label: "settings.runtime.session.stopExitWait",
                hint: "settings.runtime.session.stopExitWait.hint",
                keys: ["stop_exit_wait"],
                duration: true,
            },
        ],
    },
    {
        id: "tool",
        title: "settings.runtime.tool.title",
        note: "settings.runtime.tool.note",
        rows: [
            {
                label: "settings.runtime.tool.timeout",
                hint: "settings.runtime.tool.timeout.hint",
                keys: ["timeout", "timeout_max"],
                duration: true,
            },
            {
                label: "settings.runtime.tool.hookTimeout",
                hint: "settings.runtime.tool.hookTimeout.hint",
                keys: ["hook_timeout", "hook_timeout_max"],
                duration: true,
            },
        ],
    },
    {
        id: "shell",
        title: "settings.runtime.shell.title",
        rows: [
            {
                label: "settings.runtime.shell.toBackground",
                hint: "settings.runtime.shell.toBackground.hint",
                keys: ["bash_timeout"],
                duration: true,
            },
            {
                label: "settings.runtime.shell.backgroundLimit",
                hint: "settings.runtime.shell.backgroundLimit.hint",
                keys: ["timeout"],
                duration: true,
            },
            {
                label: "settings.runtime.shell.outputCap",
                hint: "settings.runtime.shell.outputCap.hint",
                keys: ["max_output_mb"],
                unit: "settings.runtime.unit.mb",
            },
            {
                label: "settings.runtime.shell.running",
                hint: "settings.runtime.shell.running.hint",
                keys: ["max_running"],
                unit: "settings.runtime.unit.commands",
            },
            {
                label: "settings.runtime.shell.keepOutputs",
                hint: "settings.runtime.shell.keepOutputs.hint",
                keys: ["keep_outputs"],
                unit: "settings.runtime.unit.outputs",
            },
        ],
    },
    {
        id: "sandbox",
        title: "settings.runtime.sandbox.title",
        note: "settings.runtime.sandbox.note",
        rows: [
            {
                label: "settings.runtime.sandbox.mode",
                hint: "settings.runtime.sandbox.mode.hint",
                keys: ["mode"],
                select: {
                    docker: "settings.runtime.sandbox.mode.docker",
                    local: "settings.runtime.sandbox.mode.local",
                },
            },
            {
                label: "settings.runtime.sandbox.socket",
                hint: "settings.runtime.sandbox.socket.hint",
                keys: ["docker_socket"],
            },
            { label: "settings.runtime.sandbox.image", hint: "settings.runtime.sandbox.image.hint", keys: ["image"] },
            {
                label: "settings.runtime.sandbox.idleStop",
                hint: "settings.runtime.sandbox.idleStop.hint",
                keys: ["idle_stop"],
                duration: true,
                off: { value: "0s", label: "settings.runtime.never" },
            },
            {
                label: "settings.runtime.sandbox.env",
                hint: "settings.runtime.sandbox.env.hint",
                keys: ["env"],
                textarea: "settings.runtime.sandbox.env.placeholder",
            },
        ],
    },
];

export function RuntimeSettings({ ids }: { ids: SectionId[] }) {
    const t = useT();
    const { data, error } = useRuntimeSettings<SettingsView>();
    const [saved, setSaved] = React.useState<SettingsView | null>(null);
    const view = saved ?? data;
    if (error) {
        return (
            <Alert variant="destructive">
                <AlertDescription>{error}</AlertDescription>
            </Alert>
        );
    }
    if (!view)
        return (
            <>
                {SECTIONS.filter((sec) => ids.includes(sec.id)).map((sec) => (
                    <section key={sec.id} className="@container" aria-busy="true">
                        <SettingsHead
                            title={ids.length > 1 ? t(sec.title) : undefined}
                            note={sec.note && t(sec.note)}
                            actions={
                                <Button variant="ghost" size="sm" disabled>
                                    <RotateCcw /> {t("settings.runtime.restoreDefaults")}
                                </Button>
                            }
                        />
                        <div className="mt-4 border-t border-border">
                            {sec.rows.map((row) => (
                                <SettingRow
                                    key={row.keys[0]}
                                    row={row}
                                    form={{}}
                                    defaults={{}}
                                    onChange={() => {}}
                                    loading
                                />
                            ))}
                        </div>
                    </section>
                ))}
            </>
        );
    return (
        <>
            {SECTIONS.filter((sec) => ids.includes(sec.id)).map((sec) => (
                // 按服务端返回值重建表单状态
                <SettingsSection
                    key={`${sec.id}:${JSON.stringify(view.settings[sec.id])}`}
                    def={sec}
                    solo={ids.length === 1}
                    values={view.settings[sec.id]}
                    defaults={view.defaults[sec.id]}
                    onSaved={setSaved}
                />
            ))}
        </>
    );
}

const asForm = (v: Values) => Object.fromEntries(Object.entries(v).map(([k, x]) => [k, String(x)]));
const same = (a: Record<string, string>, b: Record<string, string>) => Object.keys(a).every((k) => a[k] === b[k]);

function SettingsSection({
    def,
    solo,
    values,
    defaults,
    onSaved,
}: {
    solo: boolean;
    def: (typeof SECTIONS)[number];
    values: Values;
    defaults: Values;
    onSaved: (v: SettingsView) => void;
}) {
    const t = useT();
    const initial = asForm(values);
    const fallback = asForm(defaults);
    const [form, setForm] = React.useState(initial);
    const [saving, setSaving] = React.useState(false);
    const [err, setErr] = React.useState<string | null>(null);
    const dirty = !same(form, initial);
    const set = (k: string, v: string) => {
        setForm((f) => ({ ...f, [k]: v }));
        setErr(null);
    };
    const save = async () => {
        setSaving(true);
        // 按默认值类型将数值字段转回 number
        const body = Object.fromEntries(
            Object.entries(form).map(([k, v]) => [k, typeof defaults[k] === "number" ? Number(v) : v]),
        );
        const res = await patchRuntimeSettings<SettingsView>({ [def.id]: body });
        setSaving(false);
        if (res.ok && res.data) onSaved(res.data);
        else if (!res.ok) setErr(res.message);
    };
    return (
        <section id={def.id} className="@container scroll-mt-4">
            <SettingsHead
                title={solo ? undefined : t(def.title)}
                note={def.note && t(def.note)}
                actions={
                    <Button
                        variant="ghost"
                        size="sm"
                        disabled={saving || same(form, fallback)}
                        onClick={() => setForm(fallback)}
                        title={t("settings.runtime.fillDefaults")}
                    >
                        <RotateCcw /> {t("settings.runtime.restoreDefaults")}
                    </Button>
                }
            />
            <form
                className="mt-4 border-t border-border"
                onSubmit={(e) => {
                    e.preventDefault();
                    if (dirty && !saving) void save();
                }}
                onKeyDown={submitOnShortcut}
            >
                {def.rows.map((row) => (
                    <SettingRow key={row.keys[0]} row={row} form={form} defaults={fallback} onChange={set} />
                ))}
                {(dirty || saving) && (
                    <div className="flex animate-in items-center gap-2 border-t border-border-subtle py-2.5 duration-300 fade-in-0">
                        <span className={cn("flex-1 text-xs", err ? "text-danger" : "text-subtle-foreground")}>
                            {err ?? t("settings.runtime.unsaved")}
                        </span>
                        <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            disabled={saving}
                            onClick={() => setForm(initial)}
                        >
                            {t("settings.runtime.discard")}
                        </Button>
                        <Button type="submit" size="sm" disabled={saving}>
                            {saving && <Loader2 className="animate-spin" />}
                            {t("settings.runtime.save")}
                        </Button>
                    </div>
                )}
            </form>
        </section>
    );
}

function SettingRow({
    row,
    form,
    defaults,
    onChange,
    loading = false,
}: {
    loading?: boolean;
    row: RowDef;
    form: Record<string, string>;
    defaults: Record<string, string>;
    onChange: (k: string, v: string) => void;
}) {
    const t = useT();
    const pair = row.keys.length === 2;
    const label = t(row.label);
    const unit = row.unit ? t(row.unit) : "";
    const fallback = row.keys.map((k) => (k in defaults ? shownValue(t, row, defaults[k]) : "")).join(" / ");
    return (
        <div
            className={cn(
                "flex min-h-13 gap-4 border-t border-border-subtle py-2.5 first:border-t-0 @max-xl:flex-col @max-xl:items-stretch @max-xl:gap-1.5",
                row.textarea ? "items-start" : "items-center",
            )}
        >
            <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-baseline gap-x-2 text-sm font-medium">
                    {label}
                    {!row.textarea && (loading || fallback !== "") && (
                        <span className="min-w-0 font-mono text-xs font-normal break-all text-subtle-foreground">
                            {loading ? (
                                <Skeleton className="inline-block h-2.5 w-20 align-middle" />
                            ) : (
                                t("settings.runtime.defaultValue", { value: fallback })
                            )}
                        </span>
                    )}
                </p>
                <p className="mt-0.5 text-xs text-muted-foreground">{t(row.hint)}</p>
            </div>
            <div className="w-full max-w-sm shrink-0 text-sm">
                {loading ? (
                    <Skeleton className={cn("block w-full rounded-lg", row.textarea ? "min-h-16" : "h-8")} />
                ) : row.keys[0] === "image" ? (
                    <DockerImageSelect
                        key={form.docker_socket.trim()}
                        label={label}
                        socket={form.docker_socket.trim()}
                        value={form.image}
                        onChange={(image) => onChange("image", image)}
                    />
                ) : row.select ? (
                    <Select value={form[row.keys[0]]} onValueChange={(v) => onChange(row.keys[0], v)}>
                        <SelectTrigger aria-label={label} className="w-full">
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            {Object.entries(row.select).map(([opt, key]) => (
                                <SelectItem key={opt} value={opt}>
                                    {t(key)}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                ) : row.textarea ? (
                    <Textarea
                        aria-label={label}
                        value={form[row.keys[0]]}
                        onChange={(e) => onChange(row.keys[0], e.target.value)}
                        placeholder={t(row.textarea)}
                        spellCheck={false}
                        rows={5}
                        className="w-full font-mono text-xs"
                    />
                ) : (
                    <div className="flex gap-1.5">
                        {row.keys.map((k, i) => (
                            <InputGroup key={k} className="min-w-0 flex-1">
                                {pair && (
                                    <InputGroupAddon>
                                        {i === 0 ? t("settings.runtime.default") : t("settings.runtime.cap")}
                                    </InputGroupAddon>
                                )}
                                <InputGroupInput
                                    aria-label={
                                        pair
                                            ? t(i === 0 ? "settings.runtime.ariaDefault" : "settings.runtime.ariaCap", {
                                                  label,
                                              })
                                            : label
                                    }
                                    value={form[k]}
                                    onChange={(e) => onChange(k, e.target.value)}
                                    inputMode={row.unit ? "numeric" : undefined}
                                    className="text-xs tabular-nums"
                                />
                                {unit && <InputGroupAddon>{unit}</InputGroupAddon>}
                            </InputGroup>
                        ))}
                    </div>
                )}
            </div>
        </div>
    );
}
