import type { SearchOption } from "@ocellus/design";
import * as React from "react";
import { toast } from "sonner";
import { tNow } from "@/i18n";
import { apiJSON, apiSend, HttpError, ok } from "@/lib/api";
import { onFact, touches } from "@/lib/changes";
import { followStream, retryDelay } from "@/lib/sse";
import {
    cachedData,
    errText,
    type FetchState,
    fetchOnce,
    type Refetch,
    refetchWhere,
    useAsync,
    useFetch,
} from "@/lib/use-fetch";
import { command, deleteRow, type Outcome, saveRow, useList } from "@/lib/use-list";
import { useOptionLabel, useOptionSearch } from "@/lib/use-options";
import {
    type BlockedNote,
    estimateTokens,
    insertBySeq,
    type LiveText,
    mergeBySeq,
    type StreamProgress,
} from "./messages";
import { MENTION_KINDS } from "./plugin-mentions";
import { type RefMap, seedRefs } from "./refs";
import { cover, gapsOf, keepTail, type Span } from "./spans";
import type { UserQuestion } from "./questions";
import type {
    AgentBugReport,
    AgentCheckpoint,
    AgentFailedRequest,
    AgentInput,
    AgentMcpServer,
    AgentModel,
    AgentProbeResult,
    AgentProvider,
    AgentRole,
    AgentRound,
    AgentSchedule,
    AgentSession,
    AgentShell,
    AgentSkill,
    AgentStep,
    AgentToolCallReport,
    AgentUsageReport,
    CatalogTeam,
    Feedback,
    MessageMatch,
    MessageTurn,
    ModelCall,
    SessionContext,
    SessionMessage,
    SessionMeta,
    SessionPage,
    SessionStatus,
    SessionUsageInfo,
    RoleOverride,
    WorkspaceTeam,
} from "./types";

const AGENT = "/api/v1/agent";
const PLUGINS = "/api/v1/plugins";

export const SESSIONS: Refetch = [`${AGENT}/sessions?`];
export const sessionOf = (id: number): Refetch => [
    `${AGENT}/sessions/${id}`,
    `${AGENT}/failed-requests?session_id=${id}`,
];

// 会话行或轮次变更时刷新列表, 概览与当前会话读数; 排队/步骤/shell/定时由会话流直接推送.
onFact("session", (f) => {
    const out: string[] = [];
    if (touches(f, "row", "round")) {
        out.push(...SESSIONS, `${AGENT}/overview`, `${AGENT}/workspaces/*/teams`);
        if (f.id) out.push(...sessionOf(f.id));
    }
    if (touches(f, "round")) out.push(`${AGENT}/usage`, `${AGENT}/tool-calls`);
    return out;
});
onFact("automators", () => [
    ...SESSIONS,
    `${AGENT}/automators`,
    `${AGENT}/teams`,
    `${AGENT}/workspaces/*/teams`,
    `${AGENT}/overview`,
]);

export interface SessionQuery {
    workspace_id?: number;
    top_level?: boolean;
    origin?: "user" | "team";
    parent_session_id?: number;
    root_session_id?: number;
    status?: SessionStatus[];
    limit?: number;
    offset?: number;
    /** 翻页拉取全量 (上限 5000). */
    all?: boolean;
    /** user_input 按用户最近输入时间排; 缺省按最近活动排. */
    order?: "user_input";
    /** 仅列最近一轮失败的会话. */
    failed?: boolean;
    archived?: boolean;
    /** 仅列回收站会话 (7 天内可恢复). */
    deleted?: boolean;
    /** 检索标题与消息正文, 结果附带最近命中摘录 match. */
    q?: string;
    /** 仅列团队常驻置顶顶层会话. */
    pinned?: boolean;
    /** 仅列不在组织清单内的工作空间会话 (如规则实验室). */
    unlisted?: boolean;
}

const SESSION_PAGE_MAX = 500;
const SESSION_ALL_CAP = 5000;

function sessionsPath(q: SessionQuery): string {
    const sp = new URLSearchParams();
    if (q.workspace_id) sp.set("workspace_id", String(q.workspace_id));
    if (q.top_level) sp.set("top_level", "true");
    if (q.origin) sp.set("origin", q.origin);
    if (q.parent_session_id) sp.set("parent_session_id", String(q.parent_session_id));
    if (q.root_session_id) sp.set("root_session_id", String(q.root_session_id));
    if (q.status?.length) sp.set("status", q.status.join(","));
    if (q.limit) sp.set("limit", String(q.limit));
    if (q.offset) sp.set("offset", String(q.offset));
    if (q.order) sp.set("order", q.order);
    if (q.failed) sp.set("failed", "true");
    if (q.archived !== undefined) sp.set("archived", String(q.archived));
    if (q.deleted) sp.set("deleted", "true");
    if (q.q) sp.set("q", q.q);
    if (q.pinned) sp.set("pinned", "true");
    if (q.unlisted) sp.set("unlisted", "true");
    const qs = sp.toString();
    return `${AGENT}/sessions${qs ? `?${qs}` : ""}`;
}

/** 分页拉取会话并按 id 去重 (单次上限 500, 防止翻页期间排序变动重复). */
async function fetchSessionPages(q: SessionQuery, signal?: AbortSignal): Promise<SessionPage> {
    const want = q.all ? SESSION_ALL_CAP : (q.limit ?? 100);
    const base = q.offset ?? 0;
    const items = new Map<number, AgentSession>();
    let total = 0;
    while (items.size < want) {
        const res = await apiJSON<SessionPage>(
            sessionsPath({
                ...q,
                all: false,
                limit: Math.min(SESSION_PAGE_MAX, want - items.size),
                offset: base + items.size,
            }),
            { signal },
        );
        if (!ok(res) || !res.data) throw new HttpError(res.code, res.message);
        total = res.data.total;
        const before = items.size;
        for (const s of res.data.items) items.set(s.id, s);
        if (items.size === before || base + items.size >= total) break;
    }
    return { items: [...items.values()], total };
}

export function useSessions(q: SessionQuery | null): FetchState<SessionPage> {
    return useFetch<SessionPage>(q ? sessionsPath({ ...q, all: false, limit: q.limit ?? 100 }) : null, {
        keepError: true,
        keepPrevious: true,
    });
}

/** 拉取前 count 条会话; 增大 count 滚动加载时保留已渲染数据防闪烁. */
export function useSessionsUpTo(q: SessionQuery, count: number): FetchState<SessionPage> {
    const query = { ...q, all: false, limit: count };
    return useAsync<SessionPage>(
        sessionsPath(query),
        async (_key, signal) => ({ data: await fetchSessionPages(query, signal) }),
        { keepError: true, keepPrevious: true },
    );
}

