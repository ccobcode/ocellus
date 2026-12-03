import { useRouter } from "@/navigation";

import { mainSurface } from "@ocellus/design";

import * as React from "react";
import { SidebarDrawer, SidebarPanel, useWorkspaceDetail } from "@/window";
import { ListEmpty } from "@ocellus/design";
import { useT } from "@/i18n";
import {
    type WorkspaceCustomView,
    type WorkspaceOverviewSlot,
    WorkspaceView,
} from "@/agent/harness/workspace/workspace-view";
import { type WorkspaceNavGroup, type WorkspaceNavItem, WorkspaceSidebar } from "@/agent/harness/workspace-sidebar";
import { useSessionsFrame } from "@/agent/harness/sessions-frame";
import { SessionsSidebar } from "@/agent/harness/sessions-sidebar";
import { PageMotion } from "@/window";
import { useLiveSessions, usePluginPanes, useSession } from "@/agent/lib/client";
import { BASE_ROLE, compareSessionActivity, listedTeamTopLevel, listedUserTopLevel } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { useEnsurePlugins, paneKey } from "@/agent/plugin-port";
import { isNotFound } from "@/lib/use-fetch";
import type { Organization } from "@/lib/types";
import { isWorkspacePane, type WorkspacePane } from "@/agent/lib/workspace-panes";
import { draftHref, sessionHref, sessionsFrameOf, workspaceHref } from "@/lib/console";

