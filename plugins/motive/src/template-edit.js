// 用户工作团队模板编辑 (team.template.*): 读取, 保存, 复制与移入回收目录; 内置模板只读, 变更后重建注册表并回传 manifest_changed: true.
import fs from "node:fs";
import path from "node:path";
import pg from "pg";
import { types } from "./db.js";
import { PLANNER_TEXT_DEFAULTS, PLANNER_TEXT_KINDS } from "./planner-texts.js";
import { PLUGIN, roleName, checkToolContracts } from "./roles.js";
import { hasToolSchemas } from "./templates.js";
import {
    FUNCTION_HINTS,
    NAME,
    ONESHOT,
    OPTIONAL_SLOTS,
    RESIDENT,
    SLOTS,
    TEMPLATE_FILE,
    builtinTemplatesDir,
    freePath,
    motiveToolShort,
    readTemplate,
    registry,
    reloadTemplates,
    templateYaml,
    trashTime,
    userTemplatesDir,
    validateTemplate,
    writeFileAtomic,
} from "./templates.js";
import { both, textIn } from "./i18n.js";

const str = (value) => String(value ?? "").trim();
const say = (locale, en, zh) => textIn(both(en, zh), locale);

export const editableFunctions = (locale) =>
    SLOTS.map((id) => ({
        id,
        label: id,
        hint: textIn(FUNCTION_HINTS[id], locale),
        required: !OPTIONAL_SLOTS.includes(id),
    }));

const dataDir = () => process.env.OCELLUS_PLUGIN_DATA_DIR || "";
const isBuiltin = (template) => Boolean(template?.dir) && path.dirname(template.dir) === builtinTemplatesDir();

/** 经独立连接查询各工作空间显式选用的模板 (templateID -> workspaceID[]); 未显式配置者走只读默认模板. */
export async function templatesInUse(url = process.env.OCELLUS_PLUGIN_DATABASE_URL || "") {
    const used = new Map();
    if (!url) return used;
    const client = new pg.Client({ connectionString: url, types });
    await client.connect();
    try {
        const { rows } = await client.query(
            "SELECT value,workspace_id FROM workspace_config WHERE key='template' AND value!='' ORDER BY workspace_id",
        );
        for (const row of rows) used.set(row.value, [...(used.get(row.value) ?? []), row.workspace_id]);
    } finally {
        await client.end();
    }
    return used;
}

export const templateSource = (template) => (isBuiltin(template) ? "builtin" : "user");
async function editableView(template, locale) {
    return {
        id: template.id,
        label: textIn(template.labels, locale) || template.label,
        description: textIn(template.descriptions, locale),
        planner_texts: plannerTextsView(template.plannerTexts),
        source: templateSource(template),
        used_by: (await templatesInUse()).get(template.id) ?? [],
        skills: template.skills ?? [],
        roles: template.roles.map((role) => ({
            name: roleName(role.name),
            function: role.slot,
            description: role.description,
            lifecycle: role.lifecycle,
            tools: role.tools,
            overwrite: role.overwrite,
            prompt: role.overlay,
        })),
    };
}

const plannerTextsView = (texts = {}) =>
    Object.entries(PLANNER_TEXT_KINDS).map(([kind, spec]) => ({
        kind,
        hint: spec.hint,
        text: texts[kind] ?? "",
        default: PLANNER_TEXT_DEFAULTS[kind],
        placeholders: spec.placeholders,
        required: spec.required,
    }));

const noTeam = (id, locale) => notFound(say(locale, `There is no team named ${id}`, `没有名为 ${id} 的工作团队`));
const readOnly = (id, locale) =>
    fail(
        409,
        say(
            locale,
            `Team ${id} ships with the plugin and is read-only; copy it to make changes`,
            `工作团队 ${id} 随插件发布, 只读; 要改就先复制一份`,
        ),
    );
const findTemplate = (id, locale) => {
    const template = registry().templates.get(str(id));
    if (!template) throw noTeam(str(id), locale);
    return template;
};
function fail(code, message) {
    const error = new Error(message);
    error.code = code;
    return error;
}
const notFound = (message) => fail(404, message);

