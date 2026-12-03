// planner 各类推送的默认正文与占位符渲染; 模板可在 template.yaml 的 planner 节覆盖, 空段落自动省略.

/**
 * 推送种类与占位符定义 (required 表示必须保留的事实占位符):
 *   - baseline: 首轮或压缩后补课输入, 含事件游标 {{cursor}}.
 *   - continuation: 批次中断 (上游错误, 超时或宿主重启) 后的接续提示.
 *   - retry: 非批次轮失败后的接续提示, 含可选 {{error}}.
 */
export const PLANNER_TEXT_KINDS = {
    baseline: {
        hint: "首轮, 重新打开与压缩后",
        placeholders: ["cursor"],
        required: ["cursor"],
    },
    continuation: { hint: "中断后接续这一批", placeholders: [], required: [] },
    retry: { hint: "失败后接续", placeholders: ["error"], required: [] },
};
const at = (kind) => `planner.${kind}`;

const NOTHING_TO_DECIDE = "If there is nothing you need to decide, end this round directly.";
export const PLANNER_TEXT_DEFAULTS = {
    baseline: ["{{cursor}}", NOTHING_TO_DECIDE].join("\n\n"),
    continuation: "Continue and finish the current reasoning batch.",
    retry: "The last round did not end normally{{error}}. Continue from where it stopped and finish this round.",
};

const PLACEHOLDER = /\{\{([^{}]*)\}\}/g;
const placeholderNames = (text) => [...String(text).matchAll(PLACEHOLDER)].map((match) => match[1].trim());

/** 校验 planner 推送正文种类与占位符 (禁止未知占位符, 须保留 required 占位符). */
export function checkPlannerText(kind, text) {
    const spec = PLANNER_TEXT_KINDS[kind];
    if (!spec)
        throw new Error(`${at(kind)} is not a planner text kind (only ${Object.keys(PLANNER_TEXT_KINDS).join(", ")})`);
    const names = placeholderNames(text);
    const unknown = [...new Set(names.filter((name) => !spec.placeholders.includes(name)))];
    if (unknown.length) {
        const known = spec.placeholders.length
            ? `this kind only takes ${spec.placeholders.map((name) => `{{${name}}}`).join(", ")}`
            : "this kind takes no placeholders";
        throw new Error(
            `${at(kind)} has unknown placeholders ${unknown.map((name) => `{{${name}}}`).join(", ")} (${known})`,
        );
    }
    const missing = spec.required.filter((name) => !names.includes(name));
    if (missing.length)
        throw new Error(
            `${at(kind)} lacks the placeholders ${missing.map((name) => `{{${name}}}`).join(", ")}: without them the planner does not receive these facts`,
        );
}

/** 先按空行分段再替换占位符 (保留替换值内的空行), 过滤展开后为空的段落. */
export const renderPlannerText = (text, values) =>
    String(text)
        .split(/\n[ \t]*\n/)
        .map((paragraph) => paragraph.replace(PLACEHOLDER, (_, name) => values[name.trim()] ?? ""))
        .filter((paragraph) => paragraph.trim())
        .join("\n\n");
