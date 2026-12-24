import { en } from "./i18n/en.js";
import { zhCN } from "./i18n/zh-CN.js";

/** 插件前端双语词表（默认 zh-CN，入口 index.jsx 挂载后同步宿主 useT；独立于宿主 SPI 便于单测）。 */
export const DICTS = { en, "zh-CN": zhCN };

const intl = (locale) => (locale === "en" ? "en-US" : "zh-CN");

const FILL = /((?<=\p{Script=Han}) )?\{(\w+)\}( (?=\p{Script=Han}))?/gu;
const HAN_START = /^\p{Script=Han}/u;
const HAN_END = /\p{Script=Han}$/u;

/** 填 {name}：填进来的一侧也是汉字时，收掉它与汉字之间的空格（同宿主 i18n/translate.ts）。 */
function interpolate(text, vars) {
    return text.replace(FILL, (whole, before = "", name, after = "") => {
        if (!(name in vars)) return whole;
        const value = String(vars[name]);
        return (HAN_START.test(value) ? "" : before) + value + (HAN_END.test(value) ? "" : after);
    });
}

/** 按宿主 translate 规则查词表：缺失键且 vars.count 为数字时按 PluralRules 回退 key.<rule> / key.other。 */
export function translate(dict, locale, key, vars) {
    let text = dict[key];
    if (text === undefined && typeof vars?.count === "number") {
        const rule = new Intl.PluralRules(intl(locale)).select(vars.count);
        text = dict[`${key}.${rule}`] ?? dict[`${key}.other`];
    }
    if (text === undefined) return key;
    if (!vars) return text;
    return interpolate(text, vars);
}

let currentLocale = "zh-CN";
let current = (key, vars) => translate(zhCN, "zh-CN", key, vars);

export const t = (key, vars) => current(key, vars);
export const locale = () => currentLocale;
export const intlLocale = () => intl(currentLocale);

/** 绑定宿主翻译器与语言（由 index.jsx 或测试调用）。 */
export function setTranslator(next, nextLocale) {
    current = next;
    currentLocale = nextLocale;
}

/** 构造惰性词条映射表（getter 每次按当前界面语言读取 `<prefix>.<name>`）。 */
export const labels = (prefix, names) =>
    Object.defineProperties(
        {},
        Object.fromEntries(names.map((name) => [name, { enumerable: true, get: () => t(`${prefix}.${name}`) }])),
    );
