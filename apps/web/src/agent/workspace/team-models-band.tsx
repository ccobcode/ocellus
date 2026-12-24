import { Band, Button, cn, OverflowText, selectTrigger } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { ChevronDown, RotateCcw } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { ModelMenu } from "@/agent/harness/workspace/model-picker";
import { defaultModel, findModel } from "@/agent/lib/model-ref";
import { ChipLabel, ThinkingEffortFields } from "@/agent/harness/workspace/thinking-effort-picker";
import { updateWorkspaceTeam, useModelPriority, useProviders, useRoles, useWorkspaceTeams } from "@/agent/lib/client";
import { roleLabel } from "@/agent/lib/meta";
import type { AgentProvider, AgentRole, RoleOverride, WorkspaceTeam } from "@/agent/lib/types";
import { useT } from "@/i18n";
import { SettingRow } from "@/window";

/** 工作团队：各专家此后新开会话用的模型与推理（role_overrides）；children 接在后面，放团队的其他设置。 */
export function TeamBand({ workspaceID, children }: { workspaceID: number; children?: React.ReactNode }) {
    const t = useT();
    const teams = useWorkspaceTeams(workspaceID);
    const roles = useRoles();
    const providers = useProviders();
    const shown = (teams.data ?? []).filter((tm) => tm.available && tm.roles.length > 0);
    return (
        <Band className="@container" title={t("workspace.team.title")} note={t("workspace.team.note")}>
            <div className="border-t border-border">
                {shown.map((team) => (
                    <TeamModels
                        key={team.id}
                        workspaceID={workspaceID}
                        team={team}
                        named={shown.length > 1}
                        roles={roles.data ?? []}
                        providers={providers.data ?? []}
                    />
                ))}
                {children}
            </div>
        </Band>
    );
}

function TeamModels({
    workspaceID,
    team,
    named,
    roles,
    providers,
}: {
    workspaceID: number;
    team: WorkspaceTeam;
    /** 不止一个团队时，行上注明专家属于哪个。 */
    named: boolean;
    roles: AgentRole[];
    providers: AgentProvider[];
}) {
    // 乐观更新本地预设，服务端回写刷新或保存失败后复位
    const [local, setLocal] = React.useState<Record<string, RoleOverride> | null>(null);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 团队上的预设变了才丢掉本地的
    React.useEffect(() => setLocal(null), [team.role_overrides]);
    const overrides = local ?? team.role_overrides ?? {};

    const save = async (role: string, next: RoleOverride) => {
        const all = { ...overrides, [role]: next };
        const clean = Object.fromEntries(
            Object.entries(all)
                .map(([r, o]) => [r, Object.fromEntries(Object.entries(o).filter(([, v]) => v))] as const)
                .filter(([, o]) => Object.keys(o).length > 0),
        );
        setLocal(clean);
        const res = await updateWorkspaceTeam(workspaceID, team.id, { role_overrides: clean });
        if (!res.ok) {
            setLocal(null);
            toast.error(res.message);
        }
    };

    return team.roles.map((role) => {
        const declared = roles.find((r) => r.name === role);
        const name = declared?.display_name || roleLabel(role);
        return (
            <SettingRow
                key={role}
                label={name}
                aside={
                    named ? <span className="text-xs font-normal text-subtle-foreground">{team.name}</span> : undefined
                }
            >
                <RolePreset
                    name={name}
                    declared={declared}
                    providers={providers}
                    value={overrides[role] ?? {}}
                    onChange={(next) => void save(role, next)}
                />
            </SettingRow>
        );
    });
}

function RolePreset({
    name,
    declared,
    providers,
    value,
    onChange,
}: {
    name: string;
    declared: AgentRole | undefined;
    providers: AgentProvider[];
    value: RoleOverride;
    onChange: (next: RoleOverride) => void;
}) {
    const t = useT();
    const priority = useModelPriority();
    const ref = value.model || declared?.model || "";
    const choice = ref ? findModel(providers, ref) : defaultModel(providers, priority);
    const modelText = choice?.model.name || choice?.model.id || ref || t("model.defaultModel");
    const thinking = value.thinking || declared?.thinking || "";
    const effort = value.effort || declared?.effort || "";
    const hint = t("workspace.teamModels.hint", { name });
    const set = Boolean(value.model || value.thinking || value.effort);
    return (
        <Popover>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    data-role-preset=""
                    aria-label={t("workspace.teamModels.aria", { name, model: modelText })}
                    title={hint}
                    className={selectTrigger}
                >
                    <OverflowText
                        title={modelText}
                        className={cn(value.model ? "text-foreground" : "text-muted-foreground")}
                    />
                    <span
                        className={cn(
                            "flex shrink-0 items-center",
                            value.thinking || value.effort ? "text-foreground" : "text-muted-foreground",
                        )}
                    >
                        <ChipLabel thinking={thinking} effort={effort} />
                    </span>
                    <ChevronDown className="ml-auto size-4 shrink-0 opacity-50" aria-hidden />
                </button>
            </PopoverTrigger>
            <PopoverContent align="end" sideOffset={6} className="flex w-[min(28rem,calc(100vw-2rem))] flex-col p-0">
                <div className="max-h-64 overflow-hidden border-b border-border [&_[cmdk-list]]:max-h-52">
                    <ModelMenu
                        providers={providers}
                        current={value.model ? findModel(providers, value.model) : undefined}
                        onSelect={(model) => onChange({ ...value, model })}
                    />
                </div>
                <div className="flex flex-col gap-3 p-3">
                    <ThinkingEffortFields
                        thinking={value.thinking ?? ""}
                        effort={value.effort ?? ""}
                        declared={declared}
                        hint={hint}
                        onChange={(field, v) => onChange({ ...value, [field]: v } as RoleOverride)}
                    />
                    {set ? (
                        <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            className="self-start"
                            onClick={() => onChange({})}
                        >
                            <RotateCcw className="size-3.5" />
                            {t("workspace.teamModels.follow")}
                        </Button>
                    ) : null}
                </div>
            </PopoverContent>
        </Popover>
    );
}
