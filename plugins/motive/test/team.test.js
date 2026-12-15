import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { buildRegistry, PLANNER_OCELLUS_TOOLS } from "../src/templates.js";
import { motivePrompts, rolesFrom } from "../src/roles.js";
import { startPlugin } from "./host.js";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const FUNCTIONS = [
    { id: "planner", label: "planner", hint: "规划", required: true },
    { id: "recon", label: "recon", hint: "侦察", required: false },
    { id: "executor", label: "executor", hint: "执行", required: true },
    { id: "reviewer", label: "reviewer", hint: "审查", required: true },
    { id: "curator", label: "curator", hint: "整合", required: false },
    { id: "writer", label: "writer", hint: "成稿", required: false },
];

test("the shared data note comes separately from the manifest; overriding team bodies neither removes nor duplicates the shared layer", async (t) => {
    const plugin = await startPlugin(t, {
        setup(dataDir) {
            const file = path.join(dataDir, "templates/research/template.yaml");
            writeFileSync(
                file,
                readFileSync(file, "utf8").replace(
                    "    - name: res-reader\n",
                    "    - name: res-reader\n      overwrite: true\n",
                ),
            );
            writeFileSync(path.join(dataDir, "templates/research/res-reader.md"), "当前团队的精读契约.\n");
        },
    });
    const { agent } = await plugin.request("plugin.manifest");
    const common = readFileSync(path.join(root, "prompts/common.md"), "utf8").trim();
    assert.equal(agent.prompt, common);
    assert.equal(agent.roles.find((role) => role.name === "res-reader").prompt, "当前团队的精读契约.");
    for (const role of agent.roles) assert(!role.prompt.includes(common), role.name);
    assert.doesNotMatch(common, /You are|Your role|你是|必须先|优先|task_finish|goal_finish/);
});

test("team templates: Automator declares team; team.templates needs no workspace and lists functions and templates; roles use full names with function, description, and lifecycle", async (t) => {
    const plugin = await startPlugin(t);
    const manifest = await plugin.request("plugin.manifest");
    assert.equal(manifest.agent.automators[0].team, true);
    const { functions, templates } = await plugin.request("team.templates", { automator: "automator" });
    assert.deepEqual(functions, FUNCTIONS);
    assert.deepEqual(
        templates.map(({ id, label }) => [id, label]),
        [
            ["cyber-proactive", "Cyber Proactive"],
            ["research", "调研团队"],
        ],
    );
    for (const template of templates) {
        assert.equal("planner_texts" in template, false, template.id);
    }
    const research = templates.find((item) => item.id === "research");
    assert.deepEqual(
        research.roles.map((role) => [role.name, role.function, role.lifecycle]),
        [
            ["motive:res-planner", "planner", "resident"],
            ["motive:res-assignee", "executor", "oneshot"],
            ["motive:res-scout", "recon", "oneshot"],
            ["motive:res-reader", "executor", "oneshot"],
            ["motive:res-reviewer", "reviewer", "oneshot"],
        ],
    );
    const described = new Map(manifest.agent.roles.map((role) => [`motive:${role.name}`, role.description]));
    for (const contract of [manifest.agent.prompt, ...manifest.agent.tools])
        assert.doesNotMatch(JSON.stringify(contract), /\p{Script=Han}/u);
    for (const role of templates.flatMap((template) => template.roles)) {
        assert.ok(role.description, role.name);
        assert.equal(role.description, described.get(role.name), role.name);
        assert.ok(manifest.agent.automators[0].roles.includes(role.name), role.name);
    }
});

test("team.skills: resolves a template's skills directory (absolute path) without creating a database; returns empty strings when template is omitted, unknown, or ships no template Skill (cyber-proactive's Skills are plugin-domain)", async (t) => {
    const plugin = await startPlugin(t, {
        setup: (dataDir) => {
            const dir = path.join(dataDir, "templates/research/skills/source-checklist");
            mkdirSync(dir, { recursive: true });
            writeFileSync(
                path.join(dir, "SKILL.md"),
                "---\nname: source-checklist\ndescription: 来源清单\n---\n先列来源.\n",
            );
        },
    });
    const skills = (template) => plugin.request("team.skills", { automator: "automator", template });
    assert.deepEqual(await skills(""), { template: "", dir: "" });

    assert.deepEqual(await skills("research"), {
        template: "research",
        dir: path.join(plugin.dataDir, "templates/research/skills"),
    });
    assert.deepEqual(await skills("cyber-proactive"), { template: "cyber-proactive", dir: "" });
    assert.deepEqual(await skills("unknown"), { template: "", dir: "" }, "未知模板返回空");

    const { templates } = await plugin.request("team.templates", { automator: "automator" });
    assert.deepEqual(
        templates.map(({ id, skills: list }) => [id, list]),
        [
            ["cyber-proactive", []],
            ["research", ["source-checklist"]],
        ],
    );
    await assert.rejects(
        plugin.request("team.skills", { automator: "nope", template: "research" }),
        /Automator nope has no team template/,
    );
});

