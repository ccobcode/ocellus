// 前端的依赖方向 (见 @docs/architecture.md). 运行时界面在下: base ← window ← editor ← agent ← plugins ← app;
// Ocellus 界面在上, 它是组装根: ocellus/{lib,messages} ← ocellus/window ← ocellus/components ← ocellus/app (含 main.tsx).
// 每个文件只能 import 同层或下层; 上层要让下层用到的东西, 经下层的注册表或插槽登记进去. 运行时界面因此从不 import Ocellus 界面.
// 另守数据层的几条: 宿主接口的路径只在 api 模块里, 没有自定义的数据变更事件, 定时重取只走 refetchInterval, 且只给文件区的兜底与测绘进度.
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, normalize, relative } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const SRC = dirname(fileURLToPath(import.meta.url));
const LAYERS = [
    "base",
    "window",
    "editor",
    "agent",
    "plugins",
    "app",
    "ocellus-base",
    "ocellus-window",
    "ocellus-components",
    "ocellus-app",
];
/** 组装的几层: 认识运行时界面的全部, 不受领域门面的限制. */
const ASSEMBLY = new Set(["app", "ocellus-base", "ocellus-window", "ocellus-components", "ocellus-app"]);

/** 一个文件属于哪一层: Ocellus 的四层, 运行时的领域目录, 插件宿主 (plugins), 运行时的组装 (app), 其余是 base. */
function layerOf(rel) {
    if (rel === "main.tsx" || rel.startsWith("ocellus/app/")) return "ocellus-app";
    if (rel.startsWith("ocellus/components/")) return "ocellus-components";
    if (rel.startsWith("ocellus/window/")) return "ocellus-window";
    if (rel.startsWith("ocellus/")) return "ocellus-base";
    const top = rel.split("/")[0];
    if (top === "window" || top === "editor" || top === "agent" || top === "plugins") return top;
    if (top === "app") return "app";
    return "base";
}

function walk(dir) {
    return readdirSync(dir).flatMap((name) => {
        const p = join(dir, name);
        if (statSync(p).isDirectory()) return name === "node_modules" ? [] : walk(p);
        return /\.(ts|tsx|mjs)$/.test(name) && !name.endsWith(".test.mjs") ? [p] : [];
    });
}

const rel = (file) => relative(SRC, file).replaceAll("\\", "/");

