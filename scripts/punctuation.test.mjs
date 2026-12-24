// 标点规范的改写（punctuation.mjs）：该改的改、代码不动、再跑一遍不变。
import assert from "node:assert/strict";
import { test } from "node:test";
import { normalize, transform } from "./punctuation.mjs";

const cases = (pairs) => {
    for (const [from, to] of pairs) {
        assert.equal(normalize(from), to);
        assert.equal(normalize(to), to, "stable");
    }
};

test("Chinese sentences take fullwidth marks and a space next to Latin words", () => {
    cases([
        ["保存失败, 请重试.", "保存失败，请重试。"],
        ["已入队{queued}个探针, 跳过{skipped}条", "已入队 {queued} 个探针，跳过 {skipped} 条"],
        ['要删除"{name}"吗? 不可撤销!', '要删除"{name}"吗？不可撤销！'],
        ["返回 404. 说明: 见下 (可选);", "返回 404。说明：见下（可选）；"],
        ["// 首行 (跨行括号\n// 到这里结束), 完.", "// 首行（跨行括号\n// 到这里结束），完。"],
        ["名称、键、分类", "名称、键、分类"],
    ]);
});

test("code, links, list numbers and tool directives stay as written", () => {
    cases([
        ["//  1. 先校验 (见 @docs/a/b.md#选路与切片).", "//  1. 先校验（见 @docs/a/b.md#选路与切片）。"],
        ["/** $ws 带 ::bigint, 其余列用 ?. */", "/** $ws 带 ::bigint，其余列用 ?。 */"],
        ["// 只放行 mcp.ping.* 与 *.gov; foo(a, b) 照旧...", "// 只放行 mcp.ping.* 与 *.gov；foo(a, b) 照旧..."],
        ["// biome-ignore lint/a/b: 有意为之", "// biome-ignore lint/a/b: 有意为之"],
        ["// 每行以 \\n 结尾, 见 https://a.b/c?d=1,2.", "// 每行以 \\n 结尾，见 https://a.b/c?d=1,2。"],
        ["plain English, untouched.", "plain English, untouched."],
    ]);
});

test("only comments and Chinese copy are rewritten, never the code around them", () => {
    assert.equal(
        transform("a.go", 'x := "甲, 乙" // 说明, 完.\ny := `// 不是注释, 的`\n'),
        'x := "甲, 乙" // 说明，完。\ny := `// 不是注释, 的`\n',
    );
    assert.equal(
        transform("a.ts", 'const a = `第${f(1, "甲, 乙")}条, 完.`; // 注, 释\n'),
        'const a = `第${f(1, "甲，乙")}条，完。`; // 注，释\n',
    );
    assert.equal(transform("a.test.ts", 'eq("甲, 乙"); // 说明, 完.\n'), 'eq("甲, 乙"); // 说明，完。\n');
    assert.equal(transform("a.yaml", 'name: "甲, 乙"\ncmd: a, b\n'), 'name: "甲，乙"\ncmd: a, b\n');
    assert.equal(transform("docs/a.md", "甲, 乙."), "甲, 乙.");
    assert.equal(
        transform("plugins/motive/skills/a/SKILL.md", "---\ndescription: 甲, 乙\n---\n- 说明: 丙.\n"),
        "---\ndescription: 甲，乙\n---\n- 说明：丙。\n",
    );
});
