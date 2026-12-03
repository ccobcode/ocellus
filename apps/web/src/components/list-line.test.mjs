// 刻线列表 (list-line) 守卫:
// 所有刻线列表统一收敛到 components/list-line.tsx (ListLine / ListLineRow / ListLineAction / listLineHead),
// 不再保留旧的平行定义 (foldList, foldRow, foldRowHead, BandList, BandRow),
// 也不在业务页面手工拼接 "-mx-2 ... w-[calc(100%+1rem)]" 悬停行头.
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const SRC = path.join(path.dirname(fileURLToPath(import.meta.url)), "..");

function* sources(dir) {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) yield* sources(full);
        else if (/\.tsx?$/.test(entry.name)) yield full;
    }
}

test("legacy parallel list-line primitives (foldList, foldRow, foldRowHead, BandList, BandRow) are gone", () => {
    const legacy = /\b(foldList|foldRow|foldRowHead|BandList|BandRow)\b/;
    const hits = [...sources(SRC)]
        .filter((file) => legacy.test(readFileSync(file, "utf8")))
        .map((file) => path.relative(SRC, file));
    assert.deepEqual(hits, []);
});

test("list-line gutter bleed (-mx-2 with calc(100%+1rem)) lives only in shared list-line", () => {
    const bleed = /w-\[calc\(100%\+1rem\)\]/;
    const hits = [...sources(SRC)]
        .filter((file) => bleed.test(readFileSync(file, "utf8")))
        .map((file) => path.relative(SRC, file));
    assert.deepEqual(hits, []);
});
