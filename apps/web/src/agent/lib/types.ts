// Agent 模块 (/api/v1/agent) 接口类型, 对应 runtime/internal/agent 的 JSON 契约.

import type { TKey } from "@/i18n";
import type { UserQuestion } from "./questions";

/** 会话状态 (见 @docs/runtime/harness.md). */
export type SessionStatus = "running" | "idle" | "stopped";

/** 轮次阶段; compacting 独立于轮次执行. */
export type SessionPhase = "none" | "queued" | "running" | "suspended" | "compacting";

/** 最近一轮结束原因; 空串表示尚未完成过轮次. */
export type EndReason =
    | ""
    | "natural"
    | "max_turns"
    | "timeout"
    | "stop"
    | "restart"
    | "hook_stop"
    | "input_blocked"
    | "api_error"
    | "retired";

export interface MessageTurn {
    seq: number;
    text: string;
}

export interface MessageMatch {
    seq: number;
    role: string;
    snippet: string;
    at: string;
}

export interface AgentSession {
    id: number;
    workspace_id: number;
    parent_session_id?: number;
    root_session_id: number;
    /** 派生本子会话的 SessionSpawn tool_use_id. */
    parent_tool_use_id?: string;
    depth: number;
    role: string;
    title: string;
    title_manual?: boolean;
    /** 会话级覆盖, 存模型引用 (见 model-ref.ts); 空串依次回退 Role 声明与全局默认. */
    model: string;
    thinking: "" | "disabled" | "enabled";
    effort: "" | "low" | "medium" | "high" | "xhigh" | "max";
    status: SessionStatus;
    phase: SessionPhase;
    round: number;
    stop_kind?: "stop" | "interrupt";
    /** 最近一次 stop 原因 (至下一轮开始); stop_kind 非空时表示停止中. */
    stop_reason?: string;
    end_reason: EndReason;
    /** 最近一轮失败信息 (errored_at 非空即失败), 下一轮启动时清空. */
    error?: string;
    error_model?: string;
    errored_at?: string;
    /** Automator 对顶层会话的自动重试计划; attempt > max 表示重试耗尽待人工处理. */
    retry_plan?: { attempt: number; max: number; next_at: string } | null;
    deadline_at?: string;
    batch?: unknown[];
    /** 非空时会话只读 (Role 或 Automator 已缺失). */
    read_only_reason?: "role_gone" | "orchestrator_gone";
    workspace_name?: string;
    archived_at?: string;
    deleted_at?: string | null;
    expires_at?: string | null;
    /** 内部会话 (子会话随顶层会话): 工作空间里的非内部会话看不到它, 它看得到全部会话. */
    internal?: boolean;
    match?: MessageMatch;
    user_input_at?: string;
    /** 后台团队会话归属 (子会话继承顶层); 普通用户会话为 null. */
    team_id?: number | null;
    team_name?: string | null;
    automator_id?: string | null;
    label?: string | null;
    pinned?: boolean | null;
    /** Automator 维护的团队会话关注态; 普通会话为 null. */
    attention?: "" | "paused" | "failed" | null;
    created_at: string;
    updated_at: string;
}

export interface AgentRole {
    name: string;
    display_name: string;
    /** 插件前端 icons 表键名, 空串用通用图标. */
    icon: string;
    description: string;
    prompt: string;
    /** 生效工具集 (含自动附带的 Skill, TaskStop 与子会话工具). */
    tools: string[];
    skills: string[];
    max_turns: number;
    round_timeout_ms: number;
    model: string;
    thinking: "" | "disabled" | "enabled";
    effort: "" | "low" | "medium" | "high" | "xhigh" | "max";
}

/** 模型创建的定时任务; cron 为空为一次性 (ScheduleWakeup). */
export interface AgentSchedule {
    id: number;
    session_id: number;
    cron: string;
    prompt: string;
    reason?: string;
    recurring: boolean;
    next_at: string;
    fired: number;
}

/** 轮次开始时的工作空间快照, 绑定至该轮首条消息 seq. */
export interface AgentCheckpoint {
    seq: number;
    commit: string;
    created_at: string;
}

/** plugin(内置只读), global(运行时目录 skills/), project(工作空间 skills/, 同名覆盖 global). */
export type SkillScope = "plugin" | "global" | "project";

export interface AgentSkill {
    name: string;
    description: string;
    when_to_use?: string;
    scope: SkillScope;
    plugin: string;
    roles: string[];
    body: string;
    /** 外部 Skill 校验失败原因 (加载时跳过). */
    error?: string;
    path?: string;
    overrides?: boolean;
}

