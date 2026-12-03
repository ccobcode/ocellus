import test from "node:test";
import assert from "node:assert/strict";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
    buildRegistry,
    loadTemplates,
    validateTemplate,
    FUNCTION_PROMPTS,
    OPTIONAL_SLOTS,
    ROLE_KEYS,
    SLOT_MOTIVE_TOOLS,
    SLOT_REQUIRED_TOOLS,
    SLOTS,
    TEMPLATE_KEYS,
    DEFAULT_TEMPLATE,
} from "../src/templates.js";
import { PLANNER_TEXT_KINDS } from "../src/planner-texts.js";
import { readPrompt, rolesFrom } from "../src/roles.js";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const functionLayer = (slot) => FUNCTION_PROMPTS[slot].map(readPrompt).join("\n\n");
const withResearch = () => loadTemplates({ user: path.join(root, "test/templates") });

const minimal = (over = {}) => ({
    id: "demo",
    roles: [
        { name: "d-planner", function: "planner" },
        { name: "d-exec", function: "executor" },
        { name: "d-reviewer", function: "reviewer" },
    ],
    ...over,
});

test("validateTemplate: every slot except the optional recon has at least one role; planner is always resident, reviewer always one-shot; the rest default to one-shot", () => {
    const template = validateTemplate(minimal());
    assert.deepEqual(
        template.roles.map((role) => [role.name, role.slot, role.lifecycle]),
        [
            ["d-planner", "planner", "resident"],
            ["d-exec", "executor", "oneshot"],
            ["d-reviewer", "reviewer", "oneshot"],
        ],
    );
    const planner = validateTemplate(
        minimal({ roles: minimal().roles.map((r) => (r.function === "planner" ? { ...r, lifecycle: "oneshot" } : r)) }),
    );
    assert.equal(planner.roles.find((r) => r.slot === "planner").lifecycle, "resident");
    assert.throws(
        () =>
            validateTemplate(
                minimal({
                    roles: minimal().roles.map((r) =>
                        r.function === "reviewer" ? { ...r, lifecycle: "resident" } : r,
                    ),
                }),
            ),
        /is always oneshot and cannot be resident/,
    );
    const crew = validateTemplate(
        minimal({
            roles: minimal().roles.map((r) => (r.function === "executor" ? { ...r, lifecycle: "resident" } : r)),
        }),
    );
    assert.equal(crew.roles.find((r) => r.slot === "executor").lifecycle, "resident");
    assert.throws(
        () =>
            validateTemplate(
                minimal({
                    roles: minimal().roles.map((r) =>
                        r.function === "reviewer" ? { ...r, lifecycle: "resident" } : r,
                    ),
                }),
            ),
        /is always oneshot and cannot be resident/,
    );
});

test("validateTemplate: missing function, unknown function, unknown lifecycle, and invalid names all error; base prompts are given per function", () => {
    for (const slot of SLOTS.filter((slot) => !OPTIONAL_SLOTS.includes(slot))) {
        const roles = minimal().roles.filter((role) => role.function !== slot);
        assert.throws(
            () => validateTemplate({ id: "x", roles }),
            new RegExp(`has no ${slot}: every required function needs at least one expert`),
        );
    }
    assert.throws(
        () => validateTemplate(minimal({ roles: [{ name: "a", function: "boss" }] })),
        /function boss is invalid/,
    );
    assert.throws(
        () =>
            validateTemplate(
                minimal({ roles: minimal().roles.map((r, i) => (i ? r : { ...r, lifecycle: "forever" })) }),
            ),
        /lifecycle forever is invalid/,
    );
    assert.throws(() => validateTemplate(minimal({ id: "Demo" })), /template id Demo may only use/);
    assert.throws(
        () => validateTemplate(minimal({ roles: [{ name: "../x", function: "planner" }] })),
        /role name \.\.\/x may only use/,
    );
    const template = validateTemplate(
        minimal({ roles: minimal().roles.map((r, i) => (i ? r : { ...r, overlay: " 叠加 " })) }),
    );
    assert.deepEqual(template.roles[0].prompts, FUNCTION_PROMPTS.planner);
    assert.equal(template.roles[0].overlay, "叠加");
    assert.deepEqual(template.roles[1].prompts, FUNCTION_PROMPTS.executor);
});

