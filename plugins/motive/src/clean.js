// 入库的值的清洗 (db.js 的参数与 store-write.js 的 JSON 值共用): PostgreSQL 的文本与 JSONB 都不收 NUL 与孤立的代理对, 换成 U+FFFD.

export const cleanText = (value) =>
    value.includes("\0") || !value.isWellFormed() ? value.replaceAll("\0", "\uFFFD").toWellFormed() : value;

export const cleanParam = (value) =>
    typeof value === "string" ? cleanText(value) : Array.isArray(value) ? value.map(cleanParam) : value;

/** 递归清洗 JSON 文本与对象键; 带 toJSON 的对象先展开再清洗. */
export const cleanJSON = (value) => {
    if (typeof value === "string") return cleanText(value);
    if (Array.isArray(value)) return value.map(cleanJSON);
    if (value && typeof value === "object") {
        if (typeof value.toJSON === "function") return cleanJSON(value.toJSON());
        return Object.fromEntries(Object.entries(value).map(([key, item]) => [cleanText(key), cleanJSON(item)]));
    }
    return value;
};
