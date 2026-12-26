import { CategoryTag, Field, Input } from "@ocellus/design";
import { Compass } from "lucide-react";
import { useT } from "@/i18n";
import {
    AutoSurveyScopeField,
    ConfigDialog,
    type ConfigDialogProps,
    ConfigFact,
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

const INITIAL: SurveyDerivationInput = { auto_scope: "all", max_depth: 0 };

const toForm = (s: SurveyDerivation): SurveyDerivationInput => ({
    auto_scope: s.auto_scope,
    max_depth: s.max_depth ?? 0,
});

/** 测绘派生配置对话框。 */
export function SurveyDerivationDialog(props: ConfigDialogProps) {
    const t = useT();
    const { open, organizationID } = props;
    return (
        <ConfigDialog
            {...props}
            text="surveys.derivation"
            lines={3}
            global={useGlobalSurveyDerivation(open && organizationID === 0)}
            organization={useOrganizationSurveyDerivation(organizationID, open)}
            initial={INITIAL}
            toForm={toForm}
            saveGlobal={saveGlobalSurveyDerivation}
            saveOrganization={saveOrganizationSurveyDerivation}
            resetOrganization={resetOrganizationSurveyDerivation}
            facts={(s) => (
                <>
                    <ConfigFact label={t("surveys.derivation.autoScope")}>
                        <CategoryTag icon={Compass}>{t(`autoSurvey.scope.${s.auto_scope}`)}</CategoryTag>
                    </ConfigFact>
                    <ConfigFact label={t("surveys.derivation.maxDepth")} className="font-mono">
                        {s.max_depth > 0 ? s.max_depth : t("surveys.derivation.maxDepthDefault")}
                    </ConfigFact>
                </>
            )}
            fields={(form, set) => (
                <>
                    <AutoSurveyScopeField
                        label={t("surveys.derivation.autoScope")}
                        value={form.auto_scope}
                        onChange={(auto_scope) => set({ auto_scope })}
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
                                onChange={(e) => set({ max_depth: Math.max(0, Number(e.target.value) || 0) })}
                                placeholder="0"
                                className="font-mono"
                            />
                        </Field>
                    ) : null}
                </>
            )}
        />
    );
}
