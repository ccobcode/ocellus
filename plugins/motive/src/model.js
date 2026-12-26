// 黑板模型常量与小工具：节点种类的中文名、日志种类、派发与目标的状态，产生者（语义见 @docs/motive/blackboard-semantic-model.md）。
// 库里的 CHECK 约束由迁移写死（migrations/），改这里的取值要配一个新迁移。

export const KIND_NAMES = {
    goal: "目标",
    library: "知识库",
    log: "日志",
    hypothesis: "假设",
    task: "任务",
    finding: "漏洞",
    resource: "资源",
    goal_review: "目标审查",
    digest: "摘要",
    host: "主机",
    asset: "资产",
};
export const LOG_KINDS = ["command", "http", "file", "note", "user"];
/** 派发终态（succeeded / abandoned）与活跃态（ready / running / paused；failed 等待重试）。 */
export const TASK_TERMINAL = new Set(["succeeded", "abandoned"]);
export const TASK_LIVE = new Set(["ready", "running", "paused"]);
export const GOAL_STATUSES = ["open", "met", "abandoned"];
export const GOAL_TERMINAL = new Set(["met", "abandoned"]);
/** Automator 与 planner 推进中的目标：open 且尚未收尾。 */
export const workable = (goal) => Boolean(goal) && goal.status === "open" && !goal.finished;
export const taskKey = (taskID, dispatch) => `task:${taskID}:${dispatch}`;
export const unique = (values) => [...new Set(values)];
/** 由宿主会话快照（phase，round）推导已完成轮数（running/suspended 计为 round-1；queued/compacting 不计入）。 */
export const roundsEnded = (session) => {
    const round = Number(session?.round) || 0;
    return session?.phase === "running" || session?.phase === "suspended" ? round - 1 : round;
};
/** 各槽位单轮超时秒数（交给宿主限时，亦是占用类状态判定会话已无人照看的依据）。 */
export const ROUND_TIMEOUT = {
    planner: 3600,
    recon: 5400,
    executor: 5400,
    reviewer: 1200,
    curator: 1800,
    writer: 1200,
};
/** 资源有效性枚举（valid / invalid）。 */
export const VALIDITY = new Set(["valid", "invalid"]);
/** 漏洞误报状态（对齐 apps/server/internal/finding）。 */
export const FINDING_REFUTED = "false_positive";
/** 知识库状态（新条目仅可为 valid/invalid，superseded 仅由取代关系产生）。 */
export const LIBRARY_STATES = new Set(["valid", "invalid", "superseded"]);
export const ACTOR_KINDS = ["session", "user", "automator"];
export const USER_ACTOR = { kind: "user", id: "user" };
export const AUTOMATOR_ACTOR = { kind: "automator", id: "motive:automator" };
export const GRAPH_ACTOR = { kind: "automator", id: "motive:graph" };
export const OCELLUS_ACTOR = { kind: "automator", id: "ocellus" };
/** 知识库检验假设的态度及其对应的假设状态。 */
export const STANCES = { supports: "支持", refutes: "反驳" };
export const STANCE_STATE = { supports: "valid", refutes: "invalid" };
const PROSE_PUNCTUATION =
    /[,.;:?!'"`()[\]{}\u3001\u3002\u300c\u300d\u300e\u300f\u300a\u300b\u3008\u3009\u3010\u3011\u3014\u3015\u2014\u2013\u00b7\u30fb\u201c\u201d\u2018\u2019]/u;
const ASCII_WORD = /[a-z0-9]/;
/** 陈述归一化查重键（NFKC + 小写 + 去空白与行文标点，保留词内符号如 1.5/config.yaml/a::b 与 !=）。 */
export function claimKey(claim) {
    const chars = [
        ...String(claim ?? "")
            .normalize("NFKC")
            .toLowerCase(),
    ];
    let key = "";
    for (let i = 0; i < chars.length;) {
        if (!PROSE_PUNCTUATION.test(chars[i])) {
            key += chars[i++];
            continue;
        }
        let end = i;
        while (end < chars.length && PROSE_PUNCTUATION.test(chars[end])) end++;
        const run = chars.slice(i, end).join("");
        const inWord = ASCII_WORD.test(chars[i - 1] ?? "") && ASCII_WORD.test(chars[end] ?? "");
        if (inWord || (run === "!" && chars[end] === "=")) key += run;
        i = end;
    }
    return key.replace(/\s+/gu, "");
}
export const isValid = (item) => item?.status === "valid";
/** 当前 Unix 秒整数（与 db.js 的 TIMESTAMPTZ 解析及 store-write.js 的 to_timestamp(?) 对应）。 */
export const now = () => Math.floor(Date.now() / 1000);
/** 异步版 String.prototype.replace（pattern 须带 g）：按匹配顺序求值后一次替换。 */
export async function replaceAsync(text, pattern, replacer) {
    const values = [];
    for (const match of text.matchAll(pattern)) values.push(await replacer(...match));
    let index = 0;
    return text.replace(pattern, () => values[index++]);
}
/** 递归按键字典序规范化对象（数组保序），用于确定性序列化与哈希。 */
export function canonical(value) {
    if (Array.isArray(value)) return value.map(canonical);
    if (value && typeof value === "object")
        return Object.fromEntries(
            Object.keys(value)
                .sort()
                .map((key) => [key, canonical(value[key])]),
        );
    return value;
}
/** 忽略对象键序比较两个 JSON 值（兼容 PostgreSQL JSONB 键序重排）。 */
export const sameJSON = (a, b) => JSON.stringify(canonical(a ?? null)) === JSON.stringify(canonical(b ?? null));
export const specOf = (value) => value ?? {};
export const clipText = (value, chars) => {
    const all = [...String(value ?? "").trim()];
    return all.length > chars ? `${all.slice(0, chars).join("")}…` : all.join("");
};
export const titled = (kind, title, id, chars = 80) =>
    `${kind} "${clipText(String(title ?? "").replace(/\s+/gu, " "), chars)}" (${id})`;
export function camel(row) {
    if (!row) return null;
    return Object.fromEntries(
        Object.entries(row).map(([key, value]) => [
            key.replace(/_([a-z])/g, (_, c) => c.toUpperCase()).replace(/Id$/, "ID"),
            value,
        ]),
    );
}
