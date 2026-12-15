// 团队模板宿主调用 (见 @docs/runtime/plugin-protocol.md): team.templates, team.skills, team.template.* 与 role.layers; 角色写完整名 motive:<name>.
import fs from "node:fs";
import path from "node:path";
import { FUNCTION_HINTS, OPTIONAL_SLOTS, SLOTS, pluginRoot, registry } from "./templates.js";
import { motivePrompts, readPrompt, roleName } from "./roles.js";
import { both, textIn } from "./i18n.js";
import { copyTemplate, deleteTemplate, getTemplate, saveTemplate, templateSource } from "./template-edit.js";

/** 按 SLOTS 顺序返回职能目录 (OPTIONAL_SLOTS 可省略, 其余必备). */
const functions = (locale) =>
    SLOTS.map((id) => ({
        id,
        label: id,
        hint: textIn(FUNCTION_HINTS[id], locale),
        required: !OPTIONAL_SLOTS.includes(id),
    }));
const templateView = (template, locale) => ({
    id: template.id,
    label: textIn(template.labels, locale) || template.label,
    description: textIn(template.descriptions, locale),
    source: templateSource(template),
    roles: template.roles.map((role) => ({
        name: roleName(role.name),
        function: role.slot,
        description: role.description,
        lifecycle: role.lifecycle,
        tools: role.tools,
        overwrite: role.overwrite,
        prompt: role.overlay,
    })),
    skills: template.skills,
});
const catalog = (locale) => ({
    functions: functions(locale),
    templates: registry()
        .list()
        .map((template) => templateView(template, locale)),
});

function skillsDir(template) {
    const dir = template?.dir ? path.join(template.dir, "skills") : "";
    return dir && fs.statSync(dir, { throwIfNoEntry: false })?.isDirectory() ? dir : "";
}

/** 宿主 team.* 处理器 (键为去掉 team. 前缀的方法名; 保存/删除/复制返回 manifest_changed). */
export function teamHandlers() {
    return {
        templates: (_ctx, params) => catalog(params?.locale),
        "template.get": async (_ctx, params) => await getTemplate(params),
        "template.save": async (_ctx, params) => await saveTemplate(params),
        "template.delete": async (_ctx, params) => await deleteTemplate(params),
        "template.copy": async (_ctx, params) => await copyTemplate(params),
        skills: (_ctx, { template } = {}) => {
            const id = String(template ?? "").trim();
            const chosen = id ? registry().templates.get(id) : null;
            return chosen ? { template: chosen.id, dir: skillsDir(chosen) } : { template: "", dir: "" };
        },
    };
}

/** 内置模板文件返回相对插件根路径, 用户目录模板返回绝对路径. */
function shown(file) {
    const relative = path.relative(pluginRoot(), file);
    return relative.startsWith("..") || path.isAbsolute(relative) ? file : relative.split(path.sep).join("/");
}

/**
 * 宿主 role.layers 处理器: 返回职能层 (prompts/ 内置只读提示词) 与专家领域层 (<role>.md 正文及声明的 tools);
 * 内置模板正文为空时省略专家层, 用户模板始终输出以便界面编辑. 标题与提示按宿主传入的 locale 输出.
 */
export function roleLayers(_ctx, { role, locale } = {}) {
    const say = (en, zh) => textIn(both(en, zh), locale);
    const def = registry()
        .roles()
        .find((item) => roleName(item.name) === role);
    if (!def) throw new Error(say(`Motive has no role ${role}`, `Motive 没有角色 ${role}`));
    const bundled = say("Ships with the Motive plugin and cannot be edited here", "随 Motive 插件发布, 界面上不能改");
    const layers = [];
    const files = motivePrompts(def);
    if (files.length)
        layers.push({
            key: "function",
            title: `${say("Function", "职能")} · ${def.slot}`,
            source: files.map((file) => `prompts/${file}`).join(", "),
            editable: false,
            edit_hint: bundled,
            text: files.map(readPrompt).filter(Boolean).join("\n\n"),
        });
    const editable = templateSource(registry().templates.get(def.template)) === "user";
    if (def.overlay || editable) {
        const file = def.file ? shown(def.file) : "";
        layers.push({
            key: "expert",
            title: say("Expert", "专家领域"),
            source: file,
            editable,
            edit_hint: editable
                ? say(
                      "Edit this expert's prompt here; new sessions use it after saving",
                      "在这里改这位专家的正文, 保存后新开的会话生效",
                  )
                : bundled,
            text: def.overlay,
            tools: def.tools,
        });
    }
    return { layers };
}
