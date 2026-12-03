import { Button, ChoiceGroup, Field } from "@ocellus/design";
import { Archive, Globe, Link2, type LucideIcon, Network, ShieldBan, SlidersHorizontal } from "lucide-react";
import { useT } from "@/i18n";
import { AUTO_SURVEY_SCOPES, type AutoSurveyScope } from "@/ocellus/lib/client";

export type ConfigSource = "inherit" | "custom";

export function ConfigSourceField({
    value,
    onChange,
}: {
    value: ConfigSource;
    onChange: (next: ConfigSource) => void;
}) {
    const t = useT();
    return (
        <Field label={t("config.source")}>
            <ChoiceGroup<ConfigSource>
                layout="tiles"
                columns={2}
                value={value}
                onChange={onChange}
                ariaLabel={t("config.source")}
                options={[
                    {
                        value: "inherit",
                        label: t("config.source.inherit"),
                        description: t("config.source.inheritHint"),
                        icon: Link2,
                    },
                    {
                        value: "custom",
                        label: t("config.source.custom"),
                        description: t("config.source.customHint"),
                        icon: SlidersHorizontal,
                    },
                ]}
            />
        </Field>
    );
}

const SCOPE_ICON: Record<AutoSurveyScope, LucideIcon> = { off: Archive, public: Globe, all: Network };

export function AutoSurveyScopeField({
    label,
    value,
    onChange,
}: {
    label: string;
    value: AutoSurveyScope;
    onChange: (next: AutoSurveyScope) => void;
}) {
    const t = useT();
    return (
        <Field label={label}>
            <ChoiceGroup<AutoSurveyScope>
                layout="tiles"
                columns={3}
                value={value}
                onChange={onChange}
                ariaLabel={label}
                options={AUTO_SURVEY_SCOPES.map((scope) => ({
                    value: scope,
                    label: t(`autoSurvey.scope.${scope}`),
                    description: t(`autoSurvey.scopeHint.${scope}`),
                    icon: SCOPE_ICON[scope],
                }))}
            />
        </Field>
    );
}

export function ExclusionsNote({ onOpen }: { onOpen: () => void }) {
    const t = useT();
    return (
        <div className="flex items-center justify-between gap-2 rounded-md border border-border/70 bg-muted/20 px-3 py-2 text-xs text-muted-foreground">
            <span className="flex items-center gap-1.5">
                <ShieldBan className="size-3.5 shrink-0" />
                {t("exclusions.note")}
            </span>
            <Button type="button" variant="ghost" size="sm" onClick={onOpen}>
                {t("exclusions.manage")}
            </Button>
        </div>
    );
}
