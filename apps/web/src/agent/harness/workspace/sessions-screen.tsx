import { Button, cn, fillPage, ListEmpty } from "@ocellus/design";
import { ListTree } from "lucide-react";
import * as React from "react";
import { useSessionsFrame } from "@/agent/harness/sessions-frame";
import { SessionsSidebar } from "@/agent/harness/sessions-sidebar";
import { useSession, useSessionsUpTo } from "@/agent/lib/client";
import { BASE_ROLE } from "@/agent/lib/meta";
import { useWorkspaceSessions } from "@/agent/lib/workspace-sessions";
import { useT } from "@/i18n";
import { draftHref, sessionHref, sessionsFrameOf } from "@/lib/console";
import { isNotFound } from "@/lib/use-fetch";
import { useRouter } from "@/navigation";
import {
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarTitle,
    usePlatformWorkspace,
    useWorkspaceDetail,
    useWorkspaces,
} from "@/window";
import { SessionWorkspace } from "./session-workspace";

const SESSIONS_BATCH = 50;

/** 会话页的地址，由保活的宿主传入：隐藏时停在离开那一刻，不跟随当前路由。 */
export interface SessionsPlace {
    pathname: string;
    query: string;
}

/**
 * 会话页：列表、会话与副栏。副栏打开而几列放不下（正文不足 80rem）时收起列表，把宽度让给会话；此时与窄屏一样由页头的列表键叫出。
 */
function SessionsPage({
    list,
    children,
}: {
    list: (close?: () => void) => React.ReactNode;
    children: (listToggle: React.ReactNode) => React.ReactNode;
}) {
    const t = useT();
    const [listOpen, setListOpen] = React.useState(false);
    const close = () => setListOpen(false);
    return (
        <div data-sessions-page="" className={cn("group/sessions @container/sessions flex min-w-0", fillPage)}>
            <div
                data-session-list=""
                className={cn(
                    "hidden w-62 shrink-0 flex-col border-r border-border px-2 md:flex",
                    !listOpen && "@max-[80rem]/sessions:group-has-[[data-side-pane][data-open]]/sessions:hidden",
                )}
            >
                {list(close)}
            </div>
            <SidebarDrawer
                open={listOpen}
                onClose={close}
                header={
                    <SidebarHeader action={<SidebarCloseButton onClick={close} />}>
                        <span className="px-2.5">
                            <SidebarTitle>{t("workspace.sessions")}</SidebarTitle>
                        </span>
                    </SidebarHeader>
                }
            >
                {list(close)}
            </SidebarDrawer>
            {children(
                <Button
                    variant="ghost"
                    size="icon-xs"
                    onClick={() => setListOpen((open) => !open)}
                    aria-label={t("session.list")}
                    aria-expanded={listOpen}
                    className="shrink-0 text-subtle-foreground md:hidden @max-[80rem]/sessions:group-has-[[data-side-pane][data-open]]/sessions:inline-flex"
                >
                    <ListTree className="size-4" />
                </Button>,
            )}
        </div>
    );
}

/** 换到同一页的另一个会话时保留副栏里正看着的内容。 */
function useSessionHref(workspaceID: number, query: string) {
    const side = new URLSearchParams(query).get("side");
    return React.useCallback(
        (id: number) => {
            const href = sessionHref(id, workspaceID);
            return side ? `${href}?${new URLSearchParams({ side })}` : href;
        },
        [workspaceID, side],
    );
}

