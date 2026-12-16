import type { Status } from "@ocellus/design";
import { EMPTY_TEXT } from "@ocellus/design/i18n";
import type { T, TKey } from "@/i18n";
import type { AgentSession, StepStatus } from "./types";

/** 按最近用户输入时间倒序 (缺省取创建时间), 同值按 id 倒序. */
export const compareSessionActivity = (a: AgentSession, b: AgentSession) =>
    (Date.parse(b.user_input_at || b.created_at) || 0) - (Date.parse(a.user_input_at || a.created_at) || 0) ||
    b.id - a.id;

export const isTeamSession = (s: Pick<AgentSession, "team_id" | "automator_id">): boolean =>
    s.team_id != null || Boolean(s.automator_id);

export const listedTopLevel = (s: AgentSession) => s.parent_session_id == null && !s.archived_at && !s.deleted_at;

export const listedUserTopLevel = (s: AgentSession) => listedTopLevel(s) && !isTeamSession(s);

export const listedTeamTopLevel = (s: AgentSession) => listedTopLevel(s) && isTeamSession(s);

type SessionState = Pick<AgentSession, "status"> & Partial<Pick<AgentSession, "end_reason" | "stop_reason">>;

/** 区分显式停止 (有 stop_reason) 与自然就绪. */
export const stoppedByStop = (s: SessionState) => s.status === "stopped" && Boolean(s.stop_reason);

/** 映射至统一状态词表: 运行中优先, 仅非运行态展示最近失败. */
export function sessionStatus(s: SessionState): Status {
    if (s.status === "running") return "run";
    if (s.end_reason === "api_error" || s.end_reason === "timeout") return "fail";
    if (s.status !== "stopped") return "run";
    return stoppedByStop(s) ? "stop" : "idle";
}

export function sessionLabel(t: T, s: SessionState): string {
    if (sessionStatus(s) === "fail") return t("session.failed");
    if (s.status === "running") return t("session.state.running");
    if (s.status === "idle") return t("session.state.background");
    return t(stoppedByStop(s) ? "session.state.stopped" : "session.state.ready");
}

const TOKENS = new Intl.NumberFormat("en-US", { notation: "compact" });

/** 全站统一 token 紧凑格式 (999 / 1.2K / 34K / 1.2M); 空值同设计系统 EMPTY_TEXT (经纯常量子路径引入, 本模块仍是 node 可直接单测的纯函数). */
export function formatTokens(n?: number | null): string {
    return n == null ? EMPTY_TEXT : TOKENS.format(n);
}

const STEP_TO_STATUS: Record<StepStatus, Status> = { pending: "todo", in_progress: "run", completed: "done" };
export const stepStatus = (s: StepStatus): Status => STEP_TO_STATUS[s] ?? "todo";

export type RunPhase = "waiting" | "queued" | "running";

export function runPhase(s: Pick<AgentSession, "status" | "phase">): RunPhase | null {
    if (s.status !== "running") return null;
    if (s.phase === "suspended") return "waiting";
    if (s.phase === "queued") return "queued";
    return "running";
}

const END_REASONS = [
    "natural",
    "max_turns",
    "timeout",
    "cancel",
    "stop",
    "restart",
    "hook_stop",
    "input_blocked",
    "api_error",
    "retired",
    "output_limit",
    "lost",
] as const;
export type EndReason = (typeof END_REASONS)[number];
const isEndReason = (reason: string): reason is EndReason => (END_REASONS as readonly string[]).includes(reason);

/** run.* 为时间线英文运行态词表, session.* 跟随界面语言. */
type Voice = "run" | "session";
export const phaseText = (t: T, phase: RunPhase, voice: Voice = "session"): string => t(`${voice}.phase.${phase}`);
export const endReasonText = (t: T, reason: string, voice: Voice = "session"): string =>
    isEndReason(reason) ? t(`${voice}.end.${reason}`) : reason;

/** run.* 英文单复数计数词表. */
export const runCount = (t: T, key: "run.steps" | "run.subSessions" | "run.lines", count: number): string =>
    t(`${key}.${count === 1 ? "one" : "other"}`, { count });

/** 剥离首条输入标题自带的 Markdown 行首符号, 空标题回退编号. */
export const sessionName = (t: T, s: Pick<AgentSession, "id" | "title">): string =>
    s.title.replace(/^[\s#>*-]+/, "").trim() || t("session.untitled", { id: s.id });

export const shellOutputPath = (dir: string, id: number): string => `${dir}/shells/${id}.output`;

/** 解析 Claude Code 约定 task_id: 纯数字为子会话, b<id> 为后台 shell/Monitor. */
export function parseTaskId(taskId: string | undefined): { shell: boolean; id: number } {
    const m = /^(b?)([1-9]\d*)$/.exec(taskId ?? "");
    return m ? { shell: m[1] === "b", id: Number(m[2]) } : { shell: false, id: 0 };
}

export function roleLabel(role: string): string {
    const i = role.indexOf(":");
    return i >= 0 ? role.slice(i + 1) : role;
}

export const BASE_ROLE = "agent";

type Effort = Exclude<AgentSession["effort"], "">;

const EFFORT_LABEL: Record<Effort, TKey> = {
    low: "thinking.level.low",
    medium: "thinking.level.medium",
    high: "thinking.level.high",
    xhigh: "thinking.level.xhigh",
    max: "thinking.level.max",
};

/** 推理强度档位, 由低到高. */
export const EFFORTS = Object.keys(EFFORT_LABEL) as Effort[];

/** 推理强度的界面名称; 空串 (跟随默认) 与未知档位原样返回. */
export const effortLabel = (t: T, effort: string): string =>
    effort in EFFORT_LABEL ? t(EFFORT_LABEL[effort as Effort]) : effort;
