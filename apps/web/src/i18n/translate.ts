import type { Locale } from "./locale";

/** 词表键注册接口 (各领域经 declaration merging 扩展). */
// biome-ignore lint/suspicious/noEmptyInterface: 各份英文词条经 declaration merging 往里加键
export interface MessageKeys {}

export type MessageKey = keyof MessageKeys;

export type Messages = Readonly<Partial<Record<MessageKey, string>>>;

/** 简体中文词条类型 (省略英文单数 .one 键). */
export type ZhMessages<E> = { readonly [K in keyof E as K extends `${string}.one` ? never : K]: string };

/** 复数词条基名 (对应词表中的 <key>.one / <key>.other). */
export type PluralKey = MessageKey extends infer K ? (K extends `${infer B}.other` ? B : never) : never;

export type TKey = MessageKey | PluralKey;

export type TVars = Record<string, string | number>;

export type T = (key: TKey, vars?: TVars) => string;

/** 查表并插值 {name}; 命中复数时按 Intl.PluralRules 选择后缀, 缺失返回原键. */
export function translate(messages: Messages, locale: Locale, key: TKey, vars?: TVars): string {
    const table = messages as Readonly<Record<string, string | undefined>>;
    let text = table[key];
    if (text === undefined && typeof vars?.count === "number") {
        const rule = new Intl.PluralRules(locale === "en" ? "en-US" : "zh-CN").select(vars.count);
        text = table[`${key}.${rule}`] ?? table[`${key}.other`];
    }
    if (text === undefined) return key;
    if (!vars) return text;
    return text.replace(/\{(\w+)\}/g, (whole, name: string) => (name in vars ? String(vars[name]) : whole));
}