export interface MessagePart {
    /** ledger 仅记账本来源, 跳过模型与时间线渲染. */
    type: "text" | "thinking" | "redacted_thinking" | "tool_call" | "tool_result" | "compaction" | "media" | "ledger";
    text?: string;
    /** redacted_thinking 的加密载荷, 仅透传回原模型. */
    data?: string;
    tool_use_id?: string;
    name?: string;
    input?: Record<string, unknown>;
    output?: string;
    is_error?: boolean;
    summary?: string;
    media?: { path: string; media_type: string }[];
    /** 仅控制台展示的结构化结果 (如 Write/Edit 文件改动). */
    display?: FileChange;
    /** 运行时标注的来源元数据 (loop.Origin), 控制台按此识别片段. */
    origin?: PartOrigin;
}

/** 片段来源元数据; 同一来源批次仅首段携带 state. */
export interface PartOrigin {
    source: string;
    op?: "baseline" | "delta" | "overwrite" | "retract";
    state?: unknown;
}

export interface FileChange {
    path: string;
    created?: boolean;
    added: number;
    removed: number;
    hunks?: DiffHunk[];
    /** 改动过长时 hunks 仅截留前段, added/removed 仍为全量. */
    clipped?: boolean;
}

/** 统一 diff 块 (前后 3 行上下文, 行号从 1 起, 保留 CRLF 中的 \r). */
export interface DiffHunk {
    old_start: number;
    old_lines: number;
    new_start: number;
    new_lines: number;
    lines: string[];
}

/** 历史消息: user+input 为轮次输入, user+synthetic 为运行时注入, user+"" 为工具结果, assistant+error 为 API 错误. */
export interface SessionMessage {
    session_id: number;
    seq: number;
    /** 非轮次写入 (如压缩) 为 0. */
    round: number;
    role: "user" | "assistant" | "system" | "developer";
    kind?: "" | "input" | "synthetic" | "error" | "retry";
    parts: MessagePart[];
    /** 助手消息含 provider/model/stop/usage, 接替后的首条回复或接替模型的错误另含 replaced; 输入消息含 input 及 external 的 sender. */
    meta?: {
        model?: string;
        provider?: number;
        replaced?: ReplacedModel;
        stop?: string;
        usage?: { input: number; output: number };
        input?: string;
        sender?: string;
    };
    created_at: string;
}

export interface AgentInput {
    id: number;
    /** user / external / parent / peer / schedule 或触发类 compact / replay / continue. */
    kind: string;
    role: "user" | "system" | "developer";
    text: string;
    /** 投递方标记 (external 映射见 feed/registries/inputs.ts). */
    sender?: string;
    created_at: string;
    from_session_id?: number;
    /** 为 true 时等当前轮结束入下轮, 否则下一次模型调用前插队. */
    next_round?: boolean;
}

export type StepStatus = "pending" | "in_progress" | "completed";

/** 会话内 LLM 维护的计划步骤 (外部只读). */
export interface AgentStep {
    session_id: number;
    id: number;
    subject: string;
    description?: string;
    active_form?: string;
    status: StepStatus;
    blocks: number[];
    blocked_by: number[];
    owner?: string;
    metadata?: Record<string, unknown>;
    created_at: string;
    updated_at: string;
}

export interface AgentShell {
    id: number;
    session_id: number;
    workspace_id: number;
    tool_use_id: string;
    command: string;
    description: string;
    status: "running" | "ended";
    /** natural | timeout | output_limit | stop | restart | lost, 运行中为空. */
    end_reason: string;
    exit_code: number | null;
    output_purged: boolean;
    created_at: string;
    ended_at?: string;
}

export interface AgentRound {
    round: number;
    kind: "run" | "unstarted";
    started_at: string;
    ended_at?: string;
    end_reason?: EndReason;
}

/** SSE 执行反馈帧 (runtime/internal/agent/harness.Feedback); delta/output/提示仅实时推送, 其余为提交后快照. */
export type Feedback =
    | { kind: "message"; session_id: number; message: SessionMessage }
    /** thinking 为思考流; tool 非空时为工具入参增量 JSON. */
    | { kind: "delta"; session_id: number; delta: string; thinking?: boolean; tool?: string }
    | { kind: "output"; session_id: number; tool_use_id: string; output: string }
    /** session 缺失表示会话已彻底删除; 工作空间流仅推此帧. */
    | { kind: "session"; session_id: number; session?: AgentSession }
    | { kind: "queue"; session_id: number; queue?: AgentInput[] }
    | { kind: "question"; session_id: number; questions?: UserQuestion[] }
    /** 游标所在及后续轮次记录. */
    | { kind: "round"; session_id: number; rounds: AgentRound[] }
    | { kind: "shell"; session_id: number; shells?: AgentShell[] }
    | { kind: "schedule"; session_id: number; schedules?: AgentSchedule[] }
    | { kind: "steps"; session_id: number; steps?: AgentStep[] }
    /** 不落库提示帧, key/args 对应前端词表. */
    | {
          kind: "hook_blocked" | "read_only" | "compaction_failed";
          session_id: number;
          key: TKey;
          args?: Record<string, string>;
      }
    | { kind: "retry"; session_id: number; retry: { attempt: number; max: number; at: string; error: string } };

