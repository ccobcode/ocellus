import { Container, LayoutGrid, Variable } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import { Field } from "@ocellus/design";
import { FormDialog } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { Skeleton } from "@ocellus/design";
import { Textarea } from "@ocellus/design";
import {
    type EnvForm,
    EnvVarsFields,
    parseEnv,
    SandboxFields,
    WorkspaceInstructionsField,
} from "@/agent/workspace/environment-fields";
import { type EnvironmentView, saveWorkspaceEnv, saveWorkspaceEnvironment, type WorkspaceEnv } from "@/editor";
import type { Organization } from "@/lib/types";
import { useRuntimeSettings } from "@/agent/lib/client";
import { createWorkspace, updateWorkspace } from "@/window";

const EMPTY = { name: "", description: "" };

/** 新建时还没有工作空间可取：环境变量与执行环境从设置页的沙箱一节起步，都跟随设置页。 */
function useNewWorkspaceBase(enabled: boolean): { env?: WorkspaceEnv; environment?: EnvironmentView; error?: string } {
    const { data, error } = useRuntimeSettings<{ settings: { sandbox: { mode: string; image: string; env: string } } }>(
        enabled,
    );
    const sandbox = data?.settings.sandbox;
    return React.useMemo(
        () =>
            sandbox
                ? {
                      env: { env: null, global: sandbox.env },
                      environment: {
                          environment: { mode: null, image: null, prompt: null },
                          global_mode: sandbox.mode,
                          global_image: sandbox.image,
                      },
                  }
                : { error: error ?? undefined },
        [sandbox, error],
    );
}

interface EnvironmentForm {
    mode: string;
    image: string;
    prompt: string;
}

