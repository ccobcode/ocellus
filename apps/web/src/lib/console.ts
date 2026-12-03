export const HOME_HREF = "/overview";

export function workspaceHref(workspaceID: number, query = ""): string {
    const base = `/organizations/${workspaceID}`;
    return query ? `${base}?${query}` : base;
}

export const workspaceIDOf = (pathname: string): number =>
    Number(/^\/organizations\/(\d+)(?:\/|$)/.exec(pathname)?.[1]) || 0;

/** 会话路由地址 (workspaceID 为 0 时指向全局会话外框, sessionID 为 0 时指向列表). */
export function sessionHref(sessionID: number, workspaceID = 0): string {
    const base = workspaceID ? `${workspaceHref(workspaceID)}/sessions` : "/sessions";
    return sessionID ? `${base}/${sessionID}` : base;
}

/** 新建会话草稿地址 (?draft=<role>), 发送首条消息时建会话. */
export const draftHref = (role: string, workspaceID = 0): string =>
    `${sessionHref(0, workspaceID)}?draft=${encodeURIComponent(role)}`;

export function sessionsFrameOf(pathname: string): { workspaceID: number; sessionID: number } | null {
    const m = /^(?:\/organizations\/(\d+))?\/sessions(?:\/(\d+))?\/?$/.exec(pathname);
    return m ? { workspaceID: Number(m[1] ?? 0), sessionID: Number(m[2] ?? 0) } : null;
}

let unauthorized: (() => void) | undefined;

export function onUnauthorized(handler: () => void): void {
    unauthorized = handler;
}

export function notifyUnauthorized(): void {
    unauthorized?.();
}

export function wsURL(path: string): string {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    return `${proto}://${location.host}${path}`;
}
