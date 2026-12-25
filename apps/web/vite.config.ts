import { createReadStream } from "node:fs";
import { createHash } from "node:crypto";
import { cp, readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import tailwind from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv } from "vite";
import { themeInitScript } from "./src/window/lib/theme-script.ts";

const root = fileURLToPath(new URL(".", import.meta.url));
const designDir = path.resolve(root, "../../packages/design");
/** 插件前端的宿主单例 shim（@ocellus/design 的 runtime/ 加上生成的 design.js），伺服在 /plugin-runtime/*. */
const runtimeDir = path.join(designDir, "runtime");
/** 构建产物写进安装根的 web/（开发时安装根是仓库的 deploy/），后端从这里伺服控制台。 */
const outDir = path.resolve(root, "../../deploy/web");
/** 版本号的唯一来源是仓库根的 package.json（同 Makefile），构建时写进界面。 */
const { version } = JSON.parse(await readFile(path.join(root, "../../package.json"), "utf8")) as { version: string };
let building = false;

/** @ocellus/design 的 shim：导出名取自 src/index.ts 的值导出（略去 type），随设计系统同步。 */
async function designShim() {
    const index = await readFile(path.join(designDir, "src/index.ts"), "utf8");
    const names = [...index.matchAll(/export\s*\{([^}]*)\}/g)]
        .flatMap(([, list]) => list.split(","))
        .map((name) => name.trim())
        .filter((name) => name && !name.startsWith("type "));
    return [
        'const m = globalThis.__OCELLUS_SHARED__ && globalThis.__OCELLUS_SHARED__["@ocellus/design"];',
        'if (!m) throw new Error("[ocellus] design shim: __OCELLUS_SHARED__ is not initialized");',
        `export const { ${names.join(", ")} } = m;`,
        "",
    ].join("\n");
}

/** 转发层的文件名固定而内容随升级变化：构建时给 import map 的地址附上内容指纹，缓存里的旧文件不会配上新插件。 */
async function stampShims(html: string) {
    let out = html;
    for (const [address, name] of html.matchAll(/\/plugin-runtime\/([a-z0-9-]+\.js)/g)) {
        const text = name === "design.js" ? await designShim() : await readFile(path.join(runtimeDir, name), "utf8");
        const stamp = createHash("sha256").update(text).digest("hex").slice(0, 8);
        out = out.replace(`"${address}"`, `"${address}?v=${stamp}"`);
    }
    return out;
}

export default defineConfig({
    define: { __OCELLUS_VERSION__: JSON.stringify(version) },
    plugins: [
        react(),
        tailwind(),
        {
            name: "ocellus-console",
            configResolved(config) {
                building = config.command === "build";
            },
            configureServer(server) {
                // 控制台的 API 与插件走后端同源，只有后端入口可用：横幅打印它，不打印 Vite 自己的地址。
                server.printUrls = () => {
                    const env = loadEnv(server.config.mode, path.dirname(outDir), "PUBLIC_LISTEN_ADDR");
                    server.config.logger.info(`  ➜  Ocellus: http://${env.PUBLIC_LISTEN_ADDR || "127.0.0.1:10600"}/`);
                };
                server.middlewares.use("/plugin-runtime", async (req, res, next) => {
                    const name = (req.url ?? "").split("?")[0].replace(/^\/+/, "");
                    if (!/^[a-z0-9-]+\.js$/.test(name)) return next();
                    res.setHeader("Content-Type", "application/javascript; charset=utf-8");
                    if (name === "design.js") return res.end(await designShim());
                    createReadStream(path.join(runtimeDir, name))
                        .on("error", () => next())
                        .pipe(res);
                });
            },
            async transformIndexHtml(html) {
                return {
                    html: building ? await stampShims(html) : html,
                    tags: [{ tag: "script", children: themeInitScript, injectTo: "head-prepend" }],
                };
            },
            async closeBundle() {
                if (!building) return;
                await cp(runtimeDir, path.join(outDir, "plugin-runtime"), { recursive: true });
                await writeFile(path.join(outDir, "plugin-runtime/design.js"), await designShim());
            },
        },
    ],
    // 与后端，air，motive 共用一个终端，不清屏。
    clearScreen: false,
    build: { outDir, emptyOutDir: true },
    resolve: {
        alias: [{ find: /^@\//, replacement: `${path.join(root, "src")}/` }],
    },
    server: {
        host: "127.0.0.1",
        port: 10603,
        strictPort: true,
    },
});
