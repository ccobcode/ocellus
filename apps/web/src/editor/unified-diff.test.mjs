// 差异标签的行 (unified-diff.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { diffRows } from "./unified-diff.ts";

const kinds = (diff, truncated = false) => diffRows(diff, truncated).map((r) => [r.text, r.className]);

const PATCH = `diff --git a/q.sql b/q.sql
index 1111111..2222222 100644
--- a/q.sql
+++ b/q.sql
@@ -1,2 +1,2 @@ select
 select 1;
--- comment
+++ counter
\\ No newline at end of file
`;

test("hunk lines are colored by their hunk, even when they look like file headers", () => {
    assert.deepEqual(kinds(PATCH), [
        ["diff --git a/q.sql b/q.sql", "text-code-dim"],
        ["index 1111111..2222222 100644", "text-code-dim"],
        ["--- a/q.sql", "text-code-dim"],
        ["+++ b/q.sql", "text-code-dim"],
        ["@@ -1,2 +1,2 @@ select", "text-syn-function"],
        [" select 1;", ""],
        ["--- comment", "bg-diff-del"],
        ["+++ counter", "bg-diff-add"],
        ["\\ No newline at end of file", "text-code-dim"],
    ]);
});

test("a truncated diff colors its last, incomplete hunk by line prefix", () => {
    const cut = `diff --git a/x b/x
--- a/x
+++ b/x
@@ -1,1 +1,1 @@
-a
+b
@@ -10,5 +10,5 @@
 ctx
-gone
+par`;
    assert.deepEqual(kinds(cut, true).slice(3), [
        ["@@ -1,1 +1,1 @@", "text-syn-function"],
        ["-a", "bg-diff-del"],
        ["+b", "bg-diff-add"],
        ["@@ -10,5 +10,5 @@", "text-syn-function"],
        [" ctx", ""],
        ["-gone", "bg-diff-del"],
        ["+par", "bg-diff-add"],
    ]);
});

test("hunks end at their header's line counts: blank lines are context, an omitted count is one", () => {
    const two = `diff --git a/a b/a
--- a/a
+++ b/a
@@ -1,2 +1,2 @@

-x
+y
diff --git a/b b/b
new file mode 100644
--- /dev/null
+++ b/b
@@ -0,0 +1 @@
+one`;
    assert.deepEqual(kinds(two).slice(3), [
        ["@@ -1,2 +1,2 @@", "text-syn-function"],
        ["", ""],
        ["-x", "bg-diff-del"],
        ["+y", "bg-diff-add"],
        ["diff --git a/b b/b", "text-code-dim"],
        ["new file mode 100644", "text-code-dim"],
        ["--- /dev/null", "text-code-dim"],
        ["+++ b/b", "text-code-dim"],
        ["@@ -0,0 +1 @@", "text-syn-function"],
        ["+one", "bg-diff-add"],
    ]);
});

test("a hunkless git diff is all header", () => {
    const binary = "diff --git a/i.png b/i.png\nindex 1..2 100644\nBinary files a/i.png and b/i.png differ\n";
    assert.ok(kinds(binary).every(([, c]) => c === "text-code-dim"));
});
