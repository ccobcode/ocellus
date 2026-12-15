// 打包单文件插件 .js (后端自包含 CJS + 末尾 //@ocellus:meta / //@ocellus:file 标记行); bundle 与 dev.mjs 共用.
// 运行时文件含库迁移 (migrations/*.sql): 宿主装插件时见到 migrations/ 就在 plugin.json 里登记, 启动边车前执行.
import { build } from "esbuild";
import { existsSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { basename, dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const R = (p) => resolve(dirname(fileURLToPath(import.meta.url)), p);
const b64 = (b) => Buffer.from(b).toString("base64");
/** 系统生成的目录元数据 (Finder 的 .DS_Store 等) 不进插件包. */
const JUNK = new Set([".DS_Store", "Thumbs.db"]);
const listFiles = (dir) =>
    existsSync(R(dir))
        ? readdirSync(R(dir), { recursive: true })
              .filter((rel) => !JUNK.has(basename(rel)) && statSync(R(`${dir}/${rel}`)).isFile())
              .map((rel) => `${dir}/${rel}`)
        : [];

/** 构建插件: 元数据, 后端 bundle (entry), 运行时文件 (相对路径 -> 内容). 前端产物 web/dist 要先构建好. */
export async function bundle() {
    const out = await build({
        entryPoints: [R("src/index.js")],
        bundle: true,
        platform: "node",
        format: "cjs",
        target: "node22",
        // pg 的原生绑定是可选依赖, 不打包 (pg 只在显式启用 native 时才加载它)
        external: ["pg-native"],
        write: false,
    });
    const { id, name, version, description, protocol, skills, migrations } = JSON.parse(
        readFileSync(R("plugin.json"), "utf8"),
    );
    const rels = ["web/dist", "prompts", "schema", "templates", skills, migrations].flatMap(listFiles);
    if (!rels.some((rel) => rel.startsWith("web/dist/")))
        throw new Error("web/dist is empty: run pnpm build:web first (pack:plugin builds it)");
    const files = new Map(rels.map((rel) => [rel, readFileSync(R(rel))]));
    return {
        id,
        name,
        version,
        description,
        protocol,
        skills,
        migrations,
        entry: out.outputFiles[0].text,
        files,
    };
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
    const { id, name, version, description, protocol, skills, entry, files } = await bundle();
    if (![...files.keys()].some((rel) => rel.startsWith("migrations/")))
        throw new Error("migrations/ is empty: the host needs the migration files to create the tables");
    const marks = [`//@ocellus:meta:${b64(JSON.stringify({ id, name, version, description, protocol, skills }))}`];
    for (const [rel, content] of files) marks.push(`//@ocellus:file:${rel}:${b64(content)}`);
    mkdirSync(R("dist"), { recursive: true });
    const packed = `${entry}\n${marks.join("\n")}\n`;
    writeFileSync(R(`dist/${id}.js`), packed);
    console.log(
        `dist/${id}.js: ${packed.length} bytes (backend ${entry.length} + ${files.size} files: ${[...files.keys()].join(", ")})`,
    );
}
