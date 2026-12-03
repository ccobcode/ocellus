import { labels } from "./i18n.js";

/** 黑板节点种类的名称 (名字表都按当前界面语言取, 见 i18n.js 的 labels). */
export const KIND_LABEL = labels("kind", [
    "digest",
    "host",
    "asset",
    "goal",
    "knowledge",
    "finding",
    "resource",
    "log",
    "hypothesis",
    "task",
    "goal_review",
]);
export const kindLabel = (kind) => KIND_LABEL[kind] ?? kind;
/** Motive 黑板分区的推理与过程记录分类顺序. */
export const CATEGORIES = ["task", "hypothesis", "knowledge", "log"];

// 主机连接目标, 资产连接它的主机, 主机与资产连接实际引用它们的调查节点; 普通任务的目标归属保存在业务记录里.
export const REL_LABEL = labels("rel", [
    "produces",
    "context",
    "covers",
    "has_host",
    "has_asset",
    "resolves",
    "asset_ref",
    "verifies",
    "reviews",
    "refutes",
    "supersedes",
    "concludes",
    "basis",
    "blocked_by",
    "targets",
]);

export const shortID = (id) => String(id ?? "").slice(0, 8);
