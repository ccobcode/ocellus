import { Button, ChoiceGroup, cn, Field, FormDialog, InlineError, SkeletonLines } from "@ocellus/design";
import { Archive, Globe, Link2, type LucideIcon, Network, ShieldBan, SlidersHorizontal } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { FetchState } from "@/lib/use-fetch";
import type { Outcome } from "@/lib/use-list";
import { useRouter } from "@/navigation";
import { AUTO_SURVEY_SCOPES, type AutoSurveyScope } from "@/ocellus/lib/client";

type ConfigSource = "inherit" | "custom";

function ConfigSourceField({ value, onChange }: { value: ConfigSource; onChange: (next: ConfigSource) => void }) {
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

function ExclusionsNote({ onOpen }: { onOpen: () => void }) {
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

/** 沿用全局时列出的一项全局取值。 */
export function ConfigFact({
    label,
    className,
    children,
}: {
    label: string;
    className?: string;
    children: React.ReactNode;
}) {
    return (
        <div className="flex flex-col gap-0.5">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className={className}>{children}</dd>
        </div>
    );
}

export interface ConfigDialogProps {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    organizationID: number;
    organizationName?: string;
    exclusionsHref: string;
}

/** 分两层的配置对话框；organizationID 为 0 时编辑全局默认，否则在沿用全局与组织自定义间切换。text 为词条前缀，lines 为加载骨架的行数。 */
export function ConfigDialog<S extends { updated_at: string }, F>({
    open,
    onOpenChange,
    organizationID,
    organizationName,
    exclusionsHref,
    text,
    lines,
    global,
    organization,
    initial,
    toForm,
    saveGlobal,
    saveOrganization,
    resetOrganization,
    facts,
    fields,
}: ConfigDialogProps & {
    text: "probes.settings" | "surveys.derivation";
    lines: number;
    global: FetchState<S>;
    organization: FetchState<{ inherited: boolean; effective: S; global: S; custom?: S }>;
    initial: F;
    toForm: (settings: S) => F;
    saveGlobal: (form: F) => Promise<Outcome<unknown>>;
    saveOrganization: (organizationID: number, form: F) => Promise<Outcome<unknown>>;
    resetOrganization: (organizationID: number) => Promise<Outcome<unknown>>;
    facts: (inherited: S) => React.ReactNode;
    fields: (form: F, set: (patch: Partial<F>) => void) => React.ReactNode;
}) {
    const t = useT();
    const router = useRouter();
    const scoped = organizationID > 0;
    const own = organization.data;
    const [mode, setMode] = React.useState<ConfigSource>("inherit");
    const [form, setForm] = React.useState(initial);

    const loadedKey = scoped
        ? `${organizationID}:${own?.inherited ?? "loading"}:${own?.effective.updated_at ?? ""}`
        : `global:${global.data?.updated_at ?? "loading"}`;

    // biome-ignore lint/correctness/useExhaustiveDependencies: toForm 只取字段，不随渲染改变结果
    React.useEffect(() => {
        if (!open) return;
        if (scoped) {
            if (!own) return;
            setMode(own.inherited ? "inherit" : "custom");
            setForm(toForm(own.custom ?? own.global));
        } else if (global.data) setForm(toForm(global.data));
    }, [open, scoped, own, global.data]);

    const { loading, error, reload } = scoped
        ? { ...organization, loading: organization.loading && !own }
        : { ...global, loading: global.loading && !global.data };
    const inherited = scoped ? own?.global : undefined;
    const inherit = mode === "inherit" && inherited !== undefined;

    return (
        <FormDialog
            open={open}
            onOpenChange={onOpenChange}
            size="lg"
            title={t(scoped ? `${text}.orgTitle` : `${text}.globalTitle`)}
            description={
                scoped
                    ? t(`${text}.orgDesc`, { name: organizationName || `#${organizationID}` })
                    : t(`${text}.globalDesc`)
            }
            canSubmit={!loading && !error}
            resetKey={loadedKey}
            onSubmit={async () => {
                const reset = scoped && mode === "inherit";
                if (reset && (!own || own.inherited)) return undefined;
                const res = await (reset
                    ? resetOrganization(organizationID)
                    : scoped
                      ? saveOrganization(organizationID, form)
                      : saveGlobal(form));
                if (!res.ok) return res.message;
                toast.success(t(reset ? `${text}.reset` : `${text}.saved`));
                return undefined;
            }}
        >
            {loading ? (
                <SkeletonLines lines={lines} />
            ) : error ? (
                <InlineError message={error} onRetry={reload} />
            ) : (
                <div className="flex flex-col gap-4">
                    {scoped ? (
                        <ConfigSourceField
                            value={mode}
                            onChange={(next) => {
                                setMode(next);
                                if (next === "custom" && own) setForm(toForm(own.custom ?? own.global));
                            }}
                        />
                    ) : null}

                    {/* 双模式同格叠加并保留隐藏态占位, 避免切换时弹窗高度跳动 */}
                    <div className="grid">
                        {inherited ? (
                            <div
                                className={cn(
                                    "col-start-1 row-start-1 flex flex-col gap-3 self-start rounded-md border border-border bg-muted/30 p-3.5 text-xs",
                                    !inherit && "invisible",
                                )}
                            >
                                <dl className="grid grid-cols-1 gap-2 sm:grid-cols-2">{facts(inherited)}</dl>
                            </div>
                        ) : null}
                        <div className={cn("col-start-1 row-start-1 flex flex-col gap-4", inherit && "invisible")}>
                            {fields(form, (patch) => setForm((prev) => ({ ...prev, ...patch })))}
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