/** 组织与工作空间统一主屏: 协调侧栏切换 (业务分区 / 会话列表), 路由规范化与主体视图. */
export function WorkspaceScreen({
    workspaceID,
    pathname = "",
    query,
    topItems,
    hostGroups,
    customView = null,
    overviewRender,
    mobileHeader,
    wrapContent,
}: {
    workspaceID: number;
    pathname?: string;
    query: string;
    topItems?: WorkspaceNavItem[];
    hostGroups?: WorkspaceNavGroup[];
    customView?:
        | WorkspaceCustomView
        | ((ctx: { detail?: Organization; onChanged: () => void }) => WorkspaceCustomView | null)
        | null;
    overviewRender?: WorkspaceOverviewSlot;
    mobileHeader?: (close: () => void) => React.ReactNode;
    wrapContent?: (content: React.ReactNode, openMobileNav: () => void) => React.ReactNode;
}) {
    const t = useT();
    const [mobileNavOpen, setMobileNavOpen] = React.useState(false);
    const search = React.useMemo(() => new URLSearchParams(query), [query]);
    const router = useRouter();
    const valid = Number.isFinite(workspaceID) && workspaceID > 0;
    const workspace = useWorkspaceDetail(valid ? workspaceID : 0);
    const sessions = useLiveSessions(
        workspaceID,
        valid
            ? {
                  workspace_id: workspaceID,
                  top_level: true,
                  origin: "user",
                  all: true,
                  archived: false,
                  order: "user_input",
              }
            : null,
        listedUserTopLevel,
    );
    const teamSessions = useLiveSessions(
        workspaceID,
        valid ? { workspace_id: workspaceID, top_level: true, origin: "team", all: true, archived: false } : null,
        listedTeamTopLevel,
    );

    const detail = workspace.data;
    const list = React.useMemo(
        () => (sessions.data?.items ?? []).filter(listedUserTopLevel).toSorted(compareSessionActivity),
        [sessions.data?.items],
    );
    const frame = sessionsFrameOf(pathname);
    const inSessions = frame !== null;
    const requested = frame?.sessionID ?? 0;
    const tab = search.get("tab");
    const pluginPanes = usePluginPanes();
    // 带插件名前缀防止跨插件分区 key 冲突
    const pluginKeys = React.useMemo(() => (pluginPanes.data ?? []).map(paneKey), [pluginPanes.data]);
    useEnsurePlugins((pluginPanes.data ?? []).map((p) => p.plugin));
    const resolvedCustom =
        typeof customView === "function"
            ? customView({ detail: detail ?? undefined, onChanged: workspace.reload })
            : customView;
    const hasCustom = Boolean(resolvedCustom);
    const pane: WorkspacePane = hasCustom
        ? "overview"
        : inSessions
          ? "chat"
          : isWorkspacePane(tab, pluginKeys)
            ? tab
            : "overview";
    const activeKey = resolvedCustom ? (resolvedCustom.navKey ?? "") : pane;
    const fullLocation = pathname ? `${pathname}${query ? `?${query}` : ""}` : query;

    const [focusSeq, setFocusSeq] = React.useState(0);
    const [mainCovered, setMainCovered] = React.useState(false);

    const navigate = React.useCallback(
        (
            next: { session?: number; pane?: WorkspacePane; draft?: string },
            options?: { drill?: boolean; quiet?: boolean; focusView?: boolean },
        ) => {
            if (options?.focusView) setFocusSeq((n) => n + 1);
            const hostItem = next.pane
                ? [...(topItems ?? []), ...(hostGroups?.flatMap((g) => g.items) ?? [])].find(
                      (it) => it.key === next.pane,
                  )
                : undefined;
            if (hostItem) {
                if (`${window.location.pathname}${window.location.search}` === hostItem.href) return;
                router.push(hostItem.href);
                return;
            }
            // 重建规范地址以清除无关查询参数, 仅透传未消费的 ?ref= / ?title=
            const base = next.draft
                ? draftHref(next.draft, workspaceID)
                : next.session && next.session > 0
                  ? sessionHref(next.session, workspaceID)
                  : next.pane === "chat"
                    ? sessionHref(0, workspaceID)
                    : next.pane && next.pane !== "overview"
                      ? workspaceHref(workspaceID, new URLSearchParams([["tab", next.pane]]).toString())
                      : workspaceHref(workspaceID);
            const current = new URLSearchParams(window.location.search);
            const pending = new URLSearchParams();
            const pendingRef = current.get("ref");
            const pendingTitle = current.get("title");
            if (pendingRef) pending.set("ref", pendingRef);
            if (pendingTitle) pending.set("title", pendingTitle);
            const qs = pending.toString();
            const target = qs ? `${base}${base.includes("?") ? "&" : "?"}${qs}` : base;
            const here = `${window.location.pathname}${window.location.search}`;
            if (target === here) return;
            // 下钻与跨层级切入会推入历史, 同级分区/会话切换原地替换
            const toSessions = Boolean(next.draft || next.session || next.pane === "chat");
            if (options?.drill) router.push(target, { relation: "drill-in" });
            else if (toSessions !== inSessions) router.push(target);
            else router.replace(target, options?.quiet ? { relation: null } : undefined);
        },
        [workspaceID, topItems, hostGroups, router, inSessions],
    );

    const openSession = React.useCallback(
        (id: number) => navigate({ session: id, pane: "chat" }, { quiet: true }),
        [navigate],
    );
    const listedIDs = React.useMemo(() => list.map((s) => s.id), [list]);
    const sessionsFrame = useSessionsFrame({
        active: inSessions,
        requested,
        draftAsked: search.get("draft") !== null,
        sessions: sessions.data !== null ? listedIDs : null,
        openSession,
    });
    // 草稿会话固定使用 BASE_ROLE
    const draftRole = sessionsFrame.drafting ? BASE_ROLE : null;
    const selectedID = pane === "chat" ? sessionsFrame.selectedID : 0;
    const current = useSession(selectedID);
    const activeRootSessionID = current.data?.root_session_id ?? selectedID;

    const select = (s: AgentSession) => navigate({ session: s.id, pane: "chat" }, { focusView: true });

    const newSession = () => navigate({ draft: BASE_ROLE }, { focusView: true });
    const created = (s: AgentSession) => openSession(s.id);

    // 仅首次无数据时展示整页错误, 后台刷新失败保留既有视图
    if (!valid || (!detail && workspace.error)) {
        return (
            <div data-main-surface className={`flex min-h-0 min-w-0 flex-1 ${mainSurface}`}>
                {!valid || isNotFound(workspace.failure) ? (
                    <ListEmpty
                        kind="missing"
                        noun={t("workspace.noun")}
                        id={valid ? String(workspaceID) : undefined}
                        className="flex-1"
                    />
                ) : (
                    <ListEmpty
                        kind="error"
                        message={workspace.error ?? ""}
                        onRetry={workspace.reload}
                        className="flex-1"
                    />
                )}
            </div>
        );
    }

    const loading = !detail || (sessions.loading && !sessions.data);

    const teamList = teamSessions.data?.items ?? [];
    const running = [...list, ...teamList].filter((s) => s.status === "running").length;
    const sidebarBadges = {
        sessions: running
            ? {
                  value: running,
                  tone: "live" as const,
                  hint: t("nav.badge.sessions", { count: running }),
                  working: true,
              }
            : undefined,
    };
    const activeTopSession =
        current.data && current.data.parent_session_id == null
            ? current.data
            : (teamList.find((s) => s.id === activeRootSessionID) ??
              list.find((s) => s.id === activeRootSessionID) ??
              null);
    const reloadSessions = () => {
        sessions.reload();
        teamSessions.reload();
    };

    const renderSidebar = (onNavigate?: () => void) => (
        <PageMotion name="workspace-sidebar" page={inSessions ? "sessions" : "panes"}>
            {inSessions ? (
                <SessionsSidebar
                    workspaceID={workspaceID}
                    items={sessions.error ? [] : sessions.data ? list : null}
                    teamSessions={teamList}
                    activeSession={activeTopSession}
                    activeRootSessionID={activeRootSessionID}
                    covered={mainCovered}
                    drafting={draftRole === BASE_ROLE}
                    onSelect={select}
                    onNewSession={newSession}
                    onChanged={reloadSessions}
                    onDeleted={(id) => {
                        if (id === activeRootSessionID)
                            navigate({ session: list.find((s) => s.id !== id)?.id, pane: "chat" });
                    }}
                    onNavigate={onNavigate}
                />
            ) : (
                <WorkspaceSidebar
                    workspaceID={workspaceID}
                    activeKey={activeKey}
                    covered={mainCovered}
                    topItems={topItems}
                    hostGroups={hostGroups}
                    pluginPanes={pluginPanes.data ?? []}
                    onFocusView={() => setFocusSeq((n) => n + 1)}
                    onNavigate={onNavigate}
                    badges={sidebarBadges}
                />
            )}
        </PageMotion>
    );

    const openMobileNav = () => setMobileNavOpen(true);
    const viewNode = (
        <WorkspaceView
            workspaceID={workspaceID}
            workspaceName={detail?.name}
            detail={detail}
            topLevel={list}
            teamSessions={teamList}
            sessionID={selectedID}
            sessionRes={current}
            pane={pane}
            pluginPanes={pluginPanes.data ?? []}
            customView={resolvedCustom}
            overviewRender={overviewRender}
            onPaneChange={(p) => navigate({ pane: p }, { focusView: true })}
            onOpenSession={(id) =>
                navigate({ session: id, pane: "chat" }, { drill: id !== selectedID, focusView: true })
            }
            onNewSession={() => newSession()}
            draftRole={hasCustom ? null : draftRole}
            onDraftCreated={created}
            onWorkspaceChanged={workspace.reload}
            loading={loading}
            error={sessions.error}
            onRetry={sessions.reload}
            location={fullLocation}
            focusSeq={focusSeq}
            onMainActiveChange={setMainCovered}
            onMenu={mobileHeader ? openMobileNav : undefined}
        />
    );

    return (
        <>
            <SidebarPanel>{renderSidebar()}</SidebarPanel>
            {mobileHeader ? (
                <SidebarDrawer
                    open={mobileNavOpen}
                    onClose={() => setMobileNavOpen(false)}
                    header={mobileHeader(() => setMobileNavOpen(false))}
                >
                    {renderSidebar(() => setMobileNavOpen(false))}
                </SidebarDrawer>
            ) : null}
            {wrapContent ? wrapContent(viewNode, openMobileNav) : viewNode}
        </>
    );
}
