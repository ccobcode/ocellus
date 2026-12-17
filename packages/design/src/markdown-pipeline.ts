import rehypeRaw from "rehype-raw";
import rehypeSanitize from "rehype-sanitize";
import remarkGfm from "remark-gfm";
import { ansiTokens, stripAnsi } from "./ansi.ts";

export type MarkdownSource = "document" | "message";
export type ResolveUrl = (url: string, key: string) => string;

interface Node {
    type: string;
    value?: string;
    url?: string;
    tagName?: string;
    properties?: Record<string, unknown>;
    data?: Record<string, unknown>;
    children?: Node[];
}

const FLOW = new Set(["root", "blockquote", "listItem", "footnoteDefinition"]);

function remarkHtmlBlocks() {
    const walk = (node: Node) => {
        for (const child of node.children ?? []) {
            if (child.type === "html" && FLOW.has(node.type)) {
                child.data = { ...child.data, hName: "p", hProperties: { className: "whitespace-pre-wrap" } };
            }
            walk(child);
        }
    };
    return walk;
}

/** 正文里的终端颜色 (代码块由 CodeBlock 自己着色). */
function remarkAnsi() {
    const walk = (node: Node) => {
        if (node.url) node.url = stripAnsi(node.url);
        node.children &&= node.children.flatMap((child): Node[] => {
            if (child.type === "text")
                return ansiTokens(child.value ?? "").map(({ content, style }) => {
                    const text = { type: "text", value: content };
                    return style
                        ? { type: "ansi", data: { hName: "span", hProperties: { style } }, children: [text] }
                        : text;
                });
            if (child.type === "inlineCode" || child.type === "html") child.value = stripAnsi(child.value ?? "");
            walk(child);
            return [child];
        });
    };
    return walk;
}

export function resolveSrcset(value: string, resolve: ResolveUrl): string {
    return value
        .split(",")
        .map((item) => {
            const [url = "", ...size] = item.trim().split(/\s+/);
            const resolved = url ? resolve(url, "srcSet") : "";
            return resolved ? [resolved, ...size].join(" ") : "";
        })
        .filter(Boolean)
        .join(", ");
}

function rehypeSrcset(resolve: ResolveUrl) {
    const walk = (node: Node) => {
        const set = node.properties?.srcSet;
        if (node.type === "element" && node.properties && set !== undefined) {
            const next = resolveSrcset(Array.isArray(set) ? set.join(", ") : String(set), resolve);
            if (next) node.properties.srcSet = next;
            else delete node.properties.srcSet;
        }
        for (const child of node.children ?? []) walk(child);
    };
    return walk;
}

export const remarkPluginsFor = (source: MarkdownSource) =>
    source === "document" ? [remarkGfm] : [remarkGfm, remarkAnsi, remarkHtmlBlocks];

export const rehypePluginsFor = (source: MarkdownSource, resolve: ResolveUrl) =>
    source === "document"
        ? [rehypeRaw, rehypeSanitize, [rehypeSrcset, resolve] as [typeof rehypeSrcset, ResolveUrl]]
        : [];
