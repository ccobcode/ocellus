import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("..", import.meta.url));
const walk = (dir) =>
    readdirSync(join(root, dir), { withFileTypes: true }).flatMap((entry) =>
        entry.isDirectory() ? walk(join(dir, entry.name)) : /\.jsx?$/.test(entry.name) ? [join(dir, entry.name)] : [],
    );

/**
 * 界面与会话里看得到的文案：面板，Automator 发进会话的文字，Automator 写给宿主的原因，路由的提示、清单里的分区名与角色说明，
 * @ 引用的标签与附给模型的内容。
 */
const COPY = [
    ...walk("web/motive"),
    "src/messages.js",
    "src/planner-texts.js",
    "src/automator.js",
    "src/api.js",
    "src/index.js",
    "src/roles.js",
    "src/mentions.js",
];
/** 文案里的中文片段：字符串与 JSX 文本里含汉字，不跨引号，尖括号与花括号的一段（注释行不算）。 */
function spans(file) {
    return readFileSync(join(root, file), "utf8")
        .split("\n")
        .flatMap((line, index) => {
            const text = line.trim();
            if (/^(\/\/|\*|\/\*|\{\/\*)/.test(text)) return [];
            const code = line.replace(/\s\/\/\s.*$/, "");
            return (code.match(/[^"'`<>{}\n]*[一-鿿][^"'`<>{}\n]*/gu) ?? []).map((span) => ({
                at: `${file}:${index + 1}`,
                span,
            }));
        });
}

test("terminology: UI and session copy use glossary terms, not colloquialisms; creation uses the console's verb for 'New'", () => {
    const COLLOQUIAL = [
        "催一下",
        "接着做",
        "在跑",
        "没做完",
        "卡住",
        "卡在",
        "不回应也会继续",
        "已按默认推进",
        "出错",
        "用时",
        "花费",
        "看证据",
        "看会话",
        "按状态看",
        "开工",
        "派任务",
        "没有动静",
        "拍板",
        "知道了",
        "弯路",
        "收件箱",
        "待你决定",
        "添加目标",
        "目标已添加",
    ];
    const hits = COPY.flatMap(spans).flatMap(({ at, span }) =>
        COLLOQUIAL.filter((word) => span.includes(word)).map((word) => `${at} ${word}: ${span.trim()}`),
    );
    assert.deepEqual(hits, []);
});
