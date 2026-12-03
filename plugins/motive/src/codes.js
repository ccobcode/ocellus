// 工作空间内短编号 (如 h12, n37) 与内部 UUID 的映射 (表 short_ids): 工具入参将短编号转内部 id, 输出转回短编号.
import { NODE_TYPES, OCELLUS_ID, UUID } from "./graph-contract.js";
import { replaceAsync } from "./model.js";

export const CODE_LETTERS = {
    goal: "g",
    hypothesis: "h",
    knowledge: "n",
    log: "l",
    task: "t",
    finding: "f",
    resource: "c",
    goal_review: "r",
    digest: "d",
    host: "s",
    asset: "u",
};
/** Ocellus 主机与资产桩短编号前缀 (随投影来去, 节点缺席时忽略其短编号). */
export const HOST_ASSET_LETTERS = [CODE_LETTERS.host, CODE_LETTERS.asset];
const SEQ = "[1-9][0-9]*";
const CODE = new RegExp(`^([a-z])(${SEQ})$`);
/** 清单 @ 引用 ref 的整词匹配模式 (供控制台在正文中识别短编号). */
export const REF_PATTERN = `^[${NODE_TYPES.map((kind) => CODE_LETTERS[kind]).join("")}]${SEQ}$`;
export const parseCode = (value) => {
    const match = CODE.exec(
        String(value ?? "")
            .trim()
            .toLowerCase(),
    );
    return match ? { letter: match[1], seq: Number(match[2]) } : null;
};

/** 工具 schema 节点编号字段标记 (Symbol 不进清单 JSON, 展开保留; 入口据此转内部 id). */
export const ID = Symbol("motive.id");

/** 将模型传入的短编号, @{kind:code}, kind:code 与派发标签 (task:t5:1) 转为内部 id, 其余原样透传. */
export async function fromModel(store, value) {
    if (typeof value !== "string") return value;
    // 剥离 @{kind:code} 与 kind:code 外壳 (宿主的 @{plugin/kind:key} 不匹配此正则, 原样保留).
    value = /^@\{[\w-]+:([^}]+)\}$/.exec(value.trim())?.[1] ?? value;
    const kinded = /^([a-z_]+):([a-z][1-9]\d*)$/i.exec(value.trim());
    if (kinded && Object.hasOwn(CODE_LETTERS, kinded[1].toLowerCase())) value = kinded[2];
    const key = /^task:([a-z][1-9]\d*):(\d+)$/i.exec(value.trim());
    if (key) {
        const ref = await store.refOf(key[1]);
        return ref ? `task:${ref}:${key[2]}` : value;
    }
    return (await store.refOf(value)) ?? value;
}
/** 按 schema 递归将带 ID 标记字段中的短编号转为内部 id. */
export async function resolveInput(store, schema, value) {
    if (schema?.[ID]) return await fromModel(store, value);
    if (Array.isArray(value))
        return schema?.items ? await Array.fromAsync(value, (item) => resolveInput(store, schema.items, item)) : value;
    if (!value || typeof value !== "object" || !schema?.properties) return value;
    return Object.fromEntries(
        await Array.fromAsync(Object.entries(value), async ([key, item]) => [
            key,
            schema.properties[key] ? await resolveInput(store, schema.properties[key], item) : item,
        ]),
    );
}

/** 文本中的内部 id 匹配 (摘要, Ocellus 桩与 UUID); 宿主引用 @{plugin/kind:id} 优先匹配并原样保留. */
const REF = new RegExp(`@\\{[\\w-]+/[\\w-]+:[^}]*\\}|digest:(?:${OCELLUS_ID}|${UUID})|${OCELLUS_ID}|${UUID}`, "g");
async function codeFor(store, ref) {
    return (await store.codeOf(ref)) ?? ref;
}
/** 将面向模型文本中的内部 id 替换为短编号. */
export async function toModel(store, text) {
    if (typeof text !== "string") return text;
    const codes = new Map();
    return await replaceAsync(text, REF, async (ref) => {
        if (ref.startsWith("@{")) return ref;
        if (!codes.has(ref)) codes.set(ref, await codeFor(store, ref));
        return codes.get(ref);
    });
}

/** 包装会话工具: 入参短编号转内部 id, 普通输出与错误信息内部 id 转短编号 (rawOutput 跳过输出替换). */
export function forModel(stores, tools) {
    return tools.map(({ rawOutput = false, ...tool }) => ({
        ...tool,
        async call(ctx, input, env) {
            const store = stores.for(Number(env?.workspace_id ?? 0));
            let output;
            try {
                output = await tool.call(ctx, await resolveInput(store, tool.schema, input ?? {}), env);
            } catch (error) {
                throw new Error(await toModel(store, error?.message ?? String(error)));
            }
            if (rawOutput) return output;
            return typeof output === "object" && output !== null
                ? { ...output, output: await toModel(store, output.output) }
                : await toModel(store, output);
        },
    }));
}
