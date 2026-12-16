// 构建前端产物 web/dist/{index.js, index.css} (仅宿主运行时单例作 external, CSS 直接取 @ocellus/design/preset.css); 供 build:web / pack.mjs / dev.mjs 共用.
import { build } from "esbuild";
import { readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import postcss from "postcss";
import tailwindcss from "@tailwindcss/postcss";

const here = dirname(fileURLToPath(import.meta.url));
const dist = resolve(here, "dist");
const HOST = ["react", "react/jsx-runtime", "sonner", "@ocellus/design", "@ocellus/runtime"];
// esbuild 的 external 连带包内子路径; 这里只放过宿主提供的单例本身, 设计包的纯函数子路径 (如 @ocellus/design/keywords) 并入产物.
const hostSingletons = {
    name: "host-singletons",
    setup(build) {
        build.onResolve(
            { filter: /^(react|react\/jsx-runtime|sonner|@ocellus\/design|@ocellus\/runtime)$/ },
            (args) => ({
                path: args.path,
                external: true,
            }),
        );
    },
};

export async function buildWeb() {
    // 先清空 dist: 防止上次产物残留进打包, 构建失败时保持空目录以阻断打包.
    rmSync(dist, { recursive: true, force: true });
    const result = await build({
        entryPoints: { index: resolve(here, "motive/index.jsx") },
        outdir: dist,
        bundle: true,
        format: "esm",
        jsx: "automatic",
        target: "es2022",
        minify: true,
        plugins: [hostSingletons],
        metafile: true,
        logLevel: "info",
    });
    // 前端依赖边界: 仅允许宿主 import map 提供的运行时单例作为裸 import.
    const imports = Object.values(result.metafile.outputs).flatMap((o) => o.imports.map((i) => i.path));
    const stray = imports.filter((p) => !HOST.includes(p));
    if (stray.length) throw new Error(`bundle imports modules the host does not provide: ${stray.join(", ")}`);
    // 宿主路由一律经 SPI 获取 (useWorkspaceTeams, pluginPath 等), 禁止硬编码 /api/v1/.
    if (readFileSync(resolve(dist, "index.js"), "utf8").includes("/api/v1/"))
        throw new Error(
            "bundle hard-codes the host API path (/api/v1/): take host data and plugin route paths from @ocellus/runtime",
        );

    const entry = resolve(here, "motive.css");
    const css = await postcss([tailwindcss({ base: here })]).process(readFileSync(entry, "utf8"), { from: entry });
    writeFileSync(resolve(dist, "index.css"), css.css);
    console.log(`index.css: ${css.css.length} bytes`);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) await buildWeb();
