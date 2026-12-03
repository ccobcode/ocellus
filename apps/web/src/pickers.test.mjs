// 选项取自别的表的选择 (组织, 网络平面, 节点, 资源, 主机, 网桥, 团队 ...) 一律是按输入现查的搜索下拉 (见 @docs/internals/console.md 视觉):
// 表单里是 @ocellus/design 的 SearchSelect, 工具栏是 FilterSearchSelect. 一次列出整张表的普通下拉会随记录增多失控; 这里守住最常见的退化写法:
// 普通的 Select 或 FilterSelect 的选项值是记录的数字编号 (String(x.id)). 浏览器检查 (scripts/console-browser/checks/pickers.mjs) 逐个打开现有的搜索下拉.
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const DIRS = ["apps/web/src", "packages/design/src", "plugins/motive/web/motive"];

function walk(dir) {
    return readdirSync(dir).flatMap((name) => {
        const p = join(dir, name);
        if (statSync(p).isDirectory()) return name === "node_modules" || name === "dist" ? [] : walk(p);
        return /\.(tsx|jsx)$/.test(name) ? [p] : [];
    });
}

/** 一个记录的数字编号当作选项值: String(org.id), String(net.id) ... */
const RECORD_ID = /String\(\s*[\w.]+\.id\s*\)/;

/** 违例: 普通下拉的一项 (SelectItem) 或工具栏的 FilterSelect 以记录编号为值, 写作 "文件:行". */
export function plainRecordPickers(source) {
    const out = [];
    const line = (at) => source.slice(0, at).split("\n").length;
    for (const m of source.matchAll(/<SelectItem\b[^>]*>/g)) {
        if (RECORD_ID.test(m[0])) out.push(line(m.index));
    }
    for (const m of source.matchAll(/<FilterSelect\b[\s\S]*?\/>/g)) {
        if (RECORD_ID.test(m[0])) out.push(line(m.index));
    }
    return out;
}

test("pickers of another table's records search as you type: no plain Select or FilterSelect lists records by id", () => {
    const found = DIRS.flatMap((dir) =>
        walk(join(ROOT, dir)).flatMap((file) =>
            plainRecordPickers(readFileSync(file, "utf8")).map((at) => `${relative(ROOT, file)}:${at}`),
        ),
    );
    assert.deepEqual(found, [], "use SearchSelect (forms) or FilterSearchSelect (toolbars) with useOptionSearch");
});

test("the guard recognises a records select and leaves closed sets alone", () => {
    assert.equal(
        plainRecordPickers(
            `{orgs.map((org) => (<SelectItem key={org.id} value={String(org.id)}>{org.name}</SelectItem>))}`,
        ).length,
        1,
    );
    assert.equal(
        plainRecordPickers(
            `<FilterSelect label="Team" value={v} onChange={set} options={teams.map((tm) => ({ key: String(tm.id), label: tm.name }))} />`,
        ).length,
        1,
    );
    assert.deepEqual(plainRecordPickers(`<SelectItem key={k} value={k}>{t(\`kind.\${k}\`)}</SelectItem>`), []);
    assert.deepEqual(
        plainRecordPickers(
            `<FilterSelect label="Kind" value={v} onChange={set} options={KINDS.map((k) => ({ key: k, label: k }))} />`,
        ),
        [],
    );
});