test("buildRegistry: role names are unique across templates; slotOf / lifecycleOf / slotRole / executingRoles look up the registry, falling back for unregistered ones", () => {
    const registry = buildRegistry([
        minimal(),
        minimal({ id: "demo2", roles: minimal().roles.map((r) => ({ ...r, name: `${r.name}2` })) }),
    ]);
    assert.equal(registry.slotOf("d-exec"), "executor");
    assert.equal(registry.lifecycleOf("d-planner"), "resident");
    assert.deepEqual(registry.executingRoles("demo2"), ["d-exec2"]);
    assert.equal(registry.slotOf("reviewer"), "reviewer");
    assert.equal(registry.slotOf("未登记的角色"), "executor");
    assert.equal(registry.lifecycleOf("未登记的角色"), "oneshot");
    assert.throws(() => buildRegistry([minimal(), minimal({ id: "dup" })]), /role names must be unique/);
});

test("recon: optional in a template; an expert in recon uses the recon base prompt, shares the tool set and execution submission with executor, and both count as executing roles", async () => {
    assert.doesNotThrow(() => validateTemplate(minimal()), "没有 recon 的模板合法");
    const withRecon = minimal({ roles: [...minimal().roles, { name: "d-recon", function: "recon" }] });
    const recon = validateTemplate(withRecon).roles.find((role) => role.slot === "recon");
    assert.deepEqual(recon.prompts, FUNCTION_PROMPTS.recon);
    assert.ok(recon.prompts.includes("recon.md") && !recon.prompts.includes("assignee.md"));
    const registry = buildRegistry([withRecon]);
    assert.equal(registry.slotOf("d-recon"), "recon");
    assert.deepEqual(registry.executingRoles("demo"), ["d-exec", "d-recon"]);
    assert.equal(await registry.slotRole("demo", "executor"), "d-exec", "派发不写 role 时仍取 executor 的第一位");
    const built = Object.fromEntries(rolesFrom(registry).map((role) => [role.name, role]));
    assert.deepEqual(built["d-recon"].tools, built["d-exec"].tools);
    assert.ok(built["d-recon"].prompt.startsWith(readPrompt("recon.md")), "职能层取 recon.md");
    assert.match(built["d-recon"].prompt, /motive__task_finish/, "执行提交契约同 executor");
});

test("rolesFrom: all roles support session messaging; resident executors add the resident contract", () => {
    const registry = buildRegistry([
        minimal({
            roles: minimal().roles.map((role) =>
                role.function === "executor" ? { ...role, lifecycle: "resident" } : role,
            ),
        }),
    ]);
    const built = Object.fromEntries(rolesFrom(registry).map((role) => [role.name, role]));
    const exec = built["d-exec"];
    for (const name of ["SendMessage", "SessionList"]) assert.ok(exec.tools.includes(name), name);
    assert.match(exec.prompt, /resident role/);
    for (const role of Object.values(built))
        for (const name of ["SendMessage", "SessionList", "SessionTrace"])
            assert.ok(role.tools.includes(name), role.name);
});

