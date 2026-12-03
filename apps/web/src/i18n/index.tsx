import * as React from "react";
import { LOCALE_COOKIE, type Locale } from "./locale";
import { type Messages, type T, type TKey, type TVars, translate } from "./translate";

export type { Locale } from "./locale";
export type { MessageKey, PluralKey, T, TKey } from "./translate";

const I18nContext = React.createContext<{ locale: Locale; chosen: Locale | null; messages: Messages } | null>(null);

/** 界面语言上下文 (切换语言通过整页刷新生效). */
export function I18nProvider({
    locale,
    chosen,
    messages,
    children,
}: {
    locale: Locale;
    /** 用户显式选择的语言, 跟随系统为 null. */
    chosen: Locale | null;
    messages: Messages;
    children: React.ReactNode;
}) {
    const value = React.useMemo(() => ({ locale, chosen, messages }), [locale, chosen, messages]);
    current = value;
    return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

let current: { locale: Locale; messages: Messages } | null = null;

/** 非组件上下文 (事件回调, 请求层) 使用的同步翻译函数. */
export const tNow: T = (key, vars) => (current ? translate(current.messages, current.locale, key, vars) : key);

export const listNow = (items: string[]) =>
    new Intl.ListFormat(current?.locale === "zh-CN" ? "zh-CN" : "en-US", {
        type: "conjunction",
        style: "narrow",
    }).format(items);

function useI18n() {
    const ctx = React.useContext(I18nContext);
    if (!ctx) throw new Error("useT and useLocale must be used inside I18nProvider");
    return ctx;
}

export function useLocale(): Locale {
    return useI18n().locale;
}

export function useT(): T {
    const { locale, messages } = useI18n();
    return React.useCallback((key: TKey, vars?: TVars) => translate(messages, locale, key, vars), [locale, messages]);
}

export type LocalePref = "system" | Locale;

export function useLocalePref(): LocalePref {
    return useI18n().chosen ?? "system";
}

/** 写入语言 cookie (system 则清除) 并刷新页面. */
export function setLocalePref(pref: LocalePref) {
    // biome-ignore lint/suspicious/noDocumentCookie: 要在整页重新加载之前同步写好; Cookie Store API 是异步的, 也不是各浏览器都有
    document.cookie =
        pref === "system"
            ? `${LOCALE_COOKIE}=; Path=/; Max-Age=0; SameSite=Lax`
            : `${LOCALE_COOKIE}=${pref}; Path=/; Max-Age=31536000; SameSite=Lax`;
    window.location.reload();
}
