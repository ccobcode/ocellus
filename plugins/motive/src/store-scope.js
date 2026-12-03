// 工作空间 SQL 作用域守卫: 校验每条涉及带 workspace_id 表的 SQL 均绑定 $ws, Store 准备语句时强制执行.

const KEYWORDS = new Set(
    "WHERE ON USING JOIN LEFT RIGHT FULL INNER CROSS NATURAL OUTER SET ORDER GROUP HAVING LIMIT OFFSET UNION EXCEPT INTERSECT WINDOW VALUES DEFAULT SELECT RETURNING DO INDEXED NOT AND OR".split(
        " ",
    ),
);
const REFERENCE = /\b(FROM|JOIN|INTO|UPDATE)\s+(\w+)(\s+(?:AS\s+)?(\w+))?/gi;
const count = (text, pattern) => [...text.matchAll(pattern)].length;
const escape = (name) => name.replace(/[^\w]/g, "");

/** 一条 SQL 里没有限定本工作空间的引用, 每处一句说明; 全都限定了时为空. tables 是带 workspace_id 列的表名. */
export function scopeProblems(sql, tables) {
    // 字符串常量里的词不算引用; 带引号的标识符照不带引号的认
    const text = String(sql)
        .replace(/'(?:[^']|'')*'/g, "''")
        .replace(/"(\w+)"/g, "$1");
    const problems = [];
    const aliased = new Map();
    const unaliased = new Map();
    for (const match of text.matchAll(REFERENCE)) {
        const [whole, verb, table, tail = "", alias] = match;
        if (!tables.has(table)) continue;
        const name = alias && !KEYWORDS.has(alias.toUpperCase()) ? alias : null;
        const end = match.index + whole.length - (name ? 0 : tail.length);
        if (/^\s*,/.test(text.slice(end))) {
            problems.push(`${table} is joined with a comma`);
            continue;
        }
        if (verb.toUpperCase() === "INTO") {
            const columns = /^\s*\(([^)]*)\)/.exec(text.slice(end))?.[1] ?? "";
            if (!/\bworkspace_id\b/.test(columns) || !text.includes("$ws"))
                problems.push(`the columns inserted into ${table} lack workspace_id=$ws`);
            continue;
        }
        const map = name ? aliased : unaliased;
        const key = name ?? table;
        map.set(key, (map.get(key) ?? 0) + 1);
    }
    for (const [alias, refs] of aliased) {
        const a = escape(alias);
        const found =
            count(text, new RegExp(`\\b${a}\\.workspace_id\\s*=\\s*\\$ws\\b`, "g")) +
            count(text, new RegExp(`\\$ws\\s*=\\s*${a}\\.workspace_id\\b`, "g"));
        if (found < refs) problems.push(`${alias}.workspace_id=$ws is missing`);
    }
    let pool = count(text, /(?<![\w.])workspace_id\s*=\s*\$ws\b/g);
    for (const [table, refs] of unaliased) {
        const qualified = count(text, new RegExp(`\\b${escape(table)}\\.workspace_id\\s*=\\s*\\$ws\\b`, "g"));
        const short = Math.max(0, refs - qualified);
        if (short > pool) problems.push(`workspace_id=$ws is missing for ${table}`);
        pool = Math.max(0, pool - short);
    }
    return problems;
}