test("rolesFrom: only planner roles keep the direct question tool by default; roles declare explicit tool lists without toolsDrop", () => {
    const reg = loadTemplates({ user: null });
    const bundled = rolesFrom(reg);
    assert.equal(bundled.length, 7);
    for (const role of bundled) {
        assert.equal("toolsDrop" in role, false, role.name);
        const isPlanner = reg.slotOf(role.name) === "planner";
        assert.equal(role.tools.includes("AskUserQuestion"), isPlanner, role.name);
    }

    const registry = buildRegistry([
        minimal({
            roles: minimal().roles.map((role) => {
                if (role.function === "executor") return { ...role, overwrite: true, overlay: "Expert prompt." };
                return role;
            }),
        }),
    ]);
    const roles = rolesFrom(registry);
    for (const name of ["d-exec", "d-reviewer"]) {
        const built = roles.find((role) => role.name === name);
        assert.equal("toolsDrop" in built, false, name);
        assert.equal(built.tools.includes("AskUserQuestion"), false, name);
    }
});

test("icons: the manifest gives an icon per function, every key is in the plugin frontend's icons table, and every value there is a lucide export", async () => {
    const built = rolesFrom(buildRegistry([minimal()]));
    for (const role of built) assert.equal(typeof role.icon, "string", role.name);
    assert.equal(new Set(built.map((role) => role.icon)).size, 3);
    const source = readFileSync(path.join(root, "web/motive/index.jsx"), "utf8");
    const table = new Map(
        [...source.matchAll(/^\s{4}(?:"([a-z0-9-]+)"|([a-z][A-Za-z]*)):\s*([A-Z][A-Za-z0-9]*),/gm)].map((m) => [
            m[1] ?? m[2],
            m[3],
        ]),
    );
    const lucide = await import("lucide-react");
    for (const role of built) {
        const component = table.get(role.icon);
        assert.ok(component, `icons 表里有 ${role.icon}`);
        assert.ok(lucide[component], `lucide 导出里有 ${component}`);
    }
    for (const key of ["brain-circuit", "telescope", "hammer", "shield-check", "combine"])
        assert.ok(table.has(key), key);
});

test("rolesFrom: overwrite fully replaces the function and resident add-on prompts with the body; by default they still stack", () => {
    const registry = buildRegistry([
        minimal({
            roles: minimal().roles.map((role, index) =>
                index === 1
                    ? { ...role, lifecycle: "resident", overwrite: true, overlay: "完整的自定义正文" }
                    : { ...role, overlay: "叠加正文" },
            ),
        }),
    ]);
    const built = Object.fromEntries(rolesFrom(registry).map((role) => [role.name, role]));
    assert.equal(built["d-exec"].prompt, "完整的自定义正文");
    assert.match(built["d-planner"].prompt, /motive__task_create/);
    assert.match(built["d-planner"].prompt, /叠加正文/);
    assert.throws(
        () =>
            validateTemplate(
                minimal({
                    roles: minimal().roles.map((role, index) => (index === 1 ? { ...role, overwrite: true } : role)),
                }),
            ),
        /overwrite needs a prompt body/,
    );
    assert.throws(
        () =>
            validateTemplate(
                minimal({
                    roles: minimal().roles.map((role, index) => (index === 1 ? { ...role, overwrite: "true" } : role)),
                }),
            ),
        /overwrite must be a boolean/,
    );
});

