import {
    Band,
    Button,
    Dialog,
    DialogContent,
    DialogHeader,
    DialogTitle,
    LinkBaseContext,
    ListEmpty,
    ListLineFacts,
    LogoMark,
    OpenLinkContext,
    Skeleton,
    ThinkingFeather,
    Tip,
} from "@ocellus/design";
import { PanelRight, Plus } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { UserQuestionForm } from "@/agent/harness/user-question";
import {
    deleteSchedule,
    draftSession,
    interruptSession,
    moveToBackground,
    stopShell,
    usePluginViews,
} from "@/agent/lib/client";
import { hasForegroundBash } from "@/agent/lib/messages";
import { BASE_ROLE, roleLabel, runPhase, sessionName } from "@/agent/lib/meta";
import { usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { useSessionView } from "@/agent/lib/session-view";
import type { AgentSession } from "@/agent/lib/types";
import {
    besidePath,
    initializeWorkspaceDirectory,
    NewTab,
    newTab,
    openContentLink,
    revealInFiles,
    useWorkspaceDirectory,
    workspaceFileURL,
} from "@/editor";
import { useT } from "@/i18n";
import { KeyHint, useShortcut } from "@/keyboard";
import { sessionHref } from "@/lib/console";
import type { FetchState } from "@/lib/use-fetch";
import { isNotFound } from "@/lib/use-fetch";
import { Link, LinkTarget, useRouter } from "@/navigation";
import {
    ActiveTabContext,
    Split,
    tabOfHref,
    usePageTitle,
    useWorkspaceTabs,
    WorkspaceBottomPanels,
    WorkspaceNavProvider,
    WorkspaceOpen,
    WorkspacePanels,
    WorkspacePanelToggles,
    WorkspaceRightViews,
} from "@/window";
import { BugReportDialog } from "./bug-report-dialog";
import { ChatDropOverlay, ChatDropProvider, useChatDrop } from "./chat-drop";
import { Composer } from "./composer";
import { consoleScreen } from "./console-screen";
import { FailureBanner } from "./failure-banner";
import { FeedFindButton } from "./feed-find";
import { LiveStrip, QueueList } from "./live-strip";
import { PlanBar } from "./plan-bar";
import { SessionFeed } from "./session-feed";
import { SessionMetaDialog } from "./session-prompt-dialog";
import { StatusLine } from "./status-line";

/** 延迟 500ms 淡入的会话加载骨架，避免快速返回时闪烁。 */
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

const NO_SESSIONS: AgentSession[] = [];

/** 会话页主体：会话在左，侧栏在右（开着哪一个写在地址的 ?side= 里），底部与最右是终端，文件等面板。 */
export function SessionWorkspace({
    workspaceID,
    workspaceName = "",
    pathname,
    query,
    listed = NO_SESSIONS,
    sessionID,
    sessionRes,
    draftRole,
    onDraftCreated,
    onNewSession,
    hrefOf = (id) => sessionHref(id, workspaceID),
    loading,
    error,
    onRetry,
    listToggle,
}: {
    workspaceID: number;
    workspaceName?: string;
    pathname: string;
    query: string;
    /** 会话列表已有的会话，用于会话树取名与首屏占位。 */
    listed?: AgentSession[];
    sessionID: number;
    sessionRes: FetchState<AgentSession>;
    /** 草稿会话的 Role，发出首条消息时才创建会话并回调 onDraftCreated。 */
    draftRole: string | null;
    onDraftCreated: (session: AgentSession) => void;
    onNewSession: () => void;
    hrefOf?: (sessionID: number) => string;
    loading: boolean;
    error?: string | null;
    onRetry?: () => void;
    /** 收起会话列表时页头左侧的列表键。 */
    listToggle: React.ReactNode;
}) {
    const t = useT();
    const router = useRouter();
    // 缓存草稿刚创建的会话，在路由切换拉取完成前避免闪出骨架
    const [created, setCreated] = React.useState<AgentSession | null>(null);
    const fetched =
        sessionRes.data && sessionRes.data.id === sessionID
            ? sessionRes.data.workspace_id === workspaceID
                ? sessionRes.data
                : null
            : created && created.id === sessionID
              ? created
              : (listed.find((s) => s.id === sessionID) ?? null);
    const draft = React.useMemo(
        () => (draftRole && workspaceID > 0 ? draftSession(workspaceID, draftRole) : null),
        [draftRole, workspaceID],
    );
    const isChild = fetched?.parent_session_id != null;
    const view = useSessionView(fetched ? fetched.id : 0);
    const feed = view.feed;
    const found = fetched && view.session?.id === fetched.id ? view.session : fetched;
    const isTeamSession = !isChild && found != null && (found.team_id != null || Boolean(found.automator_id));

    const [showMeta, setShowMeta] = React.useState(false);
    const [showBug, setShowBug] = React.useState(false);
    const [showPath, setShowPath] = React.useState(false);
    const [sentVersion, setSentVersion] = React.useState(0);
    const chatDrop = useChatDrop();
    const directory = useWorkspaceDirectory(workspaceID).data;
    const side = useWorkspaceTabs(workspaceID, {
        dir: { path: directory?.path ?? "", home: directory?.home },
        blank: newTab,
        side: new URLSearchParams(query).get("side"),
        onSide: (key, history) => {
            const sp = new URLSearchParams(query);
            if (key) sp.set("side", key);
            else sp.delete("side");
            const qs = sp.toString();
            router[history](qs ? `${pathname}?${qs}` : pathname);
        },
    });
    const openTab = side.open;
    const openLink = React.useMemo(() => openContentLink(openTab), [openTab]);
    // 会话里点到有自己页面的记录时就地在侧栏打开，不离开会话
    const openHere = React.useCallback(
        (href: string) => {
            const tab = tabOfHref(href);
            if (tab) openTab(tab);
            return tab !== null;
        },
        [openTab],
    );
    const dirPath = directory?.path;
    // 正文相对路径按工作空间默认目录解析为文件 URL
    const linkBase = React.useMemo(
        () => (path: string) => workspaceFileURL(workspaceID, dirPath ? besidePath(`${dirPath}/`, path) : path),
        [workspaceID, dirPath],
    );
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
    const known = React.useMemo(() => new Map([...listed, ...(tree ?? [])].map((c) => [c.id, c])), [listed, tree]);

    const status = found?.status ?? "stopped";
    const running = status === "running";
    const stop = React.useCallback(
        async (id: number) => {
            const res = await interruptSession(id);
            if (!res.ok) toast.error(t("session.stopFailed", { error: res.message }));
        },
        [t],
    );
    // 仅焦点位于会话区（或 body）时响应 session.stop，避免拦截文件栏等处的 Esc
    const mainRef = React.useRef<HTMLDivElement>(null);
    useShortcut("session.stop", (_e, context) => {
        if (!found || !running) return false;
        const target = context.target;
        if (target && target !== document.body && !mainRef.current?.contains(target)) return false;
        void stop(found.id);
    });
    React.useEffect(() => {
        if (workspaceID <= 0) return;
        let disposed = false;
        void initializeWorkspaceDirectory(workspaceID).then((result) => {
            if (!disposed && !result.ok) toast.error(result.message);
        });
        return () => {
            disposed = true;
        };
    }, [workspaceID]);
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
    const onOpenSession = (id: number) => router.push(hrefOf(id));

    const mentionKinds = usePluginMentionKinds();
    const pluginViews = usePluginViews().data;
    const head = found ?? draft;
    // 仅 Agent（BASE_ROLE）会话附带当前控制台打开标签上下文
    const screen =
        head?.role === BASE_ROLE
            ? consoleScreen(workspaceID, side.tabs, side.activeKey, {
                  pluginKinds: mentionKinds,
                  pluginViews: pluginViews ?? [],
              })
            : undefined;
    const title = head ? (head.id ? sessionName(t, head) : t("session.draft")) : "";
    usePageTitle(title);
    const phase = found ? runPhase(found) : null;
    const parentID = isChild ? (found?.parent_session_id ?? 0) : 0;
    const parent = known.get(parentID);

    const body = () => {
        if (error) {
            return (
                <div className="flex flex-1 items-center justify-center p-6">
                    <ListEmpty kind="error" message={error} onRetry={onRetry} />
                </div>
            );
        }
        if (draft) {
            return (
                <div className="flex min-h-0 flex-1 flex-col px-6 pb-4 @max-sm:px-3">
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
        if (!found && (loading || (sessionID > 0 && sessionRes.loading && !sessionRes.data))) {
            return (
                <div className="scroll-y-center min-h-0 flex-1 px-6 pt-6 pb-48 @max-sm:px-3">
                    <SessionSkeleton />
                </div>
            );
        }
        if (sessionID > 0 && !found) {
            return (
                <div className="flex flex-1 items-center justify-center p-6">
                    {sessionRes.error && !isNotFound(sessionRes.failure) ? (
                        <ListEmpty kind="error" message={sessionRes.error} onRetry={sessionRes.reload} />
                    ) : (
                        <ListEmpty kind="missing" noun={t("session.noun")} id={String(sessionID)} />
                    )}
                </div>
            );
        }
        if (!found) {
            return (
                <div className="flex flex-1 flex-col items-center justify-center px-6 pb-[12vh] @max-sm:px-3">
                    <LogoMark className="size-11" />
                    <h2 className="mt-5 text-center text-xl font-medium tracking-tight text-balance text-foreground">
                        {t("workspace.welcome", { name: workspaceName || t("workspace.fallbackName") })}
                    </h2>
                    <Button className="mt-6" onClick={onNewSession}>
                        <Plus className="size-3.5" />
                        {t("session.new")}
                    </Button>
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

    const paneOpen = side.activeKey !== null;
    const paneLabel = t(paneOpen ? "pane.close" : "pane.open");
    return (
        <WorkspaceOpen.Provider value={openTab}>
            <ActiveTabContext.Provider value={side.active}>
                <OpenLinkContext.Provider value={openLink}>
                    <LinkBaseContext.Provider value={linkBase}>
                        <LinkTarget.Provider value={openHere}>
                            <WorkspacePanels workspaceID={workspaceID}>
                                <WorkspaceNavProvider workspaceID={workspaceID}>
                                    <div
                                        ref={mainRef}
                                        data-workspace-id={workspaceID > 0 ? workspaceID : undefined}
                                        data-session-id={found?.id}
                                        className="flex min-h-0 min-w-0 flex-1 flex-col"
                                    >
                                        <Split side={side.pane} open={paneOpen} full={side.full}>
                                            <header
                                                data-session-header=""
                                                className="flex h-11 shrink-0 items-center gap-2 border-b border-border-subtle px-3"
                                            >
                                                {listToggle}
                                                <div className="flex min-w-0 flex-1 items-center gap-1.5 text-sm md:pl-1.5">
                                                    {parentID ? (
                                                        <>
                                                            <Link
                                                                data-parent-session=""
                                                                href={hrefOf(parentID)}
                                                                title={t("session.parent")}
                                                                className="max-w-[40%] min-w-0 shrink-0 truncate rounded-xs text-muted-foreground transition-colors hover:text-foreground focus-ring"
                                                            >
                                                                {parent ? sessionName(t, parent) : t("session.parent")}
                                                            </Link>
                                                            <span aria-hidden className="text-subtle-foreground">
                                                                /
                                                            </span>
                                                        </>
                                                    ) : null}
                                                    <h1 className="min-w-0 truncate font-medium text-foreground">
                                                        {title || t("workspace.sessions")}
                                                    </h1>
                                                    {isTeamSession && found ? (
                                                        <ListLineFacts
                                                            inline
                                                            facts={[found.team_name, roleLabel(found.role)]}
                                                            className="max-w-[45%] shrink-0 pl-1"
                                                        />
                                                    ) : null}
                                                </div>
                                                {found ? (
                                                    <>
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
                                                    </>
                                                ) : null}
                                                <div
                                                    data-panel-toggles=""
                                                    className="flex shrink-0 items-center gap-0.5"
                                                >
                                                    <WorkspacePanelToggles />
                                                    <Tip
                                                        label={
                                                            <>
                                                                {paneLabel} <KeyHint id="pane.toggle" />
                                                            </>
                                                        }
                                                    >
                                                        <Button
                                                            variant="ghost"
                                                            size="icon-xs"
                                                            aria-label={paneLabel}
                                                            aria-pressed={paneOpen}
                                                            onClick={side.toggle}
                                                            className="text-subtle-foreground hover:text-foreground aria-pressed:bg-fill aria-pressed:text-foreground"
                                                        >
                                                            <PanelRight aria-hidden className="size-4" />
                                                        </Button>
                                                    </Tip>
                                                </div>
                                            </header>
                                            <section
                                                {...chatDrop.handlers}
                                                className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background"
                                            >
                                                <ChatDropProvider target={chatDrop.target}>{body()}</ChatDropProvider>
                                                {chatDrop.over ? <ChatDropOverlay /> : null}
                                            </section>
                                        </Split>
                                        <WorkspaceBottomPanels />
                                    </div>

                                    <WorkspaceRightViews workspaceID={workspaceID} />

                                    <SessionMetaDialog
                                        session={found}
                                        open={showMeta}
                                        onClose={() => setShowMeta(false)}
                                    />
                                    <Dialog open={showPath} onOpenChange={setShowPath}>
                                        <DialogContent className="h-[min(60dvh,400px)]" aria-describedby={undefined}>
                                            <DialogHeader>
                                                <DialogTitle>{t("shortcut.files.goTo")}</DialogTitle>
                                            </DialogHeader>
                                            <NewTab
                                                workspaceID={workspaceID}
                                                active={showPath}
                                                onOpen={(tab) => {
                                                    openTab(tab);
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
                                </WorkspaceNavProvider>
                            </WorkspacePanels>
                        </LinkTarget.Provider>
                    </LinkBaseContext.Provider>
                </OpenLinkContext.Provider>
            </ActiveTabContext.Provider>
        </WorkspaceOpen.Provider>
    );
}
