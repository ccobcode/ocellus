import * as React from "react";
import { useLocale } from "@/i18n/index";
import type { Locale } from "@/i18n/locale";
import { type Messages, type TKey, type TVars, translate } from "@/i18n/translate";

export type PluginDicts = Readonly<Record<Locale, Readonly<Record<string, string>>>>;

/** 插件前端本地化 hook (SPI useT), 使用插件自有双语词表. */
export function usePluginT(dicts: PluginDicts): (key: string, vars?: TVars) => string {
    const locale = useLocale();
    return React.useCallback(
        (key: string, vars?: TVars) => translate(dicts[locale] as Messages, locale, key as TKey, vars),
        [dicts, locale],
    );
}
