// 一个键只属于一份词条 (见 @docs/internals/i18n.md): base 与各领域的词条合成整张词表时后合的会盖掉先合的,
// 所以同一种语言里, 同一个键不得出现在两份词条里. 界面文字不用分号: 两件事拆成两句或用逗号连起来.
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const SRC = path.join(path.dirname(fileURLToPath(import.meta.url)), "..");
const KEY = /^\s+"([^"]+)":/gm;

function dictionaries(locale) {
    const domains = readdirSync(SRC, { withFileTypes: true })
        .filter((d) => d.isDirectory())
        .map((d) => path.join(d.name, "messages", `${locale}.ts`));
    return [path.join("i18n", `${locale}.ts`), ...domains].filter((rel) => existsSync(path.join(SRC, rel)));
}

for (const locale of ["en", "zh-CN"]) {
    test(`every ${locale} key belongs to one dictionary`, () => {
        const owner = new Map();
        const clashes = [];
        for (const rel of dictionaries(locale)) {
            for (const [, key] of readFileSync(path.join(SRC, rel), "utf8").matchAll(KEY)) {
                const first = owner.get(key);
                if (first && first !== rel) clashes.push(`${key}: ${first}, ${rel}`);
                else owner.set(key, rel);
            }
        }
        assert.ok(owner.size > 100, `scanned only ${owner.size} keys`);
        assert.deepEqual(clashes, []);
    });
}

for (const locale of ["en", "zh-CN"]) {
    test(`no ${locale} text has a semicolon`, () => {
        // 词条的行 (键行与续写的字符串行) 都以缩进加引号开头
        const hits = dictionaries(locale).flatMap((rel) =>
            readFileSync(path.join(SRC, rel), "utf8")
                .split("\n")
                .filter((line) => /^\s+"/.test(line) && /[;\uff1b]/.test(line))
                .map((line) => `${rel}: ${line.trim()}`),
        );
        assert.deepEqual(hits, []);
    });
}
