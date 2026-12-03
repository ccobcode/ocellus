const LOCALES = ["en", "zh-CN"] as const;
export type Locale = (typeof LOCALES)[number];

export const LOCALE_COOKIE = "ocellus_locale";

export function toLocale(tag: string | null | undefined): Locale | null {
    const t = (tag ?? "").trim().toLowerCase();
    if (!t || t === "*") return null;
    return t === "zh" || t.startsWith("zh-") || t.startsWith("zh_") ? "zh-CN" : "en";
}

export function exactLocale(value: string | null | undefined): Locale | null {
    return (LOCALES as readonly string[]).includes(value ?? "") ? (value as Locale) : null;
}

export const resolveLocale = (chosen: string | null | undefined, languages: readonly string[]): Locale =>
    exactLocale(chosen) ?? languages.map(toLocale).find(Boolean) ?? "en";

export const intlLocale = (locale: Locale) => (locale === "en" ? "en-US" : "zh-CN");
