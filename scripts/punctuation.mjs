#!/usr/bin/env node
// 中文标点规范：中文语境用全角句内标点（，。、；：？！（）），汉字与英文、数字、占位符之间留一个半角空格；
// 引号、破折号与省略号不作规定。不带参数时校验并逐行列出不合规处，--fix 就地改写，--staged 只看暂存的文件。
// 处理注释、源码与词表里的中文串、规则与模板的中文值、模型可见的 Markdown。测试只处理注释；
// 迁移是不再改动的历史，README 与设计文档不在此列。
import { execFileSync } from "node:child_process";
import { readFileSync, statSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { pathToFileURL } from "node:url";

const HAN = "\\u3400-\\u9fff\\uf900-\\ufaff";
const hasHan = (text) => /[\u3400-\u9fff\uf900-\ufaff]/.test(text);
const FULL = { ",": "，", ".": "。", ";": "；", ":": "：", "?": "？", "!": "！" };

// 整体不动的片段。前一组算作一个英文词，与汉字之间留空格；后一组（引文、转义、标签）不留。
const WORDS = [
    /`[^`\n]+`/, // 行内代码
    /https?:\/\/[A-Za-z0-9\-._~:/?#[\]@!$&'*+,;=%{}]*[A-Za-z0-9/}]/,
    /@docs\/[^\s(),;，。；：、（）"`]*[^\s(),;.:，。；：、（）"`]/, // 文档链接，锚点可含汉字
    /@?\$?\{[^{}\n]*\}/, // 占位符与 @{提及}
    /\*\.[\w.*-]*(?<!\w\.)/, // *.example.com
    /[A-Za-z_][\w.$]*\([^()\u3400-\u9fff\n]*\)/, // 调用 foo(a, b)
].map((re) => re.source);
const ESCAPES = [
    /"[^"\u3400-\u9fff\n]*"/, // 不含汉字的引文
    /\\u[0-9a-fA-F]{4}|\\[^\s\u3400-\u9fff]/,
    /<\/?[A-Za-z][^<>\u3400-\u9fff\n]*>/,
    /\.{3}/,
].map((re) => re.source);
const HELD = new RegExp(`(${WORDS.join("|")})|(${ESCAPES.join("|")})`, "g");
const WORD = "\ue000";
const ESCAPE = "\ue001";
const HOLE = "\ue002"; // 模板串里的 ${}：填进去的可能是词，也可能是空串或整段话，两侧的空格不作要求
const MARKS = new RegExp(`[${WORD}${ESCAPE}]`, "g");

// 工具按半角冒号认的指令。
const DIRECTIVE =
    /(?:\b(?:TODO|FIXME|NOTE|i18n-allow)|\b(?:biome|eslint|prettier|c8|v8)[\w-]*(?: [\w/@-]+)*|@ts-[\w-]+|nolint\S*)$/;

// 行首的注释符、列表符号与编号，行尾的注释收尾：原样保留。
const LEAD = /^\s*(?:\/\/+|\/\*+|\*(?!\/)|#+(?=\s)|--(?=\s))?\s*(?:(?:[-*•]|\d+[.)])\s+)?/;
const TAIL = /\s*(?:\*\/)?\s*$/;

// 成对的半角括号改全角，可以跨行；紧跟在英文或数字后面、里面又没有汉字的是代码。
function parens(text) {
    const out = [...text];
    const stack = [];
    for (let i = 0; i < out.length; i++) {
        if (out[i] === "(") stack.push(i);
        else if (out[i] === ")" && stack.length) {
            const open = stack.pop();
            if (/[\w\])$.]/.test(out[open - 1] ?? "") && !hasHan(out.slice(open, i).join(""))) continue;
            out[open] = "（";
            out[i] = "）";
        }
    }
    return out.join("");
}

