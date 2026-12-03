import { nodeContent } from "../../src/content.js";
// 搜索: Graph 与黑板共用一套匹配. 纯函数, 不依赖 React, 也在 node 里直接单测.
import { kindLabel } from "./kind-meta.js";

export const searchQuery = (query) =>
    String(query ?? "")
        .trim()
        .toLowerCase();

export const matchesSearch = (node, query) => {
    const content = nodeContent(node);
    return `${content.title} ${content.description} ${node.title ?? ""} ${node.id ?? ""} ${node.short_id ?? ""} ${kindLabel(node.kind)}`
        .toLowerCase()
        .includes(query);
};

export const titleStarts = (node, query) =>
    String(node.title ?? "")
        .toLowerCase()
        .startsWith(query);

export function filterBoard(lists, query) {
    const q = searchQuery(query);
    if (!q) return lists;
    return Object.fromEntries(
        Object.entries(lists).map(([kind, nodes]) => [kind, nodes.filter((node) => matchesSearch(node, q))]),
    );
}
