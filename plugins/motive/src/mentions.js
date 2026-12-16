// @ 引用种类 (mention.search / mention.resolve, 工作空间取宿主派生的 workspace_id), 点击打开节点详情视图 (node).
import { toModel } from "./codes.js";
import { nodeLabel } from "./content.js";
import { searchRecords } from "./record-query.js";
import { KIND_NAMES, clipText } from "./model.js";
import { statusText } from "./status.js";
import { EN, KIND_EN, localeOf } from "./i18n.js";

export const KNOWLEDGE = "knowledge";
export const REF = "ref";

const DEFAULT_LIMIT = 8;
const LABEL_CHARS = 40;

const clipLabel = (value) => clipText(value.replace(/\s+/gu, " "), LABEL_CHARS);
const kindName = (kind, locale) => (localeOf(locale) === EN ? KIND_EN[kind] : KIND_NAMES[kind]) ?? kind;
const labelOf = (knowledge) => clipLabel(knowledge.claim);
const knowledgeText = (knowledge, locale) => statusText(knowledge.status, locale);
const queryText = (query) =>
    String(query ?? "")
        .trim()
        .toLowerCase();
const limitOf = (limit) => (Number.isInteger(limit) && limit > 0 ? limit : DEFAULT_LIMIT);

/** mention.resolve 批量解析包装 (未初始化或已删除工作空间返回空表). */
const resolveKeys =
    (stores, entry) =>
    async (_ctx, { keys, workspace_id: workspaceID, locale }) => {
        const store = stores.existing(workspaceID);
        const entries = {};
        if (store)
            for (const key of keys ?? []) {
                const e = await entry(store, key, locale);
                if (e) entries[key] = e;
            }
        return { entries };
    };

/** 知识库引用 (search 含冷记录; resolve 仅附陈述与状态). */
export function knowledgeMention(stores) {
    return {
        async search(_ctx, { query, limit, workspace_id: workspaceID, locale }) {
            const store = stores.existing(workspaceID);
            if (!store) return { items: [] };
            const { items } = await searchRecords(store, KNOWLEDGE, {
                keywords: String(query ?? ""),
                limit: limitOf(limit),
                include_cold: true,
            });
            return {
                items: items.map((row) => ({
                    key: row.node_id,
                    label: clipLabel(row.title),
                    hint: knowledgeText(row, locale),
                })),
            };
        },
        resolve: resolveKeys(stores, async (store, key, locale) => {
            const knowledge = await store.knowledgeByID(key);
            if (!knowledge) return null;
            return {
                label: labelOf(knowledge),
                hint: knowledgeText(knowledge, locale),
                meta: { status: knowledge.status },
                content: `Claim: ${knowledge.claim}\nStatus: ${knowledgeText(knowledge, EN)}`,
            };
        }),
    };
}

/** 短编号引用 (ref): 依赖注入的 refNode/refNodes 按库版本懒缓存概要条目. */
export function refMention(stores, { refNode, refNodes }) {
    const label = (node) => clipLabel(`${node.short_id} ${node.title}`);
    const hint = (node, locale) =>
        node.state ? `${kindName(node.kind, locale)} · ${statusText(node.state, locale)}` : kindName(node.kind, locale);
    // 按 store 版本缓存索引与已读概要, 避免按键检索重复扫库.
    const listed = new WeakMap();
    const entriesOf = async (store) => {
        const version = typeof store.version === "function" ? await store.version() : null;
        let list = listed.get(store);
        if (version === null || list?.version !== version) {
            list = { version, entries: await refNodes(store), nodes: [] };
            listed.set(store, list);
        }
        return list;
    };
    return {
        async search(_ctx, { query, limit, workspace_id: workspaceID, locale }) {
            const store = stores.existing(workspaceID);
            const text = queryText(query);
            const items = [];
            const list = store ? await entriesOf(store) : { entries: [], nodes: [] };
            for (const [index, entry] of list.entries.entries()) {
                if (items.length >= limitOf(limit)) break;
                list.nodes[index] ??= await entry.read();
                const node = list.nodes[index];
                if (!text || node.short_id.startsWith(text) || node.title.toLowerCase().includes(text))
                    items.push({ key: node.short_id, label: label(node), hint: hint(node, locale) });
            }
            return { items };
        },
        resolve: resolveKeys(stores, async (store, key, locale) => {
            const node = await refNode(store, key);
            if (!node) return null;
            const state = node.state ? `\nStatus: ${statusText(node.state, EN)}` : "";
            return {
                label: label(node),
                hint: hint(node, locale),
                meta: {
                    status: node.state,
                    kind: node.kind,
                    id: node.id,
                },
                content: await toModel(
                    store,
                    `${KIND_EN[node.kind] ?? node.kind} ${node.short_id}: ${node.modelTitle ?? node.title}${state}`,
                ),
            };
        }),
    };
}

