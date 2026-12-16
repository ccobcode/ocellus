// 团队模板注册表: 加载内置 templates/ 与用户目录 <OCELLUS_PLUGIN_DATA_DIR>/templates/, 映射六种职能基础提示词与全局唯一角色名.
import fs from "node:fs";
import path from "node:path";
import { Document, Scalar, parse } from "yaml";
import { PLANNER_TEXT_KINDS, checkPlannerText } from "./planner-texts.js";
import { RECORD_TYPES } from "./record-query.js";
import { EN, ZH, both, textIn } from "./i18n.js";

let schemasByName = new Map();
export function setToolSchemas(tools) {
    schemasByName = new Map(tools.map((tool) => [tool.name, { description: tool.description, schema: tool.schema }]));
}
export const toolSchema = (name) => schemasByName.get(name);
export const hasToolSchemas = () => schemasByName.size > 0;

/** 六种职能槽位 (除 OPTIONAL_SLOTS 外每个模板至少配置一位). */
export const SLOTS = ["planner", "recon", "executor", "reviewer", "curator", "writer"];
export const OPTIONAL_SLOTS = ["recon", "curator", "writer"];
/** 执行类职能: 共用执行提交契约与工具集, 仅基础提示词不同. */
export const EXECUTING = ["recon", "executor"];
/** 各职能基础提示词 (位于插件根 prompts/, 角色领域叠加拼在其后). */
export const FUNCTION_PROMPTS = {
    planner: ["planner.md"],
    recon: ["recon.md", "execution-contract.md"],
    executor: ["assignee.md", "execution-contract.md"],
    reviewer: ["reviewer.md"],
    curator: ["curator.md"],
    writer: ["writer.md"],
};
export const FUNCTION_HINTS = {
    planner: both("Planning", "规划"),
    recon: both("Recon", "侦察"),
    executor: both("Execution", "执行"),
    reviewer: both("Review", "审查"),
    curator: both("Consolidation", "整合"),
    writer: both("Writing", "成稿"),
};
/** 职能图标键 (对应插件前端 web/motive/index.jsx 导出的 icons 表, 宿主原样透传). */
export const FUNCTION_ICONS = {
    planner: "brain-circuit",
    recon: "telescope",
    executor: "hammer",
    reviewer: "shield-check",
    curator: "combine",
    writer: "file-pen",
};
export const TEMPLATE_FILE = "template.yaml";
export const TEMPLATE_KEYS = new Set(["label", "description", "roles", "planner"]);
export const ROLE_KEYS = new Set(["name", "function", "description", "lifecycle", "tools", "overwrite", "skills"]);
/** 模板 ID 与角色名格式 (角色名兼作叠加文件名, 宿主附加 motive: 前缀). */
export const NAME = /^[a-z][a-z0-9-]*$/;
/** Skill 名称与目录名规则 (与宿主一致, 至多 64 字符). */
const SKILL_NAME = /^(?=.{1,64}$)[a-z0-9]+(-[a-z0-9]+)*$/;
export const DEFAULT_TEMPLATE = "cyber-proactive";
export const RESIDENT = "resident";
export const ONESHOT = "oneshot";

export const pluginRoot = () => process.env.OCELLUS_PLUGIN_ROOT || process.cwd();
const str = (value) => String(value ?? "").trim();