/** 将文件或目录移入 <数据目录>/trash/<时间>/templates/ 回收 (重名自动追加序号). */
function toTrash(from, relative) {
    const to = freePath(path.join(dataDir(), "trash", trashTime(new Date()), "templates", relative));
    fs.mkdirSync(path.dirname(to), { recursive: true, mode: 0o700 });
    fs.renameSync(from, to);
    return to;
}

// ---- 校验 ----

const LIFECYCLES = [RESIDENT, ONESHOT];

const shortName = (value) => str(value).replace(new RegExp(`^${PLUGIN}:`), "");
/** 由团名派生唯一模板 ID (提取 ASCII 字母数字, 空则回退 team, 重名递增序号). */
export function freshID(label, base = "") {
    const slug =
        base ||
        str(label)
            .toLowerCase()
            .replace(/[^a-z0-9]+/g, "-")
            .replace(/^-+|-+$/g, "")
            .replace(/^[^a-z]+/, "");
    const stem = NAME.test(slug) ? slug.slice(0, 40).replace(/-+$/, "") : "team";
    const taken = (id) => registry().templates.has(id) || fs.existsSync(path.join(userTemplatesDir() ?? "", id));
    let id = stem;
    for (let n = 2; taken(id); n++) id = `${stem}-${n}`;
    return id;
}

function normalize(input, locale) {
    if (!input || typeof input !== "object") throw new Error(say(locale, "template is missing", "缺少 template"));
    const id = str(input.id);
    if (!NAME.test(id))
        throw new Error(
            say(
                locale,
                `Team id ${id || "(empty)"} must start with a lowercase letter and contain only lowercase letters, digits and hyphens`,
                `工作团队 id ${id || "(空)"} 只能用小写字母开头, 只含小写字母, 数字与连字符`,
            ),
        );
    const label = str(input.label);
    if (!label) throw new Error(say(locale, "The team name must not be empty", "团名不能为空"));
    if (!Array.isArray(input.roles) || !input.roles.length)
        throw new Error(say(locale, "A team needs at least one expert", "工作团队至少要有一位专家"));
    const roles = input.roles.map((role, index) => {
        const name = shortName(role?.name);
        const at = say(
            locale,
            `Expert ${index + 1}${name ? ` (${name})` : ""}`,
            `第 ${index + 1} 位专家${name ? ` ${name}` : ""}`,
        );
        if (!NAME.test(name))
            throw new Error(
                say(
                    locale,
                    `${at}: the name must start with a lowercase letter and contain only lowercase letters, digits and hyphens`,
                    `${at} 的名字只能用小写字母开头, 只含小写字母, 数字与连字符`,
                ),
            );
        const fn = str(role.function);
        const lifecycle = str(role.lifecycle);
        if (lifecycle && !LIFECYCLES.includes(lifecycle))
            throw new Error(
                say(
                    locale,
                    `${at}: the lifecycle must be ${RESIDENT} or ${ONESHOT}`,
                    `${at} 的生命周期只能是 ${RESIDENT} 或 ${ONESHOT}`,
                ),
            );
        let tools;
        if (role.tools !== undefined && role.tools !== null) {
            if (!Array.isArray(role.tools))
                throw new Error(say(locale, `${at}: tools must be a list`, `${at} 的 tools 要是列表`));
            tools = role.tools
                .map((item) => (typeof item === "string" ? str(item) : item))
                .filter((item) => item !== "");
        }
        return {
            name,
            function: fn || null,
            description: str(role.description),
            lifecycle: lifecycle || null,
            ...(tools !== undefined ? { tools } : {}),
            ...(Array.isArray(role.skills) ? { skills: role.skills.map(str).filter(Boolean) } : {}),
            overwrite: role.overwrite ?? false,
            overlay: String(role.prompt ?? role.overlay ?? "").trim(),
        };
    });
    return {
        id,
        label,
        description: str(input.description),
        plannerTexts: plannerTextsInput(input.planner_texts, locale),
        roles,
    };
}

function plannerTextsInput(value, locale) {
    if (value === undefined || value === null) return {};
    if (!Array.isArray(value)) throw new Error(say(locale, "planner_texts must be a list", "planner_texts 要是列表"));
    return Object.fromEntries(
        value.map((item) => [str(item?.kind), str(item?.text)]).filter(([kind, text]) => kind && text),
    );
}

