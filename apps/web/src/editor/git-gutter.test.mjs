// 编辑器 git 改动标记的逐行比对 (git-gutter.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { Chunk } from "@codemirror/merge";
import { ChangeSet, Text } from "@codemirror/state";
import { lineChanges } from "./git-gutter.ts";

// 同 setGitBase: 基准给行, 空数组是空文档
const text = (s) => Text.of(Array.isArray(s) ? (s.length ? s : [""]) : s.split("\n"));
const marks = (chunks, a, b) => Object.fromEntries(lineChanges(chunks, a, b));
const changes = (base, doc) => {
    const a = text(base);
    const b = text(doc);
    return marks(Chunk.build(a, b), a, b);
};

test("new lines are added, changed lines are modified, and a pure deletion marks the line above it", () => {
    assert.deepEqual(changes("a\nb\nc", "a\nb\nc"), {});
    assert.deepEqual(changes("a\nc", "a\nb\nc"), { 2: "added" });
    assert.deepEqual(changes("a\nb\nc", "a\nB\nc"), { 2: "modified" });
    assert.deepEqual(changes("a\nb\nc\nd", "a\nd"), { 1: "deleted" });
    assert.deepEqual(changes("a\nb", "b"), { 1: "deleted" }, "开头删掉的标第 1 行");
    assert.deepEqual(changes([], "x\ny"), { 1: "added", 2: "added" }, "未跟踪的文件 (基准没有行): 整个都是新加的");
    assert.deepEqual(changes("a\nb\n", "a\nb\nc"), { 3: "added" }, "末尾的换行不算一行: 在最后的空行上打字是新加的");
    assert.deepEqual(changes("a\nb\n", "a\nb\n"), {});
    assert.deepEqual(changes("a\nb\n", ""), { 1: "deleted" }, "删空了: 标第 1 行");
    assert.deepEqual(changes("a\nb\nc\nd\ne", "a\nX\nc\nd\nY\nZ"), { 2: "modified", 5: "modified", 6: "modified" });
});

test("edits far apart in a long file mark only the edited lines", () => {
    const base = Array.from({ length: 1500 }, (_, i) => `line ${i + 1}`);
    const doc = [...base];
    doc[0] = "first";
    doc[1499] = "last";
    assert.deepEqual(changes(base, doc), { 1: "modified", 1500: "modified" });
});

test("incremental updates agree with a full rebuild", () => {
    const a = text("one\ntwo\nthree\nfour\nfive\n");
    let b = a;
    let chunks = Chunk.build(a, b);
    const edits = [
        { from: 4, to: 7, insert: "TWO" },
        { from: 0, insert: "zero\n" },
        { from: b.length + 5, insert: "six\n" },
    ];
    for (const edit of edits) {
        const set = ChangeSet.of(edit, b.length);
        b = set.apply(b);
        chunks = Chunk.updateB(chunks, a, b, set);
        assert.deepEqual(marks(chunks, a, b), changes(a.toString(), b.toString()));
    }
    assert.deepEqual(marks(chunks, a, b), { 1: "added", 3: "modified", 7: "added" });
});