function line(text) {
    const lead = LEAD.exec(text)[0];
    const tail = TAIL.exec(text.slice(lead.length))[0];
    let body = text.slice(lead.length, text.length - tail.length);
    if (!hasHan(body) && !/[，。、；：？！（）]/.test(body)) return text;
    // 句内标点紧跟在词后，后面是空格、行尾、汉字或收尾的引号括号；a::b、:name、*.go 与单独的 ? 都不满足。
    body = body.replace(/(?<=\S)([,.;:?!])(?=\s|$|["'”’」』）]|\*\*|[\u3400-\u9fff（])/g, (mark, _, at) => {
        const before = body.slice(0, at);
        const after = body.slice(at + 1);
        const prev = before.at(-1);
        const next = after.trimStart()[0] ?? "";
        if (/[,.;:?!]/.test(prev) && !(mark === "." && /\s\?$/.test(before))) return mark;
        if (/["'*]/.test(after[0] ?? "") && !/[\u3400-\u9fff）}\ue000-\ue002\w]/.test(prev)) return mark;
        // Host: x、TODO: x 这类英文键不算中文语境。
        if (mark === ":" && /[\w)\]>]/.test(prev) && !/[\u3400-\u9fff（"“\ue000-\ue002]/.test(next)) return mark;
        if (mark === ":" && DIRECTIVE.test(before)) return mark;
        return FULL[mark];
    });
    body = body
        .replace(/[ \t]*([，。、；：？！）])[ \t]*/g, "$1")
        .replace(/[ \t]*（[ \t]*/g, "（")
        .replace(new RegExp(`([${HAN}])([A-Za-z0-9$@#${WORD}])`, "g"), "$1 $2")
        .replace(new RegExp(`([A-Za-z0-9%${WORD}])([${HAN}])`, "g"), "$1 $2");
    return lead + body + tail;
}

export function normalize(text) {
    if (!hasHan(text)) return text;
    const held = [];
    const masked = text.replace(HELD, (m, word) => {
        held.push(m);
        return word ? WORD : ESCAPE;
    });
    const out = parens(masked).split("\n").map(line).join("\n");
    let next = 0;
    return out.replace(MARKS, () => held[next++]);
}

function rewrite(source, ranges) {
    ranges.sort((a, b) => a[0] - b[0]);
    let out = "";
    let at = 0;
    for (const [start, end, text] of ranges) {
        if (start < at) continue;
        out += source.slice(at, start) + (text ?? normalize(source.slice(start, end)));
        at = end;
    }
    return out + source.slice(at);
}

// 紧挨着的整行注释并成一段，跨行的括号才配得上对。
function joinComments(source, ranges) {
    const joined = [];
    for (const [start, end] of ranges.sort((a, b) => a[0] - b[0])) {
        const last = joined.at(-1);
        const own = /^[ \t]*$/.test(source.slice(source.lastIndexOf("\n", start - 1) + 1, start));
        if (last && own && last[2] && /^[ \t]*\r?\n[ \t]*$/.test(source.slice(last[1], start))) last[1] = end;
        else joined.push([start, end, own]);
    }
    return joined.filter(([start, end]) => hasHan(source.slice(start, end))).map(([start, end]) => [start, end]);
}

let ts;
function script(source, file, strings) {
    ts ??= createRequire(new URL("../apps/web/package.json", import.meta.url))("typescript");
    const kind = { ts: "TS", tsx: "TSX", jsx: "JSX" }[file.split(".").pop()] ?? "JS";
    const tree = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, ts.ScriptKind[kind]);
    const comments = new Map();
    const copy = [];
    const collect = (found) => found?.forEach((r) => comments.set(r.pos, [r.pos, r.end]));
    const visit = (node) => {
        if (node.kind !== ts.SyntaxKind.JsxText) {
            collect(ts.getLeadingCommentRanges(source, node.pos));
            collect(ts.getTrailingCommentRanges(source, node.end));
        }
        if (strings) {
            if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node))
                copy.push([node.getStart(tree) + 1, node.end - 1]);
            else if (ts.isJsxText(node)) copy.push([node.pos, node.end]);
            else if (ts.isTemplateExpression(node)) copy.push(...template(node, source, tree));
        }
        ts.forEachChild(node, visit);
    };
    visit(tree);
    const inCopy = ([start]) => copy.some(([from, to]) => start >= from && start < to);
    return rewrite(source, [
        ...joinComments(
            source,
            [...comments.values()].filter((r) => !inCopy(r)),
        ),
        ...copy,
    ]);
}

// 模板串整句一起看：${} 当作一个词，改完再拆回各段，表达式里的代码不动。
function template(node, source, tree) {
    const parts = [node.head, ...node.templateSpans.map((span) => span.literal)].map((part) => [
        part.getStart(tree) + 1,
        part.end - (part.kind === ts.SyntaxKind.TemplateTail ? 1 : 2),
    ]);
    const texts = normalize(parts.map(([start, end]) => source.slice(start, end)).join(HOLE)).split(HOLE);
    if (texts.length !== parts.length) throw new Error("template holes lost");
    return parts.map(([start, end], i) => [start, end, texts[i]]);
}