/** 缺省按协议回退默认值 (anthropic: 200K/64K/图片+PDF; openai: 128K/无上限/纯文本). */
export interface AgentModel {
    id: string;
    /** 别名 (保存时缺省为模型 id); 别名相同的模型故障时互为接替. */
    name: string;
    context_window?: number;
    max_tokens?: number;
    images?: boolean;
    pdf?: boolean;
    /** 仅从供应商导入并原样回传的 thinking 类型. */
    thinking_on?: string;
    thinking_off?: string;
}

export interface AgentProvider {
    id: number;
    name: string;
    kind: "anthropic" | "openai";
    base_url: string;
    models: AgentModel[];
    has_key: boolean;
    /** 故障冷却中的模型, 按模型 id; 冷却期间接替时跳过, 到期, 手动恢复或在会话里选定它即解除. */
    faults?: Record<string, AgentModelFault>;
    created_at: string;
    updated_at: string;
}

export interface AgentModelFault {
    cause: FailedRequestCause;
    /** 预计恢复时间. */
    until: string;
}

/** 被接替的模型与原因 (模型已不存在时 cause 为空). */
export interface ReplacedModel {
    provider: number;
    model: string;
    cause?: FailedRequestCause;
}

export interface AgentProbeResult {
    ok: boolean;
    latency_ms?: number;
    models?: AgentModel[];
    message?: string;
}

export type McpTransport = "stdio" | "http" | "sse";
export type McpState = "disabled" | "connecting" | "connected" | "failed";

/** 外部 MCP 服务器状态与工具列表; env/header 仅返回键名. */
export interface AgentMcpServer {
    id: number;
    name: string;
    transport: McpTransport;
    command: string;
    args: string[];
    url: string;
    /** 工具超时 (秒), 0 跟随全局默认. */
    timeout: number;
    enabled: boolean;
    env_names: string[];
    header_names: string[];
    state: McpState;
    error?: string;
    /** 会话内工具名为 mcp__<server>__<tool>. */
    tools: { name: string; description: string; read_only?: boolean }[];
    created_at: string;
    updated_at: string;
}

export interface SessionToolSpec {
    name: string;
    description: string;
    schema: unknown;
    read_only: boolean;
}

export interface SessionToolCalls extends AgentCallStats {
    name: string;
}

/** 会话累计用量; input_tokens 含缓存子项. */
export interface SessionUsageInfo {
    input_tokens: number;
    cached_input_tokens: number;
    cache_creation_input_tokens: number;
    output_tokens: number;
    reasoning_output_tokens: number;
    requests: number;
    /** 当前上下文估算 (末次回复 input+output 加后续增量), 与自动压缩同口径. */
    context_tokens: number;
    model: string;
    context_window: number;
}

export interface SessionRuntime {
    status: SessionStatus;
    /** true 表示未设置会话级模型, 跟随 Role 或全局默认. */
    follows_default: boolean;
    workdir: string;
    environment: string;
}

/** 按当前 Role 与工作空间实时计算的会话透视; Role 缺失时提示词与工具集为空. */
export interface SessionMeta {
    session_id: number;
    role: string;
    title: string;
    system_prompt: string;
    tools: SessionToolSpec[];
    tool_calls: SessionToolCalls[];
    usage: SessionUsageInfo;
    runtime: SessionRuntime;
}

export interface ContextFragment {
    seq: number;
    /** text 送入模型, ledger 仅记账本, tool_result 挂于工具结果. */
    type: MessagePart["type"];
    op?: PartOrigin["op"];
    state?: unknown;
    texts: string[];
    /** 已撤回或领域停供, 跳过模型输入. */
    withheld?: boolean;
    created_at: string;
}

export interface SessionContext {
    sources: { source: string; state?: unknown; fragments: ContextFragment[] }[];
}

export interface AgentUsageSummary {
    input_tokens: number;
    cached_input_tokens: number;
    cache_creation_input_tokens: number;
    output_tokens: number;
    reasoning_output_tokens: number;
    requests: number;
}

