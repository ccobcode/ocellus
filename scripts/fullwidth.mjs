#!/usr/bin/env node
// 全角标点扫描与修复, 覆盖仓库内受版本控制的文本文件 (含 .md); --staged 只看暂存的文件, --fix 就地换成半角.
import { execFileSync } from "node:child_process";
import { readFileSync, statSync, writeFileSync } from "node:fs";

// 全角区段 (码位): 全角 ASCII, 顿号与句号, 书名号与括号, 中文引号.
const RANGES = [
    [0xff01, 0xff5e],
    [0x3001, 0x3002],
    [0x3008, 0x3011],
    [0x201c, 0x201d],
    [0x2018, 0x2019],
];
const FULLWIDTH = new RegExp(
    `[${RANGES.map(([from, to]) => `${String.fromCodePoint(from)}-${String.fromCodePoint(to)}`).join("")}]`,
    "gu",
);

const EXTRA = {
    0x3002: ".",
    0x3001: ",",
    0x3008: "<",
    0x3009: ">",
    0x300a: "<",
    0x300b: ">",
    0x300c: '"',
    0x300d: '"',
    0x300e: '"',
    0x300f: '"',
    0x3010: "[",
    0x3011: "]",
    0x201c: '"',
    0x201d: '"',
    0x2018: "'",
    0x2019: "'",
};

const BINARY =
    /\.(png|jpe?g|gif|webp|ico|bmp|tiff?|woff2?|ttf|otf|eot|pdf|zip|gz|tgz|bz2|xz|7z|rar|mp4|webm|mp3|wav|wasm|db|sqlite3?|bin)$/i;
// 面向外部读者的中文 README 采用标准全角标点, 不纳入半角扫描.
const EXEMPT = new Set(["README.zh-CN.md"]);

function toAscii(ch) {
    const cp = ch.codePointAt(0);
    if (cp >= 0xff01 && cp <= 0xff5e) return String.fromCharCode(cp - 0xfee0);
    return EXTRA[cp] ?? ch;
}

function readable(filePath) {
    if (BINARY.test(filePath)) return null;
    try {
        if (!statSync(filePath).isFile()) return null;
        const text = readFileSync(filePath, "utf8");
        return text.includes("\0") ? null : text;
    } catch {
        return null;
    }
}

const fix = process.argv.includes("--fix");
const staged = process.argv.includes("--staged");
const root = execFileSync("git", ["rev-parse", "--show-toplevel"], { encoding: "utf8" }).trim();
const files = execFileSync(
    "git",
    staged
        ? ["diff", "--cached", "--name-only", "-z", "--diff-filter=ACMR"]
        : ["ls-files", "-z", "--cached", "--others", "--exclude-standard"],
    { encoding: "utf8", cwd: root },
)
    .split("\0")
    .filter(Boolean);

let total = 0;
let dirty = 0;
for (const filePath of files) {
    if (EXEMPT.has(filePath)) continue;
    const text = readable(filePath);
    if (text === null) continue;
    const hits = text.split("\n").flatMap((line, index) =>
        [...line.matchAll(FULLWIDTH)].map((match) => ({
            line: index + 1,
            column: match.index + 1,
            char: match[0],
        })),
    );
    if (hits.length === 0) continue;
    total += hits.length;
    dirty++;
    if (fix) {
        writeFileSync(filePath, text.replace(FULLWIDTH, toAscii));
        console.log(`fixed  ${filePath}  (${hits.length})`);
        continue;
    }
    for (const hit of hits) {
        const cp = hit.char.codePointAt(0).toString(16).toUpperCase().padStart(4, "0");
        console.log(
            `${filePath}:${hit.line}:${hit.column}  ${hit.char} (U+${cp}) -> ${JSON.stringify(toAscii(hit.char))}`,
        );
    }
}

if (fix) {
    console.log(`\nFixed ${dirty} files.`);
} else if (total > 0) {
    console.error(
        `\nFound ${total} fullwidth punctuation marks in ${dirty} files. Run make fix-punct to convert them.`,
    );
    process.exit(1);
} else {
    console.log(`Checked ${files.length} files, no fullwidth punctuation found.`);
}
