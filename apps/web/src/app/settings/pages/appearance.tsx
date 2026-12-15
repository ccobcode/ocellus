import * as React from "react";
import { ChoiceGroup } from "@ocellus/design";
import { Input } from "@ocellus/design";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@ocellus/design";
import type { MessageKey } from "@/i18n";
import { type LocalePref, setLocalePref, type T, useLocalePref, useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { CODE_FONTS, fontInstalled, isListedCodeFont } from "@/window/lib/code-fonts";
import {
    SYSTEM_THEMES,
    setThemePref,
    THEME_PICKER_SHOWN,
    THEMES,
    type ThemePref,
    themeById,
    useTheme,
    useThemePref,
} from "@ocellus/design";
import { CODE_THEMES, type CodeThemePref, setCodeThemePref, useCodeThemePref } from "@/window/lib/theme";
import { CODE_SIZES, setTypography, UI_SIZES, useTypography } from "@/window/lib/typography";
import { SettingsHead } from "../settings-head";

const THEME_NAME: Record<string, MessageKey> = {
    light: "theme.light",
    ink: "theme.ink",
};
const themeName = (t: T, id: string) => (THEME_NAME[id] ? t(THEME_NAME[id]) : (themeById(id)?.name ?? id));

export default function AppearancePage() {
    const t = useT();
    const pref = useThemePref();
    const codePref = useCodeThemePref();
    const current = useTheme();
    const lang = useLocalePref();
    const codeOptions: { value: CodeThemePref; label: string }[] = [
        { value: "ui", label: t("appearance.followTheme") },
        ...CODE_THEMES.map((c) => ({ value: c.id, label: c.name })),
    ];
    const options: { value: ThemePref; label: string; preview: string[] }[] = [
        { value: "system", label: t("appearance.followSystem"), preview: [SYSTEM_THEMES.light, SYSTEM_THEMES.dark] },
        ...THEMES.map((theme) => ({ value: theme.id, label: themeName(t, theme.id), preview: [theme.id] })),
    ];
    return (
        <>
            {THEME_PICKER_SHOWN && (
                <section>
                    <SettingsHead
                        title={t("appearance.theme")}
                        note={t("appearance.theme.note", {
                            light: themeName(t, SYSTEM_THEMES.light),
                            dark: themeName(t, SYSTEM_THEMES.dark),
                        })}
                    />
                    <ChoiceGroup<ThemePref>
                        layout="tiles"
                        columns={4}
                        value={pref}
                        onChange={setThemePref}
                        ariaLabel={t("appearance.theme")}
                        className="mt-4 gap-3"
                        options={options.map((o) => ({
                            value: o.value,
                            label: o.label,
                            preview: <ThemePreview ids={o.preview} />,
                        }))}
                    />
                </section>
            )}
            <section>
                <SettingsHead title={t("appearance.codeTheme")} note={t("appearance.codeTheme.note")} />
                <ChoiceGroup<CodeThemePref>
                    layout="tiles"
                    columns={4}
                    value={codePref}
                    onChange={setCodeThemePref}
                    ariaLabel={t("appearance.codeTheme")}
                    className="mt-4 gap-3"
                    options={codeOptions.map((o) => ({
                        value: o.value,
                        label: o.label,
                        preview: <CodePreview code={o.value} theme={current.id} />,
                    }))}
                />
            </section>
            <Fonts />
            <section>
                <SettingsHead title={t("appearance.language")} note={t("appearance.language.note")} />
                <Select value={lang} onValueChange={(next) => next !== lang && setLocalePref(next as LocalePref)}>
                    <SelectTrigger aria-label={t("appearance.language")} className="mt-4 w-56">
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        <SelectItem value="system">{t("appearance.followSystem")}</SelectItem>
                        <SelectItem value="en">English</SelectItem>
                        {/* i18n-allow: 语言的名字两种界面都写它自己的写法 */}
                        <SelectItem value="zh-CN">简体中文</SelectItem>
                    </SelectContent>
                </Select>
            </section>
        </>
    );
}

/** 借子树 [data-theme] 隔离渲染主题缩略图; 多主题分栏裁剪拼接. */
function ThemePreview({ ids }: { ids: string[] }) {
    return (
        <span
            aria-hidden
            className="relative block aspect-[16/10] overflow-hidden rounded-lg ring-1 ring-border-subtle"
        >
            {ids.map((id, i) => (
                <span
                    key={id}
                    data-theme={id}
                    data-theme-kind={themeById(id)?.kind}
                    className="app-bg absolute inset-0 flex gap-1.5 p-2"
                    style={i > 0 ? { clipPath: `inset(0 0 0 ${(100 * i) / ids.length}%)` } : undefined}
                >
                    <span className="flex w-1/4 flex-col gap-1 p-1.5">
                        <span className="h-1.5 w-full rounded-full bg-fill-strong" />
                        <span className="h-1.5 w-3/4 rounded-full bg-fill" />
                        <span className="h-1.5 w-2/3 rounded-full bg-fill" />
                    </span>
                    <span className="flex flex-1 flex-col gap-1 rounded-md bg-background p-2">
                        <span className="h-1.5 w-1/2 rounded-full bg-foreground/70" />
                        <span className="h-1.5 w-5/6 rounded-full bg-fill-strong" />
                        <span className="h-1.5 w-2/3 rounded-full bg-fill-strong" />
                        <span className="mt-auto h-2.5 w-1/4 self-end rounded-full bg-brand" />
                    </span>
                </span>
            ))}
        </span>
    );
}

/** 借子树 [data-code-theme] 渲染代码主题缩略图; 跟随界面 (ui) 同步指定当前界面主题. */
function CodePreview({ code, theme }: { code: CodeThemePref; theme: string }) {
    return (
        <span
            aria-hidden
            data-theme={code === "ui" ? theme : undefined}
            data-code-theme={code}
            className="block aspect-[16/10] overflow-hidden rounded-lg bg-code-surface p-2.5 font-mono text-2xs leading-4 text-code-ink ring-1 ring-border-subtle"
        >
            {/* 最长一行 20 个字符, 四列最窄的缩略图里也不会从词中间截断 */}
            <span className="block whitespace-pre">
                <span className="text-syn-keyword">def</span> <span className="text-syn-function">greet</span>(
                <span className="text-syn-property">who</span>):
            </span>
            <span className="block whitespace-pre text-syn-comment">{"  # say hello"}</span>
            <span className="block whitespace-pre">
                {"  "}
                <span className="text-syn-keyword">return</span> <span className="text-syn-string">"Hi "</span> +{" "}
                <span className="text-syn-property">who</span>
            </span>
        </span>
    );
}

/** 代码字体下拉的哨兵值, 避免与字体名冲突. */
const DEFAULT_CODE_FONT = "\0default";
const OTHER_CODE_FONT = "\0other";

function Fonts() {
    const t = useT();
    const type = useTypography();
    const [codeFont, setCodeFont] = React.useState(type.codeFont);
    React.useEffect(() => setCodeFont(type.codeFont), [type.codeFont]);
    const installed = React.useMemo(() => new Map(CODE_FONTS.map((f) => [f, fontInstalled(f)])), []);
    const [other, setOther] = React.useState(() => type.codeFont !== "" && !isListedCodeFont(type.codeFont));
    const choice = other ? OTHER_CODE_FONT : type.codeFont || DEFAULT_CODE_FONT;
    const field = (label: string, control: React.ReactNode) => (
        <div className="flex flex-col gap-1.5">
            <span className="text-xs text-muted-foreground">{label}</span>
            {control}
        </div>
    );
    const sizes = (label: string, value: number, options: readonly number[], set: (n: number) => void) => (
        <Select value={String(value)} onValueChange={(v) => set(Number(v))}>
            <SelectTrigger aria-label={label} className="w-full">
                <SelectValue />
            </SelectTrigger>
            <SelectContent>
                {options.map((n) => (
                    <SelectItem key={n} value={String(n)}>
                        {n} px
                    </SelectItem>
                ))}
            </SelectContent>
        </Select>
    );
    return (
        <section>
            <SettingsHead title={t("appearance.fonts")} note={t("appearance.fonts.note")} />
            <div className="mt-4 grid max-w-xl grid-cols-2 gap-x-4 gap-y-3">
                {field(
                    t("appearance.uiFont"),
                    <Select
                        value={type.uiFont}
                        onValueChange={(v) => setTypography({ uiFont: v === "inter" ? "inter" : "system" })}
                    >
                        <SelectTrigger aria-label={t("appearance.uiFont")} className="w-full">
                            <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="system">{t("appearance.uiFont.system")}</SelectItem>
                            <SelectItem value="inter">Inter</SelectItem>
                        </SelectContent>
                    </Select>,
                )}
                {field(
                    t("appearance.uiSize"),
                    sizes(t("appearance.uiSize"), type.uiSize, UI_SIZES, (n) =>
                        setTypography({ uiSize: n as (typeof UI_SIZES)[number] }),
                    ),
                )}
                {field(
                    t("appearance.codeFont"),
                    <>
                        <Select
                            value={choice}
                            onValueChange={(v) => {
                                setOther(v === OTHER_CODE_FONT);
                                if (v !== OTHER_CODE_FONT)
                                    setTypography({ codeFont: v === DEFAULT_CODE_FONT ? "" : v });
                            }}
                        >
                            <SelectTrigger aria-label={t("appearance.codeFont")} className="w-full">
                                <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                                <SelectItem value={DEFAULT_CODE_FONT}>{t("appearance.codeFont.default")}</SelectItem>
                                {CODE_FONTS.map((font) => (
                                    <SelectItem
                                        key={font}
                                        value={font}
                                        disabled={!installed.get(font)}
                                        style={{ fontFamily: `"${font}", monospace` }}
                                    >
                                        {font}
                                        {installed.get(font) ? null : (
                                            <span className="ml-2 font-sans text-subtle-foreground">
                                                {t("appearance.codeFont.missing")}
                                            </span>
                                        )}
                                    </SelectItem>
                                ))}
                                <SelectItem value={OTHER_CODE_FONT}>{t("appearance.codeFont.other")}</SelectItem>
                            </SelectContent>
                        </Select>
                        {other ? (
                            <Input
                                value={codeFont}
                                aria-label={t("appearance.codeFont.other")}
                                placeholder="Berkeley Mono"
                                onChange={(e) => setCodeFont(e.target.value)}
                                onBlur={() => setTypography({ codeFont: codeFont.trim() })}
                                onKeyDown={(e) => matchesShortcut(e, "input.confirm") && e.currentTarget.blur()}
                                className="font-mono"
                            />
                        ) : null}
                    </>,
                )}
                {field(
                    t("appearance.codeSize"),
                    sizes(t("appearance.codeSize"), type.codeSize, CODE_SIZES, (n) =>
                        setTypography({ codeSize: n as (typeof CODE_SIZES)[number] }),
                    ),
                )}
            </div>
        </section>
    );
}
