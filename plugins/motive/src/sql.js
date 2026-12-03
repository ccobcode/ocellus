// SQL 占位符编译: 将 $ws (工作空间隔离), :name 与 ? 转为 PostgreSQL $n, 保留字面量, 引号标识符与 :: 类型转换.

const IDENT_START = /[A-Za-z_]/;
const IDENT = /\w/;

/** 编译 SQL 为 {text, scoped, bind}; $ws 带 ::bigint, 同名参数复用同一 $n. */
export function compileSQL(sql) {
    const slots = []; // {ws} | {name} | {index}
    const named = new Map();
    let positional = 0;
    let text = "";
    const slot = (key, make) => {
        if (key !== null && named.has(key)) return named.get(key);
        slots.push(make());
        const placeholder = `$${slots.length}`;
        if (key !== null) named.set(key, placeholder);
        return placeholder;
    };
    for (let i = 0; i < sql.length; i++) {
        const c = sql[i];
        if (c === "'" || c === '"') {
            const end = closing(sql, i, c);
            text += sql.slice(i, end + 1);
            i = end;
            continue;
        }
        if (c === ":" && sql[i + 1] === ":") {
            text += "::";
            i++;
            continue;
        }
        if ((c === ":" || c === "$") && IDENT_START.test(sql[i + 1] ?? "")) {
            let j = i + 1;
            while (j < sql.length && IDENT.test(sql[j])) j++;
            const name = sql.slice(i + 1, j);
            text +=
                c === "$" && name === "ws"
                    ? `${slot("$ws", () => ({ ws: true }))}::bigint`
                    : slot(`:${name}`, () => ({ name }));
            i = j - 1;
            continue;
        }
        if (c === "?") {
            const index = positional++;
            text += slot(null, () => ({ index }));
            continue;
        }
        text += c;
    }
    return {
        text,
        scoped: slots.some((item) => item.ws),
        bind(workspaceID, params, args) {
            return slots.map((item) => {
                if (item.ws) return workspaceID;
                if (item.name !== undefined) {
                    if (!params || !(item.name in params)) throw new Error(`Missing SQL parameter :${item.name}`);
                    return params[item.name];
                }
                return args[item.index];
            });
        },
    };
}

function closing(sql, start, quote) {
    for (let i = start + 1; i < sql.length; i++) {
        if (sql[i] !== quote) continue;
        if (sql[i + 1] === quote) {
            i++;
            continue;
        }
        return i;
    }
    throw new Error(`Unterminated ${quote} in SQL: ${sql}`);
}
