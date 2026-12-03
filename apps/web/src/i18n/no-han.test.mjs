// 控制台与 Motive 面板的界面文案都在词表里 (见 @docs/internals/i18n.md): apps/web/src 与 plugins/motive/web 里的字符串字面量,
// 模板字符串与 JSX 文本没有汉字, 注释不算; 只有简体中文的词表 (i18n/zh-CN.ts, 各领域的 messages/zh-CN.ts 与 Motive 的 motive/i18n/zh-CN.js) 本身除外.
// 实在要留的 (如比对宿主写好的中文原文) 在同一行或上一行写注释 i18n-allow 并说明原因;
// 整个文件都是给模型看的文字 (见 @docs/internals/i18n.md: 提示词与工具结果不译) 时, 文件开头写注释 i18n-allow-file 并说明原因.
// node --test apps/web/src/i18n/no-han.test.mjs; 直接跑 node apps/web/src/i18n/no-han.test.mjs --list 列出全部.
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const REPO = path.join(path.dirname(fileURLToPath(import.meta.url)), "../../../..");

/** 扫描的界面源码 (相对仓库根) 与其中的简体中文词表: 唯一可以写汉字字面量的文件 (相对那个目录). */
const SOURCES = [
    { dir: "apps/web/src", dictionary: /^(i18n|[\w-]+\/messages)\/zh-CN\.ts$/ },
    { dir: "plugins/motive/web", dictionary: /^motive\/i18n\/zh-CN\.js$/ },
];

const HAN = /\p{Script=Han}/u;
const ALLOW = "i18n-allow";
const ALLOW_FILE = "i18n-allow-file";
const SCRIPT_KIND = {
    ".ts": ts.ScriptKind.TS,
    ".tsx": ts.ScriptKind.TSX,
    ".js": ts.ScriptKind.JS,
    ".jsx": ts.ScriptKind.JSX,
    ".mjs": ts.ScriptKind.JS,
};

/** 一个目录下的源码文件; 构建产物 (dist) 与依赖不算. */
function* files(dir) {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) {
            if (entry.name !== "dist" && entry.name !== "node_modules") yield* files(full);
        } else if (path.extname(entry.name) in SCRIPT_KIND && !/\.test\.mjs$/.test(entry.name)) yield full;
    }
}

/** 一个文件里带汉字的字面量与 JSX 文本: [行号, 文字]. */
export function hanLiterals(file) {
    const text = readFileSync(file, "utf8");
    if (text.slice(0, 2000).includes(ALLOW_FILE)) return [];
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, SCRIPT_KIND[path.extname(file)]);
    const lines = text.split("\n");
    const found = [];
    const visit = (node) => {
        const literal =
            ts.isStringLiteral(node) ||
            ts.isNoSubstitutionTemplateLiteral(node) ||
            ts.isTemplateHead(node) ||
            ts.isTemplateMiddle(node) ||
            ts.isTemplateTail(node) ||
            ts.isJsxText(node);
        if (literal && HAN.test(node.text)) {
            const line = source.getLineAndCharacterOfPosition(node.getStart(source)).line;
            if (!lines[line]?.includes(ALLOW) && !lines[line - 1]?.includes(ALLOW))
                found.push([line + 1, node.text.trim().replace(/\s+/g, " ")]);
        }
        ts.forEachChild(node, visit);
    };
    visit(source);
    return found;
}

function offenders() {
    const out = [];
    for (const { dir, dictionary } of SOURCES) {
        const root = path.join(REPO, dir);
        for (const file of files(root)) {
            const rel = path.relative(root, file).replaceAll("\\", "/");
            if (dictionary.test(rel)) continue;
            for (const [line, text] of hanLiterals(file)) out.push(`${dir}/${rel}:${line} ${text}`);
        }
    }
    return out;
}

test("string literals and JSX text outside the dictionaries contain no Chinese characters", () => {
    const found = offenders();
    assert.deepEqual(found, [], `${found.length} hardcoded Chinese literals:\n${found.join("\n")}`);
});

if (process.argv.includes("--list")) console.log(offenders().join("\n"));
