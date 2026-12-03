import * as React from "react";

/** 会话页默认选区协调: 优先地址指定的 requested, 否则进入草稿或自动经 openSession 锁定列表首项. */
export function useSessionsFrame({
    active = true,
    requested,
    draftAsked,
    sessions,
    openSession,
}: {
    active?: boolean;
    requested: number;
    draftAsked: boolean;
    sessions: readonly number[] | null;
    openSession: (id: number) => void;
}): { drafting: boolean; selectedID: number } {
    const drafting = active && !requested && (draftAsked || (sessions !== null && sessions.length === 0));
    const first = sessions?.[0] ?? 0;
    React.useEffect(() => {
        if (active && !requested && !drafting && first) openSession(first);
    }, [active, requested, drafting, first, openSession]);
    return { drafting, selectedID: !active || drafting ? 0 : requested || first };
}