function oneLine(value, message) {
    if (/[\r\n]/.test(String(value ?? ""))) throw new Error(message);
}

/** 保存前校验: 模板规范, 角色跨模板唯一, 标题/说明单行及工具契约兼容性. */
function check(raw, locale) {
    const template = validateTemplate(raw);
    const taken = new Map();
    for (const other of registry().list())
        if (other.id !== raw.id) for (const role of other.roles) taken.set(role.name, other.id);
    for (const role of template.roles) {
        const owner = taken.get(role.name);
        if (owner)
            throw new Error(
                say(
                    locale,
                    `The expert name ${role.name} is already used in team ${owner}; expert names must be unique across all teams`,
                    `专家名 ${role.name} 已在工作团队 ${owner} 里用了, 专家名在所有工作团队里要唯一`,
                ),
            );
    }
    oneLine(raw.label, say(locale, "The team name must be a single line", "团名只能写一行"));
    oneLine(raw.description, say(locale, "The team description must be a single line", "团的说明只能写一行"));
    for (const role of raw.roles)
        oneLine(
            role.description,
            say(
                locale,
                `The description of expert ${role.name} must be a single line`,
                `专家 ${role.name} 的说明只能写一行`,
            ),
        );
    if (hasToolSchemas()) checkToolContracts(template.roles);
    return template;
}

/** 原子写入用户模板 (先写 <role>.md 后写 template.yaml, 多余 .md 移入回收目录, 保留 skills/) 并回读校验. */
function writeTemplate(raw) {
    const home = path.join(userTemplatesDir(), raw.id);
    fs.mkdirSync(home, { recursive: true, mode: 0o700 });
    const keep = new Set();
    for (const role of raw.roles) {
        const body = str(role.overlay);
        if (!body) continue;
        writeFileAtomic(path.join(home, `${role.name}.md`), `${body}\n`);
        keep.add(`${role.name}.md`);
    }
    writeFileAtomic(path.join(home, TEMPLATE_FILE), templateYaml(raw));
    for (const name of fs.readdirSync(home))
        if (name.endsWith(".md") && !keep.has(name)) toTrash(path.join(home, name), path.join(raw.id, name));
    validateTemplate(readTemplate(userTemplatesDir(), raw.id));
}

/** 界面省略的专家字段沿用已有值; 字符串形式的 tools 自动还原原模板中的契约重写对象. */
const KEPT_KEYS = ["lifecycle", "overwrite", "skills"];
function keepUnsent(raw, input, existing) {
    const before = new Map(existing.roles.map((role) => [role.name, role]));
    raw.roles.forEach((role, index) => {
        const sent = input.roles[index] ?? {};
        const old = before.get(role.name);
        if (!old) return;
        for (const key of KEPT_KEYS) if (!(key in sent) && old[key] !== undefined) role[key] = old[key];
        if (!("tools" in sent)) {
            if (old.toolsExplicit && old.rawTools) role.tools = structuredClone(old.rawTools);
            return;
        }
        if (Array.isArray(role.tools) && old.toolContracts && Object.keys(old.toolContracts).length) {
            role.tools = role.tools.map((entry) => {
                if (typeof entry !== "string") return entry;
                const short = motiveToolShort(entry);
                if (short && old.toolContracts[short]) return { [entry]: structuredClone(old.toolContracts[short]) };
                return entry;
            });
        }
    });
}

function requireUserDir(locale) {
    if (!userTemplatesDir())
        throw new Error(
            say(
                locale,
                "The host provided no plugin data directory, so teams cannot be saved",
                "宿主没有提供插件数据目录, 不能保存工作团队",
            ),
        );
}

// ---- 宿主的 team.template.* ----

export async function getTemplate({ template, locale } = {}) {
    return {
        template: await editableView(findTemplate(template, locale), locale),
        functions: editableFunctions(locale),
    };
}

