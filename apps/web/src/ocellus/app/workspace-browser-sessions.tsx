import {
    Button,
    ConfirmDialog,
    cn,
    formatAgo,
    InlineError,
    ListEmpty,
    listItem,
    listItemAction,
    listItemOn,
    rowAction,
    rowMeta,
    Tip,
    useNow,
} from "@ocellus/design";
import { ExternalLink, Globe, Moon, Plus, RefreshCw, Trash2 } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import { useRouter } from "@/navigation";
import { BrowserSessionView } from "@/ocellus/app/pages/browser-session-detail";
import {
    BrowserSessionStatus,
    browserSessionLabel,
    browserSessionOperable,
    OpenBrowserSessionDialog,
} from "@/ocellus/app/pages/browser-sessions";
import { organizationRouteOf, recordHref } from "@/ocellus/app/places";
import {
    type BrowserSession,
    closeBrowserSession,
    hibernateBrowserSession,
    useBrowserHealth,
    useBrowserSessionsList,
} from "@/ocellus/lib/client";
import {
    defineTabKind,
    defineTabLink,
    defineSideView,
    SideView,
    SideViewHeader,
    screenTitle,
    useActiveTab,
    useOpenInWorkspace,
    useWorkspaces,
} from "@/window";

declare module "@/window/tab-host" {
    interface WorkspaceTabMap {
        /** 组织工作空间内的浏览器会话标签，按 sessionID 去重。 */
        "browser-session": { sessionID: number; title?: string };
    }
}

function BrowserSessionTab({
    sessionID,
    workspaceID,
    active,
    onClosed,
}: {
    sessionID: number;
    workspaceID: number;
    active: boolean;
    onClosed: () => void;
}) {
    const t = useT();
    const router = useRouter();
    return (
        <BrowserSessionView
            sessionID={sessionID}
            organizationID={workspaceID}
            active={active}
            organizations={useWorkspaces().data ?? []}
            onLeft={(hibernated) => !hibernated && onClosed()}
            menu={[
                {
                    icon: ExternalLink,
                    label: t("browsers.panel.openFull"),
                    onSelect: () => router.push(recordHref("browser", sessionID, workspaceID)),
                },
            ]}
        />
    );
}

