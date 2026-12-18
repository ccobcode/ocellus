import { Brain, Check, ChevronDown } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { formatClock, OverflowText, StatusBadge } from "@ocellus/design";
import { failureCause } from "@/agent/harness/failed-request-dialog";
import { Button } from "@ocellus/design";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { patchSession, useModelPriority, useProviders, useRoles } from "@/agent/lib/client";
import { defaultModel, findModel, type ModelChoice, modelRef } from "@/agent/lib/model-ref";
import type { AgentModelFault, AgentProvider, AgentSession } from "@/agent/lib/types";
import { useLocale, useT } from "@/i18n";

/** 故障冷却中的模型标记; 悬停看原因与预计恢复时间. */
export function ModelFaultBadge({ fault }: { fault: AgentModelFault }) {
    const t = useT();
    const locale = useLocale();
    const hint = t("model.faultHint", {
        cause: failureCause(t, fault.cause)?.label ?? fault.cause,
        time: formatClock(locale, fault.until),
    });
    return <StatusBadge size="sm" status="fail" label={t("model.fault")} title={hint} className="shrink-0" />;
}

export function ModelMenu({
    providers,
    current,
    onSelect,
    disabled = false,
}: {
    providers: AgentProvider[];
    current?: ModelChoice;
    onSelect: (ref: string) => void;
    disabled?: boolean;
}) {
    const t = useT();
    const priority = useModelPriority();
    useProviders(); // 打开菜单时重新读取供应商, 故障标记是实时的
    const first = defaultModel(providers, priority);
    const defaultRef = first && modelRef(first);
    return (
        <Command>
            <CommandInput placeholder={t("model.search")} />
            <CommandList>
                <CommandEmpty />
                {providers.map((p) => (
                    <CommandGroup
                        key={p.id}
                        heading={
                            <span className="flex h-5 min-w-0 max-w-full items-center gap-1.5">
                                <span className="min-w-0 flex-1 truncate">{p.name}</span>
                                {!p.has_key && <span className="shrink-0 text-warning">{t("model.noKey")}</span>}
                            </span>
                        }
                    >
                        {p.models.map((m) => {
                            const ref = modelRef({ provider: p, model: m });
                            return (
                                <CommandItem
                                    key={ref}
                                    className="h-8"
                                    value={ref}
                                    keywords={[p.name, m.name || m.id]}
                                    disabled={!p.has_key || disabled}
                                    onSelect={() => onSelect(ref)}
                                >
                                    <OverflowText title={m.name || m.id} className="text-xs" />
                                    {p.faults?.[m.id] && <ModelFaultBadge fault={p.faults[m.id]} />}
                                    {defaultRef === ref && (
                                        <span className="shrink-0 text-2xs text-subtle-foreground">
                                            {t("model.default")}
                                        </span>
                                    )}
                                    {current && modelRef(current) === ref && (
                                        <Check className="size-3 text-brand-text" />
                                    )}
                                </CommandItem>
                            );
                        })}
                    </CommandGroup>
                ))}
            </CommandList>
        </Command>
    );
}

/** 会话级模型选择器 (下轮生效); 未指定时回退到 Role 模型与全局默认模型. */
export function ModelPicker({
    session,
    providers,
    onPick,
    readOnly = false,
}: {
    session?: AgentSession | null;
    providers: AgentProvider[];
    onPick?: (model: string) => void;
    readOnly?: boolean;
}) {
    const t = useT();
    const [open, setOpen] = React.useState(false);
    const [saving, setSaving] = React.useState(false);
    const roles = useRoles();
    const priority = useModelPriority();
    const roleModel = session ? roles.data?.find((r) => r.name === session.role)?.model : undefined;
    const ref = session?.model || roleModel;
    const current = ref ? findModel(providers, ref) : defaultModel(providers, priority);
    const label = current?.model.name || current?.model.id || ref || t("model.defaultModel");

    const change = async (model: string) => {
        if (onPick) {
            onPick(model);
            setOpen(false);
            return;
        }
        if (!session || saving) return;
        setSaving(true);
        const res = await patchSession(session.id, { model });
        setSaving(false);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        setOpen(false);
    };

    if (readOnly) {
        return (
            <span
                data-overflow-row
                title={t("model.childReadOnly")}
                className="inline-flex h-7 min-w-0 max-w-[180px] items-center gap-1.5 rounded-full bg-muted pr-2.5 pl-2.5 text-xs font-medium text-muted-foreground"
            >
                <Brain className="size-3.5 shrink-0" />
                <OverflowText title={label} className="@max-xs:hidden" />
            </span>
        );
    }

    return (
        <Popover open={open} onOpenChange={setOpen}>
            <PopoverTrigger asChild>
                <Button
                    variant="ghost"
                    size="sm"
                    disabled={!session || saving}
                    data-overflow-row
                    aria-label={t("model.aria", { name: label })}
                    title={t("model.hint", { name: label })}
                    className="h-7 min-w-0 max-w-[180px] shrink gap-1.5 rounded-full bg-muted pr-2 pl-2.5 text-xs font-medium text-muted-foreground hover:bg-fill-strong hover:text-foreground"
                >
                    <Brain className="size-3.5 shrink-0" />
                    <OverflowText title={label} className="@max-xs:hidden" />
                    <ChevronDown className="size-3 shrink-0 opacity-60" />
                </Button>
            </PopoverTrigger>
            <PopoverContent align="end" sideOffset={8} className="w-72 p-0">
                <ModelMenu
                    providers={providers}
                    current={current}
                    disabled={saving}
                    onSelect={(id) => void change(id)}
                />
            </PopoverContent>
        </Popover>
    );
}
