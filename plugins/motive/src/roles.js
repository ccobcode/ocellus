// 角色清单装配: 基于团队模板将职能基础提示词 (prompts/) 与专家叠加正文拼装为 Role (overwrite 时整段替换);
// 工具集按模板声明的 tools (未声明时取职能默认工具列表) 展开为完整工具名与契约重写交给宿主. 宿主加 motive: / motive__ 前缀.
import fs from "node:fs";
import path from "node:path";
import { RESIDENT, FUNCTION_ICONS, pluginRoot, registry, verifyContractSchema } from "./templates.js";

export const PLUGIN = "motive";
export const roleName = (role) => `${PLUGIN}:${role}`;
const tool = (name) => `${PLUGIN}__${name}`;
export const readPrompt = (name) => fs.readFileSync(path.join(pluginRoot(), "prompts", name), "utf8").trim();
const residentContract = (def) => def.lifecycle === RESIDENT && def.slot !== "planner";
/** 返回角色职能层内置提示词文件名 (overwrite 为真时为空, 常驻非 planner 追加 resident.md). */
export const motivePrompts = (def) =>
    def.overwrite ? [] : residentContract(def) ? [...def.prompts, "resident.md"] : def.prompts;

/** 各槽位单轮超时秒数. */
const ROUND_TIMEOUT = { planner: 3600, recon: 5400, executor: 5400, reviewer: 1200, curator: 1800, writer: 1200 };

/** 将角色内联工具契约转为宿主格式 [{name, description, params}], 校验工具归属与参数路径. */
function resolveContracts(def, tools) {
    const entries = Object.entries(def.toolContracts ?? {});
    if (!entries.length) return undefined;
    const out = [];
    const where = `template ${def.template} role ${def.name}`;
    for (const [name, spec] of entries) {
        const full = tool(name);
        if (!tools.includes(full))
            throw new Error(`${where}: overrides the contract of tool ${name}, which this role does not have`);
        verifyContractSchema(name, spec, where);
        const params = spec.params ?? {};
        const entry = { name: full, description: spec.description ?? "" };
        if (Object.keys(params).length) entry.params = { ...params };
        if (entry.description || entry.params) out.push(entry);
    }
    return out.length ? out : undefined;
}

export function checkToolContracts(templateRoles) {
    for (const def of templateRoles)
        if (def.toolContracts && Object.keys(def.toolContracts).length) resolveContracts(def, def.expandedTools);
}

function buildRole(def) {
    // 职能层在前, 专家领域层在后 (与 team.js roleLayers 分层顺序一致).
    const parts = [...motivePrompts(def).map(readPrompt), def.overlay];
    const tools = [...def.expandedTools];
    const toolContracts = resolveContracts(def, tools);
    return {
        name: def.name,
        icon: FUNCTION_ICONS[def.slot],
        description: def.description,
        prompt: parts.filter(Boolean).join("\n\n"),
        tools,
        ...(toolContracts ? { toolContracts } : {}),
        ...(def.skills?.length ? { skills: def.skills } : {}),
        maxTurns: -1,
        roundTimeout: ROUND_TIMEOUT[def.slot],
    };
}

export const rolesFrom = (reg) => reg.roles().map(buildRole);
export function roles() {
    return rolesFrom(registry());
}
