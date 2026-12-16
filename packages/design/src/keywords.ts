/**
 * 台账关键词检索, 同常见搜索引擎, 与服务端台账及 Agent 检索工具一致:
 * 按空白分词 (忽略大小写), 命中任一词即入选, 命中词多的排在前面, 命中数相同保持原顺序.
 */
export function searchKeywords<T>(
    items: readonly T[],
    query: string,
    text: (item: T) => string | readonly string[],
): T[] {
    const words = [...new Set(query.toLowerCase().split(/\s+/u).filter(Boolean))];
    if (!words.length) return [...items];
    return items
        .map((item) => {
            const body = [text(item)].flat().join("\n").toLowerCase();
            return { item, hits: words.filter((word) => body.includes(word)).length };
        })
        .filter(({ hits }) => hits > 0)
        .sort((a, b) => b.hits - a.hits)
        .map(({ item }) => item);
}