/** 未在当前注册表中的角色槽位兜底 (同名槽位照认, 其余归 executor). */
const fallbackSlot = (role) => (SLOTS.includes(role) ? role : "executor");
const dedup = (items) => [...new Set(items)];
const SESSION_TOOLS = ["SendMessage", "SessionList", "SessionTrace"];
const FILE_TOOLS = ["Read", "Glob", "Grep", "Write", "Edit"];
export const PLANNER_OCELLUS_TOOLS = [
    "ocellus__organization_get",
    "ocellus__host_list",
    "ocellus__asset_search",
    "ocellus__host_get",
    "ocellus__graph_get",
    "ocellus__survey_list",
    "ocellus__survey_get",
    "ocellus__asset_get",
    "ocellus__host_register",
    "ocellus__path_search",
    "ocellus__path_get",
    "ocellus__resource_search",
    "ocellus__resource_get",
    "ocellus__finding_search",
    "ocellus__finding_get",
    "ocellus__fingerprint_search",
    "ocellus__fingerprint_intake_upsert",
    "ocellus__expkit_search",
    "ocellus__expkit_get",
    "ocellus__expkit_intake_create",
    "ocellus__browser_list",
    "ocellus__bridge_list",
    "ocellus__bridge_get",
];
export const EXECUTION_OCELLUS_TOOLS = [
    "ocellus__organization_get",
    "ocellus__host_list",
    "ocellus__asset_search",
    "ocellus__host_get",
    "ocellus__graph_get",
    "ocellus__survey_list",
    "ocellus__survey_get",
    "ocellus__asset_get",
    "ocellus__host_register",
    "ocellus__asset_upsert",
    "ocellus__path_search",
    "ocellus__path_get",
    "ocellus__path_upsert",
    "ocellus__resource_search",
    "ocellus__resource_get",
    "ocellus__resource_upsert",
    "ocellus__resource_update",
    "ocellus__finding_search",
    "ocellus__finding_get",
    "ocellus__finding_create",
    "ocellus__fingerprint_search",
    "ocellus__expkit_search",
    "ocellus__expkit_get",
    "ocellus__expkit_run",
    "ocellus__browser_open",
    "ocellus__browser_list",
    "ocellus__browser_hibernate",
    "ocellus__browser_close",
    "ocellus__browser_eval",
    "ocellus__browser_export",
    "ocellus__bridge_list",
    "ocellus__bridge_get",
    "ocellus__bridge_create",
    "ocellus__bridge_delete",
    "ocellus__bridge_test",
    "ocellus__resource_route_set",
];
export const READONLY_OCELLUS_TOOLS = [
    "ocellus__organization_get",
    "ocellus__host_list",
    "ocellus__asset_search",
    "ocellus__host_get",
    "ocellus__graph_get",
    "ocellus__survey_list",
    "ocellus__survey_get",
    "ocellus__asset_get",
    "ocellus__path_search",
    "ocellus__path_get",
    "ocellus__resource_search",
    "ocellus__resource_get",
    "ocellus__finding_search",
    "ocellus__finding_get",
    "ocellus__fingerprint_search",
    "ocellus__expkit_search",
    "ocellus__expkit_get",
    "ocellus__browser_list",
    "ocellus__bridge_list",
    "ocellus__bridge_get",
];
const COMMON_MOTIVE_TOOLS = dedup([
    "goal_list",
    "graph_chain",
    "node_get",
    "digest_get",
    "event_list",
    ...RECORD_TYPES.flatMap((type) => [`${type}_search`, `${type}_get`]),
]);
const EXECUTION_MOTIVE_TOOLS = dedup([
    "task_finish",
    "asset_link",
    "knowledge_create",
    "knowledge_supersede",
    "knowledge_invalidate",
    "log_create",
    ...COMMON_MOTIVE_TOOLS,
]);
/** 各职能允许的 Motive 工具短名集合 (模板中 motive.* 按角色职能展开为此表). */
export const SLOT_MOTIVE_TOOLS = {
    planner: dedup([
        "goal_create",
        "goal_finish",
        "asset_link",
        "hypothesis_create",
        "task_create",
        "task_hands",
        "task_retry",
        "task_withdraw",
        ...COMMON_MOTIVE_TOOLS,
    ]),
    recon: EXECUTION_MOTIVE_TOOLS,
    executor: EXECUTION_MOTIVE_TOOLS,
    reviewer: dedup(["goal_review_submit", "asset_link", ...COMMON_MOTIVE_TOOLS]),
    curator: dedup(["knowledge_merge", "node_remove", "events_clear", ...COMMON_MOTIVE_TOOLS]),
    writer: COMMON_MOTIVE_TOOLS,
};
const SLOT_MOTIVE_SETS = Object.fromEntries(
    Object.entries(SLOT_MOTIVE_TOOLS).map(([slot, list]) => [slot, new Set(list)]),
);
export const ALL_MOTIVE_TOOLS = new Set(Object.values(SLOT_MOTIVE_TOOLS).flat());
export const WRITER_OCELLUS_TOOLS = [...READONLY_OCELLUS_TOOLS, "ocellus__finding_update"];
export const FUNCTION_DEFAULT_TOOLS = {
    planner: [...SESSION_TOOLS, "AskUserQuestion", "motive.*", ...PLANNER_OCELLUS_TOOLS],
    recon: [...FILE_TOOLS, "Bash", ...SESSION_TOOLS, "motive.*", ...EXECUTION_OCELLUS_TOOLS],
    executor: [...FILE_TOOLS, "Bash", ...SESSION_TOOLS, "motive.*", ...EXECUTION_OCELLUS_TOOLS],
    reviewer: [...SESSION_TOOLS, "motive.*", ...READONLY_OCELLUS_TOOLS],
    curator: [...SESSION_TOOLS, "motive.*", ...READONLY_OCELLUS_TOOLS],
    writer: ["Read", "Glob", "Grep", ...SESSION_TOOLS, "motive.*", ...WRITER_OCELLUS_TOOLS],
};
/** 各职能展开后必备的交卷工具完整名. */
export const SLOT_REQUIRED_TOOLS = {
    planner: ["motive__task_create"],
    recon: ["motive__task_finish"],
    executor: ["motive__task_finish"],
    reviewer: ["motive__goal_review_submit"],
    curator: [],
    writer: ["ocellus__finding_update"],
};

