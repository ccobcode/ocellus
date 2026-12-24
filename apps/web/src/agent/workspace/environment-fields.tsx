import { Container, Link2, Monitor } from "lucide-react";
import { type T, useT } from "@/i18n";
import { Field } from "@ocellus/design";
import { ChoiceGroup } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { SwitchField } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import { DockerImageSelect } from "./docker-image-select";

/** 沙箱环境变量表单状态：own 为 true 时覆盖全局设置。 */
export interface EnvForm {
    own: boolean;
    text: string;
}

/** 工作空间执行环境覆盖表单：mode/image 空串表示跟随设置页。 */
export interface SandboxForm {
    mode: string;
    image: string;
    prompt: string;
}

/** 按 docker --env-file 语法解析变量名与首个非法行号（1-based，0 表示合法）。 */
export function parseEnv(text: string): { names: string[]; badLine: number } {
    const names: string[] = [];
    let badLine = 0;
    for (const [i, line] of text.split(/\r?\n/).entries()) {
        const t = line.trim();
        if (!t || t.startsWith("#")) continue;
        const s = line.replace(/^[ \t]+/, "");
        const eq = s.indexOf("=");
        const name = s.slice(0, eq);
        if (eq < 0 || !/^[A-Za-z_]\w*$/.test(name)) badLine ||= i + 1;
        else if (!names.includes(name)) names.push(name);
    }
    return { names, badLine };
}

/** 运行模式的界面名。 */
export const sandboxModeLabel = (t: T, mode: string) =>
    mode === "docker" || mode === "local" ? t(`sandbox.mode.${mode}`) : mode;

/** 环境变量现在用的是哪一份。 */
export function envVarsState(t: T, own: boolean, global: string): string {
    if (own) return t("workspace.env.vars.own");
    const names = parseEnv(global).names;
    return names.length > 0
        ? t("workspace.env.vars.followNames", { names: names.join(t("common.listSeparator")) })
        : t("workspace.env.vars.followEmpty");
}

export function EnvVarsFields({
    id,
    value,
    global,
    onChange,
}: {
    id: string;
    value: EnvForm;
    global: string;
    onChange: (patch: Partial<EnvForm>) => void;
}) {
    const t = useT();
    return (
        <div className="flex flex-col gap-3">
            <SwitchField
                label={t("workspace.env.vars.custom")}
                hint={envVarsState(t, value.own, global)}
                checked={value.own}
                onCheckedChange={(own) => onChange({ own })}
            />
            {value.own && (
                <Field
                    label={t("workspace.env.vars.list")}
                    htmlFor={`${id}-env`}
                    hint={t("workspace.env.vars.listHint")}
                    right={
                        value.text !== global ? (
                            <Button type="button" variant="ghost" size="xs" onClick={() => onChange({ text: global })}>
                                {t("workspace.env.vars.fill")}
                            </Button>
                        ) : undefined
                    }
                >
                    <Textarea
                        id={`${id}-env`}
                        spellCheck={false}
                        value={value.text}
                        onChange={(e) => onChange({ text: e.target.value })}
                        placeholder={t("workspace.env.vars.placeholder")}
                        className="min-h-28 max-h-64 font-mono text-xs"
                    />
                </Field>
            )}
        </div>
    );
}

export function SandboxFields({
    id,
    value,
    globalMode,
    globalImage,
    onChange,
}: {
    id: string;
    value: Pick<SandboxForm, "mode" | "image">;
    globalMode: string;
    globalImage: string;
    onChange: (patch: Partial<Pick<SandboxForm, "mode" | "image">>) => void;
}) {
    const t = useT();
    const effectiveMode = value.mode || globalMode || "docker";
    const inheritedImage = globalImage || "ocellus-sandbox:latest";
    return (
        <>
            <Field label={t("workspace.env.mode")}>
                <ChoiceGroup<"" | "docker" | "local">
                    layout="tiles"
                    columns={3}
                    value={value.mode as "" | "docker" | "local"}
                    options={[
                        {
                            value: "",
                            label: t("workspace.env.followSettingsPage"),
                            description: t("workspace.env.mode.follow", {
                                mode: sandboxModeLabel(t, globalMode || "docker"),
                            }),
                            icon: Link2,
                        },
                        {
                            value: "docker",
                            label: sandboxModeLabel(t, "docker"),
                            description: t("workspace.env.mode.docker"),
                            icon: Container,
                        },
                        {
                            value: "local",
                            label: sandboxModeLabel(t, "local"),
                            description: t("workspace.env.mode.local"),
                            icon: Monitor,
                        },
                    ]}
                    onChange={(mode) => onChange({ mode })}
                    ariaLabel={t("workspace.env.mode")}
                />
            </Field>
            {effectiveMode === "docker" && (
                <Field
                    label={t("workspace.env.image")}
                    htmlFor={`${id}-environment-image`}
                    hint={t("workspace.env.image.hint", { image: inheritedImage })}
                >
                    <DockerImageSelect
                        id={`${id}-environment-image`}
                        label={t("workspace.env.image")}
                        value={value.image}
                        inherited={inheritedImage}
                        onChange={(image) => onChange({ image })}
                    />
                </Field>
            )}
        </>
    );
}

export function WorkspaceInstructionsField({
    id,
    value,
    onChange,
}: {
    id: string;
    value: string;
    onChange: (value: string) => void;
}) {
    const t = useT();
    return (
        <Field label={t("workspace.env.instructions")} htmlFor={id} hint={t("workspace.env.instructions.hint")}>
            <Textarea
                id={id}
                rows={5}
                value={value}
                onChange={(e) => onChange(e.target.value)}
                placeholder={t("workspace.env.instructions.placeholder")}
                className="max-h-64 min-h-24"
            />
        </Field>
    );
}
