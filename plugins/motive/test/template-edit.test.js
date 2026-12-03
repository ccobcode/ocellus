import test from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { copyTemplate, deleteTemplate, getTemplate, saveTemplate, templatesInUse } from "../src/template-edit.js";
import { registry, reloadTemplates } from "../src/templates.js";
import { roles } from "../src/roles.js";
import { AUTOMATOR } from "../src/automator.js";
import { open, openStores } from "../src/db.js";
import { freshDatabase } from "./pg.js";

/** 每个测试一个临时的插件数据目录与黑板库 (不碰真实的运行时目录), 结束时还原环境与注册表. */
async function dataDir(t) {
    const dir = mkdtempSync(path.join(tmpdir(), "motive-teams-"));
    const before = { dir: process.env.OCELLUS_PLUGIN_DATA_DIR, db: process.env.OCELLUS_PLUGIN_DATABASE_URL };
    process.env.OCELLUS_PLUGIN_DATA_DIR = dir;
    process.env.OCELLUS_PLUGIN_DATABASE_URL = await freshDatabase();
    reloadTemplates();
    t.after(() => {
        for (const [key, value] of [
            ["OCELLUS_PLUGIN_DATA_DIR", before.dir],
            ["OCELLUS_PLUGIN_DATABASE_URL", before.db],
        ])
            if (value === undefined) delete process.env[key];
            else process.env[key] = value;
        reloadTemplates();
        rmSync(dir, { recursive: true, force: true });
    });
    return dir;
}
/** 黑板库里的一个工作空间, 选用模板 template. */
async function workspaceUsing(id, template) {
    const store = await open(process.env.OCELLUS_PLUGIN_DATABASE_URL, id);
    await store.setTemplateID(template);
    await store.close();
}
const shortNames = (view) => view.roles.map((role) => role.name.replace(/^motive:/, ""));

test("copy team: bundled ones are read-only and copy into a new user team (id derived from the original, name suffixed with 'copy'), expert names prefixed with the new id; written to the runtime directory, manifest roles and dispatchable roles update accordingly", async (t) => {
    const dir = await dataDir(t);
    const builtin = await getTemplate({ template: "cyber-proactive" });
    assert.equal(builtin.template.source, "builtin");
    assert.deepEqual(
        builtin.functions.map((item) => [item.id, item.required]),
        [
            ["planner", true],
            ["recon", false],
            ["executor", true],
            ["reviewer", true],
            ["curator", false],
            ["writer", false],
        ],
    );

    const copied = await copyTemplate({ from: "cyber-proactive" });
    assert.equal(copied.manifest_changed, true);
    assert.deepEqual(
        [copied.template.id, copied.template.label, copied.template.source],
        ["cyber-proactive-copy", "Cyber Proactive副本", "user"],
    );
    assert.deepEqual(shortNames(copied.template), [
        "cyber-proactive-copy-planner",
        "cyber-proactive-copy-recon",
        "cyber-proactive-copy-assignee",
        "cyber-proactive-copy-auditor",
        "cyber-proactive-copy-reviewer",
        "cyber-proactive-copy-curator",
        "cyber-proactive-copy-writer",
    ]);
    assert.ok(existsSync(path.join(dir, "templates", "cyber-proactive-copy", "template.yaml")));
    assert.ok(registry().has("cyber-proactive-copy"));
    const declared = roles().map((role) => role.name);
    assert.ok(declared.includes("cyber-proactive-copy-assignee"), "清单的角色带上新团的专家");
    assert.ok(AUTOMATOR.roles.includes("motive:cyber-proactive-copy-assignee"), "Automator 的角色现算");
    assert.ok(registry().allExecutingRoles().includes("cyber-proactive-copy-recon"), "派发可选的角色现算");
    // 再复制一次, id 加序号
    assert.equal((await copyTemplate({ from: "cyber-proactive" })).template.id, "cyber-proactive-copy-2");
});