const GROUP_MCP_SERVER = /^mcp\.([A-Za-z0-9_-]{1,32})\.\*$/;
const GROUP_PLUGIN = /^([a-z][a-z0-9-]*)\.\*$/;
const HOST_TOOL = /^[A-Z][A-Za-z]*$/;
const SESSION_SPAWN_SCOPED = /^SessionSpawn\(([^()]*)\)$/;
const MOTIVE_SHORT = /^[a-z][a-z0-9_]*$/;
const PLUGIN_FULL = /^([a-z][a-z0-9-]*)__([a-z][a-z0-9_]*)$/;
const MCP_FULL = /^mcp__[A-Za-z0-9_-]{1,32}__[A-Za-z0-9_-]+$/;
const CONTRACT_KEYS = new Set(["description", "params"]);

/** 提取本插件 Motive 工具短名 (兼容短名与 motive__ 前缀), 其余返回 null. */
export function motiveToolShort(ref) {
    const s = str(ref);
    if (!s) return null;
    if (s.startsWith("motive__")) return s.slice("motive__".length);
    if (s.includes("__")) return null;
    return MOTIVE_SHORT.test(s) ? s : null;
}

/** 按点分路径在 JSON Schema 中定位参数节点 (遇数组沿 items 下钻). */
export function paramNode(schema, paramPath) {
    let node = schema;
    for (const seg of paramPath.split(".")) {
        while (node && node.type === "array" && node.items) node = node.items;
        if (!node || !node.properties || !node.properties[seg]) return null;
        node = node.properties[seg];
    }
    return node;
}

function isValidGroup(ref) {
    return (
        ref === "ocellus.*" ||
        ref === "motive.*" ||
        ref === "mcp.*" ||
        GROUP_MCP_SERVER.test(ref) ||
        GROUP_PLUGIN.test(ref)
    );
}

function parseContractSpec(spec, where) {
    if (!isMap(spec)) throw new Error(`${where} must be an object`);
    rejectUnknown(spec, CONTRACT_KEYS, where);
    const entry = {};
    if (spec.description !== undefined && spec.description !== null) {
        if (typeof spec.description !== "string") throw new Error(`${where}.description must be a string`);
        const d = spec.description.trim();
        if (d) entry.description = d;
    }
    if (spec.params !== undefined && spec.params !== null) {
        if (!isMap(spec.params)) throw new Error(`${where}.params must be an object of parameter path → description`);
        const params = {};
        for (const [param, desc] of Object.entries(spec.params)) {
            const p = str(param);
            if (!p) throw new Error(`${where}.params has an empty parameter path`);
            if (typeof desc !== "string") throw new Error(`${where}.params.${p} must be a string`);
            const d = desc.trim();
            if (d) params[p] = d;
        }
        if (Object.keys(params).length) entry.params = params;
    }
    return entry;
}