/** 取消排队中的输入; cancelled=false 表示已被当前轮取走. */
export function cancelInput(sessionID: number, inputID: number) {
    return command<{ cancelled: boolean }>(`${AGENT}/sessions/${sessionID}/inputs/${inputID}`, "DELETE");
}

/** 将排队输入切为插队; 已被取走或已是插队时返回 409. */
export function cutInInput(sessionID: number, inputID: number) {
    return command<{ cut_in: boolean }>(`${AGENT}/sessions/${sessionID}/inputs/${inputID}/cut-in`, "POST");
}

export function cutInInputs(sessionID: number) {
    return command<number>(`${AGENT}/sessions/${sessionID}/inputs/cut-in`, "POST");
}

export function deleteSchedule(id: number) {
    return command<null>(`${AGENT}/schedules/${id}`, "DELETE");
}

export function useSession(id: number): FetchState<AgentSession> {
    return useFetch<AgentSession>(id > 0 ? `${AGENT}/sessions/${id}` : null);
}

export function useRoles(enabled = true): FetchState<AgentRole[]> {
    return useFetch<AgentRole[]>(enabled ? `${AGENT}/roles` : null);
}

export function useSkills(): FetchState<AgentSkill[]> {
    return useFetch<AgentSkill[]>(`${AGENT}/skills`);
}

export function useProviders(enabled = true): FetchState<AgentProvider[]> {
    return useFetch<AgentProvider[]>(enabled ? `${AGENT}/providers` : null);
}

const PROVIDERS: Refetch = [`${AGENT}/providers`];

/** id 为 0 时新建; 省略 api_key 保留已存密钥. */
export function saveProvider(
    id: number,
    p: { name: string; kind: AgentProvider["kind"]; base_url: string; api_key?: string; models: AgentModel[] },
) {
    return saveRow<AgentProvider>(id ? `${AGENT}/providers/${id}` : `${AGENT}/providers`, id ? "PUT" : "POST", p, {
        refetch: PROVIDERS,
    });
}

export const deleteProvider = (id: number) => deleteRow(`${AGENT}/providers/${id}`, { refetch: PROVIDERS });

/** 手动解除模型的故障冷却 (如充值之后), 下次调用直接用它. */
export const recoverModel = (id: number, model: string) =>
    saveRow<null>(`${AGENT}/providers/${id}/recover`, "POST", { model }, { refetch: PROVIDERS });

/** 批量切换全部会话至指定模型. */
export const applyProvider = (id: number, model: string) =>
    saveRow<{ sessions: number; model: string; name: string }>(
        `${AGENT}/providers/${id}/apply`,
        "POST",
        { model },
        { refetch: SESSIONS },
    );

export function useSessionMeta(id: number): FetchState<SessionMeta> {
    return useFetch<SessionMeta>(id > 0 ? `${AGENT}/sessions/${id}/meta` : null);
}

export function useSessionContext(id: number): FetchState<SessionContext> {
    return useFetch<SessionContext>(id > 0 ? `${AGENT}/sessions/${id}/context` : null);
}

export function useModelCalls(id: number): FetchState<ModelCall[]> {
    return useFetch<ModelCall[]>(id > 0 ? `${AGENT}/sessions/${id}/model-calls` : null);
}

/** 按落库历史与当前配置重建发往供应商的请求体 JSON. */
export async function fetchModelRequest(id: number, seq: number): Promise<string> {
    const res = await apiJSON<{ body: string }>(`${AGENT}/sessions/${id}/model-calls/${seq}/request`);
    if (!ok(res) || !res.data) throw new HttpError(res.code, res.message);
    return res.data.body;
}

export function useSessionUsage(id: number): FetchState<SessionUsageInfo> {
    return useFetch<SessionUsageInfo>(id > 0 ? `${AGENT}/sessions/${id}/usage` : null);
}

export function useTurns(id: number): FetchState<MessageTurn[]> {
    return useFetch<MessageTurn[]>(id > 0 ? `${AGENT}/sessions/${id}/turns` : null);
}

export function useCheckpoints(id: number): FetchState<AgentCheckpoint[]> {
    return useFetch<AgentCheckpoint[]>(id > 0 ? `${AGENT}/sessions/${id}/checkpoints` : null);
}

export interface FailedRequestQuery {
    days: number;
    workspace_id?: string;
    role?: string;
    session_id?: number;
}

const failedRequestsPath = (q: FailedRequestQuery) => {
    const sp = new URLSearchParams({ days: String(q.days) });
    if (q.workspace_id) sp.set("workspace_id", q.workspace_id);
    if (q.role) sp.set("role", q.role);
    if (q.session_id) sp.set("session_id", String(q.session_id));
    return `${AGENT}/failed-requests?${sp}`;
};

export const useFailedRequestList = (q: FailedRequestQuery) => useList<AgentFailedRequest>(failedRequestsPath(q));

export function useSessionFailedRequests(id: number): FetchState<{ items: AgentFailedRequest[] }> {
    return useFetch<{ items: AgentFailedRequest[] }>(id > 0 ? `${AGENT}/failed-requests?session_id=${id}` : null);
}

export function useFailedRequest(id: number | null): FetchState<AgentFailedRequest> {
    return useFetch<AgentFailedRequest>(id ? `${AGENT}/failed-requests/${id}` : null);
}

export interface UsageQuery {
    days?: string;
    tz?: string;
    bucket?: "hour";
    workspace_id?: string;
    session_id?: string;
    role?: string;
}

export function useUsage(query: UsageQuery | null): FetchState<AgentUsageReport> {
    return useFetch<AgentUsageReport>(query ? `${AGENT}/usage?${new URLSearchParams({ ...query })}` : null, {
        keepPrevious: true,
    });
}

export function useToolCalls(query: Record<string, string> | null): FetchState<AgentToolCallReport> {
    return useFetch<AgentToolCallReport>(query ? `${AGENT}/tool-calls?${new URLSearchParams(query)}` : null, {
        keepPrevious: true,
    });
}

export function useCatalogTeams(): FetchState<CatalogTeam[]> {
    return useFetch<CatalogTeam[]>(`${AGENT}/teams`);
}

export function useWorkspaceTeams(workspaceID: number): FetchState<WorkspaceTeam[]> {
    return useFetch<WorkspaceTeam[]>(workspaceID > 0 ? `${AGENT}/workspaces/${workspaceID}/teams` : null);
}

/** 工作空间团队搜索选项; by="id" 时按 ids 回查选中项名称. */
export function useWorkspaceTeamOptions(
    workspaceID: number,
    { automator = "", value = "", by = "id" }: { automator?: string; value?: string; by?: "id" | "key" } = {},
) {
    const base =
        workspaceID > 0
            ? `${AGENT}/workspaces/${workspaceID}/teams${automator ? `?automator=${encodeURIComponent(automator)}` : ""}`
            : null;
    const search = useOptionSearch<WorkspaceTeam>(base, (tm) => ({
        key: by === "id" ? String(tm.id) : tm.key,
        label: tm.name,
        disabled: tm.available === false,
    }));
    const pickedID = by === "id" && Number(value) > 0 ? value : "";
    const valueLabel = useOptionLabel<WorkspaceTeam>(
        base && pickedID ? `${base}${base.includes("?") ? "&" : "?"}ids=${pickedID}` : null,
        (tm) => tm.name,
    );
    return { ...search, valueLabel };
}

