import {
    Band,
    Button,
    ConfirmDialog,
    Input,
    ListEmpty,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    SkeletonLines,
    Textarea,
} from "@ocellus/design";
import { RotateCcw } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { DockerImageSelect } from "@/agent/workspace/docker-image-select";
import { envVarsState, parseEnv, sandboxModeLabel } from "@/agent/workspace/environment-fields";
import {
    rebuildSandbox,
    saveWorkspaceEnv,
    saveWorkspaceEnvironment,
    useWorkspaceEnv,
    useWorkspaceEnvironment,
} from "@/editor";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { SettingForm, SettingRow, updateWorkspace, useSettingDraft } from "@/window";

/** 名称与说明。 */
export function WorkspaceProfileBand({ detail, onSaved }: { detail: Organization; onSaved?: () => void }) {
    const t = useT();
    const { form, dirty, edit, discard } = useSettingDraft({ name: detail.name, description: detail.description });
    return (
        <Band className="@container" title={t("workspace.profile.title")}>
            <SettingForm
                dirty={dirty}
                canSave={form.name.trim() !== ""}
                onDiscard={discard}
                onSave={async () => {
                    // 服务端存的是去掉首尾空白的值，草稿先对齐，存好后才认得出已保存
                    const next = { name: form.name.trim(), description: form.description.trim() };
                    edit(next);
                    const res = await updateWorkspace(detail.id, next);
                    if (!res.ok) return res.message;
                    onSaved?.();
                    return undefined;
                }}
            >
                <SettingRow label={t("workspace.field.nameFull")}>
                    <Input
                        aria-label={t("workspace.field.nameFull")}
                        value={form.name}
                        onChange={(e) => edit({ name: e.target.value })}
                        placeholder={t("workspace.field.name.placeholder")}
                    />
                </SettingRow>
                <SettingRow top label={t("workspace.field.description")} hint={t("workspace.field.description.hint")}>
                    <Textarea
                        aria-label={t("workspace.field.description")}
                        rows={4}
                        value={form.description}
                        onChange={(e) => edit({ description: e.target.value })}
                        placeholder={t("workspace.field.description.placeholder")}
                        className="max-h-64 w-full"
                    />
                </SettingRow>
            </SettingForm>
        </Band>
    );
}

const FOLLOW = "follow";
const OWN = "own";