test("research template (declared in the runtime directory): all experts have the res- prefix; roles, slots, and lifecycles", async () => {
    const registry = withResearch();
    const research = registry.templates.get("research").roles;
    assert.deepEqual(
        research.map((role) => [role.name, role.slot, role.lifecycle]),
        [
            ["res-planner", "planner", "resident"],
            ["res-assignee", "executor", "oneshot"],
            ["res-scout", "recon", "oneshot"],
            ["res-reader", "executor", "oneshot"],
            ["res-reviewer", "reviewer", "oneshot"],
        ],
    );
    assert.deepEqual(
        research.filter((role) => !role.name.startsWith("res-")),
        [],
        "调研团队的专家统一用 res- 前缀",
    );
    assert.deepEqual(registry.executingRoles("research"), ["res-assignee", "res-scout", "res-reader"]);
    assert.deepEqual(registry.allExecutingRoles(), [
        "cp-recon",
        "cp-assignee",
        "cp-auditor",
        "res-assignee",
        "res-scout",
        "res-reader",
    ]);
    assert.equal(await registry.slotRole("research", "executor"), "res-assignee");
    const built = Object.fromEntries(rolesFrom(registry).map((role) => [role.name, role]));
    const defaults = Object.fromEntries(rolesFrom(buildRegistry([minimal()])).map((role) => [role.name, role]));
    assert.ok(built["res-assignee"].prompt.startsWith(`${functionLayer("executor")}\n\n<research_scope>`));
    assert.deepEqual(built["res-assignee"].tools, defaults["d-exec"].tools);
    assert.equal(built["res-reader"].tools.includes("Read"), true);
    assert.equal(built["res-reader"].tools.includes("Write"), false);
    assert.equal(built["res-reader"].tools.includes("Edit"), false);
    assert.equal(built["res-reader"].tools.includes("AskUserQuestion"), false);
    assert.equal(built["res-scout"].tools.includes("Write"), true);
    assert.equal(built["res-scout"].tools.includes("AskUserQuestion"), false);
    assert.deepEqual(built["res-planner"].tools, defaults["d-planner"].tools);
    for (const name of ["res-assignee", "res-scout", "res-reader"])
        assert.deepEqual(
            built[name].tools.filter((t) => /_finish$/.test(t)),
            ["motive__task_finish"],
            name,
        );
});

test("loadTemplates: cyber-proactive is the bundled default template; all functions present, role names unique across templates", () => {
    const registry = loadTemplates({ user: null });
    assert.deepEqual(
        registry.list().map((template) => template.id),
        ["cyber-proactive"],
    );
    assert.ok(registry.has(DEFAULT_TEMPLATE), "有默认模板");
    assert.equal(registry.defaultID, "cyber-proactive");
    assert.equal(registry.list()[0].id, "cyber-proactive", "默认模板排在最前");
    for (const tplID of ["cyber-proactive"]) {
        for (const slot of SLOTS)
            assert.ok(
                registry.templates.get(tplID).roles.some((role) => role.slot === slot),
                `${tplID} 有 ${slot}`,
            );
    }
    assert.deepEqual(registry.templates.get("cyber-proactive").skills, []);
    const names = registry.roles().map((role) => role.name);
    assert.equal(new Set(names).size, names.length, "角色名不重复");
});

function writeTemplate(dir, id, roles, files = {}) {
    mkdirSync(path.join(dir, id), { recursive: true });
    const list = roles
        .map(([name, fn]) => `    - name: ${name}\n      function: ${fn}\n      description: ${name} 的说明`)
        .join("\n");
    writeFileSync(path.join(dir, id, "template.yaml"), `label: ${id} 团\nroles:\n${list}\n`);
    for (const [name, , body] of roles) if (body) writeFileSync(path.join(dir, id, `${name}.md`), `${body}\n`);
    for (const [file, text] of Object.entries(files)) writeFileSync(path.join(dir, id, file), text);
}