test("save and copy team: overwrite is written to template.yaml and the role view, kept on copy", async (t) => {
    const dir = await dataDir(t);
    const saved = await saveTemplate({
        create: true,
        template: {
            label: "全量替换团",
            roles: [
                { name: "full-planner", function: "planner" },
                { name: "full-exec", function: "executor", overwrite: true, prompt: "完整替换正文" },
                { name: "full-curator", function: "curator" },
                { name: "full-reviewer", function: "reviewer" },
            ],
        },
    });
    assert.equal(saved.template.roles.find((role) => role.name === "motive:full-exec").overwrite, true);
    const yaml = readFileSync(path.join(dir, "templates", "team", "template.yaml"), "utf8");
    assert.match(yaml, /- name: full-exec\n {6}function: executor\n {6}overwrite: true/);
    const copied = await copyTemplate({ from: "team" });
    assert.equal(copied.template.roles.find((role) => role.name === "motive:team-copy-exec").overwrite, true);
});

test("save team: rename, add and remove experts, change functions and bodies; settings go to template.yaml, bodies to <name>.md, both read back as is; removed experts' md files move to the trash directory; bundled ones are read-only; invalid ones are not written and the reason is given", async (t) => {
    const dir = await dataDir(t);
    const copied = (await copyTemplate({ from: "cyber-proactive", id: "docs" })).template;
    // 先给 docs-recon 写一段正文 (有了 docs-recon.md), 下面删掉这位专家
    const { template } = await saveTemplate({
        template: {
            ...copied,
            roles: copied.roles.map((role) =>
                role.name === "motive:docs-recon" ? { ...role, prompt: "侦察的叠加" } : role,
            ),
        },
    });
    const home = path.join(dir, "templates", "docs");
    assert.equal(readFileSync(path.join(home, "docs-recon.md"), "utf8"), "侦察的叠加\n");
    const edited = {
        ...template,
        label: "文档核对团",
        description: "核对文档: 说法与代码是否一致",
        roles: [
            ...template.roles.filter((role) => role.name !== "motive:docs-recon"),
            {
                name: "docs-checker",
                function: "executor",
                description: "逐条核对: 只读",
                lifecycle: "resident",
                tools: ["Read", "Glob", "Grep", "SendMessage", "SessionList", "SessionTrace", "motive.*"],
                prompt: "你核对文档里的每一条说法, 只读, 不改文件.",
            },
        ],
    };
    const saved = await saveTemplate({ template: edited });
    assert.equal(saved.manifest_changed, true);
    const checker = saved.template.roles.find((role) => role.name === "motive:docs-checker");
    assert.deepEqual(
        [checker.function, checker.lifecycle, checker.tools, checker.prompt],
        [
            "executor",
            "resident",
            ["Read", "Glob", "Grep", "SendMessage", "SessionList", "SessionTrace", "motive.*"],
            "你核对文档里的每一条说法, 只读, 不改文件.",
        ],
    );
    assert.equal(saved.template.description, "核对文档: 说法与代码是否一致");
    assert.ok(!registry().allExecutingRoles().includes("docs-recon"));
    assert.ok(!existsSync(path.join(home, "docs-recon.md")), "删掉的专家不留在模板目录");
    const trashed = readdirSync(path.join(dir, "trash"));
    assert.equal(trashed.length, 1);
    assert.equal(
        readFileSync(path.join(dir, "trash", trashed[0], "templates", "docs", "docs-recon.md"), "utf8"),
        "侦察的叠加\n",
    );
    // 设置在 template.yaml 的 roles 里 (名单的先后同页面交来的), 正文在 <名字>.md, 没有正文的专家没有 md
    const yaml = readFileSync(path.join(home, "template.yaml"), "utf8");
    assert.match(
        yaml,
        /\n {4}- name: docs-checker\n {6}function: executor\n {6}description: "逐条核对: 只读"\n {6}lifecycle: resident\n {6}tools: \[Read, Glob, Grep, SendMessage, SessionList, SessionTrace, motive\.\*\]\n/,
    );
    assert.match(
        yaml,
        /^label: 文档核对团\ndescription: "核对文档: 说法与代码是否一致"\nroles:\n {4}- name: docs-planner\n/,
    );
    assert.equal(
        readFileSync(path.join(home, "docs-checker.md"), "utf8"),
        "你核对文档里的每一条说法, 只读, 不改文件.\n",
    );
    // 复制内置团队时, 各专家的角色正文与引用的 Skill 随之复制, 可以在新团队里改
    assert.deepEqual(readdirSync(home).sort(), [
        "docs-assignee.md",
        "docs-auditor.md",
        "docs-checker.md",
        "docs-curator.md",
        "docs-planner.md",
        "docs-reviewer.md",
        "docs-writer.md",
        "template.yaml",
    ]);
    assert.match(
        yaml,
        /\n {4}- name: docs-assignee\n(?: {6}.*\n)*? {6}skills:\n {10}- ocellus:browser\n {10}- ocellus:fingerprint\n {10}- ocellus:expkit\n {10}- motive:contract\n/,
    );

    // 新建: 不给 id 时由团名生成 (中文团名用 team)
    const fresh = await saveTemplate({
        create: true,
        template: {
            label: "新团",
            roles: ["planner", "executor", "reviewer", "curator"].map((fn) => ({
                name: `new-${fn}`,
                function: fn,
            })),
        },
    });
    assert.equal(fresh.template.id, "team");

    const reject = async (input, pattern) => await assert.rejects(async () => await saveTemplate(input), pattern);
    await reject({ template: { ...saved.template, label: "改自带的", id: "cyber-proactive" } }, /随插件发布, 只读/);
    await reject(
        { template: { ...saved.template, roles: saved.template.roles.filter((r) => r.function !== "planner") } },
        /has no planner/,
    );
    await reject(
        {
            template: {
                ...saved.template,
                roles: [...saved.template.roles, { name: "cp-planner", function: "executor" }],
            },
        },
        /专家名 cp-planner 已在工作团队 cyber-proactive 里用了/,
    );
    await reject({ template: { ...saved.template, description: "两行\n说明" } }, /只能写一行/);
    await reject(
        { template: { ...saved.template, roles: [{ name: "Bad_Name", function: "planner" }] } },
        /名字只能用小写字母/,
    );
    await reject({ create: true, template: { ...saved.template } }, /工作团队 docs 已经有了/);
    await reject({ template: { ...saved.template, id: "nope" } }, /没有名为 nope 的工作团队/);
    // 不合规的不写: 文件仍是上一次保存的
    assert.equal(readFileSync(path.join(home, "template.yaml"), "utf8"), yaml);
});

