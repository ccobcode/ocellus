import { nodeContent } from "../../src/content.js";
import * as React from "react";
import {
    pluginPath as hostPluginPath,
    saveRow,
    useFetch,
    useOptionLabel,
    useOptionSearch,
    useWorkspaceTeamOptions,
    useWorkspaceTeams,
} from "@ocellus/runtime";
import { kindLabel } from "./kind-meta";
import { AWAY_MS, baselineOf } from "./workbench-model";

const PLUGIN = "motive";
export const pluginPath = (workspaceID, path) => hostPluginPath(PLUGIN, workspaceID, path);

export const AUTOMATOR = `${PLUGIN}:automator`;
/** 读取本工作空间内 Motive 团队运行态 (存在任一可用团队时 enabled=true). */
export function useTeamState(workspaceID) {
    const res = useWorkspaceTeams(workspaceID);
    const teams = React.useMemo(() => (res.data ?? []).filter((tm) => tm.automator_id === AUTOMATOR), [res.data]);
    return { ...res, teams, enabled: teams.some((tm) => tm.available !== false) };
}

export const useTeamOptions = (workspaceID, value) =>
    useWorkspaceTeamOptions(workspaceID, { automator: AUTOMATOR, value: String(value || "") });

export function useGoalOptions(workspaceID, status, value) {
    const base = workspaceID > 0 ? pluginPath(workspaceID, status ? `goals?status=${status}` : "goals") : null;
    const search = useOptionSearch(base, (goal) => ({
        key: goal.id,
        label: goal.title,
        notes: [goal.code],
    }));
    const pick = workspaceID > 0 && value ? pluginPath(workspaceID, `goals?ids=${encodeURIComponent(value)}`) : null;
    return { ...search, valueLabel: useOptionLabel(pick, (goal) => goal.title) };
}

/** 按路径缓存版本化读路由结果 (携带 ?v= 在数据未变时复用缓存, 保留最近 VERSIONS_KEPT 条). */
const versions = new Map();
const VERSIONS_KEPT = 32;
function useVersioned(path) {
    const known = path ? versions.get(path) : undefined;
    const url = path ? `${path}${path.includes("?") ? "&" : "?"}v=${encodeURIComponent(known?.version ?? "")}` : null;
    const resource = useFetch(url);
    const body = resource.data;
    const [, bump] = React.useReducer((n) => n + 1, 0);
    React.useEffect(() => {
        if (!path || !body || body.unchanged || body.version === undefined) return;
        if (versions.get(path)?.data === body) return;
        versions.delete(path);
        versions.set(path, { version: body.version, data: body });
        while (versions.size > VERSIONS_KEPT) versions.delete(versions.keys().next().value);
        bump();
    }, [path, body]);
    const data = path ? (versions.get(path)?.data ?? (body && !body.unchanged ? body : null)) : null;
    return { ...resource, data, loading: resource.loading && !data };
}
const GRAPH_LIMIT = 20000;
export const useGraph = (workspaceID, options = {}) =>
    useVersioned(
        workspaceID > 0 ? pluginPath(workspaceID, `graph?limit=${GRAPH_LIMIT}&${new URLSearchParams(options)}`) : null,
    );
export const useNode = (workspaceID, nodeID) =>
    useVersioned(workspaceID > 0 && nodeID ? pluginPath(workspaceID, `nodes/${encodeURIComponent(nodeID)}`) : null);

export function useMotiveGoals(workspaceID, filters = {}) {
    const query = new URLSearchParams(
        Object.entries(filters)
            .filter(([, v]) => v !== undefined && v !== null && v !== "")
            .map(([k, v]) => [k, String(v)]),
    ).toString();
    return useVersioned(workspaceID > 0 ? pluginPath(workspaceID, query ? `goals?${query}` : "goals") : null);
}

export const useGoalConsolidation = (workspaceID, goalID) =>
    useVersioned(
        workspaceID > 0 && goalID ? pluginPath(workspaceID, `goals/${encodeURIComponent(goalID)}/consolidation`) : null,
    );

export function useMotiveTasks(workspaceID, filters = {}) {
    const query = new URLSearchParams(
        Object.entries(filters)
            .filter(([, v]) => v !== undefined && v !== null && v !== "")
            .map(([k, v]) => [k, String(v)]),
    ).toString();
    return useVersioned(workspaceID > 0 ? pluginPath(workspaceID, query ? `tasks?${query}` : "tasks") : null);
}
export const useWorkbench = (workspaceID) =>
    useVersioned(workspaceID > 0 ? pluginPath(workspaceID, "workbench") : null);

