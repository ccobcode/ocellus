import { Band, BandAside, Button, cn, ListLine, ListLineRow, OverflowText } from "@ocellus/design";
import { Popover, PopoverContent, PopoverTrigger } from "@ocellus/design";
import { ChevronDown, RotateCcw } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { RoleMark } from "@/agent/harness/role-mark";
import { ModelMenu } from "@/agent/harness/workspace/model-picker";
import { defaultModel, findModel } from "@/agent/lib/model-ref";
import { ChipLabel, ThinkingEffortFields } from "@/agent/harness/workspace/thinking-effort-picker";
import { updateWorkspaceTeam, useModelPriority, useProviders, useRoles, useWorkspaceTeams } from "@/agent/lib/client";
import { roleLabel } from "@/agent/lib/meta";
import type { AgentProvider, AgentRole, RoleOverride, WorkspaceTeam } from "@/agent/lib/types";
import { useT } from "@/i18n";

/** 工作空间团队模型与推理预设段 (role_overrides), 仅对后续新建团队会话生效. */
export function TeamModelsBand({ workspaceID }: { workspaceID: number }) {
    const teams = useWorkspaceTeams(workspaceID);
    const roles = useRoles();
    const providers = useProviders();
    const shown = (teams.data ?? []).filter((tm) => tm.available && tm.roles.length > 0);
    if (shown.length === 0) return null;
    return (
        <>
            {shown.map((team) => (
                <TeamModels
                    key={team.id}
                    workspaceID={workspaceID}
                    team={team}
                    roles={roles.data ?? []}
                    providers={providers.data ?? []}
                />
            ))}
        </>
    );
}

function TeamModels({
    workspaceID,
    team,
    roles,
    providers,
}: {
    workspaceID: number;
    team: WorkspaceTeam;
    roles: AgentRole[];
    providers: AgentProvider[];
}) {
    const t = useT();
    // 乐观更新本地预设, 服务端回写刷新或保存失败后复位
    const [local, setLocal] = React.useState<Record<string, RoleOverride> | null>(null);
    // biome-ignore lint/correctness/useExhaustiveDependencies: 团队上的预设变了才丢掉本地的
    React.useEffect(() => setLocal(null), [team.role_overrides]);
    const overrides = local ?? team.role_overrides ?? {};
    const preset = Object.keys(overrides).length;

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

    return (
        <Band
            title={t("workspace.teamModels.title", { team: team.name })}
            aside={preset > 0 ? <BandAside>{t("workspace.teamModels.preset", { count: preset })}</BandAside> : null}
        >
            <ListLine>
                {team.roles.map((role) => {
                    const declared = roles.find((r) => r.name === role);
                    return (
                        <ListLineRow
                            key={role}
                            lead={<RoleMark role={role} icon={declared?.icon} />}
                            title={declared?.display_name || roleLabel(role)}
                            meta={
                                <RolePreset
                                    name={declared?.display_name || roleLabel(role)}
                                    declared={declared}
                                    providers={providers}
                                    value={overrides[role] ?? {}}
                                    onChange={(next) => void save(role, next)}
                                />
                            }
                        />
                    );
                })}
            </ListLine>
        </Band>
    );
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
                <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    data-role-preset=""
                    aria-label={t("workspace.teamModels.aria", { name, model: modelText })}
                    title={hint}
                    className="h-7 max-w-80 min-w-0 gap-2 px-2 text-xs font-normal"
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
                    <ChevronDown className="size-3 shrink-0 opacity-60" aria-hidden />
                </Button>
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