function BrowsersView({ workspaceID, open }: { workspaceID: number; open: boolean }) {
    const t = useT();
    const now = useNow();
    const openTab = useOpenInWorkspace();
    const activeTab = useActiveTab();
    const organizations = useWorkspaces().data ?? [];
    const [openDialog, setOpenDialog] = React.useState(false);
    const [pendingClose, setPendingClose] = React.useState<BrowserSession | null>(null);

    const enabled = open && workspaceID > 0;
    const health = useBrowserHealth(enabled);
    const list = useBrowserSessionsList(enabled ? { organizationID: workspaceID } : null, 50);

    const openSession = (sess: BrowserSession) => {
        openTab?.({ kind: "browser-session", sessionID: sess.id, title: browserSessionLabel(sess) });
    };

    const handleHibernate = async (sess: BrowserSession) => {
        const res = await hibernateBrowserSession(sess.id);
        if (!res.ok) {
            toast.error(res.message);
            return;
        }
        toast.success(t("browsers.hibernatedNotice", { name: browserSessionLabel(sess) }));
    };

    const operableItems = list.items.filter(browserSessionOperable);
    const endedItems = list.items.filter((s) => !browserSessionOperable(s));
    const ordered = [...operableItems, ...endedItems];
    const online = Boolean(health.data?.available);
    const activeSessionID = activeTab?.kind === "browser-session" ? activeTab.sessionID : 0;

    return (
        <SideView id={`browsers-panel-${workspaceID}`} aria-label={t("browsers.title")} open={open}>
            <SideViewHeader
                title={
                    <>
                        <span className="truncate">{t("browsers.title")}</span>
                        {health.data || health.error ? (
                            <Tip label={online ? t("browsers.health.online") : t("browsers.health.offline")}>
                                <span
                                    role="img"
                                    aria-label={online ? t("browsers.health.online") : t("browsers.health.offline")}
                                    className={cn(
                                        "size-1.5 shrink-0 rounded-full",
                                        online ? "bg-success-solid" : "bg-destructive",
                                    )}
                                />
                            </Tip>
                        ) : null}
                    </>
                }
            >
                <Tip label={t("common.refresh")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("common.refresh")}
                        onClick={() => {
                            health.reload();
                            list.reload();
                        }}
                        className="text-subtle-foreground"
                    >
                        <RefreshCw className={cn("size-3.5", list.loading && "animate-spin")} />
                    </Button>
                </Tip>
                <Tip label={t("browsers.open")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("browsers.open")}
                        onClick={() => setOpenDialog(true)}
                        className="text-subtle-foreground"
                    >
                        <Plus className="size-3.5" />
                    </Button>
                </Tip>
            </SideViewHeader>

            {list.error ? (
                <div className="px-2 pb-2">
                    <InlineError message={list.error} onRetry={list.reload} />
                </div>
            ) : null}

            <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-1 pb-2">
                {!list.loading && ordered.length === 0 ? (
                    <div className="flex flex-1 flex-col items-center justify-center p-4">
                        <ListEmpty
                            kind="never"
                            icon={Globe}
                            noun={t("browsers.noun")}
                            action={
                                <Button size="sm" onClick={() => setOpenDialog(true)}>
                                    <Plus className="size-3.5" />
                                    {t("browsers.open")}
                                </Button>
                            }
                        />
                    </div>
                ) : (
                    <div className="flex flex-col gap-0.5">
                        {ordered.map((sess) => {
                            const operable = browserSessionOperable(sess);
                            const sessionHolds = sess.controller !== "operator";
                            const selected = activeSessionID === sess.id;
                            const label = browserSessionLabel(sess);
                            const subtitle = sess.current_url || sess.origin;
                            return (
                                <div
                                    key={sess.id}
                                    data-browser-item={sess.id}
                                    className={cn(
                                        "group/row relative flex items-center rounded-lg",
                                        selected ? listItemOn : "hover:bg-fill",
                                    )}
                                >
                                    <button
                                        type="button"
                                        onClick={() => openSession(sess)}
                                        className={cn(
                                            listItem,
                                            "h-auto min-w-0 flex-1 flex-col items-start gap-0.5 py-2 pr-2 pl-2.5 text-left hover:bg-transparent active:bg-transparent",
                                            !operable && "opacity-60",
                                        )}
                                    >
                                        <span className="flex w-full min-w-0 items-center gap-1.5">
                                            <span
                                                aria-hidden
                                                className={cn(
                                                    "size-1.5 shrink-0 rounded-full",
                                                    sess.status === "active"
                                                        ? "bg-success-solid"
                                                        : sess.status === "hibernated"
                                                          ? "bg-muted-foreground/60"
                                                          : "bg-border",
                                                )}
                                            />
                                            <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                                                {label}
                                            </span>
                                            <span className={cn("shrink-0 text-2xs text-subtle-foreground", rowMeta)}>
                                                {sessionHolds ? (
                                                    formatAgo(t, sess.last_active_at, now)
                                                ) : (
                                                    <BrowserSessionStatus session={sess} />
                                                )}
                                            </span>
                                        </span>
                                        <span className="w-full truncate pl-3 font-mono text-2xs text-muted-foreground">
                                            {subtitle}
                                        </span>
                                    </button>
                                    <div
                                        className={cn(
                                            "pointer-events-none absolute top-1.5 right-1 flex items-center gap-0.5 rounded-md bg-background/90 px-0.5 group-hover/row:pointer-events-auto group-has-[:focus-visible]/row:pointer-events-auto",
                                            rowAction,
                                        )}
                                    >
                                        {sess.status === "active" && sessionHolds ? (
                                            <Tip label={t("browsers.action.hibernate")}>
                                                <button
                                                    type="button"
                                                    aria-label={t("browsers.action.hibernate")}
                                                    onClick={(e) => {
                                                        e.stopPropagation();
                                                        void handleHibernate(sess);
                                                    }}
                                                    className={listItemAction}
                                                >
                                                    <Moon className="size-3.5" />
                                                </button>
                                            </Tip>
                                        ) : null}
                                        {operable && sessionHolds ? (
                                            <Tip label={t("browsers.action.close")}>
                                                <button
                                                    type="button"
                                                    aria-label={t("browsers.action.close")}
                                                    onClick={(e) => {
                                                        e.stopPropagation();
                                                        setPendingClose(sess);
                                                    }}
                                                    className={cn(listItemAction, "hover:text-destructive")}
                                                >
                                                    <Trash2 className="size-3.5" />
                                                </button>
                                            </Tip>
                                        ) : null}
                                    </div>
                                </div>
                            );
                        })}
                    </div>
                )}
            </div>

            <OpenBrowserSessionDialog
                open={openDialog}
                onOpenChange={setOpenDialog}
                organizations={organizations}
                defaultOrgID={workspaceID}
                fixedOrgID={workspaceID}
                onOpened={openSession}
            />

            <ConfirmDialog
                open={pendingClose !== null}
                onOpenChange={(o) => !o && setPendingClose(null)}
                title={t("browsers.close.title")}
                confirmText={t("browsers.action.close")}
                onConfirm={async () => {
                    if (!pendingClose) return false;
                    const res = await closeBrowserSession(pendingClose.id);
                    if (!res.ok) return res.message;
                    toast.success(t("browsers.closedNotice", { name: browserSessionLabel(pendingClose) }));
                    return undefined;
                }}
            >
                {pendingClose ? t("browsers.close.desc", { name: browserSessionLabel(pendingClose) }) : null}
            </ConfirmDialog>
        </SideView>
    );
}

defineTabKind("browser-session", {
    key: (tab) => `browser:${tab.sessionID}`,
    title: (tab) => tab.title || `#${tab.sessionID}`,
    hint: (tab) => (tab.title ? `#${tab.sessionID} ${tab.title}` : `#${tab.sessionID}`),
    icon: () => <Globe className="size-4" />,
    href: (tab, workspaceID) => (workspaceID > 0 ? recordHref("browser", tab.sessionID, workspaceID) : null),
    render: (tab, ctx) => (
        <BrowserSessionTab
            sessionID={tab.sessionID}
            workspaceID={ctx.workspaceID}
            active={ctx.active}
            onClosed={ctx.close}
        />
    ),
    // i18n-allow: 给模型看的屏幕文字不译
    screen: (tab) => `- 浏览器会话 #${tab.sessionID}${screenTitle(tab.title)}`,
});

defineTabLink("browser-session", (href, workspaceID) => {
    const route = organizationRouteOf(href.split("?")[0]);
    return route?.kind === "detail" && route.detail.kind === "browser" && route.id === workspaceID
        ? { kind: "browser-session", sessionID: route.detail.id }
        : null;
});

defineSideView("browsers", {
    order: 40,
    icon: Globe,
    label: (open, t) => (open ? t("browsers.panel.hide") : t("browsers.panel.show")),
    render: (ctx) => <BrowsersView {...ctx} />,
});