test("role.layers: the function layer lists base prompts under prompts/; the expert layer is the expert md body with declared tools; an overwriting expert has no function layer; titles follow the host locale", async (t) => {
    const plugin = await startPlugin(t);
    const manifest = await plugin.request("plugin.manifest");
    const layers = async (role, locale) =>
        (await plugin.request("role.layers", { workspace_id: 7, role, ...(locale ? { locale } : {}) })).layers;

    const curator = await layers("motive:cp-curator");
    assert.deepEqual(
        curator.map(({ text, ...rest }) => rest),
        [
            {
                key: "expert",
                title: "专家领域",
                source: "templates/cyber-proactive/cp-curator.md",
                editable: false,
                edit_hint: "随 Motive 插件发布, 界面上不能改",
                tools: [
                    "SendMessage",
                    "SessionList",
                    "SessionTrace",
                    "motive.*",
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
                    "knowledge_merge",
                    "node_remove",
                ],
            },
        ],
    );
    const planner = await layers("motive:cp-planner");
    assert.deepEqual(
        planner.map(({ text, ...rest }) => rest),
        [
            {
                key: "expert",
                title: "专家领域",
                source: "templates/cyber-proactive/cp-planner.md",
                editable: false,
                edit_hint: "随 Motive 插件发布, 界面上不能改",
                tools: [
                    "SendMessage",
                    "SessionList",
                    "SessionTrace",
                    "AskUserQuestion",
                    "motive.*",
                    ...PLANNER_OCELLUS_TOOLS,
                    "graph_chain",
                    "knowledge_get",
                    "hypothesis_search",
                    "hypothesis_create",
                    "task_create",
                    "task_search",
                    "task_get",
                    "task_hands",
                    "task_retry",
                    "task_withdraw",
                ],
            },
        ],
    );
    const reader = await layers("motive:res-reader");
    const md = path.join(plugin.dataDir, "templates", "research", "res-reader.md");
    assert.deepEqual(
        reader.map(({ text, ...rest }) => rest),
        [
            {
                key: "function",
                title: "职能 · executor",
                source: "prompts/assignee.md, prompts/execution-contract.md",
                editable: false,
                edit_hint: "随 Motive 插件发布, 界面上不能改",
            },
            {
                key: "expert",
                title: "专家领域",
                source: md,
                editable: true,
                edit_hint: "在这里改这位专家的正文, 保存后新开的会话生效",
                tools: ["Read", "Glob", "Grep", "Bash", "SendMessage", "SessionList", "SessionTrace", "motive.*"],
            },
        ],
    );
    const prompt = (file) => readFileSync(path.join(root, file), "utf8").trim();
    assert.equal(reader[0].text, reader[0].source.split(", ").map(prompt).join("\n\n"));
    assert.ok(
        reader[1].text.startsWith("<research_reading>") && readFileSync(md, "utf8").endsWith(`${reader[1].text}\n`),
    );
    const reviewer = await layers("motive:res-reviewer");
    assert.deepEqual(reviewer.map((layer) => [layer.key, layer.editable, layer.text]).slice(1), [["expert", true, ""]]);

    for (const role of manifest.agent.roles) {
        const text = (await layers(`motive:${role.name}`))
            .map((layer) => layer.text)
            .filter(Boolean)
            .join("\n\n");
        assert.equal(text, role.prompt, role.name);
    }
    assert.deepEqual(
        (await layers("motive:res-reader", "en")).map(({ title, edit_hint }) => [title, edit_hint]),
        [
            ["Function · executor", "Ships with the Motive plugin and cannot be edited here"],
            ["Expert", "Edit this expert's prompt here; new sessions use it after saving"],
        ],
    );
    await assert.rejects(layers("motive:无此角色"), /Motive 没有角色 motive:无此角色/);
    await assert.rejects(layers("motive:nope", "en"), /Motive has no role motive:nope/);
    await assert.rejects(layers("planner"), /Motive 没有角色 planner/, "要写完整名");
});

test("resident contract: resident.md for resident non-planner roles belongs to the function layer, before the expert domain", () => {
    const registry = buildRegistry([
        {
            id: "demo",
            roles: [
                { name: "d-planner", function: "planner" },
                { name: "d-exec", function: "executor", lifecycle: "resident", overlay: "领域叠加" },
                { name: "d-reviewer", function: "reviewer" },
            ],
        },
    ]);
    const exec = registry.roles().find((role) => role.name === "d-exec");
    assert.deepEqual(motivePrompts(exec), ["assignee.md", "execution-contract.md", "resident.md"]);
    assert.deepEqual(motivePrompts(registry.roles()[0]), ["planner.md"], "planner 不加");
    const built = rolesFrom(registry).find((role) => role.name === "d-exec");
    assert.ok(
        built.prompt.endsWith(`${readFileSync(path.join(root, "prompts/resident.md"), "utf8").trim()}\n\n领域叠加`),
    );
});