/** 工具 schema 已载入时校验契约参数路径存在性. */
export function verifyContractSchema(short, spec, where) {
    if (!hasToolSchemas()) return;
    const base = toolSchema(short);
    if (!base) throw new Error(`${where}: there is no tool ${short}`);
    for (const p of Object.keys(spec.params ?? {}))
        if (!paramNode(base.schema, p)) throw new Error(`${where}: tool ${short} has no parameter ${p}`);
}

/** 解析并校验角色 tools (省略时取职能默认): 展开工具组, 校验槽位权限, 契约覆盖与必备交卷工具. */
function parseRoleTools(role, name, slot, templateID) {
    const hasExplicit = role.tools !== undefined && role.tools !== null;
    if (hasExplicit && (!Array.isArray(role.tools) || !role.tools.length))
        throw new Error(`role ${name}: tools must be a non-empty array`);
    const items = hasExplicit ? role.tools : FUNCTION_DEFAULT_TOOLS[slot];
    const allowedMotive = SLOT_MOTIVE_SETS[slot];
    const ids = [];
    const seenIDs = new Set();
    const rawTools = [];
    const toolContracts = {};
    const expanded = [];
    const seenExpanded = new Set();
    const pushExpanded = (fullName) => {
        if (!seenExpanded.has(fullName)) {
            seenExpanded.add(fullName);
            expanded.push(fullName);
        }
    };
    const pushID = (id) => {
        if (!seenIDs.has(id)) {
            seenIDs.add(id);
            ids.push(id);
        }
    };
    for (let index = 0; index < items.length; index++) {
        const item = items[index];
        if (typeof item === "string") {
            const ref = str(item);
            if (!ref) throw new Error(`role ${name}: tools item ${index + 1} must not be empty`);
            if (ref.endsWith(".*")) {
                if (!isValidGroup(ref)) throw new Error(`role ${name}: tools has an invalid tool group ${ref}`);
                pushID(ref);
                rawTools.push(ref);
                if (ref === "motive.*") {
                    for (const short of SLOT_MOTIVE_TOOLS[slot]) pushExpanded(`motive__${short}`);
                } else {
                    pushExpanded(ref);
                }
                continue;
            }
            const short = motiveToolShort(ref);
            if (short !== null) {
                if (!ALL_MOTIVE_TOOLS.has(short))
                    throw new Error(`role ${name}: tools references the unknown tool ${ref}`);
                if (!allowedMotive.has(short))
                    throw new Error(`role ${name} (function ${slot}): tools cannot use the tool ${short}`);
                pushID(ref);
                rawTools.push(ref);
                pushExpanded(`motive__${short}`);
                continue;
            }
            if (HOST_TOOL.test(ref) || SESSION_SPAWN_SCOPED.test(ref) || MCP_FULL.test(ref) || PLUGIN_FULL.test(ref)) {
                pushID(ref);
                rawTools.push(ref);
                pushExpanded(ref);
                continue;
            }
            throw new Error(`role ${name}: tools has an invalid tool name ${ref}`);
        }
        if (isMap(item)) {
            const keys = Object.keys(item);
            if (keys.length !== 1)
                throw new Error(
                    `role ${name}: tools item ${index + 1} is an object, so it must hold exactly one tool name`,
                );
            const rawKey = str(keys[0]);
            if (!rawKey) throw new Error(`role ${name}: tools item ${index + 1} has an empty tool name`);
            if (rawKey.endsWith(".*"))
                throw new Error(`role ${name}: tools cannot override the contract of the tool group ${rawKey}`);
            const short = motiveToolShort(rawKey);
            if (short === null)
                throw new Error(
                    `role ${name}: tools contract overrides only support Motive's own tools, not ${rawKey}`,
                );
            if (!ALL_MOTIVE_TOOLS.has(short))
                throw new Error(`role ${name}: tools references the unknown tool ${rawKey}`);
            if (!allowedMotive.has(short))
                throw new Error(`role ${name} (function ${slot}): tools cannot use the tool ${short}`);
            const contract = parseContractSpec(item[keys[0]], `role ${name} tools.${rawKey}`);
            verifyContractSchema(short, contract, `template ${templateID} role ${name}`);
            pushID(rawKey);
            if (contract.description !== undefined || contract.params) {
                toolContracts[short] = contract;
                rawTools.push({ [rawKey]: contract });
            } else {
                rawTools.push(rawKey);
            }
            pushExpanded(`motive__${short}`);
            continue;
        }
        throw new Error(
            `role ${name}: tools item ${index + 1} must be a tool name string or a single-key contract object`,
        );
    }
    const missing = (SLOT_REQUIRED_TOOLS[slot] ?? []).filter((req) => !seenExpanded.has(req));
    if (missing.length)
        throw new Error(
            `role ${name} (function ${slot}): tools lacks the core submission tools: ${missing.join(", ")}`,
        );
    return {
        tools: ids,
        toolsExplicit: hasExplicit,
        rawTools: hasExplicit ? rawTools : null,
        expandedTools: expanded,
        toolContracts,
    };
}

