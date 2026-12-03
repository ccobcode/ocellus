import { parse } from "yaml";

const BLOCK = /^---[ \t]*\r?\n([\s\S]*?)\r?\n---[ \t]*(?:\r?\n|$)/;
const PAIR = /^([\w.-]+):[ \t]*(.*)$/;

export function splitFrontmatter(text: string): { meta: string | null; body: string } {
    const m = BLOCK.exec(text);
    if (!m || !PAIR.test(m[1].split(/\r?\n/)[0])) return { meta: null, body: text };
    return { meta: m[1], body: text.slice(m[0].length) };
}

export function simplePairs(meta: string): [string, string][] | null {
    let data: unknown;
    try {
        data = parse(meta, { schema: "failsafe" });
    } catch {
        return null;
    }
    if (!data || typeof data !== "object" || Array.isArray(data)) return null;
    const pairs = Object.entries(data);
    return pairs.every((pair): pair is [string, string] => typeof pair[1] === "string" && !pair[1].includes("\n"))
        ? pairs
        : null;
}
