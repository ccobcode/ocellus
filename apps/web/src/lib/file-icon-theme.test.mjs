// 文件图标的挑法 (file-icon-theme.ts) 照 VS Code 的次序, 用 Material Icon Theme 包里原样的主题文件验: node --test 直接跑.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { test } from "node:test";
import { fileIconOf } from "./file-icon-theme.ts";

const theme = JSON.parse(
    readFileSync(createRequire(import.meta.url).resolve("material-icon-theme/dist/material-icons.json"), "utf8"),
);
const icon = (name, more = {}) => fileIconOf(theme, { name, ...more });

test("file names win over extensions, case-insensitively", () => {
    assert.equal(icon("package.json"), "nodejs");
    assert.equal(icon("README.md"), "readme");
    assert.equal(icon("Dockerfile"), "docker");
    assert.equal(icon("src/go.mod"), "go-mod");
});

test("the longest extension wins, then the default file icon", () => {
    assert.equal(icon("app.ts"), "typescript");
    assert.equal(icon("app.spec.ts"), "test-ts");
    assert.equal(icon("types.d.ts"), "typescript-def");
    assert.equal(icon("notes.unknownext"), "file");
    assert.equal(icon("LICENSE-ish"), "file");
});

test("a file name qualified by its parent folder matches only under that folder", () => {
    assert.equal(icon("repo/.config/stylelintrc"), "stylelint");
    assert.equal(icon("repo/stylelintrc"), "file");
});

test("folders match by name and state, roots use the root icons", () => {
    assert.equal(icon("src", { folder: true }), "folder-src");
    assert.equal(icon("a/src", { folder: true, open: true }), "folder-src-open");
    assert.equal(icon("whatever", { folder: true }), "folder");
    assert.equal(icon("whatever", { folder: true, open: true }), "folder-open");
    assert.equal(icon("/Users/me/project", { folder: true, root: true }), "folder-root");
    assert.equal(icon("/Users/me/src", { folder: true, root: true, open: true }), "folder-root-open");
});

test("light themes use the light variants where the theme has them", () => {
    assert.equal(icon("pnpm-lock.yaml", { light: true }), "pnpm_light");
    assert.equal(icon("pnpm-lock.yaml"), "pnpm");
    assert.equal(icon("app.ts", { light: true }), "typescript");
});
