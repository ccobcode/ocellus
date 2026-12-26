import { Button, CategoryTag, CheckGroup, EnabledBadge, Field, Input, SwitchField } from "@ocellus/design";
import { Compass, KeyRound } from "lucide-react";
import { useT } from "@/i18n";
import {
    AutoSurveyScopeField,
    ConfigDialog,
    type ConfigDialogProps,
    ConfigFact,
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

const INITIAL: ProbeSettingsInput = { auto_probe: false, auto_kinds: [], auto_survey_scope: "off", max_keys: 0 };

const toForm = (s: ProbeSettings): ProbeSettingsInput => ({
    auto_probe: s.auto_probe,
    auto_kinds: [...(s.auto_kinds ?? [])],
    auto_survey_scope: s.auto_survey_scope,
    max_keys: s.max_keys ?? 0,
});

/** 探针配置对话框。 */
export function ProbeSettingsDialog(props: ConfigDialogProps) {
    const t = useT();
    const { open, organizationID } = props;
    return (
        <ConfigDialog
            {...props}
            text="probes.settings"
            lines={4}
            global={useGlobalProbeSettings(open && organizationID === 0)}
            organization={useOrganizationProbeSettings(organizationID, open)}
            initial={INITIAL}
            toForm={toForm}
            saveGlobal={saveGlobalProbeSettings}
            saveOrganization={saveOrganizationProbeSettings}
            resetOrganization={resetOrganizationProbeSettings}
            facts={(s) => (
                <>
                    <ConfigFact label={t("probes.settings.autoProbe")}>
                        <EnabledBadge size="sm" on={s.auto_probe} />
                    </ConfigFact>
                    <ConfigFact label={t("probes.settings.autoKinds")} className="flex flex-wrap gap-1 text-foreground">
                        {s.auto_kinds.length === 0
                            ? t("probes.settings.autoKindsAll")
                            : s.auto_kinds.map((k) => (
                                  <CategoryTag key={k} icon={KeyRound}>
                                      {k}
                                  </CategoryTag>
                              ))}
                    </ConfigFact>
                    <ConfigFact label={t("probes.settings.autoSurveyScope")}>
                        <CategoryTag icon={Compass}>{t(`autoSurvey.scope.${s.auto_survey_scope}`)}</CategoryTag>
                    </ConfigFact>
                    <ConfigFact label={t("probes.settings.maxKeys")} className="font-mono">
                        {s.max_keys > 0 ? s.max_keys : t("probes.settings.maxKeysDefault")}
                    </ConfigFact>
                </>
            )}
            fields={(form, set) => (
                <>
                    <SwitchField
                        label={t("probes.settings.autoProbe")}
                        hint={t("probes.settings.autoProbeHint")}
                        checked={form.auto_probe}
                        onCheckedChange={(auto_probe) => set({ auto_probe })}
                    />

                    {form.auto_probe ? (
                        <Field label={t("probes.settings.autoKinds")} hint={t("probes.settings.autoKindsHint")}>
                            <div className="flex flex-col gap-2">
                                <CheckGroup
                                    layout="tiles"
                                    columns={3}
                                    value={form.auto_kinds}
                                    onChange={(auto_kinds) => set({ auto_kinds })}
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
                                            className="-ml-3"
                                            onClick={() => set({ auto_kinds: [] })}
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
                            onChange={(e) => set({ max_keys: Math.max(0, Number(e.target.value) || 0) })}
                            placeholder="0"
                            className="font-mono"
                        />
                    </Field>

                    <AutoSurveyScopeField
                        label={t("probes.settings.autoSurveyScope")}
                        value={form.auto_survey_scope}
                        onChange={(auto_survey_scope) => set({ auto_survey_scope })}
                    />
                </>
            )}
        />
    );
}
