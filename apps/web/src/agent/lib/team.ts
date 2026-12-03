import { toast } from "sonner";
import { type T, tNow } from "@/i18n";
import { type FetchState, type Refetch, useFetch } from "@/lib/use-fetch";
import { command, type Outcome } from "@/lib/use-list";
import { useOptionLabel, useOptionSearch } from "@/lib/use-options";

const AGENT = "/api/v1/agent";

export interface TeamFunction {
    id: string;
    label: string;
    hint: string;
    /** 每个团队至少需有一位专家担任此职能. */
    required?: boolean;
}

export interface TeamRole {
    name: string;
    function: string;
    description: string;
    lifecycle: string;
    tools?: string[];
    prompt?: string;
}

/** planner 推送模板 (仅开发者模式); 空 text 回退 default, 提交时服务端仅取 kind 与 text. */
export interface PlannerText {
    kind: string;
    hint: string;
    text: string;
    default: string;
    placeholders: string[];
    required: string[];
}

export interface TeamTemplate {
    id: string;
    label: string;
    description: string;
    roles: TeamRole[];
    skills?: string[];
    source?: "builtin" | "user";
    used_by?: number[];
    planner_texts?: PlannerText[];
}

export interface TemplateDraft {
    label: string;
    description: string;
    roles: TeamRole[];
    planner_texts?: PlannerText[];
}

export interface AutomatorTemplates {
    functions: TeamFunction[];
    templates: TeamTemplate[];
}

export interface AutomatorInfo {
    id: string;
    name: string;
    description: string;
    plugin: string;
    roles: string[];
    team: boolean;
}

export function useAutomatorList(): FetchState<AutomatorInfo[]> {
    return useFetch<AutomatorInfo[]>(`${AGENT}/automators`);
}

export function useAutomatorOptions(value: string, { team = false }: { team?: boolean } = {}) {
    const label = (a: AutomatorInfo) => a.name || a.id;
    const search = useOptionSearch<AutomatorInfo>(`${AGENT}/automators${team ? "?team=true" : ""}`, (a) => ({
        key: a.id,
        label: label(a),
    }));
    const valueLabel = useOptionLabel<AutomatorInfo>(
        value ? `${AGENT}/automators?ids=${encodeURIComponent(value)}` : null,
        label,
    );
    return { ...search, valueLabel };
}

const templatesPath = (automator: string) => `${AGENT}/automators/${encodeURIComponent(automator)}/templates`;

export const teamsOf = (automator: string): Refetch => [
    templatesPath(automator),
    `${AGENT}/teams`,
    `${AGENT}/workspaces/*/teams`,
];

/** 提交团队模板变更; 落盘成功但宿主重载失败 (refresh_error) 时告警提示. */
async function sendTemplate(
    automator: string,
    path: string,
    method: "POST" | "PUT" | "DELETE",
    body?: unknown,
): Promise<Outcome<TeamTemplate | null>> {
    const res = await command<{ template: TeamTemplate; refresh_error?: string }>(path, method, body, {
        refetch: teamsOf(automator),
    });
    if (!res.ok) return res;
    if (res.data?.refresh_error) toast.warning(tNow("team.savedNotLive", { error: res.data.refresh_error }));
    return { ok: true, data: res.data?.template ?? null };
}

export const copyTemplate = (automator: string, from: string, label?: string) =>
    sendTemplate(automator, templatesPath(automator), "POST", {
        from,
        ...(label ? { label } : {}),
    });

export const updateTemplate = (automator: string, id: string, draft: TemplateDraft) =>
    sendTemplate(automator, `${templatesPath(automator)}/${encodeURIComponent(id)}`, "PUT", draft);

export const deleteTemplate = (automator: string, id: string) =>
    sendTemplate(automator, `${templatesPath(automator)}/${encodeURIComponent(id)}`, "DELETE");

export function useAutomatorTemplate(
    automator: string | undefined,
    id: string | undefined,
): FetchState<{ template: TeamTemplate }> {
    return useFetch<{ template: TeamTemplate }>(
        automator && id ? `${templatesPath(automator)}/${encodeURIComponent(id)}` : null,
    );
}

export function useAutomatorTemplates(automator: string | undefined): FetchState<AutomatorTemplates> {
    return useFetch<AutomatorTemplates>(automator ? templatesPath(automator) : null);
}

export const lifecycleText = (t: T, lifecycle: string) =>
    lifecycle === "resident"
        ? t("team.lifecycle.resident")
        : lifecycle === "oneshot"
          ? t("team.lifecycle.oneshot")
          : "";
