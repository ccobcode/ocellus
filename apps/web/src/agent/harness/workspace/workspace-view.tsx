import { type LucideIcon, Menu, MessageSquare, Plus } from "lucide-react";
import { upLeavesForElsewhere } from "@/navigation";
import * as React from "react";
import { toast } from "sonner";
import { Band } from "@ocellus/design";
import { chromeSurface, mainSurface } from "@ocellus/design";
import { ListEmpty } from "@ocellus/design";
import { BackButton } from "@ocellus/design";
import { ListLineFacts } from "@ocellus/design";
import { UserQuestionForm } from "@/agent/harness/user-question";
import { LogoMark } from "@ocellus/design";
import {
    revealInFiles,
    initializeWorkspaceDirectory,
    useWorkspaceDirectory,
    NewTab,
    besidePath,
    openContentLink,
    workspaceFileURL,
    newTab,
} from "@/editor";
import {
    WorkspaceBottomPanels,
    WorkspacePanels,
    WorkspacePanelToggles,
    WorkspaceRightViews,
    TitlebarActions,
    useTitlebarTabsAnchor,
    PageMotion,
    Split,
    ActiveTabContext,
    WorkspaceOpen,
    type WorkspaceNav,
    WorkspaceNavContext,
    useWorkspaceTabs,
} from "@/window";
import { findPane, usePaneFlush } from "@/agent/plugin-port";
import { ThinkingFeather } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@ocellus/design";
import { Skeleton } from "@ocellus/design";
import { RefDeepLink } from "@/agent/harness/workspace/ref-deep-link";
import { WorkspacePaneContent, workspacePanes } from "@/agent/workspace/workspace-panes";
import { useT } from "@/i18n";
import { useShortcut } from "@/keyboard";
import {
    deleteSchedule,
    draftSession,
    moveToBackground,
    interruptSession,
    stopShell,
    usePluginViews,
} from "@/agent/lib/client";
import { hasForegroundBash } from "@/agent/lib/messages";
import { BASE_ROLE, roleLabel, runPhase, sessionName } from "@/agent/lib/meta";
import { usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { useSessionView } from "@/agent/lib/session-view";
import type { AgentSession } from "@/agent/lib/types";
import type { Organization } from "@/lib/types";
import type { FetchState } from "@/lib/use-fetch";
import { isNotFound } from "@/lib/use-fetch";
import { sessionHref as workspaceSessionHref, sessionsFrameOf } from "@/lib/console";
import { cn } from "@ocellus/design";
import type { WorkspacePane } from "@/agent/lib/workspace-panes";
import { BugReportDialog } from "./bug-report-dialog";
import { Composer } from "./composer";
import { consoleScreen } from "./console-screen";
import { FailureBanner } from "./failure-banner";
import { FeedFindButton } from "./feed-find";
import { ChatDropOverlay, ChatDropProvider, useChatDrop } from "./chat-drop";
import { LiveStrip, QueueList } from "./live-strip";
import { PlanBar } from "./plan-bar";
import { SessionFeed } from "./session-feed";
import { SessionMetaDialog } from "./session-prompt-dialog";
import { StatusLine } from "./status-line";
import { LinkBaseContext, OpenLinkContext } from "@ocellus/design";

/** 延迟 500ms 淡入的会话加载骨架, 避免快速返回时闪烁. */
function SessionSkeleton() {
    return (
        <div className="mx-auto w-full max-w-[720px] animate-in fade-in-0 duration-300 delay-500 fill-mode-both">
            <div className="flex flex-col gap-4.5 pt-4 animate-pulse">
                <Skeleton className="h-10 w-56 self-end rounded-xl" />
                <div className="flex flex-col gap-2.5">
                    <Skeleton className="h-3.5 w-full" />
                    <Skeleton className="h-3.5 w-11/12" />
                    <Skeleton className="h-3.5 w-3/5" />
                </div>
                <div className="flex items-center gap-2">
                    <Skeleton className="size-5 rounded-sm" />
                    <Skeleton className="h-3.5 w-52" />
                </div>
                <div className="flex flex-col gap-2.5">
                    <Skeleton className="h-3.5 w-full" />
                    <Skeleton className="h-3.5 w-4/5" />
                    <Skeleton className="h-3.5 w-2/5" />
                </div>
            </div>
        </div>
    );
}

export interface WorkspaceCustomView {
    navKey?: string;
    title: string;
    icon?: LucideIcon;
    /** 视图自带 PageHeader 时设为 true 以隐藏工作空间默认顶栏. */
    ownHeader?: boolean;
    content: React.ReactNode;
}

export type WorkspaceOverviewSlot = (props: {
    detail: Organization;
    sessions: AgentSession[];
    teamSessions: AgentSession[];
    onChanged: () => void;
}) => React.ReactNode;

/** 工作空间主体区: 承载会话/分区视图与右侧分屏标签页. */
export function WorkspaceView({
    workspaceID = 0,
    workspaceName = "",
    detail,
    topLevel = [],
    teamSessions = [],
    sessionID = 0,
    sessionRes,
    pane = "chat",
    pluginPanes = [],
    customView = null,
    overviewRender,
    onPaneChange = () => {},
    onOpenSession = () => {},
    onNewSession = () => {},
    draftRole = null,
    onDraftCreated = () => {},
    onWorkspaceChanged = () => {},
    loading = false,
    error,
    onRetry,
    onMenu,
    location = "",
    focusSeq = 0,
    onMainActiveChange,
    sessionHref = (id) => workspaceSessionHref(id, workspaceID),
}: {
    workspaceID?: number;
    workspaceName?: string;
    detail?: Organization | null;
    topLevel?: AgentSession[];
    teamSessions?: AgentSession[];
    sessionID?: number;
    sessionRes?: FetchState<AgentSession>;
    pane?: WorkspacePane;
    pluginPanes?: { plugin: string; key: string; label: string }[];
    customView?: WorkspaceCustomView | null;
    overviewRender?: WorkspaceOverviewSlot;
    onPaneChange?: (pane: WorkspacePane) => void;
    onOpenSession?: (id: number) => void;
    onNewSession?: () => void;
    /** 草稿会话的 Role, 发出首条消息时才创建会话并回调 onDraftCreated. */
    draftRole?: string | null;
    onDraftCreated?: (session: AgentSession) => void;
    onWorkspaceChanged?: () => void;
    loading?: boolean;
    error?: string | null;
    onRetry?: () => void;
    location?: string;
    /** 递增时收起覆盖在主体之上的独立内容标签. */
    focusSeq?: number;
    onMainActiveChange?: (active: boolean) => void;
    onMenu?: () => void;
    /** 生成会话链接 (供子会话返回父会话). */
    sessionHref?: (sessionID: number) => string;
}) {
    const t = useT();
    const hasCustom = Boolean(customView);
    const ownHeader = Boolean(customView?.ownHeader);
    // 缓存草稿刚创建的会话, 在路由切换拉取完成前避免闪出骨架
    const [created, setCreated] = React.useState<AgentSession | null>(null);
    const fetched =
        sessionRes?.data && sessionRes.data.id === sessionID
            ? sessionRes.data.workspace_id === workspaceID
                ? sessionRes.data
                : null
            : created && created.id === sessionID
              ? created
              : (topLevel.find((s) => s.id === sessionID) ?? teamSessions.find((s) => s.id === sessionID) ?? null);
    const draft = React.useMemo(
        () => (!hasCustom && draftRole && workspaceID > 0 ? draftSession(workspaceID, draftRole) : null),
        [hasCustom, draftRole, workspaceID],
    );
    const isChild = !hasCustom && fetched?.parent_session_id != null;
    const effectivePane: WorkspacePane = isChild ? "chat" : pane;
    // 仅在会话区订阅会话流与会话树
    const chat = !hasCustom && effectivePane === "chat";
    const view = useSessionView(fetched && chat ? fetched.id : 0);
    const feed = view.feed;
    const found = fetched && view.session?.id === fetched.id ? view.session : fetched;
    const isTeamSession = !isChild && found != null && (found.team_id != null || Boolean(found.automator_id));

    const [showMeta, setShowMeta] = React.useState(false);
    const [showBug, setShowBug] = React.useState(false);
    const [sentVersion, setSentVersion] = React.useState(0);
    const chatDrop = useChatDrop();
    const directory = useWorkspaceDirectory(workspaceID).data;
    const side = useWorkspaceTabs(workspaceID, {
        dir: { path: directory?.path ?? "", home: directory?.home },
        blank: newTab,
        views: { location, focusSeq, describe: (at) => describeView(at) },
    });
    React.useEffect(() => {
        onMainActiveChange?.(side.mainActive);
    }, [side.mainActive, onMainActiveChange]);
    const addTab = side.open;
    const openLink = React.useMemo(() => openContentLink(addTab), [addTab]);
    const dirPath = directory?.path;
    // 正文相对路径按工作空间默认目录解析为文件 URL
    const linkBase = React.useMemo(
        () => (path: string) => workspaceFileURL(workspaceID, dirPath ? besidePath(`${dirPath}/`, path) : path),
        [workspaceID, dirPath],
    );
    const [showPath, setShowPath] = React.useState(false);
    React.useLayoutEffect(
        () => () => {
            setShowMeta(false);
            setShowBug(false);
            setShowPath(false);
        },
        [],
    );
    useShortcut("files.goTo", () => {
        setShowPath(true);
    });
    const { tree, kids } = view;
    const known = React.useMemo(
        () => new Map([...topLevel, ...teamSessions, ...(tree ?? [])].map((c) => [c.id, c])),
        [topLevel, teamSessions, tree],
    );

    const status = found?.status ?? "stopped";
    const running = status === "running";
    // 仅焦点位于主体区 (或 body) 时响应 session.stop, 避免拦截侧栏/文件栏 Esc
    const mainRef = React.useRef<HTMLDivElement>(null);
    useShortcut("session.stop", (_e, context) => {
        if (!chat || !found || !running) return false;
        const target = context.target;
        if (target && target !== document.body && !mainRef.current?.contains(target)) return false;
        void stop(found.id);
    });
    const openedWorkspaceID = detail?.id;
    React.useEffect(() => {
        if (!openedWorkspaceID) return;
        let disposed = false;
        void initializeWorkspaceDirectory(openedWorkspaceID).then((result) => {
            if (!disposed && !result.ok) toast.error(result.message);
        });
        return () => {
            disposed = true;
        };
    }, [openedWorkspaceID]);
    const foreground = running && hasForegroundBash(feed.messages);
    const toBackground = React.useCallback(async () => {
        if (!found) return;
        const res = await moveToBackground(found.id);
        if (!res.ok) toast.error(t("session.backgroundFailed", { error: res.message }));
    }, [found, t]);
    const endShell = React.useCallback(
        async (id: number) => {
            const res = await stopShell(id);
            if (!res.ok) toast.error(t("session.stopFailed", { error: res.message }));
        },
        [t],
    );
    const stop = React.useCallback(
        async (id: number) => {
            const res = await interruptSession(id);
            if (!res.ok) toast.error(t("session.stopFailed", { error: res.message }));
        },
        [t],
    );

    const nav = React.useMemo<WorkspaceNav>(
        () => ({
            openPane: (next) => onPaneChange(next as WorkspacePane),
            openSession: (sessionID) => onOpenSession(sessionID),
            closeTab: (plugin, view) =>
                side.close((tab) => tab.kind === "plugin" && tab.plugin === plugin && tab.view === view),
        }),
        [onOpenSession, onPaneChange, side.close],
    );

    const paneTabs = workspacePanes(t, pluginPanes ?? []);
    function describeView(at: string): { title: string; icon: React.ReactNode } {
        if (customView) {
            const Icon = customView.icon;
            return { title: customView.title, icon: Icon ? <Icon className="size-4" /> : null };
        }
        const qIdx = at.indexOf("?");
        const sp = new URLSearchParams(qIdx >= 0 ? at.slice(qIdx + 1) : "");
        const frame = sessionsFrameOf(qIdx >= 0 ? at.slice(0, qIdx) : at);
        if (frame) {
            const id = sp.get("draft") !== null ? 0 : frame.sessionID;
            const s = id ? (known.get(id) ?? (found?.id === id ? found : undefined)) : undefined;
            return {
                title: id ? sessionName(t, s ?? { id, title: "" }) : t("session.draft"),
                icon: <MessageSquare className="size-4" />,
            };
        }
        const option = paneTabs.find((p) => p.value === sp.get("tab")) ?? paneTabs[0];
        const Icon = option.icon;
        return { title: option.label, icon: Icon ? <Icon className="size-4" /> : null };
    }
    const paper = React.useRef<HTMLElement>(null);
    useTitlebarTabsAnchor(paper, true);
    const workspaceControls = (
        <TitlebarActions>
            <WorkspacePanelToggles />
        </TitlebarActions>
    );
    // 非会话且非自带顶栏的桌面端分区顶对齐纸面上沿
    const pluginPane = findPane(pluginPanes ?? [], effectivePane);
    const flushPane = usePaneFlush(pluginPane);
    const overviewTop = hasCustom ? !ownHeader : effectivePane !== "chat" && (!pluginPane || flushPane !== false);
    const mentionKinds = usePluginMentionKinds();
    const pluginViews = usePluginViews().data;
    const head = chat ? (found ?? draft) : null;
    // 仅 Agent (BASE_ROLE) 会话附带当前控制台打开标签上下文
    const screen =
        head?.role === BASE_ROLE
            ? consoleScreen(workspaceID, side.tabs, side.activeKey, {
                  pluginKinds: mentionKinds,
                  pluginViews: pluginViews ?? [],
              })
            : undefined;
    const sessionTitle = head ? (head.id ? sessionName(t, head) : t("session.draft")) : "";
    const mobileViewTitle = describeView(location).title;
    const phase = found ? runPhase(found) : null;

    const body = () => {
        if (customView) {
            return (
                <div className={cn("flex min-h-0 flex-1 flex-col", !ownHeader && "pt-14 md:pt-0")}>
                    <RefDeepLink />
                    {customView.content}
                </div>
            );
        }
        // 非会话分区独立于会话加载状态
        if (effectivePane !== "chat") {
            return detail ? (
                <div className={cn("flex min-h-0 flex-1 flex-col pt-14", overviewTop && "md:pt-0")}>
                    {effectivePane === "overview" && overviewRender ? (
                        <>
                            <RefDeepLink />
                            {overviewRender({
                                detail,
                                sessions: topLevel,
                                teamSessions,
                                onChanged: onWorkspaceChanged,
                            })}
                        </>
                    ) : (
                        <WorkspacePaneContent detail={detail} pane={effectivePane} pluginPanes={pluginPanes ?? []} />
                    )}
                </div>
            ) : (
                <div className="scroll-y-center min-h-0 flex-1 px-6 pt-16">
                    <SessionSkeleton />
                </div>
            );
        }
        if (error) {
            return (
                <div className="flex flex-1 items-center justify-center p-6">
                    <ListEmpty kind="error" message={error} onRetry={onRetry} />
                </div>
            );
        }
        if (draft) {
            return (
                <div className="flex min-h-0 flex-1 flex-col px-6 pt-16 pb-4 @max-sm:px-3">
                    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 py-6 text-center">
                        <ThinkingFeather className="size-20 text-subtle-foreground" />
                        <p className="text-sm text-muted-foreground">{t("session.draft.prompt")}</p>
                    </div>
                    <div className="mx-auto w-full max-w-[720px]">
                        <Composer
                            key={`draft:${draft.workspace_id}:${draft.role}`}
                            session={draft}
                            running={false}
                            onStop={() => {}}
                            onSent={() => {}}
                            onCreated={(s) => {
                                setCreated(s);
                                onDraftCreated(s);
                            }}
                            screen={screen}
                        />
                    </div>
                </div>
            );
        }
        if (!found && (loading || (sessionID > 0 && (!sessionRes || (sessionRes.loading && !sessionRes.data))))) {
            return (
                <div className="scroll-y-center min-h-0 flex-1 scroll-pt-16 px-6 pt-16 pb-48 @max-sm:px-3">
                    <SessionSkeleton />
                </div>
            );
        }
        if (sessionID > 0 && !found) {
            return (
                <div className="flex flex-1 items-center justify-center p-6">
                    {sessionRes?.error && !isNotFound(sessionRes.failure) ? (
                        <ListEmpty kind="error" message={sessionRes.error} onRetry={sessionRes.reload} />
                    ) : (
                        <ListEmpty kind="missing" noun={t("session.noun")} id={String(sessionID)} />
                    )}
                </div>
            );
        }
        if (!found && effectivePane === "chat") {
            return (
                <div className="scroll-y-center flex flex-1 flex-col items-center justify-center px-6 pt-10 pb-[12vh] @max-sm:px-3">
                    <div className="flex w-full max-w-[680px] animate-in flex-col items-center duration-500 ease-spring fade-in-0 slide-in-from-bottom-2">
                        <LogoMark className="size-11" />
                        <h2 className="mt-5 text-center text-xl font-medium tracking-tight text-balance text-foreground">
                            {t("workspace.welcome", { name: workspaceName || t("workspace.fallbackName") })}
                        </h2>
                        <div className="mt-6 flex items-center gap-2">
                            <Button onClick={onNewSession}>
                                <Plus className="size-3.5" />
                                {t("session.new")}
                            </Button>
                        </div>
                    </div>
                </div>
            );
        }
        if (!found) {
            return (
                <div className={cn("flex min-h-0 flex-1 flex-col pt-14", overviewTop && "md:pt-0")}>
                    {detail ? (
                        <WorkspacePaneContent detail={detail} pane={effectivePane} pluginPanes={pluginPanes ?? []} />
                    ) : (
                        <div className="scroll-y-center min-h-0 flex-1 px-6 pt-16">
                            <SessionSkeleton />
                        </div>
                    )}
                </div>
            );
        }
        const session = found;
        return (
            <SessionFeed
                key={found.id}
                feed={feed}
                sentVersion={sentVersion}
                session={session}
                running={running}
                sessions={known}
                onOpenSession={onOpenSession}
                screen={screen}
                liveRow={
                    <LiveStrip
                        feed={feed}
                        session={session}
                        onToBackground={foreground ? () => void toBackground() : undefined}
                    />
                }
                footer={
                    feed.questions.length ? (
                        <Band title={t("question.waiting")}>
                            {feed.questions.map((q) => (
                                <UserQuestionForm key={q.id} request={q} />
                            ))}
                        </Band>
                    ) : undefined
                }
                dock={
                    <>
                        {!running ? <FailureBanner session={session} /> : null}
                        <Composer
                            key={found.id}
                            session={session}
                            running={running}
                            onStop={() => (found ? void stop(found.id) : undefined)}
                            onSent={() => setSentVersion((n) => n + 1)}
                            onReportBug={() => setShowBug(true)}
                            screen={screen}
                            queue={<QueueList queued={feed.queue} sessionId={found.id} />}
                            meta={
                                feed.steps.length > 0 ? (
                                    <PlanBar steps={feed.steps} active={status !== "stopped"} />
                                ) : null
                            }
                        />
                    </>
                }
            />
        );
    };

    return (
        <WorkspaceOpen.Provider value={addTab}>
            <ActiveTabContext.Provider value={side.active}>
                <OpenLinkContext.Provider value={openLink}>
                    <LinkBaseContext.Provider value={linkBase}>
                        <WorkspacePanels workspaceID={workspaceID}>
                            <WorkspaceNavContext.Provider value={nav}>
                                <PageMotion name="workspace">
                                    <div
                                        ref={mainRef}
                                        data-workspace-id={workspaceID > 0 ? workspaceID : undefined}
                                        data-session-id={chat ? found?.id : undefined}
                                        className="flex min-h-0 min-w-0 flex-1 flex-col"
                                    >
                                        <main
                                            ref={paper}
                                            data-main-surface
                                            {...side.dropZone}
                                            className={`relative flex min-h-0 flex-1 flex-col ${mainSurface}`}
                                        >
                                            {side.dropHint}
                                            {/* 窄屏留在视图顶部 (标签在前, 面板开关靠右同标题栏), 宽屏通过 md:contents 与标题栏门户合流 */}
                                            <div className="flex min-w-0 shrink-0 items-center md:contents">
                                                <div className="flex min-w-0 flex-1 items-stretch overflow-x-auto md:contents">
                                                    {side.strip}
                                                </div>
                                                {workspaceControls}
                                            </div>
                                            <Split editor={side.panes}>
                                                {side.main}
                                                {/* 独立内容标签激活时仅隐藏节点, 保留滚动位置与草稿 */}
                                                <section
                                                    {...chatDrop.handlers}
                                                    hidden={side.mainActive}
                                                    className={cn(
                                                        "relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background",
                                                        side.mainActive && "hidden",
                                                    )}
                                                >
                                                    {/* 顶栏下方 8px 渐变遮罩, 防止滚动内容穿透页头 */}
                                                    <div
                                                        aria-hidden
                                                        className={cn(
                                                            "pointer-events-none absolute inset-x-0 top-14 z-20 h-2 bg-linear-to-b from-background to-transparent",
                                                            ownHeader ? "hidden" : overviewTop && "md:hidden",
                                                        )}
                                                    />

                                                    <header
                                                        className={cn(
                                                            "pointer-events-none absolute inset-x-0 top-0 z-30 flex h-14 items-center gap-2 bg-background pr-3 pl-3",
                                                            ownHeader ? "hidden" : overviewTop && "md:hidden",
                                                        )}
                                                    >
                                                        <div className="flex min-w-0 flex-1 items-center">
                                                            {isChild && found ? (
                                                                <>
                                                                    <BackButton
                                                                        data-child-session-back=""
                                                                        fallback={sessionHref(
                                                                            found.parent_session_id ?? 0,
                                                                        )}
                                                                        label={
                                                                            upLeavesForElsewhere(
                                                                                sessionHref(
                                                                                    found.parent_session_id ?? 0,
                                                                                ),
                                                                            )
                                                                                ? t("common.back")
                                                                                : t("session.parent")
                                                                        }
                                                                        className={cn(
                                                                            chromeSurface,
                                                                            "pointer-events-auto",
                                                                        )}
                                                                    />
                                                                    <h1 className="min-w-0 truncate pl-2.5 text-sm font-medium tracking-tight text-foreground">
                                                                        {sessionTitle}
                                                                    </h1>
                                                                </>
                                                            ) : (
                                                                <>
                                                                    {onMenu ? (
                                                                        <Button
                                                                            variant="ghost"
                                                                            size="icon-xs"
                                                                            onClick={onMenu}
                                                                            aria-label={t("nav.open")}
                                                                            className="mr-1.5 pointer-events-auto shrink-0 text-subtle-foreground md:hidden"
                                                                        >
                                                                            <Menu className="size-4" />
                                                                        </Button>
                                                                    ) : null}
                                                                    <div
                                                                        className={cn(
                                                                            "pointer-events-auto flex min-w-0 items-center pl-1.5",
                                                                            !(sessionTitle && head) && "md:hidden",
                                                                        )}
                                                                    >
                                                                        <h1 className="min-w-0 truncate text-sm font-medium tracking-tight text-foreground">
                                                                            {sessionTitle && head
                                                                                ? sessionTitle
                                                                                : mobileViewTitle}
                                                                        </h1>
                                                                        {chat && isTeamSession && found ? (
                                                                            <ListLineFacts
                                                                                inline
                                                                                facts={[
                                                                                    found.team_name,
                                                                                    roleLabel(found.role),
                                                                                ]}
                                                                                className="max-w-[45%] shrink-0 pl-2.5"
                                                                            />
                                                                        ) : null}
                                                                    </div>
                                                                </>
                                                            )}
                                                        </div>

                                                        {chat && found ? (
                                                            <div className="pointer-events-auto contents">
                                                                <FeedFindButton />
                                                                <StatusLine
                                                                    session={found}
                                                                    status={status}
                                                                    phase={phase}
                                                                    kids={kids}
                                                                    shells={feed.shells}
                                                                    schedules={feed.schedules}
                                                                    onDeleteSchedule={(id) =>
                                                                        void deleteSchedule(id).then(
                                                                            (res) => res.ok || toast.error(res.message),
                                                                        )
                                                                    }
                                                                    onOpenChild={onOpenSession}
                                                                    onStopChild={(id) => void stop(id)}
                                                                    onStopShell={(id) => void endShell(id)}
                                                                    onInspect={() => setShowMeta(true)}
                                                                    onReportBug={() => setShowBug(true)}
                                                                />
                                                            </div>
                                                        ) : null}
                                                    </header>

                                                    <ChatDropProvider target={chatDrop.target}>
                                                        {body()}
                                                    </ChatDropProvider>
                                                    {chatDrop.over ? <ChatDropOverlay /> : null}
                                                </section>
                                            </Split>
                                        </main>
                                        <WorkspaceBottomPanels />
                                    </div>
                                </PageMotion>

                                <WorkspaceRightViews workspaceID={workspaceID} />

                                <SessionMetaDialog session={found} open={showMeta} onClose={() => setShowMeta(false)} />
                                <Dialog open={showPath} onOpenChange={setShowPath}>
                                    <DialogContent className="h-[min(60dvh,400px)]" aria-describedby={undefined}>
                                        <DialogHeader>
                                            <DialogTitle>{t("shortcut.files.goTo")}</DialogTitle>
                                        </DialogHeader>
                                        <NewTab
                                            workspaceID={workspaceID}
                                            active={showPath}
                                            onOpen={(tab) => {
                                                addTab(tab);
                                                setShowPath(false);
                                            }}
                                            onReveal={(path) => {
                                                revealInFiles(workspaceID, path);
                                                setShowPath(false);
                                            }}
                                            onClose={() => setShowPath(false)}
                                        />
                                    </DialogContent>
                                </Dialog>
                                {found ? (
                                    <BugReportDialog
                                        key={found.id}
                                        session={found}
                                        open={showBug}
                                        onOpenChange={setShowBug}
                                    />
                                ) : null}
                            </WorkspaceNavContext.Provider>
                        </WorkspacePanels>
                    </LinkBaseContext.Provider>
                </OpenLinkContext.Provider>
            </ActiveTabContext.Provider>
        </WorkspaceOpen.Provider>
    );
}
