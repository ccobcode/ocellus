import { Button, cn } from "@ocellus/design";
import * as React from "react";
import { useT } from "@/i18n";
import { submitOnShortcut } from "@/keyboard";
import { useExitGuard } from "@/lib/exit-guard";

/** 设置行：左侧名称（带旁注）与说明，右侧控件贴段的右缘；段窄时控件折到名称下方（外层须为 @container）。 */
export function SettingRow({
    label,
    aside,
    hint,
    top = false,
    children,
}: {
    label: React.ReactNode;
    aside?: React.ReactNode;
    hint?: React.ReactNode;
    /** 控件高于一行时两侧顶对齐。 */
    top?: boolean;
    children: React.ReactNode;
}) {
    return (
        <div
            data-setting-row=""
            className={cn(
                "flex min-h-13 gap-4 border-t border-border-subtle py-2.5 first:border-t-0 @max-xl:flex-col @max-xl:items-stretch @max-xl:gap-1.5",
                top ? "items-start" : "items-center",
            )}
        >
            <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-baseline gap-x-2 text-sm font-medium">
                    {label}
                    {aside}
                </p>
                {hint ? <p className="mt-0.5 text-xs text-muted-foreground">{hint}</p> : null}
            </div>
            <div className="w-full max-w-sm shrink-0 text-sm @max-xl:max-w-none">{children}</div>
        </div>
    );
}

/** 服务端值之上的一层草稿：刷新不丢正在改的项，存好或改回原样的项不再算改动。 */
export function useSettingDraft<T extends object>(saved: T) {
    const [edits, setEdits] = React.useState<Partial<T>>({});
    const dirty = (Object.keys(edits) as (keyof T)[]).some((k) => edits[k] !== saved[k]);
    React.useEffect(() => {
        if (!dirty) setEdits({});
    }, [dirty]);
    return {
        form: { ...saved, ...edits },
        dirty,
        edit: (patch: Partial<T>) => setEdits((e) => ({ ...e, ...patch })),
        discard: () => setEdits({}),
    };
}

/** 一段设置的表单：有改动时段尾出现放弃与保存，离开页面前先确认；onSave 返回出错说明，没出错不返回。 */
export function SettingForm({
    dirty,
    canSave = true,
    onDiscard,
    onSave,
    className,
    children,
}: {
    dirty: boolean;
    canSave?: boolean;
    onDiscard: () => void;
    onSave: () => Promise<string | undefined>;
    className?: string;
    children: React.ReactNode;
}) {
    const t = useT();
    const [saving, setSaving] = React.useState(false);
    const [error, setError] = React.useState<string>();
    useExitGuard(dirty, "page");
    const save = async () => {
        setSaving(true);
        setError(await onSave());
        setSaving(false);
    };
    return (
        <form
            className={cn("border-t border-border", className)}
            onInput={() => setError(undefined)}
            onSubmit={(e) => {
                e.preventDefault();
                if (dirty && canSave && !saving) void save();
            }}
            onKeyDown={submitOnShortcut}
        >
            {children}
            {dirty || saving ? (
                <div
                    data-setting-save=""
                    className="flex animate-in items-center gap-2 border-t border-border-subtle py-2.5 duration-300 fade-in-0"
                >
                    <span
                        role={error ? "alert" : undefined}
                        className={cn("flex-1 text-xs", error ? "text-danger" : "text-subtle-foreground")}
                    >
                        {error ?? t("settings.unsaved")}
                    </span>
                    <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        disabled={saving}
                        onClick={() => {
                            setError(undefined);
                            onDiscard();
                        }}
                    >
                        {t("settings.discard")}
                    </Button>
                    <Button type="submit" size="sm" disabled={!canSave} busy={saving}>
                        {t("settings.save")}
                    </Button>
                </div>
            ) : null}
        </form>
    );
}
