// 异步调用不漏 await: src/ 里对异步函数与异步方法的调用, 要么 await, 要么 return, void 或作箭头函数的返回值交出去.
// 异步的集合按运行时取, 不靠猜: Store (连同混入的 store-*.js 方法), 各模块导出的类与方法表里的 async 方法, 各模块导出的 async 函数.
// 方法调用只看 Store 一类的接收者 (this, scope, *store, *stores), 免得同名的同步方法 (如 Hash.update) 误报.
// biome 的 noFloatingPromises 看不到 Object.assign 混入 Store 的方法, 所以在这里查.
import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const SRC = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "src");
/** 入口 (index.js) 一导入就起边车, 不在导入之列; 它的调用照样查. */
const ENTRY = "index.js";
const HANDLED = /(?:^|[^\w$])(?:await|return|void|yield)$|=>$/;
const STORE_RECEIVER = /^(?:this|scope|\w*[sS]tores?)$/;

const sources = () => {
    const out = [];
    const walk = (dir) => {
        for (const entry of readdirSync(dir, { withFileTypes: true })) {
            const file = path.join(dir, entry.name);
            if (entry.isDirectory()) walk(file);
            else if (file.endsWith(".js")) out.push(file);
        }
    };
    walk(SRC);
    return out.sort();
};

const isAsync = (value) => typeof value === "function" && value.constructor.name === "AsyncFunction";

/** 异步方法名与异步函数名. */
async function asyncNames(files) {
    const methods = new Set();
    const functions = new Set();
    const addProto = (proto) => {
        for (
            ;
            proto && proto !== Object.prototype && proto !== Function.prototype;
            proto = Object.getPrototypeOf(proto)
        )
            for (const key of Object.getOwnPropertyNames(proto))
                if (isAsync(Object.getOwnPropertyDescriptor(proto, key).value)) methods.add(key);
    };
    for (const file of files) {
        if (path.basename(file) === ENTRY && path.dirname(file) === SRC) continue;
        for (const value of Object.values(await import(pathToFileURL(file)))) {
            if (isAsync(value)) functions.add(value.name);
            else if (typeof value === "function" && /^class\b/.test(Function.prototype.toString.call(value)))
                addProto(value.prototype);
            else if (value && typeof value === "object" && !Array.isArray(value))
                for (const [key, item] of Object.entries(value)) if (isAsync(item)) methods.add(key);
        }
    }
    return { methods, functions };
}

/** 源码去掉注释与字符串的内容 (换成空格, 行号不变); 模板字符串里的 ${...} 表达式保留. */
export function code(source) {
    let out = "";
    const blank = (text) => text.replace(/[^\n]/g, " ");
    const stack = []; // 模板字符串里嵌着的 ${...} 的花括号层数
    let i = 0;
    const template = () => {
        // 从 ` 之后读到 ` 或 ${
        const start = i;
        while (i < source.length) {
            if (source[i] === "\\") i += 2;
            else if (source[i] === "`") {
                out += blank(source.slice(start, i)) + "`";
                i++;
                return;
            } else if (source[i] === "$" && source[i + 1] === "{") {
                out += `${blank(source.slice(start, i))}\${`;
                i += 2;
                stack.push(0);
                return;
            } else i++;
        }
        out += blank(source.slice(start));
    };
    while (i < source.length) {
        const c = source[i];
        const next = source[i + 1];
        if (c === "/" && next === "/") {
            const end = source.indexOf("\n", i);
            const stop = end < 0 ? source.length : end;
            out += blank(source.slice(i, stop));
            i = stop;
        } else if (c === "/" && next === "*") {
            const stop = source.indexOf("*/", i + 2) + 2;
            out += blank(source.slice(i, stop));
            i = stop;
        } else if (c === '"' || c === "'") {
            let j = i + 1;
            while (j < source.length && source[j] !== c) j += source[j] === "\\" ? 2 : 1;
            out += `${c}${blank(source.slice(i + 1, j))}${c}`;
            i = j + 1;
        } else if (c === "`") {
            out += "`";
            i++;
            template();
        } else if (stack.length && c === "{") {
            stack[stack.length - 1]++;
            out += c;
            i++;
        } else if (stack.length && c === "}") {
            if (stack[stack.length - 1] === 0) {
                stack.pop();
                out += "}";
                i++;
                template();
            } else {
                stack[stack.length - 1]--;
                out += c;
                i++;
            }
        } else {
            out += c;
            i++;
        }
    }
    return out;
}

