import { Plus, Trash2 } from "lucide-react";
import * as React from "react";
import { roleLabel } from "@/agent/lib/meta";
import {
    lifecycleText,
    type PlannerText,
    type TeamFunction,
    type TeamRole,
    type TemplateDraft,
} from "@/agent/lib/team";
import { textLink } from "@ocellus/design";
import { Field } from "@ocellus/design";
import { Segmented } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { DialogAlert } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import { cn } from "@ocellus/design";
import { paneBody } from "./panes";

const NAME = /^[a-z][a-z0-9-]*$/;
/** 生命周期固定的职能。 */
const FIXED: Record<string, string> = {
    planner: "resident",
    reviewer: "oneshot",
    curator: "oneshot",
};

const PLACEHOLDER = /\{\{([^{}]*)\}\}/g;
const wrap = (names: string[]) => names.map((n) => `{{${n}}}`).join(" ");
/** 留空或与默认相同时提交空串以沿用默认正文。 */
const isDefault = (p: PlannerText) => !p.text.trim() || p.text.trim() === p.default.trim();
function textProblem(t: T, p: PlannerText): string {
    if (isDefault(p)) return "";
    const names = [...p.text.matchAll(PLACEHOLDER)].map((m) => m[1].trim());
    const unknown = [...new Set(names.filter((n) => !p.placeholders.includes(n)))];
    if (unknown.length)
        return t("settings.teamEditor.unknownPlaceholders", {
            names: wrap(unknown),
        });
    const missing = p.required.filter((n) => !names.includes(n));
    return missing.length ? t("settings.teamEditor.missingPlaceholders", { names: wrap(missing) }) : "";
}

function PlaceholderHint({ text: p }: { text: PlannerText }) {
    const t = useT();
    const optional = p.placeholders.filter((n) => !p.required.includes(n));
    if (!p.placeholders.length) return t("settings.teamEditor.noPlaceholders");
    return (
        <>
            {p.required.length ? (
                <>
                    {t("settings.teamEditor.required")} <span className="font-mono">{wrap(p.required)}</span>
                </>
            ) : null}
            {p.required.length && optional.length ? ", " : null}
            {optional.length ? (
                <>
                    {t("settings.teamEditor.optional")} <span className="font-mono">{wrap(optional)}</span>
                </>
            ) : null}
        </>
    );
}

/** 解析逗号或空白分隔的工具列表，保留 SessionSpawn(a, b) 括号内的逗号与空格。 */
function parseToolsInput(text: string): string[] {
    const out: string[] = [];
    let cur = "";
    let depth = 0;
    for (const ch of text) {
        if (ch === "(") depth++;
        else if (ch === ")" && depth > 0) depth--;
        if (depth === 0 && (ch === "," || ch === "\n" || ch === "\r" || /\s/.test(ch))) {
            const item = cur.trim();
            if (item) out.push(item);
            cur = "";
        } else {
            cur += ch;
        }
    }
    const last = cur.trim();
    if (last) out.push(last);
    return out;
}

interface Row extends TeamRole {
    key: number;
    /** 已存在的专家不可改名。 */
    saved: boolean;
    toolsText: string;
}

