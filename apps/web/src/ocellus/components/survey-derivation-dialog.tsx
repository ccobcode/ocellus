import { CategoryTag, cn, Field, FormDialog, InlineError, Input, SkeletonLines } from "@ocellus/design";
import { Compass } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { useRouter } from "@/navigation";
import {
    AutoSurveyScopeField,
    type ConfigSource,
    ConfigSourceField,
    ExclusionsNote,
} from "@/ocellus/components/config-fields";
import {
    resetOrganizationSurveyDerivation,
    saveGlobalSurveyDerivation,
    saveOrganizationSurveyDerivation,
    type SurveyDerivation,
    type SurveyDerivationInput,
    useGlobalSurveyDerivation,
    useOrganizationSurveyDerivation,
} from "@/ocellus/lib/client";

const DEFAULT_FORM: SurveyDerivationInput = {
    auto_scope: "all",
    max_depth: 0,
};

function toForm(s?: SurveyDerivation | null): SurveyDerivationInput {
    if (!s) return DEFAULT_FORM;
    return { auto_scope: s.auto_scope, max_depth: s.max_depth ?? 0 };
}

/** 测绘派生配置对话框; organizationID 为 0 时编辑全局默认, 否则在沿用全局与组织自定义间切换. */
export function SurveyDerivationDialog({
    open,
    onOpenChange,
    organizationID,
    organizationName,
    exclusionsHref,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    organizationName?: string;
    exclusionsHref: string;
}) {
    const t = useT();
    const router = useRouter();
    const scoped = organizationID > 0;

    const globalRes = useGlobalSurveyDerivation(open && !scoped);
    const orgRes = useOrganizationSurveyDerivation(organizationID, open && scoped);

    const [mode, setMode] = React.useState<ConfigSource>("inherit");
    const [form, setForm] = React.useState<SurveyDerivationInput>(DEFAULT_FORM);

    const loadedKey = scoped
        ? `${organizationID}:${orgRes.data?.inherited ?? "loading"}:${orgRes.data?.effective.updated_at ?? ""}`
        : `global:${globalRes.data?.updated_at ?? "loading"}`;

    React.useEffect(() => {
        if (!open) return;
        if (scoped) {
            if (!orgRes.data) return;
            setMode(orgRes.data.inherited ? "inherit" : "custom");
            setForm(toForm(orgRes.data.custom ?? orgRes.data.global));
            return;
        }
        if (globalRes.data) {
            setForm(toForm(globalRes.data));
        }
    }, [open, scoped, orgRes.data, globalRes.data]);

    const loading = scoped ? orgRes.loading && !orgRes.data : globalRes.loading && !globalRes.data;
    const loadError = scoped ? orgRes.error : globalRes.error;
    const retryLoad = scoped ? orgRes.reload : globalRes.reload;

    const handleModeChange = (next: ConfigSource) => {
        setMode(next);
        if (next === "custom" && scoped && orgRes.data) {
            setForm(toForm(orgRes.data.custom ?? orgRes.data.global));
        }
    };

    const effectivePreview = scoped ? orgRes.data?.global : undefined;
    const inherit = scoped && mode === "inherit" && Boolean(effectivePreview);

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            size="lg"
            title={scoped ? t("surveys.derivation.orgTitle") : t("surveys.derivation.globalTitle")}
            description={
                scoped
                    ? t("surveys.derivation.orgDesc", {
                          name: organizationName || `#${organizationID}`,
                      })
                    : t("surveys.derivation.globalDesc")
            }
            canSubmit={!loading && !loadError}
            resetKey={loadedKey}
            onSubmit={async () => {
                if (scoped) {
                    if (mode === "inherit") {
                        if (orgRes.data && !orgRes.data.inherited) {
                            const res = await resetOrganizationSurveyDerivation(organizationID);
                            if (!res.ok) return res.message;
                            toast.success(t("surveys.derivation.reset"));
                        }
                        return undefined;
                    }
                    const res = await saveOrganizationSurveyDerivation(organizationID, form);
                    if (!res.ok) return res.message;
                    toast.success(t("surveys.derivation.saved"));
                    return undefined;
                }
                const res = await saveGlobalSurveyDerivation(form);
                if (!res.ok) return res.message;
                toast.success(t("surveys.derivation.saved"));
                return undefined;
            }}
        >
            {loading ? (
                <SkeletonLines lines={3} />
            ) : loadError ? (
                <InlineError message={loadError} onRetry={retryLoad} />
            ) : (
                <div className="flex flex-col gap-4">
                    {scoped ? <ConfigSourceField value={mode} onChange={handleModeChange} /> : null}

                    {/* 双模式同格叠加并保留隐藏态占位, 避免切换时弹窗高度跳动 */}
                    <div className="grid">
                        {scoped && effectivePreview ? (
                            <div
                                className={cn(
                                    "col-start-1 row-start-1 flex flex-col gap-3 self-start rounded-md border border-border bg-muted/30 p-3.5 text-xs",
                                    !inherit && "invisible",
                                )}
                            >
                                <dl className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                                    <div className="flex flex-col gap-0.5">
                                        <dt className="text-muted-foreground">{t("surveys.derivation.autoScope")}</dt>
                                        <dd>
                                            <CategoryTag icon={Compass}>
                                                {t(`autoSurvey.scope.${effectivePreview.auto_scope}`)}
                                            </CategoryTag>
                                        </dd>
                                    </div>
                                    <div className="flex flex-col gap-0.5">
                                        <dt className="text-muted-foreground">{t("surveys.derivation.maxDepth")}</dt>
                                        <dd className="font-mono">
                                            {effectivePreview.max_depth > 0
                                                ? effectivePreview.max_depth
                                                : t("surveys.derivation.maxDepthDefault")}
                                        </dd>
                                    </div>
                                </dl>
                            </div>
                        ) : null}
                        <div className={cn("col-start-1 row-start-1 flex flex-col gap-4", inherit && "invisible")}>
                            <AutoSurveyScopeField
                                label={t("surveys.derivation.autoScope")}
                                value={form.auto_scope}
                                onChange={(val) => setForm((prev) => ({ ...prev, auto_scope: val }))}
                            />

                            {form.auto_scope !== "off" ? (
                                <Field
                                    label={t("surveys.derivation.maxDepth")}
                                    hint={t("surveys.derivation.maxDepthHint")}
                                    htmlFor="survey-max-depth"
                                >
                                    <Input
                                        id="survey-max-depth"
                                        type="number"
                                        min={0}
                                        max={8}
                                        step={1}
                                        value={form.max_depth}
                                        onChange={(e) =>
                                            setForm((prev) => ({
                                                ...prev,
                                                max_depth: Math.max(0, Number(e.target.value) || 0),
                                            }))
                                        }
                                        placeholder="0"
                                        className="font-mono"
                                    />
                                </Field>
                            ) : null}
                        </div>
                    </div>

                    <ExclusionsNote
                        onOpen={() => {
                            onOpenChange(false);
                            router.push(exclusionsHref);
                        }}
                    />
                </div>
            )}
        </FormDialog>
    );
}