/** 组织的会话页（/organizations/<id>/sessions…）。 */
export function WorkspaceSessionsScreen({ workspaceID, place }: { workspaceID: number; place: SessionsPlace }) {
    const t = useT();
    const router = useRouter();
    const workspace = useWorkspaceDetail(workspaceID);
    const { sessions, teamSessions, error, reload } = useWorkspaceSessions(workspaceID);
    const requested = sessionsFrameOf(place.pathname)?.sessionID ?? 0;
    const draftAsked = new URLSearchParams(place.query).get("draft") !== null;
    const listedIDs = React.useMemo(() => sessions?.map((s) => s.id) ?? null, [sessions]);
    const hrefOf = useSessionHref(workspaceID, place.query);
    const settle = React.useCallback((id: number) => router.replace(hrefOf(id)), [router, hrefOf]);
    const { drafting, selectedID } = useSessionsFrame({
        requested,
        draftAsked,
        sessions: listedIDs,
        openSession: settle,
    });
    const current = useSession(selectedID);
    const activeRootSessionID = current.data?.root_session_id ?? selectedID;
    const listed = React.useMemo(() => [...(sessions ?? []), ...teamSessions], [sessions, teamSessions]);

    // 仅首次无数据时展示整页错误，后台刷新失败保留既有视图
    if (!workspace.data && workspace.error) {
        return isNotFound(workspace.failure) ? (
            <ListEmpty kind="missing" noun={t("workspace.noun")} id={String(workspaceID)} className="flex-1" />
        ) : (
            <ListEmpty kind="error" message={workspace.error} onRetry={workspace.reload} className="flex-1" />
        );
    }

    const openDraft = () => router.push(draftHref(BASE_ROLE, workspaceID));
    return (
        <SessionsPage
            list={(close) => (
                <SessionsSidebar
                    workspaceID={workspaceID}
                    items={error ? [] : sessions}
                    teamSessions={teamSessions}
                    activeSession={
                        current.data && current.data.parent_session_id == null
                            ? current.data
                            : (listed.find((s) => s.id === activeRootSessionID) ?? null)
                    }
                    activeRootSessionID={activeRootSessionID}
                    drafting={drafting}
                    hrefOf={hrefOf}
                    onNewSession={openDraft}
                    onChanged={reload}
                    onDeleted={(id) => {
                        if (id !== activeRootSessionID) return;
                        const next = sessions?.find((s) => s.id !== id)?.id;
                        router.replace(next ? hrefOf(next) : draftHref(BASE_ROLE, workspaceID));
                    }}
                    onNavigate={close}
                />
            )}
        >
            {(listToggle) => (
                <SessionWorkspace
                    workspaceID={workspaceID}
                    workspaceName={workspace.data?.name}
                    pathname={place.pathname}
                    query={place.query}
                    listed={listed}
                    sessionID={selectedID}
                    sessionRes={current}
                    draftRole={drafting ? BASE_ROLE : null}
                    onDraftCreated={(created) => settle(created.id)}
                    onNewSession={openDraft}
                    hrefOf={hrefOf}
                    loading={!workspace.data || (sessions === null && !error)}
                    error={error}
                    onRetry={reload}
                    listToggle={listToggle}
                />
            )}
        </SessionsPage>
    );
}

/** 不归属组织的会话页（/sessions…）；打开的是组织会话时转到它在组织下的地址。 */
export function AllSessionsScreen({ place }: { place: SessionsPlace }) {
    const router = useRouter();
    const platform = usePlatformWorkspace();
    const organizations = useWorkspaces().data;
    const sessionID = sessionsFrameOf(place.pathname)?.sessionID ?? 0;
    const draftAsked = new URLSearchParams(place.query).get("draft") !== null;
    const [count, setCount] = React.useState(SESSIONS_BATCH);
    const list = useSessionsUpTo({ top_level: true, archived: false, unlisted: true }, count);
    const items = list.data?.items ?? null;
    const loaded = items?.length ?? 0;
    const more = React.useCallback(() => setCount((c) => Math.max(c, loaded + SESSIONS_BATCH)), [loaded]);
    const hrefOf = useSessionHref(0, place.query);
    const settle = React.useCallback((id: number) => router.replace(hrefOf(id)), [router, hrefOf]);
    const listedIDs = React.useMemo(() => items?.map((s) => s.id) ?? null, [items]);
    const { drafting } = useSessionsFrame({
        requested: sessionID,
        draftAsked,
        sessions: listedIDs,
        openSession: settle,
    });
    const res = useSession(sessionID);
    const session = res.data?.id === sessionID ? res.data : null;
    const owner = session && organizations?.some((o) => o.id === session.workspace_id) ? session.workspace_id : 0;
    React.useEffect(() => {
        if (owner) router.replace(sessionHref(sessionID, owner));
    }, [owner, sessionID, router]);

    // 会话读到之前先按列表认归属，都没有时沿用上一个，避免换会话时副栏整个重建
    const known = session ?? items?.find((s) => s.id === sessionID);
    const lastWorkspace = React.useRef(0);
    const workspaceID = drafting ? platform : (known?.workspace_id ?? lastWorkspace.current);
    lastWorkspace.current = workspaceID;

    const openDraft = () => router.push(draftHref(BASE_ROLE));
    return (
        <SessionsPage
            list={(close) => (
                <SessionsSidebar
                    items={items}
                    total={list.data?.total ?? 0}
                    showWorkspace
                    activeRootSessionID={session?.root_session_id ?? sessionID}
                    drafting={drafting}
                    hrefOf={hrefOf}
                    onNewSession={openDraft}
                    onMore={more}
                    onChanged={list.reload}
                    onNavigate={close}
                />
            )}
        >
            {(listToggle) => (
                <SessionWorkspace
                    key={workspaceID}
                    workspaceID={workspaceID}
                    pathname={place.pathname}
                    query={place.query}
                    sessionID={sessionID}
                    sessionRes={res}
                    draftRole={drafting ? BASE_ROLE : null}
                    onDraftCreated={(created) => {
                        list.reload();
                        settle(created.id);
                    }}
                    onNewSession={openDraft}
                    hrefOf={hrefOf}
                    loading={drafting ? !platform : !sessionID}
                    listToggle={listToggle}
                />
            )}
        </SessionsPage>
    );
}
