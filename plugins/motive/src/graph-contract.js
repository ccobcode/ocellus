// 图的共同词汇: 节点种类, 关系端点与引用方向; 不依赖存储或运行时.
export const UUID = "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}";
export const OCELLUS_ID = "ocellus:[a-z_]+:[A-Za-z0-9_.:-]+";
export const NODE_TYPES = [
    "goal",
    "knowledge",
    "log",
    "hypothesis",
    "task",
    "finding",
    "resource",
    "goal_review",
    "digest",
    "host",
    "asset",
];
/** Ocellus 领域的主机与资产桩: 主机 (IP 或域名) 归属组织时是节点, 资产 (主机上的一个服务) 被引用时才是节点. */
export const HOST_ASSET_TYPES = ["host", "asset"];
/** 调查记录: 引用主机或资产 (asset_ref) 的节点种类. */
const RECORD_TYPES = NODE_TYPES.filter((type) => !["goal", "digest", ...HOST_ASSET_TYPES].includes(type));
/** 关系全部持久化; 方向由类型定义. 关系端点必须存在, 允许循环与自环; 查询按方向独立去重. */
export const RELATION_RULES = {
    has_host: [["goal", "host"]],
    has_asset: [["host", "asset"]],
    // 域名解析到的 IP (派生进组织的 IP 指回它的域名)
    resolves: [["host", "host"]],
    asset_ref: HOST_ASSET_TYPES.flatMap((src) => RECORD_TYPES.map((type) => [src, type])),
    context: [["task", "knowledge"]],
    produces: ["knowledge", "finding", "log", "resource", "goal_review"].flatMap((kind) => [
        ["task", kind],
        // 删节点时产出链折到目标 (store-write.js 的 remove)
        ["goal", kind],
    ]),
    reviews: [["goal_review", "goal"]],
    covers: NODE_TYPES.filter((kind) => kind !== "digest").map((kind) => ["digest", kind]),
    basis: [
        ...["finding"].flatMap((type) => NODE_TYPES.map((other) => [type, other])),
        ["knowledge", "log"],
        ["task", "knowledge"],
        ["hypothesis", "knowledge"],
        ["finding", "knowledge"],
        ["resource", "log"],
        // 派生资源凭来源资源取得 (Ocellus 投影)
        ["resource", "resource"],
        ["goal_review", "log"],
    ],
    blocked_by: [["task", "task"]],
    targets: [["task", "hypothesis"]],
    concludes: [["knowledge", "goal"]],
    verifies: [["knowledge", "hypothesis"]],
    refutes: [["knowledge", "knowledge"]],
    supersedes: [["knowledge", "knowledge"]],
};
/** 带值的关系与它们的取值. */
export const RELATION_VALUES = { concludes: ["holds"], verifies: ["supports", "refutes"] };

// 入/出表示存储方向, refs 表示当前节点引用了谁, 两者不能互相替代.
export const REFERENCE_DIRECTIONS = {
    basis: "outgoing",
    has_host: "incoming",
    has_asset: "incoming",
    resolves: "incoming",
    asset_ref: "incoming",
};