export const useRoleOptions = (toOption: (r: AgentRole) => SearchOption) =>
    useOptionSearch<AgentRole>(`${AGENT}/roles`, toOption);

export function updateWorkspaceTeam(
    workspaceID: number,
    teamID: number,
    patch: { role_overrides: Record<string, RoleOverride> },
) {
    return saveRow<WorkspaceTeam>(`${AGENT}/workspaces/${workspaceID}/teams/${teamID}`, "PATCH", patch, {
        refetch: [`${AGENT}/workspaces/${workspaceID}/teams`],
    });
}

export interface PluginPaneInfo {
    plugin: string;
    key: string;
    label: string;
}

export function usePluginPanes(): FetchState<PluginPaneInfo[]> {
    return useFetch<PluginPaneInfo[]>(`${AGENT}/plugins`);
}

export interface PluginViewInfo {
    plugin: string;
    key: string;
    label: string;
    /** 为 true 时同视图不同实例复用同一标签页. */
    shared_tab?: boolean;
}

export function usePluginViews(): FetchState<PluginViewInfo[]> {
    return useFetch<PluginViewInfo[]>(`${AGENT}/plugin-views`);
}

/** 同步读取已缓存的插件视图清单, 未就绪时返回 undefined. */
export const pluginViews = (): PluginViewInfo[] | undefined => cachedData<PluginViewInfo[]>(`${AGENT}/plugin-views`);

/** 拼接插件路由完整路径 (/api/v1/plugins/<id>/[workspaces/<wid>/]<path>). */
export const pluginPath = (plugin: string, workspaceID: number | null, path: string) =>
    `${PLUGINS}/${encodeURIComponent(plugin)}/${workspaceID && workspaceID > 0 ? `workspaces/${workspaceID}/` : ""}${path}`;

onFact("plugin", (f) => (f.plugin && f.workspace ? [pluginPath(f.plugin, f.workspace, "")] : undefined));

/** failed/exited/stuck 可手动重载, 系统不自动重启. */
export type PluginState = "running" | "disabled" | "failed" | "exited" | "stuck";

export interface PluginInstalled {
    id: string;
    name: string;
    version: string;
    description?: string;
    dir: string;
    /** 仅可写安装目录的上传插件可卸载, 内置/挂载插件仅支持停用. */
    removable: boolean;
    state: PluginState;
    error?: string;
    since?: string;
}

export function usePlugins(): FetchState<PluginInstalled[]> {
    return useFetch<PluginInstalled[]>(`${PLUGINS}/installed`);
}

/** 插件启停, 装卸与重载后需失效的贡献集合. */
export const CONTRIBUTIONS: Refetch = [
    `${AGENT}/plugins`,
    `${AGENT}/plugin-views`,
    MENTION_KINDS,
    `${AGENT}/roles`,
    `${AGENT}/automators`,
    `${AGENT}/teams`,
    `${AGENT}/workspaces/*/teams`,
    `${AGENT}/skills`,
    `${PLUGINS}/installed`,
];

async function afterPluginChange<T extends { ok: boolean }>(pending: Promise<T>): Promise<T> {
    const res = await pending;
    if (res.ok) refetchWhere(CONTRIBUTIONS);
    return res;
}

/** 原地执行单插件启停或重载, 保持无关会话运行. */
export function pluginAction(id: string, action: "enable" | "disable" | "reload") {
    return afterPluginChange(command<null>(`${PLUGINS}/${id}/${action}`, "POST"));
}

/** 直接以文件体 POST 上传打包后的单文件插件 (.js). */
async function sendPackage(file: File): Promise<Outcome<{ id: string } | null>> {
    try {
        const env = await apiJSON<{ id: string }>(`${PLUGINS}/install`, { method: "POST", body: file });
        return ok(env) ? { ok: true, data: env.data ?? null } : { ok: false, code: env.code, message: env.message };
    } catch (err) {
        return { ok: false, code: 0, message: errText(err) };
    }
}

export const installPlugin = (file: File) => afterPluginChange(sendPackage(file));

export const uninstallPlugin = (id: string) =>
    afterPluginChange(command<{ id: string }>(`${PLUGINS}/${encodeURIComponent(id)}`, "DELETE"));

/** 会话模型/推理选择; 新建会话时同步写入个人偏好 (空串跟随 Role). */
export type SessionChoice = Partial<Pick<AgentSession, "model" | "thinking" | "effort">>;

export interface Preferences extends Required<SessionChoice> {
    reply_language: string;
}

/** 草稿的会话选择: 模型与推理之外, 还可建成内部会话. */
export type DraftChoice = SessionChoice & { internal?: boolean };

export function createSession(
    p: { workspace_id: number; role: string; title?: string; input?: string; screen?: string } & DraftChoice,
) {
    return command<AgentSession>(`${AGENT}/sessions`, "POST", p, { refetch: SESSIONS });
}

/** 读取 <html lang> 并归一为 zh-CN 或 en. */
export function uiLanguage(): "en" | "zh-CN" {
    return document.documentElement.lang.toLowerCase().startsWith("zh") ? "zh-CN" : "en";
}

/** 静默上报界面语言作为模型回复语言偏好. */
export function reportReplyLanguage() {
    apiSend(`${AGENT}/preferences/reply-language`, "PUT", { reply_language: uiLanguage() }).catch(() => {});
}

export function usePreferences(enabled = true): Preferences | null {
    return useFetch<Preferences>(enabled ? `${AGENT}/preferences` : null).data;
}

export function initialChoice(prefs: Preferences | null | undefined): Required<SessionChoice> {
    return { model: prefs?.model ?? "", thinking: prefs?.thinking ?? "", effort: prefs?.effort ?? "" };
}

/** 仅前端存在的草稿会话 (id=0), 发出首条消息时由 startDraft 创建. */
export function draftSession(workspaceID: number, role: string): AgentSession {
    const at = new Date(0).toISOString();
    return {
        id: 0,
        workspace_id: workspaceID,
        root_session_id: 0,
        depth: 0,
        role,
        title: "",
        model: "",
        thinking: "",
        effort: "",
        status: "stopped",
        phase: "none",
        round: 0,
        end_reason: "",
        created_at: at,
        updated_at: at,
    };
}

