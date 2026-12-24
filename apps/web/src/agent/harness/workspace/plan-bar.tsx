import { ListTodo } from "lucide-react";
import { StatusGlyph } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { stepStatus } from "@/agent/lib/meta";
import type { AgentStep } from "@/agent/lib/types";
import { cn } from "@ocellus/design";
import { useT } from "@/i18n";

/** 会话步骤清单的只读胶囊与弹层（由 LLM 经 Step 工具维护）。 */
export function PlanBar({ steps, active }: { steps: AgentStep[]; active: boolean }) {
    const t = useT();
    if (steps.length === 0) return null;
    const done = steps.filter((s) => s.status === "completed").length;
    const doing = steps.find((s) => s.status === "in_progress");
    const next = doing ?? steps.find((s) => s.status === "pending");
    const label = next ? doing?.active_form || next.subject : t("plan.done");
    return (
        <Popover>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    aria-label={t("plan.aria", { done, total: steps.length })}
                    className="flex h-7 max-w-80 min-w-0 shrink items-center gap-2 rounded-full bg-fill px-2.5 text-xs text-muted-foreground outline-none transition-colors hover:text-foreground focus-ring"
                >
                    {doing && active ? (
                        <StatusGlyph status="run" />
                    ) : (
                        <ListTodo className="size-3.5 shrink-0 text-subtle-foreground" />
                    )}
                    <span className="shrink-0 tabular-nums">
                        {done}/{steps.length}
                    </span>
                    <span className="min-w-0 truncate">{label}</span>
                </button>
            </PopoverTrigger>
            <PopoverContent side="top" align="start" sideOffset={8} className="max-h-[60vh] w-96 overflow-y-auto p-2">
                <h3 className="flex items-center justify-between px-2 pt-1 pb-1.5 text-xs font-medium text-subtle-foreground">
                    <span>{t("plan.title")}</span>
                    <span className="tabular-nums">
                        {done} / {steps.length}
                    </span>
                </h3>
                <StepList steps={steps} className="px-2 pb-1" />
            </PopoverContent>
        </Popover>
    );
}

export function StepList({ steps, className }: { steps: AgentStep[]; className?: string }) {
    const t = useT();
    const open = new Set(steps.filter((s) => s.status !== "completed").map((s) => s.id));
    return (
        <ul className={cn("flex flex-col gap-1", className)}>
            {steps.map((s) => {
                const blockers = s.blocked_by.filter((id) => open.has(id));
                return (
                    <li
                        key={s.id}
                        title={s.description || undefined}
                        className={cn(
                            "flex min-h-6 items-start gap-2 py-0.5 text-xs",
                            s.status === "pending" && "text-subtle-foreground",
                            s.status === "in_progress" && "font-medium text-foreground",
                            s.status === "completed" && "text-muted-foreground",
                        )}
                    >
                        <StatusGlyph status={stepStatus(s.status)} className="mt-0.5" />
                        <span className="min-w-0 flex-1 break-words">
                            {s.status === "in_progress" && s.active_form ? s.active_form : s.subject}
                            {blockers.length > 0 ? (
                                <span className="ml-1.5 font-normal text-subtle-foreground">
                                    {t("plan.waiting", {
                                        ids: blockers.map((id) => `#${id}`).join(t("common.listSeparator")),
                                    })}
                                </span>
                            ) : null}
                        </span>
                        <span className="shrink-0 tabular-nums text-2xs text-subtle-foreground">#{s.id}</span>
                    </li>
                );
            })}
        </ul>
    );
}
