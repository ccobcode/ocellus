// 面向界面的双语文案 (en / zh-CN, 缺省简体中文); 给模型看的提示词, 事件与工具结果保持原文.

export const EN = "en";
export const ZH = "zh-CN";

export const localeOf = (value) => (value === EN ? EN : ZH);

export const both = (en, zh) => ({ [EN]: en, [ZH]: zh });

export function textIn(text, locale) {
    if (typeof text === "string") return text;
    const want = localeOf(locale);
    return text?.[want] || text?.[ZH] || text?.[EN] || "";
}

/** 节点种类英文名 (中文见 model.js 的 KIND_NAMES). */
export const KIND_EN = {
    goal: "Goal",
    knowledge: "Knowledge",
    log: "Log",
    hypothesis: "Hypothesis",
    task: "Task",
    finding: "Finding",
    resource: "Resource",
    goal_review: "Goal review",
    digest: "Digest",
    host: "Host",
    asset: "Asset",
};