/** 提交草稿首条消息; 含附件时先建会话再发送 (建会话接口不收附件). */
export async function startDraft(
    draft: AgentSession,
    text: string,
    attachments: string[],
    choice: DraftChoice = {},
    screen?: string,
): Promise<Outcome<AgentSession | null> & { sendError?: string }> {
    if (attachments.length === 0) {
        return createSession({ workspace_id: draft.workspace_id, role: draft.role, input: text, screen, ...choice });
    }
    const res = await createSession({ workspace_id: draft.workspace_id, role: draft.role, ...choice });
    if (!res.ok || !res.data) return res;
    const sent = await sendInput(res.data.id, text, { attachments, screen });
    return sent.ok ? res : { ...res, sendError: sent.message };
}

/** 发送顶层会话输入; 默认下次模型调用前插队, nextRound=true 等本轮结束入下轮; screen 变更时由服务端置于正文前作提醒. */
export function sendInput(
    id: number,
    text: string,
    {
        attachments,
        role,
        nextRound,
        screen,
    }: { attachments?: string[]; role?: "developer"; nextRound?: boolean; screen?: string } = {},
) {
    return command<null>(`${AGENT}/sessions/${id}/input`, "POST", {
        text,
        attachments,
        role,
        next_round: nextRound,
        screen: role ? undefined : screen,
    });
}

/** 后台压缩上下文; 运行中返回 409. */
export function compactSession(id: number, instructions: string) {
    return command<null>(`${AGENT}/sessions/${id}/compact`, "POST", { instructions });
}

/** 分叉顶层会话; beforeSeq 缺省含全部已完成轮次, 传入时回退至该输入之前. */
export function forkSession(id: number, beforeSeq?: number) {
    return command<AgentSession>(
        `${AGENT}/sessions/${id}/fork`,
        "POST",
        beforeSeq == null ? {} : { before_seq: beforeSeq },
        { refetch: SESSIONS },
    );
}

/** 原子从 seq 前分叉新会话, 保留原附件改写重发并归档原会话. */
export function rewriteInput(id: number, seq: number, text: string, screen?: string) {
    return command<AgentSession>(
        `${AGENT}/sessions/${id}/rewrite`,
        "POST",
        { seq, text, screen },
        {
            refetch: [...SESSIONS, ...sessionOf(id)],
        },
    );
}

/** 工作空间自指定检查点以来的变更文件 ("状态\t路径"). */
export function checkpointChanges(id: number, commit: string) {
    return fetchOnce<string[]>(`${AGENT}/sessions/${id}/checkpoints/${commit}/changes`);
}

/** 将工作空间文件恢复到指定检查点快照 (存在活跃会话或后台命令时回 409), 返回恢复前备份快照用于撤销. */
export function restoreFiles(id: number, commit: string) {
    return command<{ backup: string }>(`${AGENT}/sessions/${id}/restore-files`, "POST", { commit });
}

/** 中断整棵子树当前轮, 保留排队输入以接续下一轮. */
export function interruptSession(id: number) {
    return command<null>(`${AGENT}/sessions/${id}/interrupt`, "POST", undefined, {
        refetch: [...SESSIONS, ...sessionOf(id)],
    });
}

interface MessagePage {
    messages: SessionMessage[];
    workspace_id: number;
    refs: RefMap;
}

/** 拉取一页历史并将附带引用写入引用存储; 401/403/404 抛 HttpError. */
async function fetchMessagePage(url: string): Promise<SessionMessage[]> {
    const res = await apiJSON<MessagePage>(url);
    if (res.code === 401 || res.code === 403 || res.code === 404) throw new HttpError(res.code);
    if (!ok(res)) throw new Error(res.message || `HTTP ${res.code}`);
    if (!res.data) return [];
    seedRefs(res.data.workspace_id, res.data.refs);
    return res.data.messages;
}

export async function fetchMessage(id: number, seq: number): Promise<SessionMessage | undefined> {
    const page = await fetchMessagePage(`${AGENT}/sessions/${id}/messages?before=${seq + 1}&limit=1`);
    return page.find((m) => m.seq === seq);
}

export async function searchSession(id: number, q: string, signal?: AbortSignal): Promise<MessageMatch[]> {
    const env = await apiJSON<MessageMatch[]>(`${AGENT}/sessions/${id}/search?q=${encodeURIComponent(q)}`, {
        signal,
    });
    if (!ok(env)) throw new Error(env.message || `HTTP ${env.code}`);
    return env.data ?? [];
}

/** 重试最近失败轮 (受理 202); 运行中或无失败返回 409. */
export function retrySession(id: number) {
    return command<null>(`${AGENT}/sessions/${id}/retry`, "POST", undefined, {
        refetch: [...SESSIONS, ...sessionOf(id)],
    });
}

export function stopShell(id: number) {
    return command<null>(`${AGENT}/shells/${id}/stop`, "POST");
}

/** 将当前前台命令转入后台继续执行. */
export function moveToBackground(id: number) {
    return command<{ moved: number }>(`${AGENT}/sessions/${id}/background`, "POST");
}

/** 提交会话问题反馈 (独立于对话); 同会话同标题去重并返回 created=false. */
export function reportBug(
    id: number,
    p: { category: AgentBugReport["category"]; title: string; what_happened: string; repro: string },
) {
    return command<{ report: AgentBugReport; created: boolean }>(`${AGENT}/sessions/${id}/bug-reports`, "POST", p);
}

const BUG_REPORTS: Refetch = [`${AGENT}/bug-reports`];

export const useBugReports = (archived: boolean) =>
    useList<AgentBugReport>(`${AGENT}/bug-reports?archived=${archived}`);

export const useBugReportCounts = () => useFetch<{ open: number; archived: number }>(`${AGENT}/bug-reports/counts`);

export function archiveBugReport(id: number, archived: boolean) {
    return saveRow(`${AGENT}/bug-reports/${id}`, "PATCH", { archived }, { refetch: BUG_REPORTS });
}

/** keepalive 保证撤销窗口关闭页面时请求仍可发出. */
export const deleteBugReport = (id: number) =>
    deleteRow(`${AGENT}/bug-reports/${id}`, { keepalive: true, refetch: BUG_REPORTS });

export const useRuntimeSettings = <T>(enabled = true) => useFetch<T>(enabled ? `${AGENT}/settings` : null);

/** 同时刷新 roles (助手名映射为 BaseRole 显示名). */
export const patchRuntimeSettings = <T>(patch: Record<string, unknown>) =>
    saveRow<T>(`${AGENT}/settings`, "PATCH", patch, { refetch: [`${AGENT}/settings`, `${AGENT}/roles`] });

const NO_PRIORITY: readonly string[] = [];

/** 模型优先级 (运行设置 model.priority, 模型引用从高到低): 首项即默认模型, 也是模型故障时的接替顺序. */
export function useModelPriority(): readonly string[] {
    return (
        useRuntimeSettings<{ settings: { model?: { priority?: string[] | null } } }>().data?.settings.model?.priority ??
        NO_PRIORITY
    );
}