/** 校验并规范化模板: planner 固定常驻, reviewer/curator/writer 固定一次性, 执行类默认一次性. */
export function validateTemplate(raw) {
    const id = str(raw?.id);
    if (!id) throw new Error("the template has no id");
    if (!NAME.test(id)) throw new Error(`template id ${id} may only use lowercase letters, digits and hyphens`);
    if (!Array.isArray(raw.roles) || !raw.roles.length) throw new Error(`template ${id} has no roles`);
    const names = new Set();
    const roles = raw.roles.map((role) => {
        const name = str(role?.name);
        if (!name) throw new Error(`template ${id} has a role without a name`);
        if (!NAME.test(name)) throw new Error(`role name ${name} may only use lowercase letters, digits and hyphens`);
        if (names.has(name)) throw new Error(`template ${id} repeats the role name ${name}`);
        names.add(name);
        const slot = str(role.function);
        if (!SLOTS.includes(slot))
            throw new Error(
                `role ${name}: function ${slot || "(missing)"} is invalid; it must be one of ${SLOTS.join("/")}`,
            );
        let lifecycle = role.lifecycle ? str(role.lifecycle) : null;
        if (lifecycle && ![RESIDENT, ONESHOT].includes(lifecycle))
            throw new Error(`role ${name}: lifecycle ${lifecycle} is invalid; it must be ${RESIDENT} or ${ONESHOT}`);
        if (slot === "reviewer" || slot === "curator" || slot === "writer") {
            if (lifecycle === RESIDENT)
                throw new Error(`role ${name} is a ${slot}, which is always ${ONESHOT} and cannot be ${RESIDENT}`);
            lifecycle = ONESHOT;
        }
        if (slot === "planner") lifecycle = RESIDENT;
        lifecycle ??= ONESHOT;
        const prompts = [...FUNCTION_PROMPTS[slot]];
        const overlay = str(role.overlay);
        const overwrite = role.overwrite ?? false;
        if (typeof overwrite !== "boolean") throw new Error(`role ${name}: overwrite must be a boolean`);
        if (overwrite && !overlay) throw new Error(`role ${name}: overwrite needs a prompt body`);
        const parsedTools = parseRoleTools(role, name, slot, id);
        return {
            template: id,
            name,
            slot,
            lifecycle,
            description: str(role.description),
            prompts,
            overlay,
            overwrite,
            skills: Array.isArray(role.skills) ? role.skills.map(String) : [],
            file: role.file ? String(role.file) : null,
            tools: parsedTools.tools,
            toolsExplicit: parsedTools.toolsExplicit,
            rawTools: parsedTools.rawTools,
            expandedTools: parsedTools.expandedTools,
            toolContracts: parsedTools.toolContracts,
        };
    });
    for (const slot of SLOTS)
        if (!OPTIONAL_SLOTS.includes(slot) && !roles.some((role) => role.slot === slot))
            throw new Error(`template ${id} has no ${slot}: every required function needs at least one expert`);
    const dir = raw.dir ? path.resolve(String(raw.dir)) : null;
    const skills = Array.isArray(raw.skills) ? raw.skills.map(String) : [];
    // label/description 保留 zh-CN 文本供内部日志与模型起草使用, labels/descriptions 保留双语映射.
    const labels = localized(raw.labels ?? raw.label);
    const descriptions = localized(raw.descriptions ?? raw.description);
    return {
        id,
        label: textIn(labels, ZH) || id,
        labels: both(labels[EN] || labels[ZH] || id, labels[ZH] || labels[EN] || id),
        description: textIn(descriptions, ZH),
        descriptions,
        plannerTexts: plannerTextsOf(id, raw.plannerTexts),
        roles,
        dir,
        skills,
    };
}