test("delete team: not deleted while workspaces still use it, listing them (a workspace cannot switch teams once created); after all its workspaces are deleted it moves to the trash directory and its experts leave the manifest; bundled ones cannot be deleted", async (t) => {
    const dir = await dataDir(t);
    await copyTemplate({ from: "cyber-proactive", id: "temp" });
    await workspaceUsing(3, "temp");
    await workspaceUsing(5, "cyber-proactive");
    assert.deepEqual((await templatesInUse()).get("temp"), [3]);
    assert.equal((await getTemplate({ template: "temp" })).template.used_by[0], 3);
    await assert.rejects(
        async () => await deleteTemplate({ template: "temp" }),
        /工作团队 temp 还有工作空间在用 \(工作空间 3\); 工作空间建好后不能换团队/,
    );
    const stores = await openStores(process.env.OCELLUS_PLUGIN_DATABASE_URL);
    await stores.drop(3);
    await stores.close();
    const deleted = await deleteTemplate({ template: "temp" });
    assert.equal(deleted.manifest_changed, true);
    assert.ok(deleted.trash.includes(path.join("trash")) && existsSync(path.join(deleted.trash, "template.yaml")));
    assert.ok(!existsSync(path.join(dir, "templates", "temp")));
    assert.ok(!registry().has("temp"));
    assert.ok(!roles().some((role) => role.name.startsWith("temp-")));
    await assert.rejects(async () => await deleteTemplate({ template: "cyber-proactive" }), /随插件发布, 不能删除/);
    await assert.rejects(async () => await deleteTemplate({ template: "temp" }), /没有名为 temp 的工作团队/);
});

test("team editing errors carry status codes (the host relays them to the console): invalid 400, missing 404, bundled read-only or still in use 409", async (t) => {
    await dataDir(t);
    const code = async (fn) => {
        try {
            await fn();
        } catch (error) {
            return error.code;
        }
        return null;
    };
    const { template } = await copyTemplate({ from: "cyber-proactive", id: "codes" });
    assert.equal(await code(async () => await saveTemplate({ template: { ...template, roles: [] } })), 400);
    assert.equal(await code(async () => await saveTemplate({ template: { ...template, id: "Bad" } })), 400);
    assert.equal(await code(async () => await saveTemplate({ template: { ...template, id: "missing" } })), 404);
    assert.equal(await code(async () => await saveTemplate({ template: { ...template, id: "cyber-proactive" } })), 409);
    assert.equal(
        await code(async () => await saveTemplate({ template: { id: "cyber-proactive", label: "只改团名" } })),
        409,
        "改自带的团先答只读, 不管交来的形状",
    );
    assert.equal(await code(async () => await deleteTemplate({ template: "cyber-proactive" })), 409);
    await workspaceUsing(9, "codes");
    assert.equal(await code(async () => await deleteTemplate({ template: "codes" })), 409);
    assert.equal(await code(async () => await getTemplate({ template: "nope" })), 404);
});