/** 整体替换模型优先级. */
export const saveModelPriority = (priority: string[]) => patchRuntimeSettings({ model: { priority } });

export async function listDockerImages(socket: string | undefined, signal?: AbortSignal): Promise<Outcome<string[]>> {
    try {
        const res = await apiJSON<string[]>(`${AGENT}/settings/docker-images`, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ socket }),
            signal,
        });
        if (ok(res) && Array.isArray(res.data)) return { ok: true, data: res.data };
        return { ok: false, code: res.code, message: res.message || `HTTP ${res.code}` };
    } catch (err) {
        return { ok: false, code: 0, message: errText(err) };
    }
}

const MCP_SERVERS: Refetch = [`${AGENT}/mcp-servers`];
onFact("mcp", () => MCP_SERVERS);

export const useMcpServers = () => useFetch<AgentMcpServer[]>(`${AGENT}/mcp-servers`);

/** id 为 0 时新建; env/headers 省略保留原值, 空串清空. */
export function saveMcpServer(
    id: number,
    p: Pick<AgentMcpServer, "name" | "transport" | "command" | "args" | "url" | "timeout" | "enabled"> & {
        env?: string;
        headers?: string;
    },
) {
    return saveRow<AgentMcpServer>(id ? `${AGENT}/mcp-servers/${id}` : `${AGENT}/mcp-servers`, id ? "PUT" : "POST", p, {
        refetch: MCP_SERVERS,
    });
}

export const reconnectMcpServer = (id: number) =>
    saveRow<AgentMcpServer>(`${AGENT}/mcp-servers/${id}/reconnect`, "POST", {}, { refetch: MCP_SERVERS });

export const deleteMcpServer = (id: number) => deleteRow(`${AGENT}/mcp-servers/${id}`, { refetch: MCP_SERVERS });

export type SessionPatch = Partial<Pick<AgentSession, "title" | "model" | "thinking" | "effort" | "internal">> & {
    archived?: boolean;
};

/** 会话 PATCH 唯一入口; 等待服务端确认后刷新缓存. */
export function patchSession(id: number, patch: SessionPatch) {
    return saveRow<AgentSession>(`${AGENT}/sessions/${id}`, "PATCH", patch, {
        refetch: [...SESSIONS, ...sessionOf(id)],
    });
}

export const archiveSession = (id: number, archived: boolean) => patchSession(id, { archived });

export async function restoreSession(id: number): Promise<Outcome> {
    const res = await command<null>(`${AGENT}/sessions/${id}/restore`, "POST", undefined, {
        failure: "session.restoreFailed",
        refetch: [...SESSIONS, ...sessionOf(id)],
    });
    return res.ok ? { ok: true, data: undefined } : res;
}

export const purgeSession = (id: number) =>
    deleteRow(`${AGENT}/sessions/${id}?purge=true`, {
        failure: "session.purgeFailed",
        keepalive: true,
        refetch: SESSIONS,
    });

/** 移入回收站 (7 天后清除); keepalive 保证撤销窗口关闭页面时请求仍可发出. */
export const deleteSession = (id: number) =>
    deleteRow(`${AGENT}/sessions/${id}`, { keepalive: true, refetch: [...SESSIONS, ...sessionOf(id)] });

const skillPath = (name: string) => `${AGENT}/skills/${encodeURIComponent(name)}`;

export function createSkill(name: string, description: string) {
    return saveRow<{ name: string }>(`${AGENT}/skills`, "POST", { name, description });
}

export function deleteSkill(name: string) {
    return deleteRow(skillPath(name));
}

export function useSkillFiles(name: string | null): FetchState<string[]> {
    return useFetch<string[]>(name ? `${skillPath(name)}/files` : null);
}

export function useSkillFile(name: string | null, path: string | null): FetchState<{ path: string; content: string }> {
    return useFetch<{ path: string; content: string }>(
        name && path ? `${skillPath(name)}/file?path=${encodeURIComponent(path)}` : null,
    );
}

export function writeSkillFile(name: string, path: string, content: string) {
    return saveRow(`${skillPath(name)}/file`, "PUT", { path, content });
}

export function deleteSkillFile(name: string, path: string) {
    return deleteRow(`${skillPath(name)}/file?path=${encodeURIComponent(path)}`);
}

export async function probeProvider(input: {
    provider_id?: number;
    kind: string;
    base_url: string;
    api_key?: string;
}): Promise<AgentProbeResult> {
    const t0 = performance.now();
    try {
        const res = await apiSend<AgentModel[]>(`${AGENT}/providers/probe`, "POST", input);
        if (!ok(res)) return { ok: false, message: res.message || `HTTP ${res.code}` };
        return { ok: true, latency_ms: Math.round(performance.now() - t0), models: res.data ?? [] };
    } catch (err) {
        return { ok: false, message: errText(err) };
    }
}

const EMPTY_LIVE: LiveText = { text: "", thinking: "" };
const EMPTY_PROGRESS: StreamProgress = { tool: "", tokens: 0 };

export interface FeedLive {
    live: LiveText;
    progress: StreamProgress;
    outputs: Record<string, string>;
    retry: { attempt: number; max: number; at: string; error: string } | null;
}
const EMPTY_FEED_LIVE: FeedLive = { live: EMPTY_LIVE, progress: EMPTY_PROGRESS, outputs: {}, retry: null };

/** 独立流式状态仓, 避免高频分片触发整个会话页重渲染. */
class LiveStore {
    private state = EMPTY_FEED_LIVE;
    private subs = new Set<() => void>();
    get = () => this.state;
    subscribe = (fn: () => void) => {
        this.subs.add(fn);
        return () => {
            this.subs.delete(fn);
        };
    };
    set(patch: Partial<FeedLive> | ((cur: FeedLive) => Partial<FeedLive>)) {
        const next = typeof patch === "function" ? patch(this.state) : patch;
        let changed = false;
        for (const k of Object.keys(next) as (keyof FeedLive)[]) if (next[k] !== this.state[k]) changed = true;
        if (!changed) return;
        this.state = { ...this.state, ...next };
        for (const fn of this.subs) fn();
    }
}

export function useFeedLive(feed: SessionFeedState): FeedLive {
    return React.useSyncExternalStore(feed.liveStore.subscribe, feed.liveStore.get, feed.liveStore.get);
}

/** 单页加载轮数 (服务端另按字节封顶并保持单轮完整). */
const FEED_ROUNDS = 3;

type FeedData = { messages: SessionMessage[]; spans: Span[] };
const EMPTY_DATA: FeedData = { messages: [], spans: [] };

