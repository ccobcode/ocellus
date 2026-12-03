// Markdown 的 frontmatter (frontmatter.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { simplePairs, splitFrontmatter } from "./frontmatter.ts";

test("single-line scalars become pairs with YAML quoting and comments resolved", () => {
    const { meta, body } = splitFrontmatter("---\nname: x\n---\nbody");
    assert.equal(meta, "name: x");
    assert.equal(body, "body");
    assert.deepEqual(simplePairs(`a: "say \\"hi\\""\nb: 'it''s'\nc: value # note\nd: 1.0\ne:`), [
        ["a", 'say "hi"'],
        ["b", "it's"],
        ["c", "value"],
        ["d", "1.0"],
        ["e", ""],
    ]);
});

test("nested, multi-line or invalid frontmatter is shown as raw YAML", () => {
    assert.equal(simplePairs("tags: [a, b]"), null);
    assert.equal(simplePairs("a:\n  b: c"), null);
    assert.equal(simplePairs("a: |\n  x\n  y"), null);
    assert.equal(simplePairs("a: x\na: y"), null);
});
