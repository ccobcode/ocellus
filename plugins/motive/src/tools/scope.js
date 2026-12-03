// 工具调用的身份: 工作空间, 会话与 Automator 上下文来自宿主派生的 env (不接受模型自报); 角色与在办的派发按顶层会话的标签查出.
import { AUTOMATOR_ACTOR } from "../model.js";
import { ID } from "../codes.js";
import { filterSerial } from "../serial.js";
import { registry, slotOf } from "../templates.js";

/** 本插件自身团队模板摘要: 调宿主 team.list 时附带, 避免宿主重入回调正在处理 tool.call 的同一边车进程. */
export function selfTeamTemplates() {
    return registry()
        .list()
        .map((tpl) => ({
            automator: AUTOMATOR_ACTOR.id,
            template: tpl.id,
            name: tpl.label,
            description: tpl.description,
            roles: tpl.roles.map((role) => `motive:${role.name}`),
        }));
}

const encoder = new TextEncoder();
export const oneLine = (value) =>
    String(value ?? "")
        .trim()
        .split(/\s+/u)
        .filter(Boolean)
        .join(" ");
export function truncate(value, maxBytes) {
    const text = String(value ?? "");
    if (encoder.encode(text).length <= maxBytes) return text;
    let bytes = 0;
    let end = 0;
    for (const char of text) {
        bytes += encoder.encode(char).length;
        if (bytes > maxBytes) break;
        end += char.length;
    }
    return `${text.slice(0, end)}...`;
}
/** 工具输出采用紧凑 JSON 以节省上下文 token. */
export const json = (value) => JSON.stringify(value);
export const nodeID = { type: "string", minLength: 1, [ID]: true };
export const nodeIDs = { type: "array", items: nodeID };
export const oneID = (name, description) => ({
    type: "object",
    properties: { [name]: description ? { ...nodeID, description } : nodeID },
    required: [name],
    additionalProperties: false,
});

/** 从宿主 env 解析工作空间 Store 与会话身份 (普通用户会话 role 为 null). */
export async function toolScope(stores, env = {}) {
    const workspaceID = Number(env.workspace_id ?? 0);
    const sessionID = Number(env.session_id ?? 0);
    const store = stores.for(workspaceID).forTeam(env.team_id, env.team_template);
    const label = env.automator === AUTOMATOR_ACTOR.id ? String(env.label ?? "") : "";
    const identity = await store.identityOfLabel(label);
    return {
        store,
        workspaceID,
        sessionID,
        label,
        role: identity?.role ?? null,
        dispatchID: identity?.dispatchID ?? null,
        taskID: identity?.taskID ?? null,
        goalID: identity?.goalID ?? null,
        consolidation: Boolean(identity?.consolidation),
        resident: Boolean(identity?.resident),
    };
}
/** 判定非本插件 Automator 管辖的普通用户会话 (对 Motive 仅只读). */
export const userWindow = (scope) => !scope.label && scope.sessionID > 0;
/** 规划鉴权: 仅当前 planner 及其子会话可修改计划. */
export async function plannerScope(stores, env) {
    const scope = await toolScope(stores, env);
    if (slotOf(scope.role) !== "planner") throw new Error("Only the current planner can modify the plan");
    return { ...scope, createdBy: { kind: "session", id: scope.sessionID, role: scope.role } };
}
/** 执行鉴权: 按顶层会话标签解析在办派发并校验其槽位归属 slots. */
export async function dispatchScope(stores, env, slots) {
    const scope = await toolScope(stores, env);
    const dispatch = scope.dispatchID ? await scope.store.dispatchByID(scope.dispatchID) : null;
    if (!dispatch) throw new Error("This session has no active task");
    if (!slots.includes(slotOf(dispatch.role)))
        throw new Error(`The current task (${dispatch.role}) cannot use this tool`);
    return { ...scope, role: dispatch.role, dispatchID: dispatch.nodeID, taskID: dispatch.taskID, dispatch };
}
export function persistedIDs(value, label) {
    if (!Array.isArray(value) || value.some((id) => typeof id !== "string" || !id.trim()))
        throw new Error(`${label} must be an array of node IDs`);
    return [...new Set(value)];
}
/** 宽进过滤 knowledge_refs: 仅保留知识库节点, 非知识库项记入 notes 并说明实际类型或关联知识库. */
export async function knowledgeRefs(store, ids, label = "knowledge_refs") {
    const notes = [];
    const kept = await filterSerial(ids, async (id) => {
        const node = await store.nodeByID(id);
        if (node?.nodeType === "knowledge") return true;
        const other = node ? null : await store.kindOfRef(id);
        if (other) notes.push(`${label}: omitted ${id} (type ${other}, expected knowledge)`);
        else if (!node) notes.push(`${label}: omitted ${id} (not found)`);
        else if (node.nodeType === "log") {
            const owners = await store.knowledgeOfLog(id);
            notes.push(
                `${label}: omitted ${id} (log, expected knowledge. ${owners.length ? `Referencing knowledge records: ${owners.join(", ")}` : "No knowledge record references this log yet."})`,
            );
        } else notes.push(`${label}: omitted ${id} (type ${node.nodeType}, expected knowledge)`);
        return false;
    });
    return { ids: kept, notes };
}
export const withNotes = (text, notes) => (notes.length ? `${text}\n${notes.join("\n")}` : text);