test("team editing errors and the default name of a copy follow the request locale: English for en, Simplified Chinese otherwise", async (t) => {
    await dataDir(t);
    const message = async (fn) => {
        try {
            await fn();
        } catch (error) {
            return error.message;
        }
        return null;
    };
    const { template } = await copyTemplate({ from: "cyber-proactive", id: "words" });
    const unnamed = { template: { ...template, label: " " } };
    assert.equal(await message(() => saveTemplate({ ...unnamed, locale: "en" })), "The team name must not be empty");
    assert.equal(await message(() => saveTemplate(unnamed)), "团名不能为空");
    const empty = { template: { ...template, roles: [] } };
    assert.equal(await message(() => saveTemplate({ ...empty, locale: "en" })), "A team needs at least one expert");
    assert.equal(await message(() => saveTemplate({ ...empty, locale: "zh-CN" })), "工作团队至少要有一位专家");
    assert.match(
        await message(() => saveTemplate({ template: { ...template, id: "cyber-proactive" }, locale: "en" })),
        /^Team cyber-proactive ships with the plugin and is read-only/,
    );
    assert.equal(
        await message(() => deleteTemplate({ template: "nope", locale: "en" })),
        "There is no team named nope",
    );
    assert.equal(
        (await copyTemplate({ from: "cyber-proactive", locale: "en" })).template.label,
        "Cyber Proactive copy",
    );
});

test("keys the page omits on save keep their original values, and saving string tools from the console preserves inline contract objects losslessly", async (t) => {
    const dir = await dataDir(t);
    const { template } = await copyTemplate({ from: "cyber-proactive", id: "keep" });
    const executor = template.roles.find((role) => role.function === "executor");
    // 复制后的模板保留了 cyber-proactive 里的内联契约对象
    const beforeContracts = registry()
        .templates.get("keep")
        .roles.find((r) => r.name === "keep-assignee").toolContracts;
    assert.ok(beforeContracts.task_finish?.params?.summary, "复制模板时无损保留内联契约");
    // 控制台修改 tools 字符串列表 (例如去掉 Write/Edit, 保留 task_finish 等) 与 description 后保存
    const editedTools = executor.tools.filter((t) => t !== "Write" && t !== "Edit");
    await saveTemplate({
        template: {
            ...template,
            roles: template.roles.map((role) =>
                role === executor ? { ...role, lifecycle: "resident", tools: editedTools } : role,
            ),
        },
    });
    // 读回检查: Write/Edit 已移除, 而 task_finish 与 knowledge_create 的契约对象在 template.yaml 中被无损保留
    const afterAssignee = registry()
        .templates.get("keep")
        .roles.find((r) => r.name === "keep-assignee");
    assert.equal(afterAssignee.tools.includes("Write"), false);
    assert.deepEqual(afterAssignee.toolContracts, beforeContracts);
    const yaml = readFileSync(path.join(dir, "templates", "keep", "template.yaml"), "utf8");
    assert.match(yaml, /task_finish:\n\s+description:/);
    // 省略 lifecycle 与 tools 时沿用已有值与契约
    const page = (await getTemplate({ template: "keep" })).template;
    const trimmed = page.roles.map(({ name, function: fn, description, prompt }) => ({
        name,
        function: fn,
        description,
        prompt,
    }));
    const saved = (await saveTemplate({ template: { ...page, label: "改了团名", roles: trimmed } })).template;
    assert.equal(saved.label, "改了团名");
    const kept = saved.roles.find((role) => role.function === "executor");
    assert.deepEqual([kept.lifecycle, kept.tools], ["resident", editedTools]);
    assert.deepEqual(
        registry()
            .templates.get("keep")
            .roles.find((r) => r.name === "keep-assignee").toolContracts,
        beforeContracts,
    );
});