/** 合并历史页并更新覆盖段; fresh=true 时以新页覆盖同 seq 记录. */
const withPage = (cur: FeedData, page: SessionMessage[], lo: number, hi: number, fresh = false): FeedData => ({
    messages: fresh ? mergeBySeq(cur.messages, page) : mergeBySeq(page, cur.messages),
    spans: cover(cur.spans, lo, hi),
});

type FeedCacheEntry = FeedData & {
    steps: AgentStep[];
    rounds: ReadonlyMap<number, AgentRound>;
};
/** 最近 8 个会话的内存 LRU 缓存 (切走时截留尾部 200 条), 切换回看免闪骨架. */
const feedCache = new Map<number, FeedCacheEntry>();
const FEED_CACHE_SESSIONS = 8;
const FEED_CACHE_KEEP = 200;

function cacheGet(id: number): FeedCacheEntry | undefined {
    const hit = feedCache.get(id);
    if (hit) {
        feedCache.delete(id);
        feedCache.set(id, hit);
    }
    return hit;
}
function cachePut(id: number, value: FeedCacheEntry) {
    feedCache.delete(id);
    feedCache.set(id, value);
    while (feedCache.size > FEED_CACHE_SESSIONS) feedCache.delete(feedCache.keys().next().value as number);
}
function cacheTrim(id: number) {
    const hit = feedCache.get(id);
    if (hit) feedCache.set(id, { ...hit, ...keepTail(hit.messages, hit.spans, FEED_CACHE_KEEP) });
}

const NO_ROUNDS: ReadonlyMap<number, AgentRound> = new Map();

export interface SessionSnapshot {
    session: AgentSession | null;
    queue: AgentInput[];
    questions: UserQuestion[];
    shells: AgentShell[];
    schedules: AgentSchedule[];
}
const EMPTY_SNAPSHOT: SessionSnapshot = { session: null, queue: [], questions: [], shells: [], schedules: [] };

/** 合并轮次记录; over=true 允许 SSE 推送覆盖, 否则仅补缺. */
function mergeRounds(
    cur: ReadonlyMap<number, AgentRound>,
    rounds: AgentRound[],
    over: boolean,
): ReadonlyMap<number, AgentRound> {
    const next = new Map(cur);
    for (const r of rounds) if (over || !next.has(r.round)) next.set(r.round, r);
    return next;
}

/**
 * 订阅会话执行反馈: 连接先拉最新一页并以末条 seq 为游标接 SSE, 历史按段分页与后台补缺 (spans.ts).
 * 高频流式增量隔离在 liveStore (useFeedLive); 页面隐藏期间暂存帧并于恢复可见时回放.
 */