/** 保存或新建用户模板 (内置模板先于形状校验直接回 409), 写盘后重建注册表并置 manifest_changed. */
export async function saveTemplate({ template, create = false, locale } = {}) {
    requireUserDir(locale);
    const target = registry().templates.get(str(template?.id));
    if (!create && target && isBuiltin(target)) throw readOnly(target.id, locale);
    let raw;
    try {
        raw = normalize(
            create && !str(template?.id) ? { ...template, id: freshID(template?.label) } : template,
            locale,
        );
    } catch (error) {
        throw fail(400, error.message);
    }
    const existing = registry().templates.get(raw.id);
    if (create && (existing || fs.existsSync(path.join(userTemplatesDir(), raw.id))))
        throw fail(
            409,
            say(locale, `Team ${raw.id} already exists; choose another id`, `工作团队 ${raw.id} 已经有了, 换一个 id`),
        );
    if (!create && !existing) throw noTeam(raw.id, locale);
    if (existing) {
        keepUnsent(raw, template, existing);
        if (!("planner_texts" in template)) raw.plannerTexts = existing.plannerTexts;
    }
    if (existing && isBuiltin(existing)) throw readOnly(raw.id, locale);
    try {
        check(raw, locale);
    } catch (error) {
        throw fail(400, error.message);
    }
    writeTemplate(raw);
    reloadTemplates();
    return { ...(await getTemplate({ template: raw.id, locale })), manifest_changed: true };
}

/** 将未被引用的用户模板移入回收目录 (内置模板与仍有工作空间使用的模板回 409). */
export async function deleteTemplate({ template, locale } = {}) {
    requireUserDir(locale);
    const found = findTemplate(template, locale);
    if (isBuiltin(found))
        throw fail(
            409,
            say(
                locale,
                `Team ${found.id} ships with the plugin and cannot be deleted`,
                `工作团队 ${found.id} 随插件发布, 不能删除`,
            ),
        );
    const used = (await templatesInUse()).get(found.id) ?? [];
    if (used.length)
        throw fail(
            409,
            say(
                locale,
                `Team ${found.id} is still used by workspaces (workspace ${used.join(", ")}); a workspace cannot switch teams once it is created, so delete these workspaces before deleting the team`,
                `工作团队 ${found.id} 还有工作空间在用 (工作空间 ${used.join(", ")}); 工作空间建好后不能换团队, 这些工作空间都删掉之后才能删它`,
            ),
        );
    const moved = toTrash(found.dir, found.id);
    reloadTemplates();
    return { deleted: found.id, trash: moved, manifest_changed: true };
}

/** 复制模板为新用户模板, 重加新 ID 前缀保持角色名全局唯一并连带复制 skills/. */
export async function copyTemplate({ from, id, label, locale } = {}) {
    requireUserDir(locale);
    const source = findTemplate(from, locale);
    const target = str(id) || freshID("", `${source.id}-copy`);
    const names = source.roles.map((role) => role.name);
    const prefix = /^([a-z][a-z0-9]*-)/.exec(names[0] ?? "")?.[1];
    const shared = prefix && names.every((name) => name.startsWith(prefix) && name.length > prefix.length);
    const rename = (name) => `${target}-${shared ? name.slice(prefix.length) : name}`;
    const raw = {
        id: target,
        label:
            str(label) || say(locale, `${textIn(source.labels, locale)} copy`, `${textIn(source.labels, locale)}副本`),
        description: source.description,
        planner_texts: plannerTextsView(source.plannerTexts),
        roles: source.roles.map((role) => ({
            name: rename(role.name),
            function: role.slot,
            description: role.description,
            lifecycle: role.lifecycle,
            ...(role.toolsExplicit && role.rawTools ? { tools: structuredClone(role.rawTools) } : {}),
            skills: role.skills,
            overwrite: role.overwrite,
            prompt: role.overlay,
        })),
    };
    const result = await saveTemplate({ template: raw, create: true, locale });
    const skills = source.dir ? path.join(source.dir, "skills") : "";
    if (skills && fs.existsSync(skills)) {
        fs.cpSync(skills, path.join(userTemplatesDir(), target, "skills"), { recursive: true });
        reloadTemplates();
        return { ...(await getTemplate({ template: target, locale })), manifest_changed: true };
    }
    return result;
}
