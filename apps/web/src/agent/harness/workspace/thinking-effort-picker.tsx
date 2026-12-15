import * as React from "react";
import { ChevronDown, SlidersHorizontal } from "lucide-react";
import { toast } from "sonner";
import { Field } from "@ocellus/design";
import { Segmented, type SegmentedOption } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { patchSession, useRoles } from "@/agent/lib/client";
import { EFFORTS, effortLabel } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { type T, type TKey, useT } from "@/i18n";

type Thinking = AgentSession["thinking"];
type Effort = AgentSession["effort"];
type Setting = "thinking" | "effort";

/** 分段控件中 "跟随默认" 的占位值 (会话接口对应空串). */
const DEFAULT = "default";
const THINKING_LABEL: Record<Exclude<Thinking, "">, TKey> = { enabled: "thinking.on", disabled: "thinking.off" };

export function ChipLabel({ thinking, effort }: { thinking: Thinking; effort: Effort }) {
    const t = useT();
    const parts = [
        thinking === "enabled" ? t("thinking.chip.on") : thinking === "disabled" ? t("thinking.chip.off") : "",
        effortLabel(t, effort),
    ].filter(Boolean);
    return (
        <span className="flex min-w-0 items-center gap-1.5 @max-sm:hidden">
            {parts.length ? (
                parts.map((p, i) => (
                    <React.Fragment key={p}>
                        {i ? <span aria-hidden className="h-3 w-px shrink-0 bg-border-strong" /> : null}
                        <span className="truncate">{p}</span>
                    </React.Fragment>
                ))
            ) : (
                <span className="truncate">{t("thinking.chip.default")}</span>
            )}
        </span>
    );
}

export function summarize(t: T, thinking: Thinking, effort: Effort): string {
    const parts = [
        thinking && t("thinking.summary.thinking", { value: t(THINKING_LABEL[thinking]) }),
        effort && t("thinking.summary.effort", { value: effortLabel(t, effort) }),
    ].filter(Boolean);
    return parts.length ? parts.join(" · ") : t("thinking.summary.default");
}

/** 思考模式与推理强度的分段表单, 供会话选择器与团队预设共用. */
export function ThinkingEffortFields({
    thinking,
    effort,
    declared,
    hint,
    onChange,
}: {
    thinking: Thinking;
    effort: Effort;
    declared?: { thinking?: Thinking; effort?: Effort };
    hint: string;
    onChange: (field: Setting, value: string) => void;
}) {
    const t = useT();
    const thinkingOptions: SegmentedOption<string>[] = [
        {
            value: DEFAULT,
            label: t("thinking.followDefault"),
            count: declared?.thinking ? t(THINKING_LABEL[declared.thinking]) : undefined,
        },
        ...Object.entries(THINKING_LABEL).map(([value, key]) => ({ value, label: t(key) })),
    ];
    const effortOptions: SegmentedOption<string>[] = [
        {
            value: DEFAULT,
            label: t("thinking.followDefault"),
            count: declared?.effort ? effortLabel(t, declared.effort) : undefined,
        },
        ...EFFORTS.map((e) => ({ value: e, label: effortLabel(t, e) })),
    ];
    return (
        <>
            <Field label={t("thinking.mode")}>
                <Segmented
                    value={thinking || DEFAULT}
                    options={thinkingOptions}
                    onChange={(v) => onChange("thinking", v === DEFAULT ? "" : v)}
                    ariaLabel={t("thinking.mode")}
                />
            </Field>
            <Field
                label={t("thinking.effort")}
                hint={
                    <span className="line-clamp-2 h-8 leading-4" title={hint}>
                        {hint}
                    </span>
                }
            >
                <Segmented
                    value={effort || DEFAULT}
                    options={effortOptions}
                    onChange={(v) => onChange("effort", v === DEFAULT ? "" : v)}
                    ariaLabel={t("thinking.effort")}
                />
            </Field>
        </>
    );
}

/** 会话级思考模式与推理强度选择器 (下轮生效); 空串回退到 Role 声明与模型默认. */
export function ThinkingEffortPicker({
    session,
    onPick,
    readOnly = false,
}: {
    session?: AgentSession | null;
    onPick?: (field: Setting, value: string) => void;
    readOnly?: boolean;
}) {
    const t = useT();
    const roles = useRoles();
    const r = session ? roles.data?.find((x) => x.name === session.role) : undefined;

    const own = { thinking: session?.thinking ?? "", effort: session?.effort ?? "" };
    const thinking = own.thinking || r?.thinking || "";
    const effort = own.effort || r?.effort || "";
    const summary = summarize(t, thinking, effort);
    const hint = onPick ? t("thinking.hint.draft") : t("thinking.hint.session");

    const change = async (field: Setting, value: string) => {
        if (!session || value === own[field]) return;
        if (onPick) return onPick(field, value);
        const res = await patchSession(session.id, { [field]: value });
        if (!res.ok) toast.error(res.message);
    };

    if (readOnly) {
        return (
            <span
                title={t("thinking.childReadOnly", { summary })}
                className="inline-flex h-7 min-w-0 items-center gap-1.5 rounded-full bg-muted px-2.5 text-xs font-medium text-muted-foreground"
            >
                <SlidersHorizontal className="size-3.5 shrink-0" />
                <ChipLabel thinking={thinking} effort={effort} />
            </span>
        );
    }

    return (
        <Popover>
            <PopoverTrigger asChild>
                <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={!session}
                    aria-label={t("thinking.aria", { summary })}
                    title={summary}
                    className="h-7 min-w-0 shrink gap-1.5 rounded-full bg-muted pr-2 pl-2.5 text-xs font-medium text-muted-foreground hover:bg-fill-strong hover:text-foreground"
                >
                    <SlidersHorizontal className="size-3.5 shrink-0" />
                    <ChipLabel thinking={thinking} effort={effort} />
                    <ChevronDown className="size-3 shrink-0 opacity-60" />
                </Button>
            </PopoverTrigger>
            <PopoverContent
                align="start"
                sideOffset={8}
                className="flex w-[min(28rem,calc(100vw-2rem))] flex-col gap-3"
            >
                <ThinkingEffortFields
                    thinking={own.thinking}
                    effort={own.effort}
                    declared={r}
                    hint={hint}
                    onChange={(field, v) => void change(field, v)}
                />
            </PopoverContent>
        </Popover>
    );
}