export function useSessionFeed(sessionID: number) {
    const cached = cacheGet(sessionID);
    const [data, setData] = React.useState<FeedData>(() =>
        cached ? { messages: cached.messages, spans: cached.spans } : EMPTY_DATA,
    );
    const [steps, setSteps] = React.useState<AgentStep[]>(() => cached?.steps ?? []);
    const [rounds, setRounds] = React.useState(() => cached?.rounds ?? NO_ROUNDS);
    const [snapshot, setSnapshot] = React.useState(EMPTY_SNAPSHOT);
    const [liveStore, setLiveStore] = React.useState(() => new LiveStore());
    const [blocked, setBlocked] = React.useState<BlockedNote[]>([]);
    const [loading, setLoading] = React.useState(() => !cached && sessionID > 0);
    const [error, setError] = React.useState<string | null>(null);
    const [loadingOlder, setLoadingOlder] = React.useState(false);
    const [gapInView, setGapInView] = React.useState<number | null>(null);

    // 会话切换时在渲染期同步置换缓存, 避免闪烁上一会话内容
    const [shownID, setShownID] = React.useState(sessionID);
    if (shownID !== sessionID) {
        const hit = cacheGet(sessionID);
        setShownID(sessionID);
        setData(hit ? { messages: hit.messages, spans: hit.spans } : EMPTY_DATA);
        setSteps(hit?.steps ?? []);
        setRounds(hit?.rounds ?? NO_ROUNDS);
        setSnapshot(EMPTY_SNAPSHOT);
        setLiveStore(new LiveStore());
        setBlocked([]);
        setLoading(!hit && sessionID > 0);
        setError(null);
        setLoadingOlder(false);
        setGapInView(null);
    }
    const { messages, spans } = data;

    const latest = React.useRef({ sessionID, spans });
    latest.current = { sessionID, spans };

    React.useEffect(() => {
        if (!sessionID || sessionID <= 0) return;
        let closed = false;
        let blockedID = 0;
        // 轮次或阶段变化时刷新会话级派生产物 (用量, 检查点, 失败请求)
        let stage = "";
        let cursor = -1;
        // 页面隐藏时暂存帧, 记录到达时游标以锚定提示位置与覆盖区间
        const pending: { fb: Feedback; after: number; from: number }[] = [];

        const apply = (fb: Feedback, after: number, from: number) => {
            switch (fb.kind) {
                case "message":
                    setData((cur) => ({
                        messages: insertBySeq(cur.messages, fb.message),
                        spans: cover(cur.spans, from, fb.message.seq),
                    }));
                    liveStore.set({ live: EMPTY_LIVE, progress: EMPTY_PROGRESS, retry: null });
                    break;
                case "retry":
                    liveStore.set({ retry: fb.retry });
                    break;
                case "delta": {
                    const tokens = estimateTokens(fb.delta);
                    liveStore.set((cur) => ({
                        retry: null,
                        progress: { tool: fb.tool || cur.progress.tool, tokens: cur.progress.tokens + tokens },
                        ...(fb.tool
                            ? {}
                            : {
                                  live: fb.thinking
                                      ? { ...cur.live, thinking: cur.live.thinking + fb.delta }
                                      : { ...cur.live, text: cur.live.text + fb.delta },
                              }),
                    }));
                    break;
                }
                case "session": {
                    if (!fb.session) break;
                    const now = `${fb.session.round}:${fb.session.phase}`;
                    if (stage && stage !== now) refetchWhere(sessionOf(sessionID));
                    stage = now;
                    setSnapshot((cur) => ({ ...cur, session: fb.session ?? null }));
                    // 历史回放在首帧 session 快照前完成
                    setLoading(false);
                    if (fb.session.status !== "running") liveStore.set(EMPTY_FEED_LIVE);
                    break;
                }
                case "queue":
                    setSnapshot((cur) => ({ ...cur, queue: fb.queue ?? [] }));
                    break;
                case "question":
                    setSnapshot((cur) => ({ ...cur, questions: fb.questions ?? [] }));
                    break;
                case "shell":
                    setSnapshot((cur) => ({ ...cur, shells: fb.shells ?? [] }));
                    break;
                case "schedule":
                    setSnapshot((cur) => ({ ...cur, schedules: fb.schedules ?? [] }));
                    break;
                case "round":
                    setRounds((cur) => mergeRounds(cur, fb.rounds, true));
                    break;
                case "output":
                    liveStore.set((cur) => ({ outputs: { ...cur.outputs, [fb.tool_use_id]: fb.output } }));
                    break;
                case "steps":
                    setSteps(fb.steps ?? []);
                    break;
                case "hook_blocked":
                case "read_only":
                case "compaction_failed": {
                    const note = { id: ++blockedID, afterSeq: after, textKey: fb.key, textArgs: fb.args };
                    setBlocked((prev) => [...prev.slice(-9), note]);
                    break;
                }
            }
        };

        // 合并隐藏期间的连续同类 delta, 同工具 output 仅保留末帧
        const hold = (fb: Feedback, from: number) => {
            const prev = pending[pending.length - 1]?.fb;
            if (
                fb.kind === "delta" &&
                prev?.kind === "delta" &&
                !fb.tool &&
                !prev.tool &&
                Boolean(fb.thinking) === Boolean(prev.thinking)
            ) {
                prev.delta += fb.delta;
                return;
            }
            if (fb.kind === "output" && prev?.kind === "output" && prev.tool_use_id === fb.tool_use_id) {
                prev.output = fb.output;
                return;
            }
            pending.push({ fb, after: cursor, from });
        };
        const onVisible = () => {
            if (document.hidden || pending.length === 0) return;
            for (const x of pending.splice(0)) apply(x.fb, x.after, x.from);
        };
        document.addEventListener("visibilitychange", onVisible);

        const onData = (data: string) => {
            let fb: Feedback;
            try {
                fb = JSON.parse(data) as Feedback;
            } catch {
                return;
            }
            const from = cursor + 1;
            if (fb.kind === "message") cursor = Math.max(cursor, fb.message.seq);
            if (document.hidden) hold(fb, from);
            else apply(fb, cursor, from);
        };

        const loadSteps = async () => {
            try {
                const res = await apiJSON<AgentStep[]>(`${AGENT}/sessions/${sessionID}/steps`);
                if (!closed && ok(res)) setSteps(res.data ?? []);
            } catch {
                // 失败由后续 steps 帧补齐
            }
        };

        const loadLatestPage = async () => {
            const page = await fetchMessagePage(`${AGENT}/sessions/${sessionID}/messages?rounds=${FEED_ROUNDS}`);
            if (closed) return;
            const last = page.at(-1)?.seq;
            cursor = last ?? -1;
            if (last !== undefined) setData((cur) => withPage(cur, page, page[0].seq, last, true));
        };

        const stop = followStream(
            () => `${AGENT}/sessions/${sessionID}/stream?after=${cursor}`,
            onData,
            () => {
                setError(null);
                // 重连后清空未落库流式增量, 以落库消息为准
                for (let i = pending.length - 1; i >= 0; i--) if (pending[i].fb.kind === "delta") pending.splice(i, 1);
                liveStore.set({ live: EMPTY_LIVE, progress: EMPTY_PROGRESS });
            },
            {
                before: async () => {
                    await loadLatestPage();
                    if (!closed) void loadSteps();
                },
                onDrop: (err, fatal) => {
                    if (err === undefined) return;
                    if (!fatal) setError(errText(err));
                    else {
                        setError(
                            err instanceof HttpError && err.status === 404 ? tNow("session.missing") : errText(err),
                        );
                        setLoading(false);
                    }
                },
            },
        );
        return () => {
            closed = true;
            stop();
            document.removeEventListener("visibilitychange", onVisible);
            cacheTrim(sessionID);
        };
    }, [sessionID, liveStore]);

    React.useEffect(() => {
        if (sessionID > 0 && shownID === sessionID && (loading === false || messages.length > 0)) {
            cachePut(sessionID, { messages, spans, steps, rounds });
        }
    }, [sessionID, shownID, loading, messages, spans, steps, rounds]);

    // 按缺失区间补拉历史消息对应轮次记录 (仅补缺, 保留 SSE 推送)
    const askedRounds = React.useRef(new Set<string>());
    React.useEffect(() => {
        if (sessionID <= 0 || shownID !== sessionID) return;
        const asked = askedRounds.current;
        const missing = [...new Set(messages.map((m) => m.round))].filter(
            (r) => r > 0 && !rounds.has(r) && !asked.has(`${sessionID}:${r}`),
        );
        if (missing.length === 0) return;
        for (const r of missing) asked.add(`${sessionID}:${r}`);
        const forget = () => {
            for (const r of missing) asked.delete(`${sessionID}:${r}`);
        };
        apiJSON<AgentRound[]>(
            `${AGENT}/sessions/${sessionID}/rounds?from=${Math.min(...missing)}&to=${Math.max(...missing)}`,
        )
            .then((res) => {
                if (!ok(res)) return forget();
                const got = res.data ?? [];
                const hit = feedCache.get(sessionID);
                if (hit) cachePut(sessionID, { ...hit, rounds: mergeRounds(hit.rounds, got, false) });
                if (latest.current.sessionID === sessionID) setRounds((cur) => mergeRounds(cur, got, false));
            })
            .catch(forget);
    }, [sessionID, shownID, messages, rounds]);

    const olderBusy = React.useRef(0);
    const loadOlder = React.useCallback(async () => {
        const first = latest.current.spans[0];
        if (olderBusy.current === sessionID || !first || first.lo <= 0) return;
        const before = first.lo;
        olderBusy.current = sessionID;
        setLoadingOlder(true);
        try {
            const page = await fetchMessagePage(
                `${AGENT}/sessions/${sessionID}/messages?before=${before}&rounds=${FEED_ROUNDS}`,
            );
            if (latest.current.sessionID === sessionID)
                setData((cur) => withPage(cur, page, page[0]?.seq ?? 0, before - 1));
        } catch (err) {
            toast.error(tNow("session.olderFailed", { message: errText(err) }));
        } finally {
            if (olderBusy.current === sessionID) olderBusy.current = 0;
            if (latest.current.sessionID === sessionID) setLoadingOlder(false);
        }
    }, [sessionID]);

    /** 跳转加载 seq 起的一页消息, 与已有区间之间的空缺交由后台补齐. */
    const reveal = React.useCallback(
        async (seq: number) => {
            try {
                const page = await fetchMessagePage(
                    `${AGENT}/sessions/${sessionID}/messages?after=${seq - 1}&rounds=${FEED_ROUNDS}`,
                );
                const last = page.at(-1)?.seq;
                if (latest.current.sessionID !== sessionID || last === undefined) return false;
                setData((cur) => withPage(cur, page, seq, last));
                return true;
            } catch (err) {
                toast.error(tNow("session.pageFailed", { message: errText(err) }));
                return false;
            }
        },
        [sessionID],
    );

    // 逐页补齐区间空缺: 优先可见空缺 (自上而下), 否则补最末空缺 (自下而上)
    const gaps = React.useMemo(() => gapsOf(spans), [spans]);
    const filling = React.useRef(0);
    // 补齐失败的退避按会话记账, 切换会话后不沿用上一会话的暂停与失败次数
    const fillFailures = React.useRef({ sessionID: 0, count: 0 });
    const [pausedFor, setPausedFor] = React.useState(0);
    const fillPaused = pausedFor === sessionID;
    React.useEffect(() => {
        if (sessionID <= 0 || shownID !== sessionID || gaps.length === 0 || fillPaused) return;
        if (filling.current === sessionID) return;
        const shown = gaps.find((g) => g.after === gapInView);
        const gap = shown ?? gaps[gaps.length - 1];
        const query = shown ? `after=${gap.after}` : `before=${gap.before}`;
        filling.current = sessionID;
        fetchMessagePage(`${AGENT}/sessions/${sessionID}/messages?${query}&rounds=${FEED_ROUNDS}`)
            .then((page) => {
                if (filling.current === sessionID) filling.current = 0;
                fillFailures.current = { sessionID, count: 0 };
                if (latest.current.sessionID !== sessionID) return;
                // 空页表示空缺内无消息, 直接封闭整段空缺
                const lo = shown ? gap.after + 1 : (page[0]?.seq ?? gap.after + 1);
                const hi = shown ? (page.at(-1)?.seq ?? gap.before - 1) : gap.before - 1;
                setData((cur) => withPage(cur, page, lo, hi));
            })
            .catch(() => {
                if (filling.current === sessionID) filling.current = 0;
                if (latest.current.sessionID !== sessionID) return;
                const prev = fillFailures.current;
                const count = prev.sessionID === sessionID ? prev.count + 1 : 1;
                fillFailures.current = { sessionID, count };
                setPausedFor(sessionID);
                setTimeout(() => setPausedFor((cur) => (cur === sessionID ? 0 : cur)), retryDelay(count));
            });
    }, [sessionID, shownID, gaps, gapInView, fillPaused]);

    return {
        messages,
        spans,
        gaps,
        steps,
        rounds,
        ...snapshot,
        liveStore,
        blocked,
        loading,
        error,
        // 会话内 seq 从 0 连续递增
        hasMore: spans.length > 0 && spans[0].lo > 0,
        loadingOlder,
        loadOlder,
        reveal,
        showGap: setGapInView,
    };
}