/** 方法调用 .name( 的接收者从哪开始 (往回跨过标识符, 点, ?. 与成对的括号). */
function receiverStart(text, i) {
    for (;;) {
        while (i >= 0 && /[\w$?.]/.test(text[i])) i--;
        if (text[i] !== ")" && text[i] !== "]") return i;
        const close = text[i];
        const open = close === ")" ? "(" : "[";
        for (let depth = 0; i >= 0; i--) {
            if (text[i] === close) depth++;
            else if (text[i] === open && --depth === 0) {
                i--;
                break;
            }
        }
    }
}

const before = (text, i) => {
    while (i >= 0 && /\s/.test(text[i])) i--;
    return text.slice(Math.max(0, i - 8), i + 1);
};

/** 一份源码里没交出去的异步调用: [{line, call}]. */
export function floatingCalls(source, { methods, functions }) {
    const text = code(source);
    const lineOf = (index) => text.slice(0, index).split("\n").length;
    const found = [];
    for (const match of text.matchAll(/\.([\w$]+)\s*\(/g)) {
        if (!methods.has(match[1])) continue;
        const start = receiverStart(text, match.index - 1);
        const receiver = (text.slice(start + 1, match.index).match(/^[\w$]+/) ?? [""])[0];
        if (STORE_RECEIVER.test(receiver) && !HANDLED.test(before(text, start)))
            found.push({
                line: lineOf(match.index),
                call: `${text.slice(start + 1, match.index).trim()}.${match[1]}()`,
            });
    }
    for (const match of text.matchAll(/(?<![\w$.])([\w$]+)\s*\(/g)) {
        if (!functions.has(match[1])) continue;
        const prev = before(text, match.index - 1);
        if (/(?:^|[^\w$])(?:function\*?|async)$/.test(prev)) continue; // 定义, 不是调用
        if (!HANDLED.test(prev)) found.push({ line: lineOf(match.index), call: `${match[1]}()` });
    }
    return found;
}

test("the check itself: an unawaited call is found, awaited / returned / voided / arrow-returned calls and text in strings or comments are not", () => {
    const names = { methods: new Set(["update"]), functions: new Set(["refreshCold"]) };
    const source = `
async function f(store) {
    store.update("a");
    await store.update("b");
    void this.update("c");
    const g = () => this.update("d");
    refreshCold(store);
    // store.update("comment")
    const s = "store.update('string')";
    const t = \`\${await store.update("e")} and store.update(text)\`;
    createHash("sha256").update("not a store");
    return refreshCold(store);
}
async function refreshCold() {}`;
    assert.deepEqual(floatingCalls(source, names), [
        { line: 3, call: "store.update()" },
        { line: 7, call: "refreshCold()" },
    ]);
});

test("every async call into the store, the db and module functions in src/ is awaited, returned or voided", async () => {
    const files = sources();
    const names = await asyncNames(files);
    assert.ok(names.methods.has("update") && names.methods.has("_run") && names.functions.has("openStores"));
    const floating = files.flatMap((file) =>
        floatingCalls(readFileSync(file, "utf8"), names).map(
            ({ line, call }) => `${path.relative(SRC, file)}:${line} ${call}`,
        ),
    );
    assert.deepEqual(floating, [], `async calls neither awaited nor handed back:\n${floating.join("\n")}`);
});
