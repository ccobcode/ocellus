// 空状态的规格 (见 empty-state.tsx 开头) 的两条守卫:
// "从没有过" 的那一句只在 list.never 一处, 各处传名词 (ListEmpty kind="never", 或在 EmptyRow 与行里的事实写 t("list.never", { noun }));
// 筛选后为空的图标 SearchX 只在 empty-state.tsx 里: 筛选后为空一律用 ListEmpty kind="filtered" 或 MenuEmpty.
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const SRC = path.join(path.dirname(fileURLToPath(import.meta.url)), "..");
const ENTRY = /^\s+"([^"]+)":\s*(["'])(.*)\2,\s*$/gm;

/** "从没有过" 那句的样子 (句中出现也算); 简中旧写法 "暂无" 也算. */
const NEVER = { en: /\b(no|nothing|hasn't|haven't)\b.*\byet\.?$/i, "zh-CN": /还没有|暂无/ };
/** 留下的: 引用菜单按分区名写 (分区名是首字母大写的专名), 会话时间线的空会话是规格里的例外. 宿主报错 (errors.*) 不是空状态. */
const ALLOW = new Set(["list.never", "mention.none", "feed.empty"]);

function dictionaries(locale) {
    const domains = readdirSync(SRC, { withFileTypes: true })
        .filter((d) => d.isDirectory())
        .map((d) => path.join(d.name, "messages", `${locale}.ts`));
    return [path.join("i18n", `${locale}.ts`), ...domains].filter((rel) => existsSync(path.join(SRC, rel)));
}

function* sources(dir) {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) yield* sources(full);
        else if (/\.tsx?$/.test(entry.name)) yield full;
    }
}

for (const locale of ["en", "zh-CN"]) {
    test(`${locale}: the "No {noun} yet" sentence lives only in list.never`, () => {
        const hits = [];
        for (const rel of dictionaries(locale)) {
            for (const [, key, , value] of readFileSync(path.join(SRC, rel), "utf8").matchAll(ENTRY)) {
                if (key.startsWith("errors.") || ALLOW.has(key)) continue;
                if (NEVER[locale].test(value)) hits.push(`${rel} ${key}: ${value}`);
            }
        }
        assert.deepEqual(hits, []);
    });
}

test("the filtered-to-empty icon (SearchX) is used only by the shared empty-state components", () => {
    const hits = [...sources(SRC)]
        .filter((file) => /\bSearchX\b/.test(readFileSync(file, "utf8")))
        .map((file) => path.relative(SRC, file));
    assert.deepEqual(hits, []);
});