function readVisit(key) {
    try {
        const record = JSON.parse(localStorage.getItem(key) ?? "null");
        return record && typeof record === "object" ? record : null;
    } catch {
        return null;
    }
}
function writeVisit(key, record) {
    try {
        localStorage.setItem(key, JSON.stringify(record));
    } catch {
        // 存储不可用时静默忽略, 下次按首次访问处理.
    }
}
const enterVisit = (key) => {
    const record = key ? readVisit(key) : null;
    return { key, base: baselineOf(record, Date.now()), left: Number.isFinite(record?.at) ? record.at : null };
};
/** 仅保存于浏览器 localStorage 的来访基准 (卸载或页面隐藏满 AWAY_MS 后开启新周期). */
export function useSinceLast(view, workspaceID) {
    const key = workspaceID > 0 ? `motive.visit.${view}.${workspaceID}` : null;
    const [visit, setVisit] = React.useState(() => enterVisit(key));
    const current = visit.key === key ? visit : enterVisit(key);
    if (current !== visit) setVisit(current);
    const shown = React.useRef(current);
    React.useEffect(() => {
        shown.current = current;
    });
    React.useEffect(() => {
        if (!key) return undefined;
        let hiddenAt = 0;
        const leave = (at) => writeVisit(key, { at, base: shown.current.base });
        const onVisibility = () => {
            if (document.visibilityState === "hidden") {
                hiddenAt = Date.now();
                leave(hiddenAt);
            } else if (hiddenAt && Date.now() - hiddenAt >= AWAY_MS) {
                setVisit({ key, base: hiddenAt, left: hiddenAt });
            }
        };
        document.addEventListener("visibilitychange", onVisibility);
        return () => {
            document.removeEventListener("visibilitychange", onVisibility);
            leave(Date.now());
        };
    }, [key]);
    return current;
}

export const send = (workspaceID, path, method, body, opts) =>
    saveRow(pluginPath(workspaceID, path), method, body, opts);
export const post = (workspaceID, path, body, opts) => send(workspaceID, path, "POST", body, opts);
export const put = (workspaceID, path, body, opts) => send(workspaceID, path, "PUT", body, opts);

/** Graph 分区与节点详情共享的回溯协调槽 (分区未挂载时快照为 null). */
const trace = { handler: null, id: "", listeners: new Set() };
const emitTrace = () => {
    for (const listener of trace.listeners) listener();
};
export function provideGraphTrace(handler) {
    trace.handler = handler;
    emitTrace();
    return () => {
        if (trace.handler !== handler) return;
        trace.handler = null;
        trace.id = "";
        emitTrace();
    };
}
export function publishGraphTrace(id) {
    if (trace.id === (id ?? "")) return;
    trace.id = id ?? "";
    emitTrace();
}
export const requestGraphTrace = (id) => trace.handler?.(id);
const subscribeTrace = (listener) => {
    trace.listeners.add(listener);
    return () => trace.listeners.delete(listener);
};
const traceSnapshot = () => (trace.handler ? trace.id : null);
export const useGraphTrace = () => React.useSyncExternalStore(subscribeTrace, traceSnapshot, traceSnapshot);

/** Graph 跨分区定位槽: 分区已挂载时立即定位, 否则暂存 pending 待挂载并载入后消费. */
const locate = { handler: null, pending: "" };
export function provideGraphLocate(handler) {
    locate.handler = handler;
    if (locate.pending) {
        const id = locate.pending;
        locate.pending = "";
        handler(id);
    }
    return () => {
        if (locate.handler === handler) locate.handler = null;
    };
}
export const hasPendingGraphLocate = () => Boolean(locate.pending);
export function requestGraphLocate(id) {
    if (locate.handler) {
        locate.handler(id);
        return true;
    }
    locate.pending = id;
    return false;
}
/** 节点详情跳转联动: Graph 已打开时同步高亮但不切换当前视图模式. */
export const requestGraphGo = (id) => Boolean(locate.handler?.(id, { switchView: false }));

export function openNode(openTab, node) {
    const content = nodeContent(node);
    const title = content.title || content.description;
    openTab?.({
        plugin: "motive",
        view: "node",
        id: node.id,
        title: `${kindLabel(node.kind)} · ${title.length > 22 ? `${title.slice(0, 21)}…` : title}`,
    });
}
