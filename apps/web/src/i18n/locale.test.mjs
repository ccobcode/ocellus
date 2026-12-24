// 界面语言的选择与取词（locale.ts、translate.ts）：node --test 直接跑（Node 去掉 .ts 里的类型）。
import assert from "node:assert/strict";
import { test } from "node:test";
import { resolveLocale, toLocale } from "./locale.ts";
import { translate } from "./translate.ts";

test("a language tag falls on one of two: zh-prefixed is zh-CN, everything else is en", () => {
    for (const tag of ["zh", "zh-CN", "zh-TW", "zh-HK", "ZH-hans", "zh_CN"]) assert.equal(toLocale(tag), "zh-CN", tag);
    for (const tag of ["en", "en-US", "fr-FR", "ja", "de"]) assert.equal(toLocale(tag), "en", tag);
    assert.equal(toLocale(""), null);
    assert.equal(toLocale("*"), null);
});

test("the user's choice (X-Ocellus-Locale) wins, and only en and zh-CN are accepted", () => {
    assert.equal(resolveLocale("en", ["zh-CN", "zh"]), "en");
    assert.equal(resolveLocale("zh-CN", ["en-US", "en"]), "zh-CN");
    assert.equal(resolveLocale("zh", ["en-US"]), "en"); // 不是两种写法之一：不算选过，按语言偏好
    assert.equal(resolveLocale("fr", ["zh-TW"]), "zh-CN");
});

test("without a choice, the first language preference wins, and en when there is none", () => {
    assert.equal(resolveLocale(null, ["zh-CN", "zh", "en"]), "zh-CN");
    assert.equal(resolveLocale(null, ["en-US", "en", "zh-CN"]), "en");
    assert.equal(resolveLocale(null, ["fr-CH", "fr", "en"]), "en");
    assert.equal(resolveLocale(null, ["", "zh-TW"]), "zh-CN"); // 空的不算
    assert.equal(resolveLocale(null, []), "en");
    assert.equal(resolveLocale(undefined, []), "en");
});

test("lookup: interpolation, plural forms, and the key itself when a key is missing", () => {
    const en = {
        "x.title": "Hello {name}",
        "x.items.one": "1 item",
        "x.items.other": "{count} items",
    };
    const zh = { "x.title": "你好 {name}", "x.items.other": "{count} 项" };
    assert.equal(translate(en, "en", "x.title", { name: "Ann" }), "Hello Ann");
    assert.equal(translate(en, "en", "x.title"), "Hello {name}");
    assert.equal(translate(en, "en", "x.title", {}), "Hello {name}"); // 没给的照原样留着
    assert.equal(translate(en, "en", "x.items", { count: 1 }), "1 item");
    assert.equal(translate(en, "en", "x.items", { count: 3 }), "3 items");
    assert.equal(translate(en, "en", "x.items", { count: 0 }), "0 items");
    assert.equal(translate(zh, "zh-CN", "x.items", { count: 1 }), "1 项"); // 中文只有 other
    assert.equal(translate(en, "en", "x.missing"), "x.missing");
});

test("a filled placeholder keeps its space next to Latin text and drops it between two Chinese words", () => {
    const say = (text, vars) => translate({ k: text }, "zh-CN", "k", vars);
    assert.equal(say("全部 {label}", { label: "严重度" }), "全部严重度");
    assert.equal(say("全部 {label}", { label: "Role" }), "全部 Role");
    assert.equal(say("{noun} 不存在", { noun: "MCP 服务器" }), "MCP 服务器不存在");
    assert.equal(say("从 {a} 到 {b} 共 {count} 条", { a: "草稿", b: "open", count: 3 }), "从草稿到 open 共 3 条");
    assert.equal(say("没有 {missing} 时", { other: 1 }), "没有 {missing} 时");
    assert.equal(translate({ k: "All {label} now" }, "en", "k", { label: "严重度" }), "All 严重度 now");
});
