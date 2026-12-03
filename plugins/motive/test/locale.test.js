import test from "node:test";
import assert from "node:assert/strict";
import { open } from "../src/db.js";
import { startPlugin } from "./host.js";

const USER = { kind: "user", id: "user" };

// 回答里有给人看的文字的调用带 locale (见 src/i18n.js): 职能的说明, 随插件发布的模板的团名与说明, 引用的补充, 路由的报错按它出;
// 没带时是简体中文. 附给模型的内容照原文.
test("UI language: team.templates, and reference and route errors follow the locale the call carries, defaulting to Simplified Chinese", async (t) => {
    const plugin = await startPlugin(t);
    const store = await open(plugin.db, 7);
    const knowledge = await store.createKnowledge({ claim: "端口 8080 对外开放", createdBy: USER });
    await store.close();

    const templates = (locale) =>
        plugin.request("team.templates", { automator: "automator", ...(locale && { locale }) });
    const en = await templates("en");
    assert.deepEqual(
        en.functions.map((f) => [f.id, f.hint]),
        [
            ["planner", "Planning"],
            ["recon", "Recon"],
            ["executor", "Execution"],
            ["reviewer", "Review"],
            ["curator", "Consolidation"],
            ["writer", "Writing"],
        ],
    );
    const cp = (answer) => answer.templates.find((template) => template.id === "cyber-proactive");
    assert.equal(cp(en).label, "Cyber Proactive");
    assert.equal(cp(en).description, "Proactive Cyber Testing Team");
    for (const zh of [await templates("zh-CN"), await templates()]) {
        assert.equal(zh.functions[0].hint, "规划");
        assert.equal(cp(zh).label, "Cyber Proactive");
        assert.equal(cp(zh).description, "Proactive Cyber Testing Team");
    }

    const search = (locale) =>
        plugin.request("mention.search", {
            kind: "knowledge",
            query: "",
            limit: 8,
            workspace_id: 7,
            ...(locale && { locale }),
        });
    assert.equal((await search("en")).items[0].hint, "Valid");
    assert.equal((await search()).items[0].hint, "有效");
    const { entries } = await plugin.request("mention.resolve", {
        kind: "knowledge",
        keys: [knowledge],
        workspace_id: 7,
        locale: "en",
    });
    const resolved = entries[knowledge];
    assert.equal(resolved.hint, "Valid");
    assert.equal(resolved.content, "Claim: 端口 8080 对外开放\nStatus: Valid");
    const ref = await plugin.request("mention.search", {
        kind: "ref",
        query: "",
        limit: 8,
        workspace_id: 7,
        locale: "en",
    });
    assert.equal(ref.items[0].hint, "Knowledge · Valid");

    const handle = (locale) =>
        plugin.request(
            "http.handle",
            {
                route: "node",
                method: "GET",
                path_values: { id: "7", node_id: "nope" },
                query: {},
                body: null,
                ...(locale && { locale }),
            },
            async () => null,
        );
    assert.equal((await handle("en")).body.message, "This workspace has no node nope");
    assert.equal((await handle()).body.message, "这个工作空间里没有节点 nope");
});
