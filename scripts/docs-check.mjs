#!/usr/bin/env node
// 检查 README* 与 AGENTS.md: 相对链接指向存在的文件, 指向本仓库 .md 的锚点对上标题.
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const files = ["README.md", "README.zh-CN.md", "AGENTS.md"].map((f) => path.join(ROOT, f)).filter((f) => existsSync(f));

const stripCode = (text) =>
    text.replace(/^(```|~~~)[\s\S]*?^\1/gm, (block) => block.replace(/[^\n]/g, "")).replace(/`[^`\n]*`/g, "");

const slugCache = new Map();
function slugs(file) {
    if (!slugCache.has(file)) {
        const seen = new Map();
        const out = new Set();
        for (const [, heading] of stripCode(readFileSync(file, "utf8")).matchAll(/^#{1,6}\s+(.+?)\s*#*\s*$/gm)) {
            const base = heading
                .replace(/<[^>]+>/g, "")
                .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
                .toLowerCase()
                .replace(/[^\p{L}\p{N}\p{M}\p{Pc}\- ]/gu, "")
                .replace(/ /g, "-");
            const n = seen.get(base) ?? 0;
            seen.set(base, n + 1);
            out.add(n ? `${base}-${n}` : base);
        }
        slugCache.set(file, out);
    }
    return slugCache.get(file);
}

const link = /\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g;
const problems = [];
for (const f of files) {
    const rel = path.relative(ROOT, f);
    const text = readFileSync(f, "utf8");
    for (const m of stripCode(text).matchAll(link)) {
        if (/^[a-zA-Z][a-zA-Z+.-]*:/.test(m[1]) || m[1].startsWith("/")) continue;
        const [target, fragment] = m[1].split("#");
        const abs = target ? path.resolve(path.dirname(f), target) : f;
        if (!existsSync(abs)) problems.push(`${rel}: broken link ${m[1]}`);
        else if (fragment && abs.endsWith(".md") && !slugs(abs).has(decodeURIComponent(fragment)))
            problems.push(`${rel}: no heading for anchor ${m[1]}`);
    }
}
for (const p of problems) console.error(p);
console.log(`Checked ${files.length} docs, ${problems.length ? `${problems.length} problems` : "no problems"}.`);
process.exit(problems.length ? 1 : 0);