function plannerTextsOf(id, raw) {
    const texts = {};
    for (const [kind, value] of Object.entries(raw ?? {})) {
        const text = String(value ?? "").trim();
        if (!text) continue;
        try {
            checkPlannerText(kind, text);
        } catch (error) {
            throw new Error(`template ${id}: ${error.message}`);
        }
        texts[kind] = text;
    }
    return texts;
}

/** 从原始模板列表构建注册表并强制角色名跨模板唯一. */
export function buildRegistry(list) {
    const templates = new Map();
    const roleSlot = new Map();
    const roleLifecycle = new Map();
    for (const raw of list) {
        const template = validateTemplate(raw);
        if (templates.has(template.id)) throw new Error(`template id ${template.id} is a duplicate`);
        for (const role of template.roles) {
            if (roleSlot.has(role.name))
                throw new Error(`role name ${role.name} appears in more than one template; role names must be unique`);
            roleSlot.set(role.name, role.slot);
            roleLifecycle.set(role.name, role.lifecycle);
        }
        templates.set(template.id, template);
    }
    if (!templates.size) throw new Error("no team templates are available");
    const defaultID = templates.has(DEFAULT_TEMPLATE) ? DEFAULT_TEMPLATE : [...templates.keys()][0];
    const of = (id) => templates.get(id) ?? templates.get(defaultID);
    return {
        templates,
        defaultID,
        has: (id) => templates.has(id),
        list: () => [...templates.values()],
        slotOf: (role) => (roleSlot.has(role) ? roleSlot.get(role) : fallbackSlot(role)),
        lifecycleOf: (role) => roleLifecycle.get(role) ?? ONESHOT,
        slotRole: (id, slot) => of(id).roles.find((role) => role.slot === slot)?.name ?? null,
        executingRoles: (id) =>
            of(id)
                .roles.filter((role) => EXECUTING.includes(role.slot))
                .map((role) => role.name),
        allExecutingRoles: () => [
            ...new Set(
                [...templates.values()]
                    .flatMap((t) => t.roles)
                    .filter((r) => EXECUTING.includes(r.slot))
                    .map((r) => r.name),
            ),
        ],
        roles: () => [...templates.values()].flatMap((template) => template.roles),
    };
}

const isMap = (value) => Boolean(value) && typeof value === "object" && !Array.isArray(value);

/** 归一化团名与说明: 内置模板可用 {en, zh-CN} 映射, 单个字符串双语共用原文. */
function localized(value) {
    if (isMap(value)) return both(str(value[EN]), str(value[ZH]));
    return both(str(value), str(value));
}

function parseMap(text, where) {
    let value;
    try {
        value = parse(text);
    } catch (error) {
        throw new Error(`${where} cannot be parsed: ${error.message}`);
    }
    if (!isMap(value)) throw new Error(`${where} must be a mapping`);
    return value;
}

