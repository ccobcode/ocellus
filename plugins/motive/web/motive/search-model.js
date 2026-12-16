import { searchKeywords } from "@ocellus/design/keywords";
import { nodeContent } from "../../src/content.js";
// 搜索: Graph 联想下拉与黑板检索共用同一份可搜文字 (searchText), 匹配规则各自: 下拉整串子串, 黑板同宿主台账的关键词. 纯函数, 不依赖 React, 也在 node 里直接单测.
import { kindLabel } from "./kind-meta.js";

export const searchQuery = (query) =>
    String(query ?? "")
        .trim()
        .toLowerCase();

/** 节点可被搜到的文字: 内容标题与描述, 标题, 完整 id, 短编号与种类名. */
export const searchText = (node) => {
    const content = nodeContent(node);
    return [content.title, content.description, node.title, node.id, node.short_id, kindLabel(node.kind)].map(
        (field) => field ?? "",
    );
};

/** 整串子串匹配: 联想下拉 (Graph 搜索, @ 引用) 用, 输入多少就缩到多窄. */
export const matchesSearch = (node, query) => searchText(node).join(" ").toLowerCase().includes(query);

export const titleStarts = (node, query) =>
    String(node.title ?? "")
        .toLowerCase()
        .startsWith(query);

/** 黑板的检索同宿主台账 (searchKeywords): 按空白分词, 命中任一词即入选, 命中词多的在前. */
export function filterBoard(lists, query) {
    if (!searchQuery(query)) return lists;
    return Object.fromEntries(
        Object.entries(lists).map(([kind, nodes]) => [kind, searchKeywords(nodes, query, searchText)]),
    );
}
