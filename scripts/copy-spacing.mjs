#!/usr/bin/env node
// 控制台文案的中英文之间不留空格. 只看字面文本 (字符串, 模板字符串, JSX 文本), 注释不算.
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const ts = createRequire(new URL("../apps/web/package.json", import.meta.url))("typescript");

const REPO = fileURLToPath(new URL("..", import.meta.url));
// 控制台, 设计系统与 Motive (服务端文案与前端面板) 的界面文字.
const ROOTS = ["apps/web/src", "packages/design/src", "plugins/motive/src", "plugins/motive/web/motive"];
const SOURCE = /\.(tsx?|jsx?|mjs)$/;
const HAN = "\\p{Script=Han}";
const WORD = "[\\w.:/-]";

function tighten(text, gap = " +") {
    return text
        .replace(new RegExp(`(?<=${HAN})${gap}(?=${WORD}*[A-Za-z])`, "gu"), "")
        .replace(new RegExp(`(?<=${WORD}*[A-Za-z]${WORD}*)(?<!\\\\[A-Za-z])${gap}(?=${HAN})`, "gu"), "");
}

const isText = (n) =>
    ts.isStringLiteralLike(n) || ts.isTemplateHead(n) || ts.isTemplateMiddle(n) || ts.isTemplateTail(n);

function scan(source, fileName) {
    const kind = fileName.endsWith(".tsx")
        ? ts.ScriptKind.TSX
        : fileName.endsWith(".jsx")
          ? ts.ScriptKind.JSX
          : /\.m?js$/.test(fileName)
            ? ts.ScriptKind.JS
            : ts.ScriptKind.TS;
    const file = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true, kind);
    const hits = [];
    const visit = (node) => {
        const jsx = ts.isJsxText(node);
        if (jsx || isText(node)) {
            const start = jsx ? node.pos : node.getStart(file);
            const raw = source.slice(start, node.end);
            const fixed = tighten(raw, jsx ? "\\s+" : " +");
            if (fixed !== raw) {
                let at = 0;
                while (raw[at] === fixed[at]) at++;
                hits.push({
                    line: file.getLineAndCharacterOfPosition(start + at).line + 1,
                    start,
                    end: node.end,
                    raw,
                    fixed,
                });
            }
        }
        ts.forEachChild(node, visit);
    };
    visit(file);
    return hits;
}

const fix = process.argv.includes("--fix");
let found = 0;
const paths = ROOTS.flatMap((root) =>
    readdirSync(join(REPO, root), { recursive: true })
        .filter((p) => SOURCE.test(p) && !/\.test\./.test(p) && !p.split("/").includes("node_modules"))
        .map((p) => join(root, p)),
);
for (const rel of paths) {
    const filePath = join(REPO, rel);
    let source = readFileSync(filePath, "utf8");
    const hits = scan(source, filePath);
    found += hits.length;
    if (fix) {
        for (const h of hits.toReversed()) source = source.slice(0, h.start) + h.fixed + source.slice(h.end);
        if (hits.length > 0) writeFileSync(filePath, source);
    } else {
        for (const h of hits) console.error(`${rel}:${h.line}: ${h.raw.trim().replace(/\s+/g, " ")}`);
    }
}
if (fix) console.log(`Fixed ${found} strings.`);
if (!fix && found > 0) {
    console.error(`Found ${found} spaces between Chinese and Latin text; run make fix-punct.`);
    process.exit(1);
}
if (!fix) console.log(`Checked ${paths.length} files, no spaces between Chinese and Latin text in strings.`);
