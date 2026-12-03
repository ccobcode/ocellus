// 构建安装形态插件目录到 --out <目录> (原子替换) 并监听源码变动重建; --once 构建一次即退出.
import {
    chmodSync,
    existsSync,
    mkdirSync,
    mkdtempSync,
    readFileSync,
    renameSync,
    rmSync,
    statSync,
    utimesSync,
    watch,
    writeFileSync,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { bundle } from "./pack.mjs";
import { buildWeb } from "./web/build.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const { values: args } = parseArgs({ options: { out: { type: "string" }, once: { type: "boolean", default: false } } });
if (!args.out) {
    console.error("usage: node dev.mjs --out <dir> [--once]");
    process.exit(2);
}
const dest = path.resolve(args.out);

function install({ id, name, version, description, protocol, skills, migrations, entry, files }) {
    const parent = path.dirname(dest);
    mkdirSync(parent, { recursive: true });
    const tmp = mkdtempSync(path.join(parent, `.${path.basename(dest)}-`));
    chmodSync(tmp, 0o755);
    // 前端产物整组未变时保留原 mtime; 仅 CSS 变更时同步刷新 index.js mtime 作为开发态刷新信号.
    const sameFrontend = [...files]
        .filter(([rel]) => rel.startsWith("web/dist/"))
        .every(([rel, content]) => {
            const previous = path.join(dest, rel);
            return existsSync(previous) && readFileSync(previous).equals(Buffer.from(content));
        });
    for (const [rel, content] of files) {
        mkdirSync(path.dirname(path.join(tmp, rel)), { recursive: true });
        writeFileSync(path.join(tmp, rel), content);
        if (sameFrontend && rel.startsWith("web/dist/")) {
            const previous = statSync(path.join(dest, rel));
            utimesSync(path.join(tmp, rel), previous.atime, previous.mtime);
        }
    }
    writeFileSync(
        path.join(tmp, "plugin.json"),
        JSON.stringify({
            id,
            name,
            version,
            description,
            protocol,
            skills,
            migrations,
            entry: "entry.js",
        }),
    );
    writeFileSync(path.join(tmp, "entry.js"), entry);
    // 显式声明 CJS, 隔离上级目录可能存在的 type: module.
    writeFileSync(path.join(tmp, "package.json"), JSON.stringify({ type: "commonjs" }));
    const old = `${tmp}-old`;
    if (existsSync(dest)) renameSync(dest, old);
    renameSync(tmp, dest);
    rmSync(old, { recursive: true, force: true });
    console.log(`wrote ${dest}`);
}

await buildWeb();
install(await bundle());
if (args.once) process.exit(0);

let web = false;
let timer;
let running = Promise.resolve();
const rebuild = () => {
    const withWeb = web;
    web = false;
    running = running
        .then(async () => {
            if (withWeb) await buildWeb();
            install(await bundle());
        })
        .catch((e) => console.error(e));
};
const changed = (isWeb) => () => {
    web ||= isWeb;
    clearTimeout(timer);
    timer = setTimeout(rebuild, 150);
};
for (const dir of ["src", "prompts", "schema", "templates", "migrations", "skills"])
    watch(path.join(here, dir), { recursive: true }, changed(false));
watch(path.join(here, "plugin.json"), changed(false));
watch(path.join(here, "web/motive"), { recursive: true }, changed(true));
watch(path.join(here, "web/motive.css"), changed(true));
console.log(`watching src, prompts, templates, web/motive (rebuilds into ${dest} on change)`);
