import type { Locale } from "./locale";

/** 词表键注册接口（各领域经 declaration merging 扩展）。 */
// biome-ignore lint/suspicious/noEmptyInterface: 各份英文词条经 declaration merging 往里加键
export interface MessageKeys {}

export type MessageKey = keyof MessageKeys;

export type Messages = Readonly<Partial<Record<MessageKey, string>>>;

/** 简体中文词条类型（省略英文单数 .one 键）。 */
export type ZhMessages<E> = { readonly [K in keyof E as K extends `${string}.one` ? never : K]: string };

/** 复数词条基名（对应词表中的 <key>.one / <key>.other）。 */
export type PluralKey = MessageKey extends infer K ? (K extends `${infer B}.other` ? B : never) : never;

export type TKey = MessageKey | PluralKey;

export type TVars = Record<string, string | number>;

export type T = (key: TKey, vars?: TVars) => string;

const FILL = /((?<=\p{Script=Han}) )?\{(\w+)\}( (?=\p{Script=Han}))?/gu;
const HAN_START = /^\p{Script=Han}/u;
const HAN_END = /\p{Script=Han}$/u;

/**
 * 填 {name}。词表里占位符当作一个词，与汉字之间留着空格；填进来的一侧也是汉字时收掉那个空格
 * （「全部 {label}」填「严重度」得「全部严重度」，填「Role」得「全部 Role」）。
 */
function interpolate(text: string, vars: TVars): string {
    return text.replace(FILL, (whole, before = "", name: string, after = "") => {
        if (!(name in vars)) return whole;
        const value = String(vars[name]);
        return (HAN_START.test(value) ? "" : before) + value + (HAN_END.test(value) ? "" : after);
    });
}

/** 查表并插值 {name}；命中复数时按 Intl.PluralRules 选择后缀，缺失返回原键。 */
export function translate(messages: Messages, locale: Locale, key: TKey, vars?: TVars): string {
    const table = messages as Readonly<Record<string, string | undefined>>;
    let text = table[key];
    if (text === undefined && typeof vars?.count === "number") {
        const rule = new Intl.PluralRules(locale === "en" ? "en-US" : "zh-CN").select(vars.count);
        text = table[`${key}.${rule}`] ?? table[`${key}.other`];
    }
    if (text === undefined) return key;
    if (!vars) return text;
    return interpolate(text, vars);
}