/** 新建组织：基础信息，环境变量与执行环境三个标签页；建好之后在组织的设置页改。 */
export function WorkspaceFormDialog({
    open,
    onOpenChange,
    onSaved,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onSaved?: (p: Organization) => void;
}) {
    const [form, setForm] = React.useState(EMPTY);
    // 新建后环境变量或执行环境没存成时，再次提交改为更新这个组织，不再新建一个
    const [created, setCreated] = React.useState<Organization | null>(null);
    const { env: base, environment: environmentBase, error: baseError } = useNewWorkspaceBase(open);
    const t = useT();
    const [tab, setTab] = React.useState<"workspace" | "env" | "sandbox">("workspace");

    // 将编辑态绑定到当前拉取快照，刷新快照后自动回落最新服务端值
    const [edited, setEdited] = React.useState<{ of: WorkspaceEnv; form: EnvForm } | null>(null);
    const env: EnvForm | null = !base
        ? null
        : edited?.of === base
          ? edited.form
          : { own: base.env !== null, text: base.env ?? base.global };
    const editEnv = (patch: Partial<EnvForm>) => {
        if (base && env) setEdited({ of: base, form: { ...env, ...patch } });
    };

    const [environmentEdited, setEnvironmentEdited] = React.useState<{
        of: EnvironmentView;
        form: EnvironmentForm;
    } | null>(null);
    React.useEffect(() => {
        if (!open) return;
        setForm(EMPTY);
        setCreated(null);
        setTab("workspace");
        setEdited(null);
        setEnvironmentEdited(null);
    }, [open]);
    const environment: EnvironmentForm | null = !environmentBase
        ? null
        : environmentEdited?.of === environmentBase
          ? environmentEdited.form
          : {
                mode: environmentBase.environment.mode ?? "",
                image: environmentBase.environment.image ?? "",
                prompt: environmentBase.environment.prompt ?? "",
            };
    const editEnvironment = (patch: Partial<EnvironmentForm>) => {
        if (environmentBase && environment)
            setEnvironmentEdited({ of: environmentBase, form: { ...environment, ...patch } });
    };
    const environmentCustom = !!(environment && (environment.mode || environment.image || environment.prompt));

    const submit = async () => {
        const bad = env?.own ? parseEnv(env.text).badLine : 0;
        if (bad) {
            setTab("env");
            return t("workspace.env.badLine", { line: bad });
        }
        const res = created ? await updateWorkspace(created.id, form) : await createWorkspace(form);
        if (!res.ok) return res.message;
        const saved = res.data;
        if (!saved) return;
        setCreated(saved);
        onSaved?.(saved);
        // 主信息保存成功后再提交已变更的环境变量与执行环境覆盖
        if (base && env && !(env.own ? env.text === base.env : base.env === null)) {
            const put = await saveWorkspaceEnv(saved.id, env.own ? env.text : null);
            if (!put.ok) {
                setTab("env");
                return t("workspace.edit.varsFailed", { error: put.message });
            }
        }
        if (
            environmentBase &&
            environment &&
            (environment.mode !== (environmentBase.environment.mode ?? "") ||
                environment.image !== (environmentBase.environment.image ?? "") ||
                environment.prompt !== (environmentBase.environment.prompt ?? ""))
        ) {
            const put = await saveWorkspaceEnvironment(saved.id, {
                mode: environment.mode || null,
                image: environment.image || null,
                prompt: environment.prompt || null,
            });
            if (!put.ok) {
                setTab("sandbox");
                return t("workspace.edit.envFailed", { error: put.message });
            }
        }
    };

    const workspacePage = (
        <>
            <Field label={t("workspace.field.nameFull")} htmlFor="workspace-name" required>
                <Input
                    id="workspace-name"
                    autoFocus
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder={t("workspace.field.name.placeholder")}
                />
            </Field>
            {/* 弹窗按最高的标签页定高; 描述框占满余下高度, 本页不留空白 */}
            <Field
                label={t("workspace.field.description")}
                htmlFor="workspace-desc"
                hint={t("workspace.field.description.hint")}
                className="min-h-0 flex-1"
            >
                <Textarea
                    id="workspace-desc"
                    className="max-h-none flex-1"
                    value={form.description}
                    onChange={(e) => setForm({ ...form, description: e.target.value })}
                    placeholder={t("workspace.field.description.placeholder")}
                />
            </Field>
        </>
    );
    const envPage = (
        <div className="flex flex-col gap-2">
            <p className="text-xs text-muted-foreground">{t("workspace.env.vars.hint")}</p>
            {baseError ? (
                <p className="text-xs text-danger">{t("workspace.env.vars.loadFailed", { error: baseError })}</p>
            ) : !env || !base ? (
                <Skeleton className="h-10 rounded-lg" />
            ) : (
                <EnvVarsFields id="workspace" value={env} global={base.global} onChange={editEnv} />
            )}
        </div>
    );
    const sandboxPage = (
        <div className="flex flex-col gap-2">
            <p className="text-xs text-muted-foreground">{t("workspace.edit.envNote")}</p>
            {baseError ? (
                <p className="text-xs text-danger">{t("workspace.env.loadEnvFailed", { error: baseError })}</p>
            ) : !environment || !environmentBase ? (
                <Skeleton className="h-14 rounded-xl" />
            ) : (
                <>
                    <SandboxFields
                        id="workspace"
                        value={environment}
                        globalMode={environmentBase.global_mode}
                        globalImage={environmentBase.global_image}
                        onChange={editEnvironment}
                    />
                    <WorkspaceInstructionsField
                        id="workspace-environment-prompt"
                        value={environment.prompt}
                        onChange={(prompt) => editEnvironment({ prompt })}
                    />
                </>
            )}
        </div>
    );

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            title={t("workspace.create.title")}
            description={t("workspace.create.desc")}
            submitText={t("workspace.create.submit")}
            // 与其他表单弹窗一致：必填项（名称）为空时提交按钮不可用，不再提交后插一条错误横幅把字段往下推
            canSubmit={form.name.trim() !== ""}
            onSubmit={submit}
            tabs={{
                value: tab,
                onChange: (v) => setTab(v as typeof tab),
                ariaLabel: t("workspace.edit.tabs"),
                items: [
                    {
                        value: "workspace",
                        label: t("workspace.edit.tab.workspace"),
                        icon: LayoutGrid,
                        content: workspacePage,
                    },
                    {
                        value: "env",
                        label: t("workspace.env.vars"),
                        icon: Variable,
                        count: env?.own ? t("workspace.edit.custom") : undefined,
                        content: envPage,
                    },
                    {
                        value: "sandbox",
                        label: t("workspace.env"),
                        icon: Container,
                        count: environmentCustom ? t("workspace.edit.custom") : undefined,
                        content: sandboxPage,
                    },
                ],
            }}
        />
    );
}