function rejectUnknown(map, keys, where) {
    const unknown = Object.keys(map).filter((key) => !keys.has(key));
    if (unknown.length) throw new Error(`${where} has unknown keys: ${unknown.join(", ")}`);
}

/** 读取模板目录 <dir>/<id>/ (template.yaml, <role>.md 领域叠加与 skills/), 返回未校验原始对象. */
export function readTemplate(dir, id) {
    const home = path.join(dir, id);
    const where = `template ${id}/${TEMPLATE_FILE}`;
    const head = parseMap(fs.readFileSync(path.join(home, TEMPLATE_FILE), "utf8"), where);
    rejectUnknown(head, TEMPLATE_KEYS, where);
    for (const key of ["label", "description"])
        if (isMap(head[key])) rejectUnknown(head[key], new Set([EN, ZH]), `${where}: ${key}`);
    const planner = head.planner ?? {};
    if (!isMap(planner)) throw new Error(`${where}: planner must be a mapping of kind: text`);
    rejectUnknown(planner, new Set(Object.keys(PLANNER_TEXT_KINDS)), `${where}: planner`);
    if (!Array.isArray(head.roles) || !head.roles.length) throw new Error(`${where} lists no roles`);
    const roles = head.roles.map((role, index) => {
        if (!isMap(role)) throw new Error(`${where}: roles item ${index + 1} must be a mapping (name, function, ...)`);
        const name = str(role.name);
        rejectUnknown(role, ROLE_KEYS, `${where}: expert ${name || `#${index + 1}`}`);
        if (!NAME.test(name))
            throw new Error(`role name ${name || "(missing)"} may only use lowercase letters, digits and hyphens`);
        const file = path.join(home, `${name}.md`);
        const found = fs.existsSync(file);
        return { ...role, name, overlay: found ? fs.readFileSync(file, "utf8").trim() : "", file: found ? file : null };
    });
    return {
        id,
        label: head.label,
        description: head.description,
        plannerTexts: Object.fromEntries(Object.entries(planner).map(([kind, text]) => [kind, String(text ?? "")])),
        roles,
        dir: home,
        skills: templateSkills(home),
    };
}

/** 序列化 template.yaml: 仅写非默认生命周期 (非 planner 的 resident), planner 正文用字面块 (|), 纯字符串 tools 用行内列表. */
export function templateYaml(raw) {
    const head = { label: str(raw.label) };
    if (str(raw.description)) head.description = str(raw.description);
    head.roles = raw.roles.map((role) => {
        const item = { name: role.name, function: role.function };
        if (str(role.description)) item.description = str(role.description);
        if (role.lifecycle === RESIDENT && role.function !== "planner") item.lifecycle = RESIDENT;
        if (role.overwrite) item.overwrite = true;
        if (role.skills?.length) item.skills = role.skills.map(str);
        if (Array.isArray(role.tools) && role.tools.length) {
            item.tools = role.tools.map((entry) => (typeof entry === "string" ? str(entry) : entry));
        }
        return item;
    });
    // 末尾补换行生成字面块 (|), 读回时经 trim 还原.
    const planner = {};
    for (const kind of Object.keys(PLANNER_TEXT_KINDS))
        if (str(raw.plannerTexts?.[kind])) planner[kind] = `${str(raw.plannerTexts[kind])}\n`;
    if (Object.keys(planner).length) head.planner = planner;
    const doc = new Document(head);
    for (let i = 0; i < raw.roles.length; i++) {
        const list = raw.roles[i].tools;
        const node = doc.get("roles").items[i]?.get("tools", true);
        if (node && Array.isArray(list) && list.every((entry) => typeof entry === "string")) node.flow = true;
    }
    const texts = (doc.get("planner")?.items ?? []).map((pair) => pair.value);
    for (const node of texts) if (node) node.type = Scalar.BLOCK_LITERAL;
    return doc.toString({ indent: 4, lineWidth: 0, flowCollectionPadding: false });
}

const pad = (n) => String(n).padStart(2, "0");
/** 回收目录时间戳 (本地时间 YYYYMMDD-HHMMSS, 与宿主 trash/<时间> 对齐). */
export const trashTime = (date) =>
    `${date.getFullYear()}${pad(date.getMonth() + 1)}${pad(date.getDate())}-${pad(date.getHours())}${pad(date.getMinutes())}${pad(date.getSeconds())}`;
export function freePath(base) {
    let to = base;
    for (let n = 2; fs.existsSync(to); n++) to = `${base}-${n}`;
    return to;
}
/** 经同目录临时文件原子覆写目标文件. */
export function writeFileAtomic(file, content) {
    const temp = `${file}.tmp-${process.pid}-${Date.now()}`;
    fs.writeFileSync(temp, content, { mode: 0o600 });
    fs.renameSync(temp, file);
}

/** 扫描模板 skills/ 下名称合规且含常规文件 SKILL.md 的子目录 (排除符号链接). */
function templateSkills(home) {
    const dir = path.join(home, "skills");
    if (!fs.statSync(dir, { throwIfNoEntry: false })?.isDirectory()) return [];
    return fs
        .readdirSync(dir, { withFileTypes: true })
        .filter(
            (entry) =>
                entry.isDirectory() &&
                SKILL_NAME.test(entry.name) &&
                fs.lstatSync(path.join(dir, entry.name, "SKILL.md"), { throwIfNoEntry: false })?.isFile(),
        )
        .map((entry) => entry.name)
        .sort();
}

const templateIDs = (dir) =>
    dir && fs.existsSync(dir)
        ? fs
              .readdirSync(dir)
              .filter((id) => fs.existsSync(path.join(dir, id, TEMPLATE_FILE)))
              .sort()
        : [];

export const userTemplatesDir = () =>
    process.env.OCELLUS_PLUGIN_DATA_DIR ? path.join(process.env.OCELLUS_PLUGIN_DATA_DIR, "templates") : null;
export const builtinTemplatesDir = () => path.join(pluginRoot(), "templates");

/** 加载内置与用户模板构建注册表 (默认模板居首): 内置错误直接抛错, 用户模板出错或冲突则记 WARN 跳过. */
export function loadTemplates({ builtin = builtinTemplatesDir(), user = userTemplatesDir() } = {}) {
    const list = templateIDs(builtin).map((id) => readTemplate(builtin, id));
    if (!list.length) throw new Error(`no templates found under the plugin's templates/ (${builtin})`);
    const ids = new Set(list.map((template) => template.id));
    const names = new Set(list.flatMap((template) => validateTemplate(template).roles.map((role) => role.name)));
    for (const id of templateIDs(user)) {
        try {
            const raw = readTemplate(user, id);
            const template = validateTemplate(raw);
            if (ids.has(id)) throw new Error(`template id ${id} already exists`);
            const taken = template.roles.find((role) => names.has(role.name));
            if (taken) throw new Error(`role name ${taken.name} is already used by another template`);
            list.push(raw);
            ids.add(id);
            for (const role of template.roles) names.add(role.name);
        } catch (error) {
            console.error(
                `[WARN] skipped team template ${id} in the runtime directory (${path.join(user, id)}): ${error.message}`,
            );
        }
    }
    list.sort((a, b) => (a.id === DEFAULT_TEMPLATE ? -1 : b.id === DEFAULT_TEMPLATE ? 1 : a.id.localeCompare(b.id)));
    return buildRegistry(list);
}

let LIVE = null;
export function registry() {
    return (LIVE ??= loadTemplates());
}
export function reloadTemplates() {
    LIVE = loadTemplates();
    return LIVE;
}
/** 角色名跨模板唯一, 可直接全局解析槽位, 执行属性与生命周期. */
export const slotOf = (role) => registry().slotOf(role);
export const executes = (role) => EXECUTING.includes(slotOf(role));
export const isResident = (role) => registry().lifecycleOf(role) === RESIDENT;