function go(source) {
    const comments = [];
    const token = /"(?:\\.|[^"\\\n])*"|`[^`]*`|'(?:\\.|[^'\\\n])+'|\/\/[^\n]*|\/\*[\s\S]*?\*\//g;
    for (const m of source.matchAll(token)) if (/^\/[/*]/.test(m[0])) comments.push([m.index, m.index + m[0].length]);
    return rewrite(source, joinComments(source, comments));
}

const css = (source) => source.replace(/\/\*[\s\S]*?\*\//g, normalize);
const hash = (source) => source.replace(/^[ \t]*#.*$/gm, normalize);

// 键不动；引号内按原样的引号改；块标量按行处理。
function yaml(source) {
    return source.replace(/^([ \t]*(?:- +)?(?:[\w.-]+:[ \t]+)?)(.*)$/gm, (all, head, value) =>
        /^[>|&*]/.test(value) ? all : head + normalize(value),
    );
}

function json(source) {
    return source.replace(/(:\s*)"((?:\\.|[^"\\])*)"/g, (_, head, value) => `${head}"${normalize(value)}"`);
}

function markdown(source) {
    const front = /^---\n[\s\S]*?\n---\n/.exec(source)?.[0] ?? "";
    let fenced = false;
    const lines = source
        .slice(front.length)
        .split("\n")
        .map((text) => {
            const fence = /^\s*(```|~~~)/.test(text);
            if (fence) fenced = !fenced;
            return fence || fenced ? text : normalize(text);
        });
    return yaml(front) + lines.join("\n");
}

const TEST = /(\.(test|spec)\.[cm]?[jt]sx?|_test\.go)$|(^|\/)(test|testdata|fixtures|console-browser)\//;
const MODEL_MARKDOWN =
    /^(plugins\/motive\/(prompts|templates|skills)|apps\/server\/internal\/plugin|apps\/server\/runtime\/internal)\/.*\.md$/;

export function transform(file, source) {
    const test = TEST.test(file);
    if (/\.[cm]?[jt]sx?$/.test(file)) return script(source, file, !test);
    if (/\.go$/.test(file)) return go(source);
    if (/\.css$/.test(file)) return css(source);
    if (/\.(py|sh|toml|example)$|(^|\/)(Makefile|Dockerfile|\.\w+ignore)$|^\.githooks\//.test(file))
        return hash(source);
    if (test) return source;
    if (/\.ya?ml$/.test(file)) return yaml(source);
    if (/\.json$/.test(file)) return json(source);
    if (MODEL_MARKDOWN.test(file)) return markdown(source);
    return source;
}

function main() {
    const fix = process.argv.includes("--fix");
    const root = execFileSync("git", ["rev-parse", "--show-toplevel"], { encoding: "utf8" }).trim();
    const list = process.argv.includes("--staged")
        ? ["diff", "--cached", "--name-only", "-z", "--diff-filter=ACMR"]
        : ["ls-files", "-z", "--cached", "--others", "--exclude-standard"];
    const files = execFileSync("git", list, { encoding: "utf8", cwd: root }).split("\0").filter(Boolean);
    let bad = 0;
    for (const file of files) {
        const path = `${root}/${file}`;
        if (!statSync(path, { throwIfNoEntry: false })?.isFile()) continue;
        const source = readFileSync(path, "utf8");
        if (source.includes("\0") || !hasHan(source)) continue;
        const fixed = transform(file, source);
        if (fixed === source) continue;
        bad++;
        if (fix) {
            writeFileSync(path, fixed);
            continue;
        }
        const want = fixed.split("\n");
        source.split("\n").forEach((text, i) => {
            if (text !== want[i]) console.error(`${file}:${i + 1}\n  - ${text.trim()}\n  + ${want[i].trim()}`);
        });
    }
    if (fix) console.log(`Normalized Chinese punctuation in ${bad} files`);
    else if (bad) {
        console.error(`\n${bad} files break the Chinese punctuation convention. Run make fix-punct.`);
        process.exitCode = 1;
    } else console.log(`Checked ${files.length} files, Chinese punctuation follows the convention`);
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) main();