test("loadTemplates: templates declared in the runtime directory follow the bundled ones; broken ones and those with duplicate ids or role names are skipped with a WARN and the plugin starts as usual", async (t) => {
    const user = mkdtempSync(path.join(tmpdir(), "motive-templates-"));
    t.after(() => rmSync(user, { recursive: true, force: true }));
    const four = (prefix) => [
        [`${prefix}-planner`, "planner", "规划的叠加"],
        [`${prefix}-doer`, "executor"],
        [`${prefix}-writer`, "curator"],
        [`${prefix}-judge`, "reviewer"],
    ];
    writeTemplate(user, "ops", four("ops"));
    writeTemplate(user, "broken", [...four("brk").slice(0, 3), ["brk-boss", "boss"]]);
    writeTemplate(user, "typo", four("typ"), {
        "template.yaml": "label: typo 团\nroles:\n    - name: typ-doer\n      fucntion: executor\n",
    });
    writeTemplate(user, "clash", [...four("cls").slice(0, 3), ["cp-planner", "reviewer"]]);
    writeTemplate(user, "cyber-proactive", four("dup"));
    writeTemplate(user, "unreadable", four("bad"), { "template.yaml": "label: [没有收尾\n" });
    cpSync(path.join(root, "test/templates/research"), path.join(user, "research"), { recursive: true });

    const warnings = [];
    t.mock.method(console, "error", (message) => warnings.push(String(message)));
    const registry = loadTemplates({ user });
    assert.deepEqual(
        registry.list().map((template) => [template.id, template.label]),
        [
            ["cyber-proactive", "Cyber Proactive"],
            ["ops", "ops 团"],
            ["research", "调研团队"],
        ],
    );
    const research = registry.templates.get("research");
    assert.match(research.description, /^调研一个主题/);
    assert.equal(registry.templates.get("ops").description, "");
    assert.equal(
        research.roles.find((role) => role.name === "res-reader").file,
        path.join(user, "research", "res-reader.md"),
    );
    assert.equal(research.roles.find((role) => role.name === "res-reviewer").file, null);
    assert.deepEqual(research.roles.find((role) => role.name === "res-reader").tools, [
        "Read",
        "Glob",
        "Grep",
        "Bash",
        "SendMessage",
        "SessionList",
        "SessionTrace",
        "motive.*",
    ]);
    assert.equal(await registry.slotRole("ops", "executor"), "ops-doer");
    const built = Object.fromEntries(rolesFrom(registry).map((role) => [role.name, role]));
    assert.equal(
        built["ops-planner"].prompt,
        `${functionLayer("planner")}\n\n规划的叠加`,
        "职能的基础提示词在前, 叠加在后",
    );
    assert.equal(built["ops-doer"].prompt, functionLayer("executor"), "没有正文就只有职能的基础提示词");
    for (const [id, reason] of [
        ["broken", /function boss is invalid/],
        ["typo", /unknown keys: fucntion/],
        ["clash", /role name cp-planner is already used by another template/],
        ["cyber-proactive", /template id cyber-proactive already exists/],
        ["unreadable", /template unreadable\/template\.yaml cannot be parsed/],
    ])
        assert.ok(
            warnings.some(
                (line) =>
                    line.startsWith(`[WARN] skipped team template ${id} in the runtime directory`) && reason.test(line),
            ),
            `${id}: ${warnings.join("\n")}`,
        );
    assert.equal(warnings.length, 5, warnings.join("\n"));
});

test("loadTemplates: a template records its directory (absolute path) and the names of its Skills; Skills in the template directory (skills/) are not experts, experts come only from roles in template.yaml", (t) => {
    const user = mkdtempSync(path.join(tmpdir(), "motive-templates-"));
    t.after(() => rmSync(user, { recursive: true, force: true }));
    writeTemplate(user, "ops", [
        ["ops-planner", "planner"],
        ["ops-doer", "executor"],
        ["ops-writer", "curator"],
        ["ops-judge", "reviewer"],
    ]);
    const skill = (name) => {
        mkdirSync(path.join(user, "ops", "skills", name), { recursive: true });
        writeFileSync(
            path.join(user, "ops", "skills", name, "SKILL.md"),
            `---\nname: ${name}\ndescription: ${name} 的说明\n---\n步骤\n`,
        );
    };
    skill("runbook");
    skill("alert-triage");
    skill("Bad_Name");
    mkdirSync(path.join(user, "ops", "skills", "draft"), { recursive: true });
    writeFileSync(path.join(user, "ops", "skills", "README.md"), "不是 Skill");
    const warnings = [];
    t.mock.method(console, "error", (message) => warnings.push(String(message)));
    const registry = loadTemplates({ user });
    assert.deepEqual(warnings, []);
    const ops = registry.templates.get("ops");
    assert.equal(ops.dir, path.join(user, "ops"));
    assert.deepEqual(ops.skills, ["alert-triage", "runbook"], "名字合规且有 SKILL.md 的子目录, 按名字排");
    assert.deepEqual(
        ops.roles.map((role) => role.name),
        ["ops-planner", "ops-doer", "ops-writer", "ops-judge"],
    );
    const cp = registry.templates.get("cyber-proactive");
    assert.equal(cp.dir, path.join(root, "templates", "cyber-proactive"));
    assert.deepEqual(cp.skills, []);
    assert.equal(validateTemplate(minimal()).dir, null, "不是从目录读的模板没有目录");
    assert.deepEqual(validateTemplate(minimal()).skills, []);
});

