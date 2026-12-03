// 流式 Markdown 的稳定 (streaming-text.ts 的 settleMarkdown): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { settleMarkdown } from "./streaming-text.ts";

test("half-typed inline syntax is closed and a bare block marker waits for its text", () => {
    assert.equal(settleMarkdown("This is **bold"), "This is **bold**");
    assert.equal(settleMarkdown("a `code"), "a `code`");
    assert.equal(settleMarkdown("intro\n#"), "intro");
    assert.equal(settleMarkdown("intro\n- "), "intro");
    assert.equal(settleMarkdown("intro\n| a | b |"), "intro", "表头等分隔行一起出现");
});

test("text that ends inside a code block stays as is", () => {
    assert.equal(settleMarkdown("```js\nfoo **bar"), "```js\nfoo **bar");
    assert.equal(settleMarkdown("````md\n```js\nfoo **bar"), "````md\n```js\nfoo **bar", "围栏套围栏");
    assert.equal(settleMarkdown("````md\n```js\nfoo\n```\nmore **x"), "````md\n```js\nfoo\n```\nmore **x");
    assert.equal(settleMarkdown("- item\n  ```sh\n  ls | wc"), "- item\n  ```sh\n  ls | wc");
    assert.equal(
        settleMarkdown("````md\n```js\nfoo\n```\n````\nafter **x"),
        "````md\n```js\nfoo\n```\n````\nafter **x**",
    );
});