/** 执行环境：运行模式、镜像、环境变量与须知，各项都可跟随全局设置。 */
export function WorkspaceEnvironmentBand({ workspaceID }: { workspaceID: number }) {
    const t = useT();
    const vars = useWorkspaceEnv(workspaceID);
    const environment = useWorkspaceEnvironment(workspaceID);
    const [confirming, setConfirming] = React.useState(false);
    const globalVars = vars.data?.global ?? "";
    const own = environment.data?.environment;
    const { form, dirty, edit, discard } = useSettingDraft({
        ownVars: vars.data ? vars.data.env !== null : false,
        vars: vars.data?.env ?? globalVars,
        mode: own?.mode ?? "",
        image: own?.image ?? "",
        prompt: own?.prompt ?? "",
    });
    const globalMode = environment.data?.global_mode || "docker";
    const mode = (form.mode || globalMode) === "local" ? "local" : "docker";
    const error = (!vars.data && vars.error) || (!environment.data && environment.error);

    const save = async () => {
        const bad = form.ownVars ? parseEnv(form.vars).badLine : 0;
        if (bad) return t("workspace.env.badLine", { line: bad });
        const nextVars = form.ownVars ? form.vars : null;
        if (nextVars !== vars.data?.env) {
            const res = await saveWorkspaceEnv(workspaceID, nextVars);
            if (!res.ok) return t("workspace.edit.varsFailed", { error: res.message });
        }
        if (
            form.mode !== (own?.mode ?? "") ||
            form.image !== (own?.image ?? "") ||
            form.prompt !== (own?.prompt ?? "")
        ) {
            const res = await saveWorkspaceEnvironment(workspaceID, {
                mode: form.mode || null,
                image: form.image || null,
                prompt: form.prompt || null,
            });
            if (!res.ok) return t("workspace.edit.envFailed", { error: res.message });
        }
        return undefined;
    };

    return (
        <Band
            className="@container"
            title={t("workspace.env")}
            note={t("workspace.env.note")}
            actions={
                // 重建用的是已保存的设置，改到一半时先存再建
                <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    disabled={!environment.data || dirty}
                    onClick={() => setConfirming(true)}
                >
                    <RotateCcw />
                    {t("workspace.sandbox.rebuild")}
                </Button>
            }
        >
            {error ? (
                <ListEmpty
                    kind="error"
                    size="sm"
                    message={error}
                    onRetry={() => {
                        vars.reload();
                        environment.reload();
                    }}
                />
            ) : !vars.data || !environment.data ? (
                <SkeletonLines lines={4} />
            ) : (
                <SettingForm dirty={dirty} onDiscard={discard} onSave={save}>
                    <SettingRow label={t("workspace.env.mode")} hint={t(`workspace.env.mode.${mode}`)}>
                        <Select
                            value={form.mode || FOLLOW}
                            onValueChange={(v) => edit({ mode: v === FOLLOW ? "" : v })}
                        >
                            <SelectTrigger aria-label={t("workspace.env.mode")} className="w-full">
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                <SelectItem value={FOLLOW}>
                                    {t("workspace.env.follow", { value: sandboxModeLabel(t, globalMode) })}
                                </SelectItem>
                                <SelectItem value="docker">{sandboxModeLabel(t, "docker")}</SelectItem>
                                <SelectItem value="local">{sandboxModeLabel(t, "local")}</SelectItem>
                            </SelectContent>
                        </Select>
                    </SettingRow>
                    {mode === "docker" ? (
                        <SettingRow label={t("workspace.env.image")} hint={t("workspace.env.image.note")}>
                            <DockerImageSelect
                                label={t("workspace.env.image")}
                                value={form.image}
                                inherited={environment.data.global_image || "ocellus-sandbox:latest"}
                                onChange={(image) => edit({ image })}
                            />
                        </SettingRow>
                    ) : null}
                    <SettingRow
                        top={form.ownVars}
                        label={t("workspace.env.vars")}
                        hint={envVarsState(t, form.ownVars, globalVars)}
                    >
                        <div className="flex flex-col gap-2">
                            <Select
                                value={form.ownVars ? OWN : FOLLOW}
                                onValueChange={(v) =>
                                    // 改回跟随时丢掉没存的变量，免得只剩看不见的改动
                                    edit(
                                        v === OWN
                                            ? { ownVars: true }
                                            : { ownVars: false, vars: vars.data?.env ?? globalVars },
                                    )
                                }
                            >
                                <SelectTrigger aria-label={t("workspace.env.vars")} className="w-full">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                    <SelectItem value={FOLLOW}>{t("workspace.env.followSettingsPage")}</SelectItem>
                                    <SelectItem value={OWN}>{t("workspace.edit.custom")}</SelectItem>
                                </SelectContent>
                            </Select>
                            {form.ownVars ? (
                                <>
                                    <Textarea
                                        aria-label={t("workspace.env.vars.list")}
                                        rows={5}
                                        spellCheck={false}
                                        value={form.vars}
                                        onChange={(e) => edit({ vars: e.target.value })}
                                        placeholder={t("workspace.env.vars.placeholder")}
                                        className="max-h-64 w-full font-mono text-xs"
                                    />
                                    {globalVars && form.vars !== globalVars ? (
                                        <Button
                                            type="button"
                                            variant="ghost"
                                            size="xs"
                                            className="self-end"
                                            onClick={() => edit({ vars: globalVars })}
                                        >
                                            {t("workspace.env.vars.fill")}
                                        </Button>
                                    ) : null}
                                </>
                            ) : null}
                        </div>
                    </SettingRow>
                    <SettingRow top label={t("workspace.env.instructions")} hint={t("workspace.env.instructions.hint")}>
                        <Textarea
                            aria-label={t("workspace.env.instructions")}
                            rows={5}
                            value={form.prompt}
                            onChange={(e) => edit({ prompt: e.target.value })}
                            placeholder={t("workspace.env.instructions.placeholder")}
                            className="max-h-64 w-full"
                        />
                    </SettingRow>
                </SettingForm>
            )}
            <ConfirmDialog
                open={confirming}
                onOpenChange={setConfirming}
                title={t("workspace.sandbox.rebuild")}
                confirmText={t("workspace.sandbox.rebuild")}
                onConfirm={async () => {
                    const res = await rebuildSandbox(workspaceID);
                    if (!res.ok) return t("workspace.sandbox.rebuildFailed", { error: res.message });
                    toast.success(t("workspace.sandbox.rebuilt"));
                    return undefined;
                }}
            >
                {t("workspace.sandbox.rebuildNote")}
            </ConfirmDialog>
        </Band>
    );
}
