// 基于 prettier/standalone 的按需文档格式化.
import type { Options, Plugin } from "prettier";
import { listDir, readWorkspaceFile } from "./api";
import { splitPath } from "./address";

const estree = () => import("prettier/plugins/estree");
const babel = () => [import("prettier/plugins/babel"), estree()];
const postcss = () => [import("prettier/plugins/postcss")];
const html = () => [import("prettier/plugins/html"), ...babel(), ...postcss()];
const FORMATTERS: [RegExp, string, () => Promise<unknown>[]][] = [
    [/\.[cm]?jsx?$/i, "babel", babel],
    [/\.[cm]?tsx?$/i, "typescript", () => [import("prettier/plugins/typescript"), estree()]],
    [/\.json5?$|(^|\/)\.prettierrc$/i, "json", babel],
    [/\.css$/i, "css", postcss],
    [/\.scss$/i, "scss", postcss],
    [/\.less$/i, "less", postcss],
    [/\.html?$/i, "html", html],
    [/\.vue$/i, "vue", html],
    [/\.(md|markdown|mdx)$/i, "markdown", () => [import("prettier/plugins/markdown")]],
    [/\.ya?ml$/i, "yaml", () => [import("prettier/plugins/yaml")]],
    [/\.(graphql|gql)$/i, "graphql", () => [import("prettier/plugins/graphql")]],
];
const formatterFor = (path: string) => FORMATTERS.find(([re]) => re.test(path));

export const canFormat = (path: string) => Boolean(formatterFor(path));

export async function formatText(path: string, text: string, cursorOffset: number, options: Options = {}) {
    const found = formatterFor(path);
    if (!found) throw new Error(`no formatter for ${path}`);
    const [, parser, load] = found;
    const [prettier, ...plugins] = await Promise.all([import("prettier/standalone"), ...load()]);
    return prettier.formatWithCursor(text, { ...options, parser, plugins: plugins as Plugin[], cursorOffset });
}

const CONFIG_FILES = [
    ".prettierrc",
    ".prettierrc.json",
    ".prettierrc.yaml",
    ".prettierrc.yml",
    ".prettierrc.js",
    ".prettierrc.mjs",
    ".prettierrc.cjs",
    "prettier.config.js",
    "prettier.config.mjs",
    "prettier.config.cjs",
];

/** 解析 Prettier 配置: JSON 直接解析, YAML/JS 仅静态提取标量键值对 (不执行工作区 JS). */
function configOptions(text: string): Options {
    try {
        const parsed = JSON.parse(text);
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) return parsed as Options;
    } catch {
        // 回退至标量键值提取.
    }
    const options: Record<string, unknown> = {};
    for (const [, key, raw] of text.matchAll(
        /^\s*["']?(\w+)["']?\s*:\s*(true|false|-?\d+(?:\.\d+)?|"[^"\n]*"|'[^'\n]*')\s*,?\s*$/gm,
    ))
        options[key] = /^["']/.test(raw)
            ? raw.slice(1, -1)
            : raw === "true"
              ? true
              : raw === "false"
                ? false
                : Number(raw);
    return options as Options;
}

/** 自文件所在目录向上查找最近的 Prettier 配置文件. */
export async function workspaceFormatOptions(workspaceID: number, path: string): Promise<Options> {
    let dir = splitPath(path).dir;
    for (let depth = 0; depth < 32; depth++) {
        const entries = await listDir(workspaceID, dir);
        if (!entries) return {};
        const name = CONFIG_FILES.find((file) => entries.some((entry) => entry.name === file));
        if (name) {
            const file = await readWorkspaceFile(workspaceID, dir ? `${dir.replace(/\/$/, "")}/${name}` : name).catch(
                () => null,
            );
            return file?.content ? configOptions(file.content) : {};
        }
        const up = splitPath(dir).dir;
        if (!dir || up === dir) return {};
        dir = up;
    }
    return {};
}
