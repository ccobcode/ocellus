import { Brain, Check, ChevronDown } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { OverflowText } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { patchSession, useRoles } from "@/agent/lib/client";
import type { AgentModel, AgentProvider, AgentSession } from "@/agent/lib/types";
import { useT } from "@/i18n";

/** 解析默认模型: 优先 is_default, 否则取首个可用供应商的首个模型 (与后端一致). */
export function defaultModel(providers: AgentProvider[]): AgentModel | undefined {
    const all = providers.flatMap((p) => p.models);
    return all.find((m) => m.is_default) ?? providers.find((p) => p.models.length > 0)?.models[0];
}

export function ModelMenu({
    providers,
    current,
    onSelect,
    disabled = false,
}: {
    providers: AgentProvider[];
    current?: AgentModel;
    onSelect: (model: string) => void;
    disabled?: boolean;
}) {
    const t = useT();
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
                                <span className="min-w-0 flex-1 truncate" title={p.name}>
                                    {p.name}
                                </span>
                                {!p.has_key && <span className="shrink-0 text-warning">{t("model.noKey")}</span>}
                            </span>
                        }
                    >
                        {p.models.map((m) => (
                            <CommandItem
                                key={`${p.id}:${m.id}`}
                                className="h-8"
                                value={`${p.name} ${m.name || m.id}`}
                                disabled={!p.has_key || disabled}
                                onSelect={() => onSelect(m.id)}
                            >
                                <OverflowText title={m.name || m.id} className="text-xs" />
                                {m.is_default && (
                                    <span className="shrink-0 text-2xs text-subtle-foreground">
                                        {t("model.default")}
                                    </span>
                                )}
                                {m === current && <Check className="size-3 text-brand-text" />}
                            </CommandItem>
                        ))}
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
    const models = providers.flatMap((p) => p.models);
    const roleModel = session ? roles.data?.find((r) => r.name === session.role)?.model : undefined;
    const current = session?.model
        ? models.find((m) => m.id === session.model)
        : roleModel
          ? models.find((m) => m.id === roleModel)
          : defaultModel(providers);
    const label = current?.name || current?.id || session?.model || roleModel || t("model.defaultModel");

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
