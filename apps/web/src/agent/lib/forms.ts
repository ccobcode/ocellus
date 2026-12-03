import * as React from "react";
import { onFact, touches } from "@/lib/changes";
import { followStream } from "@/lib/sse";
import { type Refetch, refetchWhere, useFetch } from "@/lib/use-fetch";
import { command, type Outcome } from "@/lib/use-list";
import { archiveSession, interruptSession, SESSIONS } from "./client";
import type { Feedback, SessionMessage } from "./types";

const AGENT = "/api/v1/agent";

/** 表单 Role 会话折叠出的表单快照; seq 为后续 SSE 续读游标. */
export interface FormSession {
    session_id: number;
    workspace_id: number;
    role: string;
    status: "running" | "done" | "failed" | "stopped";
    created_at: string;
    ended_at?: string;
    /** 去重主键字段, 同键后项覆盖前项. */
    key: string;
    schema: Record<string, unknown>;
    items: Record<string, unknown>[];
    error?: string;
    seq: number;
}

const FORMS: Refetch = [`${AGENT}/forms`];

onFact("session", (f) => (touches(f, "row", "round") ? FORMS : undefined));

/** 启动表单会话; 非表单 Role 返回 400, 同工作空间同 Role 已有运行中会话返回 409. */
export function startForm(workspaceID: number, role: string, input = "") {
    return command<FormSession>(
        `${AGENT}/forms`,
        "POST",
        { workspace_id: workspaceID, role, input },
        { refetch: [...FORMS, ...SESSIONS] },
    );
}

/** 归档已提交的表单会话并刷新表单缓存. */
export async function archiveForm(sessionID: number): Promise<Outcome<unknown>> {
    const out = await archiveSession(sessionID, true);
    if (out.ok) refetchWhere(FORMS);
    return out;
}

/** 追踪消息中的工具调用并判定是否包含 FormAdd 结果 (早于接流发出的调用默认按 FormAdd 计). */
function formAdded(m: SessionMessage, calls: Map<string, string>): boolean {
    let added = false;
    for (const p of m.parts) {
        if (!p.tool_use_id) continue;
        if (p.type === "tool_call") calls.set(p.tool_use_id, p.name ?? "");
        if (p.type === "tool_result" && (calls.get(p.tool_use_id) ?? "FormAdd") === "FormAdd") added = true;
    }
    return added;
}

/** 按工作空间与 Role 读取最新未归档表单会话, 运行中经 SSE 监听 FormAdd 刷新; 409 冲突时自动刷新接管. */
export function useFormSession(workspaceID: number, role: string) {
    const path =
        workspaceID > 0 && role ? `${AGENT}/forms?workspace_id=${workspaceID}&role=${encodeURIComponent(role)}` : null;
    const res = useFetch<FormSession | null>(path);
    const form = res.data;
    const [failure, setFailure] = React.useState<string | null>(null);

    const running = form?.status === "running" ? form.session_id : 0;
    const seq = React.useRef(-1);
    seq.current = form?.seq ?? -1;
    React.useEffect(() => {
        if (!running || !path) return;
        const calls = new Map<string, string>();
        let cursor = seq.current;
        return followStream(
            () => `${AGENT}/sessions/${running}/stream?after=${cursor}`,
            (data) => {
                let fb: Feedback;
                try {
                    fb = JSON.parse(data) as Feedback;
                } catch {
                    return;
                }
                if (fb.kind !== "message") return;
                cursor = Math.max(cursor, fb.message.seq);
                if (formAdded(fb.message, calls)) refetchWhere([path]);
            },
            () => {},
        );
    }, [running, path]);

    const start = React.useCallback(
        async (input = "") => {
            const out = await startForm(workspaceID, role, input);
            setFailure(out.ok || out.code === 409 ? null : out.message);
            if (!out.ok && out.code === 409) refetchWhere(FORMS);
            return out;
        },
        [workspaceID, role],
    );
    const sessionID = form?.session_id ?? 0;
    const archive = React.useCallback(async () => {
        if (!sessionID) return;
        const out = await archiveForm(sessionID);
        setFailure(out.ok ? null : out.message);
        return out;
    }, [sessionID]);

    const stop = React.useCallback(async () => {
        if (!sessionID) return;
        const out = await interruptSession(sessionID);
        setFailure(out.ok ? null : out.message);
        if (out.ok) refetchWhere(FORMS);
        return out;
    }, [sessionID]);

    return { form, start, stop, archive, loading: res.loading, error: failure ?? res.error };
}

/** 按会话 ID 读取单个表单会话并在运行中经 SSE 监听 FormAdd 刷新 (用于并发多表单场景). */
export function useFormSessionByID(sessionID: number | null) {
    const path = sessionID && sessionID > 0 ? `${AGENT}/forms/${sessionID}` : null;
    const res = useFetch<FormSession>(path);
    const form = res.data;
    const [failure, setFailure] = React.useState<string | null>(null);

    const running = form?.status === "running" ? form.session_id : 0;
    const seq = React.useRef(-1);
    seq.current = form?.seq ?? -1;
    React.useEffect(() => {
        if (!running || !path) return;
        const calls = new Map<string, string>();
        let cursor = seq.current;
        return followStream(
            () => `${AGENT}/sessions/${running}/stream?after=${cursor}`,
            (data) => {
                let fb: Feedback;
                try {
                    fb = JSON.parse(data) as Feedback;
                } catch {
                    return;
                }
                if (fb.kind !== "message") return;
                cursor = Math.max(cursor, fb.message.seq);
                if (formAdded(fb.message, calls)) refetchWhere([path]);
            },
            () => {},
        );
    }, [running, path]);

    const id = form?.session_id ?? 0;
    const archive = React.useCallback(async () => {
        if (!id) return;
        const out = await archiveForm(id);
        setFailure(out.ok ? null : out.message);
        return out;
    }, [id]);

    const stop = React.useCallback(async () => {
        if (!id) return;
        const out = await interruptSession(id);
        setFailure(out.ok ? null : out.message);
        if (out.ok) refetchWhere(FORMS);
        return out;
    }, [id]);

    return { form, stop, archive, reload: res.reload, loading: res.loading, error: failure ?? res.error };
}
