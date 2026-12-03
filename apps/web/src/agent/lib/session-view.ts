import * as React from "react";
import { useLiveSessions, useSession, useSessionFeed } from "./client";
import type { AgentSession } from "./types";

/** 汇总会话流 (useSessionFeed) 与会话树 (useLiveSessions), 无轮询. */
export function useSessionView(id: number) {
    const fetched = useSession(id).data;
    const feed = useSessionFeed(id);
    const base = fetched?.id === id ? fetched : null;
    const session = feed.session?.id === id ? feed.session : base;
    const root = base?.root_session_id ?? 0;
    const keepInTree = React.useCallback((s: AgentSession) => s.root_session_id === root && !s.deleted_at, [root]);
    const treeRes = useLiveSessions(
        base?.workspace_id ?? 0,
        root ? { root_session_id: root, all: true } : null,
        keepInTree,
    );
    const tree = treeRes.data?.items;
    const kids = React.useMemo(() => (tree ?? []).filter((c) => c.parent_session_id === id), [tree, id]);

    return { session, feed, tree, kids };
}