test("loadTemplates: an error in a bundled template fails outright", (t) => {
    const builtin = mkdtempSync(path.join(tmpdir(), "motive-builtin-"));
    t.after(() => rmSync(builtin, { recursive: true, force: true }));
    writeTemplate(builtin, "broken", [["planner", "planner"]]);
    assert.throws(() => loadTemplates({ builtin, user: null }), /has no executor/);
    assert.throws(() => loadTemplates({ builtin: path.join(builtin, "无此目录"), user: null }), /no templates found/);
});

test("unknown keys and malformed shapes in template.yaml: the error names file, location, and key", (t) => {
    const user = mkdtempSync(path.join(tmpdir(), "motive-templates-"));
    t.after(() => rmSync(user, { recursive: true, force: true }));
    const roles = "roles:\n    - name: x-planner\n      function: planner\n";
    const cases = {
        top: [`label: 团\nmembers: []\n${roles}`, /template top\/template\.yaml has unknown keys: members/],
        kind: [
            `label: 团\n${roles}planner:\n    summary: 总结\n`,
            /template kind\/template\.yaml: planner has unknown keys: summary/,
        ],
        role: [
            "label: 团\nroles:\n    - name: x-doer\n      function: executor\n      model: big\n",
            /template role\/template\.yaml: expert x-doer has unknown keys: model/,
        ],
        empty: ["label: 团\n", /template empty\/template\.yaml lists no roles/],
        list: ["- 不是键值\n", /template list\/template\.yaml must be a mapping/],
        shape: [
            "label: 团\nroles:\n    - x-planner\n",
            /template shape\/template\.yaml: roles item 1 must be a mapping/,
        ],
    };
    for (const [id, [yaml]] of Object.entries(cases)) writeTemplate(user, id, [], { "template.yaml": yaml });
    const warnings = [];
    t.mock.method(console, "error", (message) => warnings.push(String(message)));
    loadTemplates({ user });
    for (const [id, [, reason]] of Object.entries(cases))
        assert.ok(
            warnings.some(
                (line) =>
                    line.startsWith(`[WARN] skipped team template ${id} in the runtime directory`) && reason.test(line),
            ),
            `${id}: ${warnings.join("\n")}`,
        );
});

test("roles come entirely from the team template; reviewer tools honor explicit allowlists and require goal_review_submit", () => {
    const raw = minimal();
    const reviewer = raw.roles.find((r) => r.function === "reviewer");
    reviewer.overwrite = true;
    reviewer.overlay = "Research-only editorial instructions.";
    reviewer.tools = [
        "SendMessage",
        "SessionList",
        "SessionTrace",
        "graph_chain",
        "knowledge_get",
        "goal_review_submit",
    ];
    const reg = buildRegistry([raw]);
    const roles = rolesFrom(reg);
    assert.deepEqual(
        roles.map((r) => r.name),
        raw.roles.map((r) => r.name),
    );
    const built = roles.find((r) => r.name === "d-reviewer");
    assert.equal(built.prompt, reviewer.overlay);
    assert(!built.tools.includes("motive__task_get"));
    assert(built.tools.includes("motive__goal_review_submit"));
    const bad = minimal();
    bad.roles.find((r) => r.function === "reviewer").tools = ["graph_chain"];
    assert.throws(() => validateTemplate(bad), /lacks the core submission tools: motive__goal_review_submit/);
    const badPlanner = minimal();
    badPlanner.roles.find((r) => r.function === "planner").tools = ["graph_chain"];
    assert.throws(() => validateTemplate(badPlanner), /lacks the core submission tools: motive__task_create/);
});

