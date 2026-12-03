// Graph 与列表的状态色与几何形状 (列表, 节点详情与引用标签共用): 颜色只给状态, 几何形状另以实心表示已有结论, 空心表示未定.
// 状态色取自 src/status.js (各种类共用的一张状态表). 纯函数, 不依赖 React / three.
import { statusTone } from "../../src/status.js";

/** 使用几何形状的节点种类 (其余主干种类见 node-mark.jsx 的 KIND_ICON). */
export const KIND_SHAPE = {
    digest: "hexagon",
    hypothesis: "triangle",
    dispatch: "play",
    goal_review: "ring",
};
const OPEN = new Set(["open", "ready", "in_progress", "running", "paused", "unsynced"]);

export function lookOf(node) {
    if (node.kind === "log") return { tone: "ink", solid: true };
    const tone = statusTone(node.state, node.kind);
    if (node.kind === "hypothesis") return { tone, solid: node.state === "valid" || node.state === "invalid" };
    if (node.kind === "knowledge") return { tone, solid: true };
    return { tone, solid: node.kind === "goal_review" || !OPEN.has(node.state) };
}