export const RECORD_MENTIONS = ["goal", "finding", "hypothesis", "task", "log", "resource"];
export const HOST = "host";
export const ASSET = "asset";

/** 通用记录引用 (目标, 漏洞, 假设, 任务, 日志, 资源; 资源桩仅含名称与摘要, 省略明文凭证). */
export function recordMention(stores, type, { searchRecords, recordBrief }) {
    const hint = (row, locale) =>
        [row.code, row.status ? statusText(row.status, locale) : ""].filter(Boolean).join(" · ");
    const name = (locale) => kindName(type, locale);
    return {
        async search(_ctx, { query, limit, workspace_id: workspaceID, locale }) {
            const store = stores.existing(workspaceID);
            if (!store) return { items: [] };
            const { items } = await searchRecords(store, type, {
                keywords: String(query ?? ""),
                limit: limitOf(limit),
                include_cold: true,
            });
            return {
                items: items.map((row) => ({
                    key: row.node_id,
                    label: clipLabel(row.title || row.code),
                    hint: hint(row, locale),
                })),
            };
        },
        resolve: resolveKeys(stores, async (store, key, locale) => {
            const row = await recordBrief(store, type, (await store.refOf(key)) ?? key);
            if (!row) return null;
            const summary = row.summary && row.summary !== row.title ? `\nSummary: ${row.summary}` : "";
            const state = row.status ? `\nStatus: ${statusText(row.status, EN)}` : "";
            return {
                label: clipLabel(row.title || row.code),
                hint: hint(row, locale),
                meta: { status: row.status, kind: type, code: row.code },
                content: await toModel(store, `${name(EN)} ${row.code}: ${row.title}${summary}${state}`),
            };
        }),
    };
}

function hostAssetDetail(type, node) {
    if (type === ASSET) return node.protocol || "";
    return [
        node.cdn ? `CDN ${node.cdn}` : "",
        node.assetCount ? `${node.assetCount} ${node.assetCount === 1 ? "asset" : "assets"}` : "",
    ]
        .filter(Boolean)
        .join(" · ");
}

/** 主机与资产桩引用 (直接读取 graph_nodes 中的 Ocellus 投影桩). */
export function hostAssetMention(stores, type) {
    const viewOf = async (store, node) => ({
        id: node.nodeID,
        code: await store.codeOf(node.nodeID),
        label: nodeLabel({ ...node, nodeType: type }),
        detail: hostAssetDetail(type, node),
        status: node.status,
    });
    const hint = (view) => [view.code, view.detail].filter(Boolean).join(" · ");
    const nodesOf = async (store) => (type === HOST ? await store.hosts() : await store.assets());
    return {
        async search(_ctx, { query, limit, workspace_id: workspaceID }) {
            const store = stores.existing(workspaceID);
            if (!store) return { items: [] };
            const terms = String(query ?? "")
                .trim()
                .toLowerCase()
                .split(/\s+/u)
                .filter(Boolean);
            const matched = (
                await Array.fromAsync((await nodesOf(store)).reverse(), async (node) => await viewOf(store, node))
            )
                .filter((view) => {
                    const hay = `${view.label}\n${view.detail}`.toLowerCase();
                    return terms.every((term) => hay.includes(term));
                })
                .slice(0, limitOf(limit));
            return { items: matched.map((view) => ({ key: view.id, label: clipLabel(view.label), hint: hint(view) })) };
        },
        resolve: resolveKeys(stores, async (store, key) => {
            const resolved = (await store.refOf(key)) ?? key;
            const node = type === HOST ? await store.hostByID(resolved) : await store.assetByID(resolved);
            if (!node) return null;
            const view = await viewOf(store, node);
            return {
                label: clipLabel(view.label),
                hint: hint(view),
                meta: { status: view.status, kind: type, code: view.code },
                content: `${KIND_EN[type]} ${view.code}: ${view.label}${view.detail ? `\n${view.detail}` : ""}`,
            };
        }),
    };
}