test("template.schema.json stays in sync with templates.js and planner-texts.js, and repo template.yaml files bind it", () => {
    const schemaPath = path.join(root, "schema/template.schema.json");
    const schema = JSON.parse(readFileSync(schemaPath, "utf8"));
    assert.deepEqual(Object.keys(schema.properties).sort(), [...TEMPLATE_KEYS].sort());
    assert.deepEqual(Object.keys(schema.definitions.role.properties).sort(), [...ROLE_KEYS].sort());
    assert.deepEqual(schema.definitions.role.properties.function.enum, SLOTS);
    assert.deepEqual(
        schema.properties.roles.allOf.map((rule) => rule.contains.properties.function.const),
        SLOTS.filter((slot) => !OPTIONAL_SLOTS.includes(slot)),
    );
    assert.deepEqual(Object.keys(schema.properties.planner.properties).sort(), Object.keys(PLANNER_TEXT_KINDS).sort());

    const resolveEnum = (node) => {
        if (node.$ref) {
            const name = node.$ref.replace(/^#\/definitions\//, "");
            return resolveEnum(schema.definitions[name]);
        }
        if (node.enum) return node.enum;
        if (node.anyOf) return node.anyOf.flatMap(resolveEnum);
        return [];
    };
    const slotDefs = {
        planner: "plannerMotiveTool",
        recon: "executionMotiveTool",
        executor: "executionMotiveTool",
        reviewer: "reviewerMotiveTool",
        curator: "curatorMotiveTool",
        writer: "writerMotiveTool",
    };
    for (const [slot, defName] of Object.entries(slotDefs)) {
        const expected = SLOT_MOTIVE_TOOLS[slot].flatMap((short) => [short, `motive__${short}`]).sort();
        const actual = [...new Set(resolveEnum(schema.definitions[defName]))].sort();
        assert.deepEqual(actual, expected, `${slot} Motive tool enum`);
    }

    const ruleFor = (slot) =>
        schema.definitions.role.allOf.find((rule) => {
            const fn = rule.if?.properties?.function;
            return fn?.const === slot || (Array.isArray(fn?.enum) && fn.enum.includes(slot));
        });
    for (const slot of SLOTS) {
        const required = SLOT_REQUIRED_TOOLS[slot] ?? [];
        const contains = ruleFor(slot)?.then?.properties?.tools?.contains;
        if (!required.length) {
            assert.equal(contains, undefined, `${slot} has no required lifecycle tool`);
            continue;
        }
        assert.ok(contains, `${slot} declares contains rule for required tools`);
        const text = JSON.stringify(contains);
        for (const full of required) {
            assert.ok(text.includes(full), `${slot} contains rule covers ${full}`);
        }
    }

    const templateFiles = ["templates", "test/templates"].flatMap((base) =>
        readdirSync(path.join(root, base), { withFileTypes: true })
            .filter((entry) => entry.isDirectory() && existsSync(path.join(root, base, entry.name, "template.yaml")))
            .map((entry) => path.join(base, entry.name, "template.yaml")),
    );
    assert.ok(templateFiles.includes("templates/cyber-proactive/template.yaml"));
    for (const rel of templateFiles) {
        const file = path.join(root, rel);
        const firstLine = readFileSync(file, "utf8").split("\n", 1)[0];
        const match = /^# yaml-language-server: \$schema=(\S+)$/.exec(firstLine);
        assert.ok(match, `${rel} binds template.schema.json via yaml-language-server modeline`);
        assert.equal(path.resolve(path.dirname(file), match[1]), schemaPath, `${rel} resolves to template.schema.json`);
    }
});