const EXTS = ["", ".ts", ".tsx", ".mjs", ".js", "/index.ts", "/index.tsx"];
const SPEC = /(?:from|import)\s*\(?\s*["']([^"']+)["']/g;

function resolve(file, spec) {
    let base;
    if (spec.startsWith("@/")) base = join(SRC, spec.slice(2));
    else if (spec.startsWith(".")) base = normalize(join(dirname(file), spec));
    else return null;
    for (const ext of EXTS) {
        try {
            if (statSync(base + ext).isFile()) return rel(base + ext);
        } catch {
            // try the next extension
        }
    }
    return null;
}

/**
 * 运行时领域的门面与另外公开的入口 (带 CodeMirror 的代码框单独走, 不进首屏). 领域之间只能引这些; 组装的几层认识全部.
 * 插件宿主是最上面的领域, 只有组装的几层引它, 没有门面. Ocellus 的窗口层也只经它的门面 (ocellus/window/index.ts) 引.
 */
const DOMAINS = ["window", "editor", "agent", "plugins"];
const PUBLIC = new Set([...["window", "editor", "agent"].map((d) => `${d}/index.ts`), "editor/code-field.tsx"]);

/** 违例: 下层 import 上层的每一处 (方向), 与绕开门面的每一处 (门面), 写作 "文件 -> 目标". */
function violations() {
    const direction = new Set();
    const facade = new Set();
    for (const file of walk(SRC)) {
        const from = rel(file);
        const layer = layerOf(from);
        for (const m of readFileSync(file, "utf8").matchAll(SPEC)) {
            const target = resolve(file, m[1]);
            if (!target) continue;
            const to = layerOf(target);
            if (LAYERS.indexOf(to) > LAYERS.indexOf(layer)) direction.add(`${from} -> ${target}`);
            if (DOMAINS.includes(to) && to !== layer && !ASSEMBLY.has(layer) && !PUBLIC.has(target))
                facade.add(`${from} -> ${target}`);
            if (
                to === "ocellus-window" &&
                layer !== "ocellus-window" &&
                layer !== "ocellus-app" &&
                target !== "ocellus/window/index.ts"
            )
                facade.add(`${from} -> ${target}`);
        }
    }
    return { direction, facade };
}

test("frontend layers only depend downwards, and the runtime UI never imports the Ocellus UI", () => {
    assert.deepEqual(
        [...violations().direction].sort(),
        [],
        "upward import: register it through a registry or slot of the lower layer instead",
    );
});

test("domains import each other only through their facades (index.ts)", () => {
    assert.deepEqual(
        [...violations().facade].sort(),
        [],
        "import across domains only from the facade: add the name to that domain's index.ts",
    );
});

test("the guard sees every layer", () => {
    const counts = Object.fromEntries(LAYERS.map((l) => [l, 0]));
    for (const file of walk(SRC)) counts[layerOf(rel(file))]++;
    for (const l of LAYERS) assert.ok(counts[l] > 0, `no files in layer ${l}: the directory layout changed`);
});

/** 写着某段文字的文件 (相对 apps/web/src), 除了 allowed 里的. */
function filesWith(pattern, allowed) {
    return walk(SRC)
        .map(rel)
        .filter((r) => !allowed(r) && pattern.test(readFileSync(join(SRC, r), "utf8")))
        .sort();
}

/** 宿主接口的路径只写在各领域的 api 模块里, 组件与页面只调它们给的 hook 与写函数. */
const API_MODULES =
    /^(agent\/lib\/[^/]+|window\/lib\/[^/]+|editor\/api\.ts|plugins\/runtime\.ts|lib\/api\.ts|lib\/changes\.ts|ocellus\/lib\/api\.ts|ocellus\/lib\/client\.ts)$/;

test("host API paths (/api/v1/) are written only in the domains' api modules", () => {
    assert.deepEqual(
        filesWith(/\/api\/v1\//, (r) => API_MODULES.test(r)),
        [],
        "move the path into the domain's api module and call the hook or write function it exports",
    );
});

test("a host envelope succeeds on any 2xx: success is read with ok(env), never compared with 200", () => {
    assert.deepEqual(
        filesWith(/\bcode\s*[!=]==?\s*20\d\b|\bokCodes\b/, () => false),
        [],
        "the envelope's code equals the HTTP status: read success with ok(env) from lib/api (2xx)",
    );
});

/** 界面命令的事件 (打开会话内搜索, 打开命令面板, 把 ⌃P ⌃N 换成方向键交给控件): 不是数据变了的通知. */
const UI_COMMAND_EVENTS = new Set([
    "agent/harness/workspace/feed-find.tsx",
    "window/command-palette.tsx",
    "keyboard/index.tsx",
]);

test("no custom data-change events: writes refetch URL prefixes instead", () => {
    assert.deepEqual(
        filesWith(/\bdispatchEvent\s*\(|\bnew\s+(Custom)?Event\s*\(/, (r) => UI_COMMAND_EVENTS.has(r)),
        [],
        "writes invalidate reads through the refetch prefixes of the write function (see refetchWhere in lib/use-fetch)",
    );
});

/** 自己定时的: 走钟 (useNow), 插件运行时的开发态自动刷新, 浏览器接管的租约续期 (写操作的心跳, 不是读取). */
const OWN_TIMERS = new Set(["lib/use-now.ts", "plugins/runtime.ts", "ocellus/app/pages/browser-session-detail.tsx"]);

test("no setInterval for refetching: timed reads go through refetchInterval", () => {
    assert.deepEqual(
        filesWith(/\bsetInterval\s*\(/, (r) => OWN_TIMERS.has(r)),
        [],
        "refetch on a timer with the read's refetchInterval (see FetchOptions in lib/use-fetch; it stops while the page is hidden)",
    );
});

/**
 * 定时重取只有两处: 文件区对 Ocellus 看不见的改动的兜底 (editor/api.ts 的 useFilesFallback),
 * 与 Ocellus 对测绘进度的重取 (ocellus/lib/client.ts: 测绘跑着时的测绘与资产列表, 取自心跳的节点在线状态); 读取 hook 只是把选项带给 React Query.
 */
const POLLERS = new Set(["lib/use-fetch.ts", "lib/use-list.ts", "editor/api.ts", "ocellus/lib/client.ts"]);

test("reads refetch on change facts, not on timers: refetchInterval only backs up files changed outside Ocellus and survey progress (jobs and node liveness)", () => {
    assert.deepEqual(
        filesWith(/\brefetchInterval\b/, (r) => POLLERS.has(r)),
        [],
        "the change stream reports changed data (onFact and useFact in lib/changes); do not start another timer",
    );
});
