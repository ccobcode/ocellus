import test from "node:test";
import assert from "node:assert/strict";
import { nodeContent } from "../src/content.js";
import { nodeView } from "../src/api.js";
import { matchesSearch } from "../web/motive/search-model.js";

test("description is shared content; claims and actions do not pose as titles; original line breaks are kept", () => {
    for (const [nodeType, key] of [
        ["goal", "text"],
        ["knowledge", "claim"],
        ["hypothesis", "claim"],
        ["task", "subject"],
        ["dispatch", "summary"],
        ["goal_review", "reason"],
    ]) {
        const view = nodeView({ nodeType, nodeID: "1", [key]: "第一行\n第二行" });
        assert.deepEqual(nodeContent(view), { title: "", description: "第一行\n第二行", body: "" }, nodeType);
    }
    assert.deepEqual(nodeContent({ kind: "log", meta: { summary: "运行记录", body: "原文\n输出" } }), {
        title: "",
        description: "运行记录",
        body: "原文\n输出",
    });
    const resource = nodeContent({
        nodeType: "resource",
        kind: "ssh",
        title: "账号",
        summary: "测试服务",
        password: "secret",
    });
    assert.deepEqual(resource, { title: "账号", description: "测试服务", body: "" });
    const fallbackResource = nodeContent({
        nodeType: "resource",
        kind: "ssh",
        address: "10.0.0.1:22",
        username: "root",
    });
    assert.deepEqual(fallbackResource, { title: "root@10.0.0.1:22", description: "root@10.0.0.1:22", body: "" });
});

test("finding title, summary, and detail map to title, description, and body; search covers description", () => {
    const finished = nodeView({
        nodeType: "finding",
        nodeID: "2",
        title: "对象与核心发现",
        summary: "正式描述中的观察与影响",
        detail: "## 论证\n详细证据",
    });
    assert.deepEqual(nodeContent(finished), {
        title: "对象与核心发现",
        description: "正式描述中的观察与影响",
        body: "## 论证\n详细证据",
    });
    assert.equal(matchesSearch(finished, "观察与影响"), true);
    assert.equal(matchesSearch(finished, "详细证据"), false);
    assert.deepEqual(nodeContent({ kind: "finding", meta: { title: "旧标题", summary: "旧描述", detail: "旧正文" } }), {
        title: "旧标题",
        description: "旧描述",
        body: "旧正文",
    });
});
