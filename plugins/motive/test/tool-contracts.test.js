import test from "node:test";
import assert from "node:assert/strict";
import { buildRegistry, loadTemplates, validateTemplate, setToolSchemas } from "../src/templates.js";
import { rolesFrom, checkToolContracts } from "../src/roles.js";
import { executionTools } from "../src/tools/execution.js";
import { planningTools } from "../src/tools/planning.js";
import { consolidationTools } from "../src/tools/consolidation.js";
import { readTools } from "../src/tools/read.js";
import { nodeGetTool } from "../src/tools/nodes.js";
import { assetTools } from "../src/tools/assets.js";

test("bundled team collaboration contracts (cyber-proactive) use real tools and parameters, and every role loads valid rewrites", () => {
    setToolSchemas([
        nodeGetTool({}),
        ...readTools({}),
        ...planningTools({}),
        ...executionTools({}),
        ...consolidationTools({}),
        ...assetTools({}),
    ]);
    try {
        const registry = loadTemplates({ user: null });
        for (const tplID of ["cyber-proactive"]) {
            const team = registry.templates.get(tplID);
            checkToolContracts(team.roles);
        }
        const defs = new Map(registry.roles().map((def) => [def.name, def]));
        for (const role of rolesFrom(registry)) {
            const expected = Object.keys(defs.get(role.name).toolContracts);
            assert.deepEqual(
                (role.toolContracts ?? []).map((entry) => entry.name),
                expected.map((name) => `motive__${name}`),
                role.name,
            );
        }
    } finally {
        setToolSchemas([]);
    }
});

const stubTools = () =>
    setToolSchemas([
        {
            name: "task_finish",
            description: "原 task_finish 说明",
            schema: {
                type: "object",
                properties: {
                    dispatch_id: { type: "string", description: "原 dispatch_id" },
                    summary: { type: "string", description: "原 summary" },
                    knowledge: {
                        type: "array",
                        items: {
                            type: "object",
                            properties: {
                                claim: { type: "string", description: "原 claim" },
                                quote: { type: "string", description: "原 quote" },
                            },
                        },
                    },
                },
            },
        },
    ]);

const team = (tools) => ({
    id: "demo",
    roles: [
        { name: "d-planner", function: "planner" },
        { name: "d-exec", function: "executor", tools },
        { name: "d-reviewer", function: "reviewer" },
    ],
});

test("templates rewrite tool contracts per role via inline objects in tools: the host gets the full tool name, the description and the parameter descriptions by path, and deduplicates against motive.*", () => {
    stubTools();
    const registry = buildRegistry([
        team([
            "Read",
            "motive.*",
            {
                task_finish: {
                    description: "本团队的交卷说明",
                    params: { summary: "一句话交代", "knowledge.claim": "看到的事实" },
                },
            },
        ]),
    ]);
    const exec = rolesFrom(registry).find((role) => role.name === "d-exec");
    assert.equal(exec.tools.filter((name) => name === "motive__task_finish").length, 1);
    assert.equal(exec.toolContracts.length, 1);
    const [c] = exec.toolContracts;
    assert.equal(c.name, "motive__task_finish");
    assert.equal(c.description, "本团队的交卷说明");
    assert.deepEqual(c.params, { summary: "一句话交代", "knowledge.claim": "看到的事实" });
    assert.equal(c.schema, undefined);
    assert.equal(rolesFrom(registry).find((role) => role.name === "d-reviewer").toolContracts, undefined);
    setToolSchemas([]);
});

test("when a template replaces only parameter descriptions and not the tool description: description is an empty string (so the host keeps the original), params carries the parameters", () => {
    stubTools();
    const registry = buildRegistry([team([{ task_finish: { params: { summary: "只改这一个" } } }])]);
    const [c] = rolesFrom(registry).find((role) => role.name === "d-exec").toolContracts;
    assert.equal(c.description, "");
    assert.deepEqual(c.params, { summary: "只改这一个" });
    setToolSchemas([]);
});

test("validateTemplate and saving a template strictly validate tool names, slot ownership, required lifecycle tools, and schema parameter paths", () => {
    stubTools();
    assert.throws(
        () => validateTemplate(team(["task_finish", { task_create: { description: "x" } }])),
        /tools cannot use the tool task_create/,
    );
    assert.throws(
        () => validateTemplate(team(["task_finish", { finding_submit: { description: "x" } }])),
        /the unknown tool finding_submit/,
    );
    assert.throws(() => validateTemplate(team([{ task_finish: { params: { nope: "x" } } }])), /has no parameter nope/);
    assert.throws(
        () => validateTemplate(team(["Read", "knowledge_create"])),
        /lacks the core submission tools: motive__task_finish/,
    );
    assert.doesNotThrow(() =>
        checkToolContracts(validateTemplate(team([{ task_finish: { params: { summary: "ok" } } }])).roles),
    );
    setToolSchemas([]);
});

test("validateTemplate checks the shape of inline contract objects in tools: single-key { tool: {description?, params?} }", () => {
    assert.throws(() => validateTemplate(team([])), /must be a non-empty array/);
    assert.throws(() => validateTemplate(team([{ task_finish: { params: "x" } }])), /params must be an object/);
    assert.throws(() => validateTemplate(team([{ task_finish: { description: 1 } }])), /description must be a string/);
    assert.throws(
        () => validateTemplate(team([{ task_finish: {}, log_create: {} }])),
        /must hold exactly one tool name/,
    );
    assert.throws(() => validateTemplate(team([{ Bash: { description: "x" } }])), /only support Motive's own tools/);
    assert.throws(
        () => validateTemplate(team(["task_finish", { ocellus__finding_create: { description: "x" } }])),
        /only support Motive's own tools/,
    );
    const def = validateTemplate(team([{ task_finish: { description: "  ", params: {} } }])).roles.find(
        (r) => r.name === "d-exec",
    );
    assert.deepEqual(def.toolContracts, {});
});

test("the receipt tool exposes only receipt parameters: artifact field descriptions belong on their own write-back tools, and putting them under task_finish errors", () => {
    setToolSchemas(executionTools({}));
    try {
        const template = team([
            { task_finish: { params: { summary: "回执摘要" } } },
            { knowledge_create: { params: { claim: "现场观察" } } },
            { log_create: { params: { quote: "工具输出" } } },
        ]);
        checkToolContracts(validateTemplate(template).roles);
        const role = rolesFrom(buildRegistry([template])).find((role) => role.name === "d-exec");
        const contracts = Object.fromEntries(role.toolContracts.map((item) => [item.name, item]));
        assert.deepEqual(contracts.motive__task_finish.params, { summary: "回执摘要" });
        assert.deepEqual(contracts.motive__knowledge_create.params, { claim: "现场观察" });
        assert.deepEqual(contracts.motive__log_create.params, { quote: "工具输出" });
        for (const param of ["knowledge.claim", "resources.title"])
            assert.throws(
                () => validateTemplate(team([{ task_finish: { params: { [param]: "x" } } }])),
                new RegExp(`tool task_finish has no parameter ${param.replace(".", "\\.")}`),
            );
    } finally {
        setToolSchemas([]);
    }
});