export type SessionFeedState = ReturnType<typeof useSessionFeed>;

type SessionFrame = Extract<Feedback, { kind: "session" }>;

interface WorkspaceReader {
    open: () => void;
    frame: (f: SessionFrame) => void;
}

/** 每工作空间复用一条 SSE 连接, 末个订阅者退出时关闭. */
const workspaceStreams = new Map<number, { readers: Set<WorkspaceReader>; connected: boolean; close: () => void }>();

function subscribeWorkspace(workspaceID: number, reader: WorkspaceReader): () => void {
    let stream = workspaceStreams.get(workspaceID);
    if (!stream) {
        const s = { readers: new Set<WorkspaceReader>(), connected: false, close: () => {} };
        const onData = (data: string) => {
            let f: Feedback;
            try {
                f = JSON.parse(data) as Feedback;
            } catch {
                return;
            }
            if (f.kind === "session") for (const r of s.readers) r.frame(f);
        };
        s.close = followStream(
            () => `${AGENT}/workspaces/${workspaceID}/stream`,
            onData,
            () => {
                s.connected = true;
                for (const r of s.readers) r.open();
            },
            {
                onDrop: () => {
                    s.connected = false;
                },
            },
        );
        stream = s;
        workspaceStreams.set(workspaceID, s);
    }
    const s = stream;
    s.readers.add(reader);
    if (s.connected) reader.open();
    return () => {
        s.readers.delete(reader);
        if (s.readers.size === 0) {
            s.close();
            workspaceStreams.delete(workspaceID);
        }
    };
}

/** 按查询条件缓存会话列表, 重挂载时免闪空态. */
const liveLists = new Map<string, AgentSession[]>();

/** 订阅工作空间流实时维护会话列表: 连接时拉取全页并回放期间暂存帧, 后续按 keep 增删替换. */
export function useLiveSessions(
    workspaceID: number,
    q: SessionQuery | null,
    keep: (s: AgentSession) => boolean,
): FetchState<SessionPage> {
    const key = q && workspaceID > 0 ? JSON.stringify(q) : null;
    const [items, setItems] = React.useState<AgentSession[] | null>(() => (key ? (liveLists.get(key) ?? null) : null));
    const [failure, setFailure] = React.useState<Error | null>(null);
    const [shown, setShown] = React.useState(key);
    if (shown !== key) {
        setShown(key);
        setItems(key ? (liveLists.get(key) ?? null) : null);
        setFailure(null);
    }
    const keepRef = React.useRef(keep);
    keepRef.current = keep;
    const refetch = React.useRef<() => void>(() => {});
    React.useEffect(() => {
        if (!key) return;
        const query = JSON.parse(key) as SessionQuery;
        let list: AgentSession[] | null = null;
        let pending: SessionFrame[] = [];
        let fetching = 0;
        const apply = (cur: AgentSession[], f: SessionFrame) => {
            const at = cur.findIndex((s) => s.id === f.session_id);
            const keepIt = f.session !== undefined && keepRef.current(f.session);
            if (at < 0) return keepIt && f.session ? [...cur, f.session] : cur;
            return keepIt && f.session ? cur.with(at, f.session) : cur.toSpliced(at, 1);
        };
        const put = (next: AgentSession[]) => {
            list = next;
            liveLists.set(key, next);
            setItems(next);
        };
        const open = () => {
            const mine = ++fetching;
            list = null;
            pending = [];
            fetchSessionPages(query).then(
                (page) => {
                    if (mine !== fetching) return;
                    put(pending.reduce(apply, page.items));
                    pending = [];
                    setFailure(null);
                },
                (err) => {
                    if (mine === fetching) setFailure(err instanceof Error ? err : new Error(String(err)));
                },
            );
        };
        refetch.current = open;
        const stop = subscribeWorkspace(workspaceID, {
            open,
            frame: (f) => {
                if (list === null) pending.push(f);
                else put(apply(list, f));
            },
        });
        return () => {
            // 作废在途请求, 避免旧工作空间的响应覆盖新工作空间的列表
            fetching++;
            refetch.current = () => {};
            stop();
        };
    }, [workspaceID, key]);
    const reload = React.useCallback(() => refetch.current(), []);
    if (!key) return { data: null, total: 0, loading: false, error: null, failure: null, reload };
    return {
        data: items ? { items, total: items.length } : null,
        total: items?.length ?? 0,
        loading: items === null && failure === null,
        error: failure ? errText(failure) : null,
        failure,
        reload,
    };
}
