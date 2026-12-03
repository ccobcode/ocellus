import {
    cn,
    Button,
    CategoryTag,
    CheckGroup,
    EnabledBadge,
    Field,
    FormDialog,
    InlineError,
    Input,
    SkeletonLines,
    SwitchField,
} from "@ocellus/design";
import { Compass, KeyRound } from "lucide-react";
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
    RESOURCE_KINDS,
    isProbeableResourceKind,
    type ProbeSettings,
    type ProbeSettingsInput,
    resetOrganizationProbeSettings,
    saveGlobalProbeSettings,
    saveOrganizationProbeSettings,
    useGlobalProbeSettings,
    useOrganizationProbeSettings,
} from "@/ocellus/lib/client";

const PROBEABLE_KINDS = RESOURCE_KINDS.filter(isProbeableResourceKind);

const DEFAULT_FORM: ProbeSettingsInput = {
    auto_probe: false,
    auto_kinds: [],
    auto_survey_scope: "off",
    max_keys: 0,
};

function toForm(s?: ProbeSettings | null): ProbeSettingsInput {
    if (!s) return DEFAULT_FORM;
    return {
        auto_probe: s.auto_probe,
        auto_kinds: [...(s.auto_kinds ?? [])],
        auto_survey_scope: s.auto_survey_scope,
        max_keys: s.max_keys ?? 0,
    };
}

/** 探针配置对话框; organizationID 为 0 时编辑全局默认, 否则在沿用全局与组织自定义间切换. */
export function ProbeSettingsDialog({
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

    const globalRes = useGlobalProbeSettings(open && !scoped);
    const orgRes = useOrganizationProbeSettings(organizationID, open && scoped);

    const [mode, setMode] = React.useState<ConfigSource>("inherit");
    const [form, setForm] = React.useState<ProbeSettingsInput>(DEFAULT_FORM);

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
            title={scoped ? t("probes.settings.orgTitle") : t("probes.settings.globalTitle")}
            description={
                scoped
                    ? t("probes.settings.orgDesc", {
                          name: organizationName || `#${organizationID}`,
                      })
                    : t("probes.settings.globalDesc")
            }
            canSubmit={!loading && !loadError}
            resetKey={loadedKey}
            onSubmit={async () => {
                if (scoped) {
                    if (mode === "inherit") {
                        if (orgRes.data && !orgRes.data.inherited) {
                            const res = await resetOrganizationProbeSettings(organizationID);
                            if (!res.ok) return res.message;
                            toast.success(t("probes.settings.reset"));
                        }
                        return undefined;
                    }
                    const res = await saveOrganizationProbeSettings(organizationID, form);
                    if (!res.ok) return res.message;
                    toast.success(t("probes.settings.saved"));
                    return undefined;
                }
                const res = await saveGlobalProbeSettings(form);
                if (!res.ok) return res.message;
                toast.success(t("probes.settings.saved"));
                return undefined;
            }}
        >
            {loading ? (
                <SkeletonLines lines={4} />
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
                                        <dt className="text-muted-foreground">{t("probes.settings.autoProbe")}</dt>
                                        <dd>
                                            <EnabledBadge
                                                size="sm"
                                                on={effectivePreview.auto_probe}
                                                labels={[t("common.enabled"), t("common.disabled")]}
                                            />
                                        </dd>
                                    </div>
                                    <div className="flex flex-col gap-0.5">
                                        <dt className="text-muted-foreground">{t("probes.settings.autoKinds")}</dt>
                                        <dd className="flex flex-wrap gap-1 text-foreground">
                                            {effectivePreview.auto_kinds.length === 0
                                                ? t("probes.settings.autoKindsAll")
                                                : effectivePreview.auto_kinds.map((k) => (
                                                      <CategoryTag key={k} icon={KeyRound}>
                                                          {k}
                                                      </CategoryTag>
                                                  ))}
                                        </dd>
                                    </div>
                                    <div className="flex flex-col gap-0.5">
                                        <dt className="text-muted-foreground">
                                            {t("probes.settings.autoSurveyScope")}
                                        </dt>
                                        <dd>
                                            <CategoryTag icon={Compass}>
                                                {t(`autoSurvey.scope.${effectivePreview.auto_survey_scope}`)}
                                            </CategoryTag>
                                        </dd>
                                    </div>
                                    <div className="flex flex-col gap-0.5">
                                        <dt className="text-muted-foreground">{t("probes.settings.maxKeys")}</dt>
                                        <dd className="font-mono">
                                            {effectivePreview.max_keys > 0
                                                ? effectivePreview.max_keys
                                                : t("probes.settings.maxKeysDefault")}
                                        </dd>
                                    </div>
                                </dl>
                            </div>
                        ) : null}
                        <div className={cn("col-start-1 row-start-1 flex flex-col gap-4", inherit && "invisible")}>
                            <SwitchField
                                label={t("probes.settings.autoProbe")}
                                hint={t("probes.settings.autoProbeHint")}
                                checked={form.auto_probe}
                                onCheckedChange={(checked) => setForm((prev) => ({ ...prev, auto_probe: checked }))}
                            />

                            {form.auto_probe ? (
                                <Field label={t("probes.settings.autoKinds")} hint={t("probes.settings.autoKindsHint")}>
                                    <div className="flex flex-col gap-2">
                                        <CheckGroup
                                            layout="tiles"
                                            columns={3}
                                            value={form.auto_kinds}
                                            onChange={(auto_kinds) => setForm((prev) => ({ ...prev, auto_kinds }))}
                                            ariaLabel={t("probes.settings.autoKinds")}
                                            options={PROBEABLE_KINDS.map((tp) => ({
                                                value: tp,
                                                label: <span className="font-mono">{tp}</span>,
                                            }))}
                                        />
                                        {form.auto_kinds.length > 0 ? (
                                            <div>
                                                <Button
                                                    type="button"
                                                    variant="ghost"
                                                    size="sm"
                                                    onClick={() => setForm((prev) => ({ ...prev, auto_kinds: [] }))}
                                                >
                                                    {t("probes.settings.autoKindsClear")}
                                                </Button>
                                            </div>
                                        ) : null}
                                    </div>
                                </Field>
                            ) : null}

                            <Field
                                label={t("probes.settings.maxKeys")}
                                hint={t("probes.settings.maxKeysHint")}
                                htmlFor="probe-max-keys"
                            >
                                <Input
                                    id="probe-max-keys"
                                    type="number"
                                    min={0}
                                    step={1000}
                                    value={form.max_keys}
                                    onChange={(e) =>
                                        setForm((prev) => ({
                                            ...prev,
                                            max_keys: Math.max(0, Number(e.target.value) || 0),
                                        }))
                                    }
                                    placeholder="0"
                                    className="font-mono"
                                />
                            </Field>

                            <AutoSurveyScopeField
                                label={t("probes.settings.autoSurveyScope")}
                                value={form.auto_survey_scope}
                                onChange={(val) => setForm((prev) => ({ ...prev, auto_survey_scope: val }))}
                            />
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