export function TeamEditor({
    initial,
    functions,
    onSave,
    onCancel,
}: {
    initial: TemplateDraft;
    functions: TeamFunction[];
    onSave: (draft: TemplateDraft) => Promise<string | undefined>;
    onCancel: () => void;
}) {
    const t = useT();
    const prefix = initial.roles.find((r) => r.name.includes(":"))?.name.split(":")[0] ?? "";
    const seq = React.useRef(0);
    const [label, setLabel] = React.useState(initial.label);
    const [description, setDescription] = React.useState(initial.description);
    const [rows, setRows] = React.useState<Row[]>(() =>
        initial.roles.map((r) => ({
            ...r,
            key: seq.current++,
            saved: true,
            toolsText: (r.tools ?? []).join(", "),
        })),
    );
    const [texts, setTexts] = React.useState<PlannerText[] | undefined>(() =>
        initial.planner_texts?.map((p) => ({ ...p, text: p.text || p.default })),
    );
    const setText = (kind: string, text: string) =>
        setTexts((prev) => prev?.map((p) => (p.kind === kind ? { ...p, text } : p)));
    const [busy, setBusy] = React.useState(false);
    const [error, setError] = React.useState("");

    const set = (key: number, patch: Partial<Row>) =>
        setRows((prev) => prev.map((r) => (r.key === key ? { ...r, ...patch } : r)));
    const add = () =>
        setRows((prev) => [
            ...prev,
            {
                key: seq.current++,
                saved: false,
                name: "",
                function: functions.find((f) => !FIXED[f.id])?.id ?? functions[0]?.id ?? "",
                description: "",
                lifecycle: "oneshot",
                tools: [],
                toolsText: "",
                prompt: "",
            },
        ]);

    const shortName = (name: string) => (name.includes(":") ? name.slice(name.indexOf(":") + 1) : name);
    const missing = functions.filter((f) => f.required && !rows.some((r) => r.function === f.id));
    const badName = rows.find((r) => !r.saved && !NAME.test(shortName(r.name)));
    const names = rows.map((r) => shortName(r.name));
    const dupe = names.find((n, i) => n && names.indexOf(n) !== i);
    const badText = texts?.find((p) => textProblem(t, p));
    const problem = !label.trim()
        ? t("settings.teamEditor.needName")
        : missing.length
          ? t("settings.teamEditor.missingFunctions", {
                functions: missing.map((f) => f.label).join(t("common.listSeparator")),
            })
          : badName
            ? t("settings.teamEditor.badName")
            : dupe
              ? t("settings.teamEditor.duplicateName", { name: dupe })
              : badText
                ? t("settings.teamEditor.badText", {
                      kind: badText.kind,
                      problem: textProblem(t, badText),
                  })
                : "";

    const save = async () => {
        setBusy(true);
        setError("");
        const message = await onSave({
            label: label.trim(),
            description: description.trim(),
            roles: rows.map(({ key: _key, saved, toolsText, tools: _tools, ...r }) => {
                const parsed = parseToolsInput(toolsText);
                return {
                    ...r,
                    name: saved ? r.name : prefix ? `${prefix}:${shortName(r.name)}` : shortName(r.name),
                    lifecycle: FIXED[r.function] ?? r.lifecycle,
                    description: r.description.trim(),
                    // 新增专家留空 tools 时省略该字段，由插件按职能填充默认工具列表
                    ...(saved || parsed.length ? { tools: parsed } : {}),
                    prompt: (r.prompt ?? "").trim(),
                };
            }),
            // 未加载 planner 推送正文时省略该字段，服务端沿用原值
            ...(texts
                ? {
                      planner_texts: texts.map((p) => ({
                          ...p,
                          text: isDefault(p) ? "" : p.text.trim(),
                      })),
                  }
                : {}),
        });
        setBusy(false);
        if (message) setError(message);
    };

    return (
        <form
            className={`${paneBody} flex flex-col gap-5 @3xl:pt-2`}
            onSubmit={(e) => {
                e.preventDefault();
                if (!problem && !busy) void save();
            }}
        >
            <Field label={t("settings.teamEditor.name")} htmlFor="team-label" required>
                <Input id="team-label" value={label} onChange={(e) => setLabel(e.target.value)} autoFocus />
            </Field>
            <Field label={t("settings.teamEditor.description")} htmlFor="team-description">
                <Textarea
                    id="team-description"
                    rows={2}
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                />
            </Field>
            <section className="flex flex-col gap-2">
                <header className="flex items-center gap-3">
                    <h3 className="text-sm font-medium text-foreground">{t("settings.teamEditor.experts")}</h3>
                    <span className="text-xs tabular-nums text-muted-foreground">{rows.length}</span>
                    <Button type="button" size="xs" variant="outline" className="ml-auto" onClick={add}>
                        <Plus />
                        {t("settings.teamEditor.addExpert")}
                    </Button>
                </header>
                <ul className="flex flex-col border-t border-border">
                    {rows.map((r) => {
                        const fixed = FIXED[r.function];
                        return (
                            <li key={r.key} className="flex flex-col gap-3 border-b border-border-subtle py-3">
                                <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto_auto] items-end gap-3 max-md:grid-cols-2">
                                    <Field label={t("settings.teamEditor.expertName")} required>
                                        {r.saved ? (
                                            <span
                                                className="flex h-8 items-center font-mono text-xs text-foreground"
                                                title={r.name}
                                            >
                                                {roleLabel(r.name)}
                                            </span>
                                        ) : (
                                            <Input
                                                value={shortName(r.name)}
                                                onChange={(e) => set(r.key, { name: e.target.value })}
                                                placeholder={t("settings.teamEditor.expertNamePlaceholder")}
                                                aria-label={t("settings.teamEditor.expertNameLabel")}
                                                className="font-mono text-xs"
                                            />
                                        )}
                                    </Field>
                                    <Field label={t("settings.teamEditor.function")} required>
                                        <Select value={r.function} onValueChange={(v) => set(r.key, { function: v })}>
                                            <SelectTrigger aria-label={t("settings.teamEditor.function")}>
                                                <SelectValue />
                                            </SelectTrigger>
                                            <SelectContent>
                                                {functions.map((f) => (
                                                    <SelectItem key={f.id} value={f.id}>
                                                        {f.label}
                                                        {f.hint ? (
                                                            <span className="ml-2 text-muted-foreground">{f.hint}</span>
                                                        ) : null}
                                                    </SelectItem>
                                                ))}
                                            </SelectContent>
                                        </Select>
                                    </Field>
                                    <Field label={t("settings.teamEditor.lifecycle")}>
                                        <Segmented
                                            value={fixed ?? r.lifecycle}
                                            onChange={(v) => set(r.key, { lifecycle: v })}
                                            ariaLabel={t("settings.teamEditor.lifecycle")}
                                            disabled={Boolean(fixed)}
                                            options={[
                                                {
                                                    value: "resident",
                                                    label: lifecycleText(t, "resident"),
                                                },
                                                {
                                                    value: "oneshot",
                                                    label: lifecycleText(t, "oneshot"),
                                                },
                                            ]}
                                        />
                                    </Field>
                                    <Button
                                        type="button"
                                        size="icon-xs"
                                        variant="ghost"
                                        aria-label={t("settings.teamEditor.removeOne", {
                                            name: roleLabel(r.name) || t("settings.teamEditor.thisExpert"),
                                        })}
                                        title={t("settings.teamEditor.remove")}
                                        className="mb-1 text-subtle-foreground hover:text-danger"
                                        onClick={() => setRows((prev) => prev.filter((x) => x.key !== r.key))}
                                    >
                                        <Trash2 />
                                    </Button>
                                </div>
                                <Field label={t("settings.teamEditor.description")}>
                                    <Input
                                        value={r.description}
                                        onChange={(e) => set(r.key, { description: e.target.value })}
                                        aria-label={t("settings.teamEditor.expertDescription")}
                                    />
                                </Field>
                                <Field label={t("settings.teamEditor.tools")} hint={t("settings.teamEditor.toolsHint")}>
                                    <Input
                                        value={r.toolsText}
                                        onChange={(e) => set(r.key, { toolsText: e.target.value })}
                                        aria-label={t("settings.teamEditor.tools")}
                                        className="font-mono text-xs"
                                    />
                                </Field>
                                <Field
                                    label={t("settings.teamEditor.prompt")}
                                    hint={t("settings.teamEditor.promptHint")}
                                >
                                    <Textarea
                                        rows={4}
                                        value={r.prompt ?? ""}
                                        onChange={(e) => set(r.key, { prompt: e.target.value })}
                                        aria-label={t("settings.teamEditor.promptLabel")}
                                        className="text-xs"
                                    />
                                </Field>
                            </li>
                        );
                    })}
                </ul>
            </section>

            {texts?.length ? (
                <section className="flex flex-col gap-2">
                    <h3 className="text-sm font-medium text-foreground">{t("settings.teamEditor.plannerPush")}</h3>
                    <ul className="flex flex-col border-t border-border">
                        {texts.map((p) => (
                            <li key={p.kind} className="border-b border-border-subtle py-3">
                                <Field
                                    label={
                                        <>
                                            <span className="font-mono">{p.kind}</span>
                                            <span className="ml-2 font-normal text-muted-foreground">{p.hint}</span>
                                        </>
                                    }
                                    htmlFor={`planner-text-${p.kind}`}
                                    right={
                                        isDefault(p) ? (
                                            t("settings.teamEditor.default")
                                        ) : (
                                            <button
                                                type="button"
                                                className={textLink}
                                                onClick={() => setText(p.kind, p.default)}
                                            >
                                                {t("settings.teamEditor.restoreDefault")}
                                            </button>
                                        )
                                    }
                                    error={textProblem(t, p) || undefined}
                                    hint={<PlaceholderHint text={p} />}
                                >
                                    <Textarea
                                        id={`planner-text-${p.kind}`}
                                        rows={Math.min(12, Math.max(2, (p.text || p.default).split("\n").length))}
                                        value={p.text}
                                        placeholder={p.default}
                                        onChange={(e) => setText(p.kind, e.target.value)}
                                        className="text-xs"
                                    />
                                </Field>
                            </li>
                        ))}
                    </ul>
                </section>
            ) : null}

            {error ? <DialogAlert>{error}</DialogAlert> : null}
            <footer className="flex items-center justify-end gap-2">
                {problem ? <span className={cn("mr-auto text-xs text-warning")}>{problem}</span> : null}
                <Button type="button" size="sm" variant="secondary" onClick={onCancel} disabled={busy}>
                    {t("settings.teamEditor.cancel")}
                </Button>
                <Button type="submit" size="sm" busy={busy} disabled={Boolean(problem)}>
                    {t("settings.teamEditor.save")}
                </Button>
            </footer>
        </form>
    );
}