export interface AgentUsageReport {
    from: string | null;
    to: string;
    total: AgentUsageSummary;
    by_bucket: (AgentUsageSummary & { bucket: string })[];
    by_model: (AgentUsageSummary & { model: string })[];
    by_kind: (AgentUsageSummary & { kind: string })[];
    by_role: (AgentUsageSummary & { role: string })[];
    by_workspace: (AgentUsageSummary & { workspace_id: number })[];
    by_session: (AgentUsageSummary & { session_id: number; workspace_id: number; title: string })[];
}

export interface ModelCall {
    seq: number;
    kind: "turn" | "compaction";
    failed?: boolean;
    model?: string;
    stop?: string;
    input_tokens: number;
    output_tokens: number;
    tools?: string[];
    created_at: string;
}

export type FailedRequestCause =
    | "auth"
    | "billing"
    | "rate_limit"
    | "server"
    | "invalid_request"
    | "context_window"
    | "network"
    | "timeout"
    | "malformed"
    | "other";

/** status 为 0 表示未收到响应. */
export interface FailedRequestAttempt {
    at: string;
    ms: number;
    status: number;
    error: string;
}

export interface AgentFailedRequest {
    id: number;
    session_id: number;
    root_session_id: number;
    workspace_id: number;
    role: string;
    seq: number;
    kind: "turn" | "compaction";
    format: string;
    /** 失败请求所用供应商的 id, 0 表示未记录. */
    provider_id: number;
    model: string;
    url: string;
    http_status: number;
    request_id: string;
    cause: FailedRequestCause;
    error: string;
    attempts: FailedRequestAttempt[];
    request_size: number;
    request_headers?: Record<string, string>;
    /** messages 仅截留末尾 (省略数见 messages_omitted), 其余为原文. */
    request_body?: string;
    messages_omitted: number;
    response_headers?: Record<string, string>;
    /** 仅截留末尾, 总字节数见 response_size. */
    response_body?: string;
    response_size: number;
    created_at: string;
}

export interface AgentBugReport {
    id: number;
    session_id: number;
    root_session_id: number;
    workspace_id: number;
    role: string;
    model: string;
    reporter: "model" | "user";
    category: "behavior" | "product";
    title: string;
    what_happened: string;
    /** 促成报告的用户原话 (模型上报时); 用户反馈为空. */
    user_said: string;
    repro: string;
    evidence: string;
    cause: string;
    created_at: string;
    archived_at: string | null;
}

export type CallOutcome = "ok" | "error" | "denied" | "timeout" | "interrupted" | "unknown";

export interface AgentCallFailure {
    session_id: number;
    workspace_id: number;
    outcome: CallOutcome;
    error: string;
    at: string;
}

export interface AgentCallStats {
    calls: number;
    sessions: number;
    ok: number;
    errors: number;
    denied: number;
    timeouts: number;
    interrupted: number;
    unknown: number;
    /** 仅统计实际执行调用 (历史回填无耗时). */
    avg_ms: number;
    p95_ms: number;
    last_at: string | null;
    failures: AgentCallFailure[];
}

export interface AgentToolUsage extends AgentCallStats {
    name: string;
    /** 所属插件; 内置工具与 MCP 工具为空. */
    plugin: string;
    mcp?: boolean;
    /** false 表示模型调用了未注册名称. */
    registered: boolean;
    roles: string[];
    /** 统计范围内引用方 Role 运行过的会话数. */
    offered: number;
    /** 每次请求估算占用 token (工具定义或 Skill 清单行). */
    prompt_tokens: number;
    /** Skill 范围; project 按工作空间分计. */
    scope?: SkillScope | "";
    workspace_id?: number;
}

export interface AgentToolCallReport {
    from: string | null;
    to: string;
    tools: AgentToolUsage[];
    skills: AgentToolUsage[];
    automators: { id: string; name: string }[];
}

export interface CatalogTeam {
    key: string;
    automator_id: string;
    template: string;
    name: string;
    description: string;
    plugin: string;
    roles: string[];
    has_templates: boolean;
}

/** 团队对单个 Role 的模型与推理预设; 省略项回退 Role 或全局默认. */
export interface RoleOverride {
    model?: string;
    thinking?: Exclude<AgentSession["thinking"], "">;
    effort?: Exclude<AgentSession["effort"], "">;
}

export interface WorkspaceTeam {
    id: number;
    workspace_id: number;
    /** 全局稳定键: automator_id 或 automator_id/template. */
    key: string;
    name: string;
    automator_id: string;
    template: string;
    description: string;
    plugin: string;
    roles: string[];
    has_templates: boolean;
    available: boolean;
    role_overrides: Record<string, RoleOverride>;
    created_at: string;
    updated_at: string;
}

export interface SessionPage {
    items: AgentSession[];
    total: number;
}
