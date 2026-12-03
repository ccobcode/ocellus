import { MENTION, type PluginMentionKind } from "./mentions";

export interface MdNode {
    type: string;
    value?: string;
    children?: MdNode[];
    data?: Record<string, unknown>;
}

// 匹配空白/括号边界的 /name 指令, 排除含 "/" 的路径
const COMMAND = String.raw`(^|[\s(\uFF08])\/([^\s/()\uFF08\uFF09,.;:!?\uFF0C\u3002\uFF1B\uFF1A\uFF01\uFF1F]+)(?=$|[\s)\uFF09,.;:!?\uFF0C\u3002\uFF1B\uFF1A\uFF01\uFF1F])`;
// 捕获组: 1-3 MENTION(插件种类/键/文件), 4-5 session/workspace, 6-7 别名, 8-9 指令, 10-11 通用 @{词:键}
const escapeRegExp = (kind: string) => kind.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
function token(aliases: ReadonlyMap<string, PluginMentionKind>): RegExp {
    const names = [...aliases.keys()]
        .filter((kind) => !kind.includes("/"))
        .map(escapeRegExp)
        .join("|");
    // 空别名以 "(?!)" 占位保持后续捕获组编号稳定
    const alias = `@\\{(${names || "(?!)"}):([^{}\\n]+)\\}`;
    // session/workspace 仅正文渲染, 置于别名前确保优先匹配
    return new RegExp(
        `${MENTION.source}|@\\{(session|workspace):(\\d+)\\}|${alias}|${COMMAND}|@\\{([a-z][a-z0-9_-]*):([^{}\\n]+)\\}`,
        "g",
    );
}

interface RefMatcher {
    kind: PluginMentionKind;
    re: RegExp;
}

/** 将文本节点中的引用与已知 /指令 拆为 span (跳过链接与代码); words=true 时按 pattern 识别裸词. */
export function remarkMentions(options: {
    commands: ReadonlySet<string>;
    aliases: ReadonlyMap<string, PluginMentionKind>;
    refs?: readonly RefMatcher[];
    words?: boolean;
}) {
    const { commands, aliases, refs = [], words = false } = options;
    const pattern = token(aliases);
    const walk = (node: MdNode) => {
        if (!node.children) return;
        const out: MdNode[] = [];
        for (const child of node.children) {
            if (child.type === "text") {
                const parts = split(child.value ?? "", commands, aliases, refs, pattern);
                out.push(
                    ...(words
                        ? parts.flatMap((p) => (p.type === "text" ? refWords(p.value ?? "", refs) : [p]))
                        : parts),
                );
            } else if (child.type === "link") out.push(child);
            else {
                walk(child);
                out.push(child);
            }
        }
        node.children = out;
    };
    return walk;
}

export function mentionParts(
    value: string,
    options: {
        commands: ReadonlySet<string>;
        aliases: ReadonlyMap<string, PluginMentionKind>;
        refs?: readonly RefMatcher[];
    },
): MdNode[] {
    return split(value, options.commands, options.aliases, options.refs ?? [], token(options.aliases));
}

const tag = (properties: Record<string, string>, text: string): MdNode => ({
    type: "mentionTag",
    data: { hName: "span", hProperties: properties },
    children: [{ type: "text", value: text }],
});

// 裸词排除经 . / \ _ - 连接的路径, 文件名或域名片段
const WORD = /[A-Za-z0-9]+/g;
const JOINER = /[./\\_-]/;
const ALNUM = /[A-Za-z0-9]/;
const joined = (value: string, joiner: number, next: number) =>
    JOINER.test(value[joiner] ?? "") && ALNUM.test(value[next] ?? "");

function refWords(value: string, refs: readonly RefMatcher[]): MdNode[] {
    const out: MdNode[] = [];
    let at = 0;
    for (const m of value.matchAll(WORD)) {
        const word = m[0];
        const index = m.index ?? 0;
        const end = index + word.length;
        if (joined(value, index - 1, index - 2) || joined(value, end, end + 1)) continue;
        const ref = refs.find((r) => r.re.exec(word)?.[0] === word);
        if (!ref) continue;
        if (index > at) out.push({ type: "text", value: value.slice(at, index) });
        out.push(tag({ dataRefKind: ref.kind, dataRefKey: word }, word));
        at = end;
    }
    if (out.length === 0) return [{ type: "text", value }];
    if (at < value.length) out.push({ type: "text", value: value.slice(at) });
    return out;
}

function split(
    value: string,
    commands: ReadonlySet<string>,
    aliases: ReadonlyMap<string, PluginMentionKind>,
    refs: readonly RefMatcher[],
    pattern: RegExp,
): MdNode[] {
    const out: MdNode[] = [];
    let at = 0;
    for (const m of value.matchAll(pattern)) {
        const index = m.index ?? 0;
        if (m[1] || m[3]) {
            if (index > at) out.push({ type: "text", value: value.slice(at, index) });
            const props: Record<string, string> = m[3]
                ? { dataFile: m[3] }
                : { dataEntryKind: m[1], dataEntryKey: m[2] };
            out.push(tag(props, m[0]));
            at = index + m[0].length;
            continue;
        }
        if (m[4]) {
            if (index > at) out.push({ type: "text", value: value.slice(at, index) });
            const attr = { session: "dataSession", workspace: "dataWorkspace" }[m[4]] ?? "dataSession";
            out.push(tag({ [attr]: m[5] }, m[0]));
            at = index + m[0].length;
            continue;
        }
        if (m[6]) {
            const kind = aliases.get(m[6]);
            if (!kind) continue;
            if (index > at) out.push({ type: "text", value: value.slice(at, index) });
            out.push(tag({ dataEntryKind: kind, dataEntryKey: m[7] }, m[0]));
            at = index + m[0].length;
            continue;
        }
        if (m[10]) {
            // 要求整键匹配 pattern, 兼容未写 ^$ 的插件正则
            const key = m[11];
            const ref = refs.find((r) => r.re.exec(key)?.[0] === key);
            if (!ref) continue;
            if (index > at) out.push({ type: "text", value: value.slice(at, index) });
            out.push(tag({ dataRefKind: ref.kind, dataRefKey: key, dataRefRaw: m[0] }, m[0]));
            at = index + m[0].length;
            continue;
        }
        const name = m[9];
        if (!commands.has(name)) continue;
        const start = index + m[8].length;
        if (start > at) out.push({ type: "text", value: value.slice(at, start) });
        out.push(tag({ dataCommand: name }, `/${name}`));
        at = start + name.length + 1;
    }
    if (out.length === 0) return [{ type: "text", value }];
    if (at < value.length) out.push({ type: "text", value: value.slice(at) });
    return out;
}
