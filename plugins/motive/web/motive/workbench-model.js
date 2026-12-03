// Motive 分区的视图模型: 纯函数, 不依赖 React, 也在 node 里直接单测.
import { t } from "./i18n.js";

/** 当工作空间无可用 Motive 团队时, 将 running 派发在界面上展示为已暂停 (仅展示层转换, 不改存储). */
export const PAUSED = {
    status: "paused",
    get hint() {
        return t("paused.hint");
    },
};
/** 工作空间 Motive 团队已确认不可用 (加载中或出错时保持原状态显示). */
export const automatorOff = (sw) => !sw.loading && !sw.error && sw.enabled === false;
export const dispatchDisplayStatus = (status, off) => (off && status === "running" ? PAUSED.status : status);
export const nodeDisplayState = (node, off) =>
    node?.kind === "dispatch" ? dispatchDisplayStatus(node.state, off) : node?.state;

/** 任务展示状态: 优先取最近一次派发状态, 否则取任务自身状态. */
export function taskStatus(task, taskState, off = false) {
    if (task?.dispatch_status) return { status: dispatchDisplayStatus(task.dispatch_status, off), of: "dispatch" };
    return { status: taskState ?? task?.status ?? "", of: "task" };
}

/** 节点展示状态: 任务优先取最近派发状态, 团队不可用时 running 映射为 paused. */
export function displayNodeOf(node, lastDispatch = null, off = false) {
    if (!node) return node;
    if (node.kind === "dispatch") return { ...node, state: dispatchDisplayStatus(node.state, off) };
    if (node.kind !== "task") return node;
    const raw =
        lastDispatch?.state ||
        lastDispatch?.status ||
        lastDispatch?.hostStatus ||
        node.dispatches?.at?.(-1)?.state ||
        node.meta?.dispatches?.at?.(-1)?.state ||
        node.meta?.dispatches?.at?.(-1)?.status ||
        "";
    const state = raw ? dispatchDisplayStatus(raw, off) : (node.state ?? node.status ?? "");
    return state === node.state ? node : { ...node, state };
}

export const PAGE_SIZE = 50;

/** 离开满 AWAY_MS 后再访开启新周期 (取离开时刻为基准), 否则沿用原基准; 首次访问返回 null. */
export const AWAY_MS = 5 * 60 * 1000;
export function baselineOf(record, now) {
    if (!record || !Number.isFinite(record.at)) return null;
    if (now - record.at < AWAY_MS) return Number.isFinite(record.base) ? record.base : null;
    return record.at;
}
export const createdOf = (node) => Number(node?.meta?.createdAt ?? node?.created_at) || 0;
export const isNewSince = (node, base) => base != null && createdOf(node) * 1000 > base;
export const newestFirst = (nodes) =>
    nodes
        .map((node, at) => ({ node, at }))
        .sort((a, b) => createdOf(b.node) - createdOf(a.node) || b.at - a.at)
        .map(({ node }) => node);

/** 统计各假设来自有效知识库的 supports/refutes 检验边数量. */
export function stanceCounts(edges, nodes) {
    const stateByID = new Map((nodes ?? []).map((node) => [node.id, node.state]));
    const counts = new Map();
    for (const edge of edges ?? []) {
        if (edge.rel !== "verifies" || (edge.outcome !== "supports" && edge.outcome !== "refutes")) continue;
        const state = stateByID.get(edge.source_node_id);
        if (state && state !== "valid") continue;
        const count = counts.get(edge.target_node_id) ?? { supports: 0, refutes: 0 };
        count[edge.outcome] += 1;
        counts.set(edge.target_node_id, count);
    }
    return counts;
}
