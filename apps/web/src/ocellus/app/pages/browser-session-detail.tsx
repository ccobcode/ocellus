import {
    BackButton,
    chromeSurface,
    cn,
    ConfirmDialog,
    formatRelative,
    formatTimeTZ,
    HeaderMenu,
    InlineError,
    mainSurface,
    Popover,
    PopoverContent,
    PopoverTrigger,
    useNow,
} from "@ocellus/design";
import {
    ChevronLeft,
    ChevronRight,
    ExternalLink,
    Globe,
    Loader2,
    Moon,
    Pause,
    RotateCw,
    Trash2,
    UserRound,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useT } from "@/i18n";
import type { Organization } from "@/lib/types";
import { useRouter } from "@/navigation";
import {
    BrowserSessionStatus,
    browserSessionHref,
    browserSessionOperable,
    shortURL,
} from "@/ocellus/app/pages/browser-sessions";
import { organizationHref } from "@/ocellus/app/places";
import { DetailUnavailable, Fact, FactLink } from "@/ocellus/components/detail";
import { backPillLabel } from "@/ocellus/components/page-header";
import {
    acquireBrowserLease,
    type BrowserScreenFrame,
    type BrowserSession,
    type BrowserStreamEnd,
    type BrowserTakeoverInput,
    closeBrowserSession,
    followBrowserScreen,
    hibernateBrowserSession,
    releaseBrowserLease,
    sendBrowserInput,
    useBrowserScreen,
    useBrowserSession,
} from "@/ocellus/lib/client";
import { FrameMotion, useTitlebarTabsAnchor } from "@/window";
import { RightRegion } from "@/window/right-aside";
import { TitlebarNewTab, TitlebarTabs } from "@/window/titlebar-status";
import { NewWindowTabButton, WindowTab } from "@/window/window-tab";
import { WindowTitlebar } from "@/window/window-titlebar";

/** 格式化为 Playwright 组合键写法 (如 Control+A). */
function keyCombo(e: React.KeyboardEvent): string {
    const mods = [e.ctrlKey && "Control", e.altKey && "Alt", e.shiftKey && "Shift", e.metaKey && "Meta"].filter(
        Boolean,
    );
    return [...mods, e.key.length === 1 ? e.key.toUpperCase() : e.key].join("+");
}

const PRESS_KEYS = new Set([
    "Enter",
    "Backspace",
    "Delete",
    "Tab",
    "Escape",
    "ArrowUp",
    "ArrowDown",
    "ArrowLeft",
    "ArrowRight",
    "Home",
    "End",
    "PageUp",
    "PageDown",
]);

/** 接管租约 60 秒过期, 每 20 秒续租一次. */
const LEASE_RENEW_MS = 20_000;

/** 维护浏览器会话接管租约: enabled 期间获取并续租, 结束或卸载时交还; 被他人占用时不抢占. */
function useTakeoverLease(sessionID: number, enabled: boolean, onRefused: () => void) {
    const [held, setHeld] = React.useState(false);
    const [refused, setRefused] = React.useState(false);
    const [error, setError] = React.useState<string | null>(null);
    const onRefusedRef = React.useRef(onRefused);
    onRefusedRef.current = onRefused;
    React.useEffect(() => {
        if (!enabled) return;
        let stopped = false;
        let holding = false;
        const release = () => {
            if (holding) void releaseBrowserLease(sessionID);
            holding = false;
        };
        const acquire = async () => {
            const res = await acquireBrowserLease(sessionID);
            if (stopped) {
                if (res.ok) void releaseBrowserLease(sessionID);
                return;
            }
            holding = res.ok;
            setHeld(res.ok);
            setRefused(!res.ok);
            setError(res.ok ? null : res.message);
            if (!res.ok) onRefusedRef.current();
        };
        void acquire();
        const timer = window.setInterval(acquire, LEASE_RENEW_MS);
        window.addEventListener("pagehide", release);
        return () => {
            stopped = true;
            window.clearInterval(timer);
            window.removeEventListener("pagehide", release);
            release();
            setHeld(false);
            setRefused(false);
        };
    }, [sessionID, enabled]);
    return { held, refused, error };
}

function useScreenStream(sessionID: number, enabled: boolean) {
    const [frame, setFrame] = React.useState<BrowserScreenFrame | null>(null);
    const [ended, setEnded] = React.useState<BrowserStreamEnd | null>(null);
    const [connection, setConnection] = React.useState(0);
    React.useEffect(() => {
        if (!enabled || connection < 0) return;
        setEnded(null);
        return followBrowserScreen(sessionID, setFrame, setEnded);
    }, [sessionID, enabled, connection]);
    const retry = React.useCallback(() => setConnection((n) => n + 1), []);
    return { frame, ended: enabled ? ended : null, retry };
}

/** 编排会话接管: 持租约并订阅画面流, 拒租或断流时回退单帧快照且暂停交互. */
function useTakeover(sessionID: number, s: BrowserSession | null, active: boolean, live: boolean, reload: () => void) {
    const operable = s ? browserSessionOperable(s) : false;
    const lease = useTakeoverLease(sessionID, active && operable, reload);
    const streaming = lease.held && s?.status === "active" && live;
    const stream = useScreenStream(sessionID, streaming);
    React.useEffect(() => {
        if (stream.ended === "session_inactive") reload();
    }, [stream.ended, reload]);
    const fallback = useBrowserScreen(
        active && s?.status === "active" && (lease.refused || stream.ended) ? sessionID : null,
    );
    const steps = useSteps(sessionID, lease.held);
    const [frame, setFrame] = React.useState<BrowserScreenFrame | null>(null);
    React.useEffect(() => {
        if (fallback.data) setFrame(fallback.data);
    }, [fallback.data]);
    React.useEffect(() => {
        if (stream.frame) setFrame(stream.frame);
    }, [stream.frame]);
    React.useEffect(() => {
        if (steps.frame) setFrame(steps.frame);
    }, [steps.frame]);
    return { operable, lease, stream, fallback, steps, frame };
}

function TakeoverNotice({ session: s, takeover }: { session: BrowserSession | null; takeover: Takeover }) {
    const t = useT();
    const { lease, stream } = takeover;
    let text: string | null = null;
    let retry: (() => void) | undefined;
    if (!lease.held && s?.controller === "operator" && s.lease_holder) {
        text = t("browsers.takeover.heldBy", { holder: s.lease_holder });
    } else if (!lease.held && lease.error) {
        text = lease.error;
    } else if (stream.ended && stream.ended !== "session_inactive") {
        text = t("browsers.takeover.streamEnded");
        retry = stream.retry;
    }
    if (!text) return null;
    return (
        <div
            data-browser-notice=""
            className="flex shrink-0 items-center gap-2 border-b border-border px-3 py-1.5 text-xs"
        >
            <UserRound className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate text-muted-foreground">{text}</span>
            {retry ? (
                <button
                    type="button"
                    onClick={retry}
                    className="shrink-0 text-foreground underline-offset-2 hover:underline"
                >
                    {t("browsers.takeover.reconnect")}
                </button>
            ) : null}
        </div>
    );
}

type Takeover = ReturnType<typeof useTakeover>;

/** 浏览器会话独立接管页 (/browser-sessions/<id>), 页面打开期间持有接管租约并独占控制权. */
export function BrowserSessionDetailPage({
    sessionID,
    organizations,
}: {
    sessionID: number;
    organizations: Organization[];
}) {
    const t = useT();
    const router = useRouter();
    const { data: s, loading, error, failure, reload } = useBrowserSession(sessionID);
    const [live, setLive] = React.useState(true);
    const [pendingClose, setPendingClose] = React.useState(false);
    const takeover = useTakeover(sessionID, s ?? null, true, live, reload);

    const leave = async (hibernate: boolean) => {
        const res = await (hibernate ? hibernateBrowserSession(sessionID) : closeBrowserSession(sessionID));
        if (!res.ok) return res.message;
        toast.success(t(hibernate ? "browsers.hibernatedNotice" : "browsers.closedNotice", { id: sessionID }));
        router.up("/browser-sessions");
        return undefined;
    };
    const backLabel = backPillLabel(t, "/browser-sessions", t("nav.browsers"));
    const back = (className?: string) => (
        <BackButton
            data-browser-back=""
            label={backLabel}
            onClick={() => router.up("/browser-sessions")}
            className={cn(chromeSurface, className)}
        />
    );

    return (
        <FrameMotion name="browser">
            <div
                data-browser-detail={sessionID}
                className="group/console app-bg relative flex h-dvh w-full flex-col overflow-clip [--rail-width:0px] [--sidebar-width:0px] [--right-width:320px]"
            >
                <WindowTitlebar leading={back()} />
                <div className="flex min-h-0 flex-1">
                    <RightRegion notices={null}>
                        {!s && !loading ? (
                            <div data-main-surface className={`flex min-h-0 min-w-0 flex-1 ${mainSurface}`}>
                                <DetailUnavailable
                                    failure={failure}
                                    error={error}
                                    onRetry={reload}
                                    noun={t("browsers.noun")}
                                    id={sessionID}
                                    list={{ href: "/browser-sessions", label: t("browsers.title"), icon: Globe }}
                                />
                            </div>
                        ) : (
                            <BrowserViewer
                                takeover={takeover}
                                live={live}
                                onLive={() => setLive((v) => !v)}
                                ended={s ? !takeover.operable : false}
                                back={back("md:hidden")}
                                notice={<TakeoverNotice session={s ?? null} takeover={takeover} />}
                                info={
                                    s ? (
                                        <SessionInfo
                                            session={s}
                                            organizations={organizations}
                                            cookies={takeover.frame?.cookie_names}
                                        />
                                    ) : null
                                }
                                menu={
                                    takeover.lease.held ? (
                                        <HeaderMenu
                                            items={[
                                                {
                                                    icon: Moon,
                                                    label: t("browsers.action.hibernate"),
                                                    onSelect: () =>
                                                        void leave(true).then((msg) => msg && toast.error(msg)),
                                                },
                                                {
                                                    icon: Trash2,
                                                    label: t("browsers.action.close"),
                                                    danger: true,
                                                    onSelect: () => setPendingClose(true),
                                                },
                                            ]}
                                        />
                                    ) : null
                                }
                                error={
                                    takeover.fallback.error && !takeover.frame ? (
                                        <InlineError
                                            message={takeover.fallback.error}
                                            onRetry={takeover.fallback.reload}
                                        />
                                    ) : null
                                }
                            />
                        )}
                    </RightRegion>
                </div>
                <ConfirmDialog
                    open={pendingClose}
                    onOpenChange={setPendingClose}
                    title={t("browsers.close.title")}
                    confirmText={t("browsers.action.close")}
                    onConfirm={() => leave(false)}
                >
                    {t("browsers.close.desc", { id: sessionID })}
                </ConfirmDialog>
            </div>
        </FrameMotion>
    );
}

function SessionInfo({
    session: s,
    organizations,
    cookies = s.cookie_names,
}: {
    session: BrowserSession;
    organizations: Organization[];
    cookies?: string[];
}) {
    const t = useT();
    const now = useNow();
    const organization = organizations.find((o) => o.id === s.organization_id);
    return (
        <Popover>
            <PopoverTrigger asChild>
                <button
                    type="button"
                    data-browser-info=""
                    aria-label={t("browsers.takeover.info")}
                    title={t("browsers.takeover.info")}
                    className="grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:text-foreground focus-ring"
                >
                    <Globe className="size-3.5" />
                </button>
            </PopoverTrigger>
            <PopoverContent align="start" className="w-80">
                <dl data-browser-facts="" className="flex flex-col gap-2 text-xs text-muted-foreground">
                    <p className="truncate text-sm font-medium text-foreground">{s.name || `#${s.id}`}</p>
                    <Fact label={t("browsers.col.status")}>
                        <BrowserSessionStatus session={s} />
                    </Fact>
                    <Fact label={t("browsers.facts.controller")}>
                        {s.controller === "operator" && s.lease_holder
                            ? s.lease_holder
                            : t("browsers.facts.controllerSession")}
                    </Fact>
                    <Fact label={t("browsers.col.organization")}>
                        <FactLink href={organizationHref(s.organization_id)}>
                            {organization?.name ?? `#${s.organization_id}`}
                        </FactLink>
                    </Fact>
                    <Fact label={t("browsers.open.origin")}>
                        <span className="font-mono">{shortURL(s.origin)}</span>
                    </Fact>
                    <Fact label={t("browsers.col.active")} title={formatTimeTZ(s.last_active_at)}>
                        {formatRelative(t, s.last_active_at, now)}
                    </Fact>
                    <Fact label={t("browsers.col.cookies")}>
                        {cookies.length > 0
                            ? t("browsers.cookies.count", { count: cookies.length })
                            : t("browsers.cookies.none")}
                    </Fact>
                    {cookies.length > 0 ? (
                        <p className="font-mono break-all text-foreground">{cookies.join(", ")}</p>
                    ) : null}
                </dl>
            </PopoverContent>
        </Popover>
    );
}

/** 串行发送接管交互队列, 合并排队中的连续移动, 滚轮与文本输入; 单步失败时清空队列. */
function useSteps(sessionID: number, enabled: boolean) {
    const queue = React.useRef<BrowserTakeoverInput[]>([]);
    const running = React.useRef(false);
    const tab = React.useRef("");
    const [pending, setPending] = React.useState(false);
    const [frame, setFrame] = React.useState<BrowserScreenFrame | null>(null);
    const [latency, setLatency] = React.useState<number | null>(null);

    const pump = React.useCallback(async () => {
        if (running.current) return;
        running.current = true;
        setPending(true);
        while (queue.current.length > 0) {
            const step = queue.current.shift() as BrowserTakeoverInput;
            const started = performance.now();
            const res = await sendBrowserInput(sessionID, { tab_id: tab.current || undefined, quality: 75, ...step });
            if (!res.ok) {
                queue.current = [];
                toast.error(res.message);
                break;
            }
            setLatency(Math.round(performance.now() - started));
            if (res.data) {
                tab.current = res.data.tab_id;
                setFrame(res.data);
            }
        }
        running.current = false;
        setPending(false);
    }, [sessionID]);

    const send = React.useCallback(
        (step: BrowserTakeoverInput) => {
            if (!enabled) return;
            const q = queue.current;
            const last = q[q.length - 1];
            if (last?.kind === "move" && step.kind === "move") q[q.length - 1] = step;
            else if (last?.kind === "wheel" && step.kind === "wheel")
                q[q.length - 1] = { ...step, dx: (last.dx ?? 0) + (step.dx ?? 0), dy: (last.dy ?? 0) + (step.dy ?? 0) };
            else if (last?.kind === "type" && step.kind === "type")
                q[q.length - 1] = { ...last, text: `${last.text ?? ""}${step.text ?? ""}` };
            else q.push(step);
            void pump();
        },
        [pump, enabled],
    );

    return { send, enabled, pending, frame, latency, tab };
}

/** 嵌入工作空间标签页的浏览器会话接管视图; 仅在标签激活期间持有租约与画面流. */
export function EmbeddedBrowserSession({
    sessionID,
    active,
    organizations,
    onTitle,
    onClosed,
}: {
    sessionID: number;
    active: boolean;
    organizations: Organization[];
    onTitle?: (title: string) => void;
    onClosed?: () => void;
}) {
    const t = useT();
    const router = useRouter();
    const { data: s, loading, error, failure, reload } = useBrowserSession(sessionID);
    const [live, setLive] = React.useState(true);
    const [pendingClose, setPendingClose] = React.useState(false);
    const takeover = useTakeover(sessionID, s ?? null, active, live, reload);
    const frame = takeover.frame;

    React.useEffect(() => {
        if (!s || !onTitle) return;
        const label = s.name?.trim() || frame?.title?.trim() || shortURL(frame?.url || s.current_url || s.origin);
        if (label) onTitle(label);
    }, [s, frame?.title, frame?.url, onTitle]);

    const leave = async (hibernate: boolean) => {
        const res = await (hibernate ? hibernateBrowserSession(sessionID) : closeBrowserSession(sessionID));
        if (!res.ok) return res.message;
        toast.success(t(hibernate ? "browsers.hibernatedNotice" : "browsers.closedNotice", { id: sessionID }));
        reload();
        if (!hibernate) onClosed?.();
        return undefined;
    };

    if (!s && !loading) {
        return (
            <div className="flex min-h-0 min-w-0 flex-1 bg-background">
                <DetailUnavailable
                    failure={failure}
                    error={error}
                    onRetry={reload}
                    noun={t("browsers.noun")}
                    id={sessionID}
                    list={{ href: "/browser-sessions", label: t("browsers.title"), icon: Globe }}
                />
            </div>
        );
    }

    return (
        <div data-browser-embedded={sessionID} className="flex min-h-0 min-w-0 flex-1 flex-col bg-background">
            <BrowserViewer
                embedded
                takeover={takeover}
                live={live}
                onLive={() => setLive((v) => !v)}
                ended={s ? !takeover.operable : false}
                back={null}
                notice={<TakeoverNotice session={s ?? null} takeover={takeover} />}
                info={
                    s ? <SessionInfo session={s} organizations={organizations} cookies={frame?.cookie_names} /> : null
                }
                menu={
                    <HeaderMenu
                        items={[
                            {
                                icon: ExternalLink,
                                label: t("browsers.panel.openFull"),
                                onSelect: () => router.push(browserSessionHref(sessionID)),
                            },
                            ...(takeover.lease.held
                                ? [
                                      {
                                          icon: Moon,
                                          label: t("browsers.action.hibernate"),
                                          onSelect: () => void leave(true).then((msg) => msg && toast.error(msg)),
                                      },
                                      {
                                          icon: Trash2,
                                          label: t("browsers.action.close"),
                                          danger: true,
                                          onSelect: () => setPendingClose(true),
                                      },
                                  ]
                                : []),
                        ]}
                    />
                }
                error={
                    takeover.fallback.error && !frame ? (
                        <InlineError message={takeover.fallback.error} onRetry={takeover.fallback.reload} />
                    ) : null
                }
            />
            <ConfirmDialog
                open={pendingClose}
                onOpenChange={setPendingClose}
                title={t("browsers.close.title")}
                confirmText={t("browsers.action.close")}
                onConfirm={() => leave(false)}
            >
                {t("browsers.close.desc", { id: sessionID })}
            </ConfirmDialog>
        </div>
    );
}

function BrowserViewer({
    embedded = false,
    takeover,
    live,
    onLive,
    ended,
    back,
    notice,
    info,
    menu,
    error,
}: {
    embedded?: boolean;
    takeover: Takeover;
    live: boolean;
    onLive: () => void;
    ended: boolean;
    back: React.ReactNode;
    notice: React.ReactNode;
    info: React.ReactNode;
    menu: React.ReactNode;
    error: React.ReactNode;
}) {
    const t = useT();
    const { frame, steps } = takeover;
    const { send, tab } = steps;
    const readOnly = ended || !steps.enabled;
    React.useEffect(() => {
        if (frame?.tab_id) tab.current = frame.tab_id;
    }, [frame?.tab_id, tab]);
    const tabs = ended ? [] : (frame?.tabs ?? []);
    const [address, setAddress] = React.useState<string | null>(null);
    const paper = React.useRef<HTMLElement>(null);
    useTitlebarTabsAnchor(paper, !embedded);
    const tool =
        "grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-fill hover:text-foreground focus-ring disabled:pointer-events-none disabled:opacity-40";

    const tabListNode = (
        <div role="tablist" aria-label={t("browsers.takeover.tabs")} className="flex min-w-0 items-center gap-0.5">
            {tabs.map((tb) => {
                const on = tb.tab_id === frame?.tab_id;
                const label = on && frame?.title ? frame.title : shortURL(tb.url) || t("browsers.takeover.blank");
                return (
                    <div key={tb.tab_id} data-browser-tab={tb.tab_id} className="contents">
                        <WindowTab
                            label={label}
                            hint={tb.url}
                            lead={<Globe className="size-4" />}
                            active={on}
                            onSelect={() => !on && send({ kind: "tab_switch", target_tab_id: tb.tab_id })}
                            onClose={
                                tabs.length > 1 && !readOnly
                                    ? () => send({ kind: "tab_close", target_tab_id: tb.tab_id })
                                    : undefined
                            }
                        />
                    </div>
                );
            })}
        </div>
    );

    return (
        <main
            ref={paper}
            data-main-surface={embedded ? undefined : ""}
            data-browser-viewer=""
            className={cn("relative flex min-h-0 min-w-0 flex-1 flex-col", embedded ? "bg-background" : mainSurface)}
        >
            {embedded ? (
                ended ? null : (
                    <div className="flex h-10 min-w-0 shrink-0 items-center gap-0.5 overflow-x-auto border-b border-border bg-muted/20 px-2">
                        {tabListNode}
                        {readOnly ? null : <NewWindowTabButton onClick={() => send({ kind: "tab_new" })} />}
                    </div>
                )
            ) : (
                <div className="flex min-w-0 shrink-0 items-center gap-1 px-2 pt-2 md:contents">
                    {back}
                    <TitlebarTabs>{tabListNode}</TitlebarTabs>
                    {readOnly ? null : (
                        <TitlebarNewTab>
                            <NewWindowTabButton onClick={() => send({ kind: "tab_new" })} />
                        </TitlebarNewTab>
                    )}
                </div>
            )}

            <div data-browser-toolbar="" className="flex h-11 shrink-0 items-center gap-1 border-b border-border px-3">
                {(
                    [
                        ["back", ChevronLeft, "browsers.takeover.back"],
                        ["forward", ChevronRight, "browsers.takeover.forward"],
                        ["reload", RotateCw, "browsers.takeover.reload"],
                    ] as const
                ).map(([kind, Icon, label]) => (
                    <button
                        key={kind}
                        type="button"
                        aria-label={t(label)}
                        title={t(label)}
                        disabled={readOnly}
                        onClick={() => send({ kind })}
                        className={tool}
                    >
                        <Icon className="size-4" />
                    </button>
                ))}
                <div className="mx-1 flex h-8 min-w-0 flex-1 items-center rounded-lg bg-fill focus-within:bg-background focus-within:ring-1 focus-within:ring-input">
                    {info}
                    <form
                        className="min-w-0 flex-1"
                        onSubmit={(e) => {
                            e.preventDefault();
                            const url = (address ?? "").trim();
                            if (url) send({ kind: "navigate", url });
                            setAddress(null);
                            (document.activeElement as HTMLElement | null)?.blur();
                        }}
                    >
                        <input
                            data-browser-address=""
                            aria-label={t("browsers.takeover.address")}
                            value={address ?? frame?.url ?? ""}
                            readOnly={readOnly}
                            onFocus={(e) => {
                                setAddress(frame?.url ?? "");
                                e.currentTarget.select();
                            }}
                            onBlur={() => setAddress(null)}
                            onChange={(e) => setAddress(e.target.value)}
                            onKeyDown={(e) => e.key === "Escape" && e.currentTarget.blur()}
                            spellCheck={false}
                            className="h-8 w-full bg-transparent pr-3 font-mono text-xs text-foreground outline-none"
                        />
                    </form>
                </div>
                {ended || !steps.enabled ? null : (
                    <button
                        type="button"
                        data-browser-live={live ? "on" : "off"}
                        aria-pressed={live}
                        onClick={onLive}
                        className="flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-xs text-muted-foreground hover:bg-fill hover:text-foreground focus-ring"
                    >
                        {steps.pending ? (
                            <Loader2 className="size-3 animate-spin" />
                        ) : live ? (
                            <span aria-hidden className="size-1.5 rounded-full bg-live" />
                        ) : (
                            <Pause className="size-3" />
                        )}
                        {live ? t("browsers.takeover.live") : t("browsers.takeover.paused")}
                        {steps.latency !== null ? (
                            <span className="tabular-nums text-subtle-foreground">{steps.latency}ms</span>
                        ) : null}
                    </button>
                )}
                {menu}
            </div>
            {notice}

            {ended ? (
                <p className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
                    {t("browsers.takeover.ended")}
                </p>
            ) : error ? (
                <div className="flex flex-1 items-center justify-center p-6">{error}</div>
            ) : (
                <BrowserStage frame={frame} send={send} readOnly={readOnly} />
            )}
        </main>
    );
}

/** 浏览器实时画布: 将视口坐标换算回页面坐标并捕获键鼠, 滚轮与隐藏 textarea 文本输入. */
function BrowserStage({
    frame,
    send,
    readOnly,
}: {
    frame: BrowserScreenFrame | null;
    send: (step: BrowserTakeoverInput) => void;
    readOnly: boolean;
}) {
    const t = useT();
    const img = React.useRef<HTMLImageElement>(null);
    const keys = React.useRef<HTMLTextAreaElement>(null);
    const [typing, setTyping] = React.useState(false);
    const size = React.useRef({ width: 1280, height: 800 });
    if (frame) size.current = { width: frame.width, height: frame.height };

    const point = React.useCallback((clientX: number, clientY: number) => {
        const box = img.current?.getBoundingClientRect();
        if (!box || box.width <= 0 || box.height <= 0) return null;
        const fx = Math.min(1, Math.max(0, (clientX - box.left) / box.width));
        const fy = Math.min(1, Math.max(0, (clientY - box.top) / box.height));
        return { x: Math.round(fx * size.current.width), y: Math.round(fy * size.current.height) };
    }, []);
    const buttonOf = (b: number) => (b === 2 ? "right" : b === 1 ? "middle" : "left") as "left" | "right" | "middle";

    // 非被动 wheel 监听以阻止控制台滚动
    const screenRef = React.useCallback(
        (el: HTMLImageElement | null) => {
            img.current = el;
            if (!el) return;
            const wheel = (e: WheelEvent) => {
                e.preventDefault();
                const p = point(e.clientX, e.clientY);
                if (p) send({ kind: "wheel", ...p, dx: Math.round(e.deltaX), dy: Math.round(e.deltaY) });
            };
            el.addEventListener("wheel", wheel, { passive: false });
            return () => el.removeEventListener("wheel", wheel);
        },
        [point, send],
    );

    // 鼠标停顿 120ms 发送悬停移动事件
    const hover = React.useRef<number | undefined>(undefined);
    // 拖拽中卸载时摘除挂在 window 上的拖拽监听
    const dragEnd = React.useRef<(() => void) | null>(null);
    React.useEffect(
        () => () => {
            window.clearTimeout(hover.current);
            dragEnd.current?.();
        },
        [],
    );

    const onMouseDown = (e: React.MouseEvent) => {
        e.preventDefault();
        if (readOnly) return;
        keys.current?.focus();
        const p = point(e.clientX, e.clientY);
        if (!p) return;
        const button = buttonOf(e.button);
        send({ kind: "down", ...p, button, double: e.detail === 2 });
        const move = (ev: MouseEvent) => {
            const q = point(ev.clientX, ev.clientY);
            if (q) send({ kind: "move", ...q });
        };
        const detach = () => {
            window.removeEventListener("mousemove", move);
            window.removeEventListener("mouseup", up);
            dragEnd.current = null;
        };
        const up = (ev: MouseEvent) => {
            detach();
            const q = point(ev.clientX, ev.clientY) ?? p;
            send({ kind: "up", ...q, button, double: ev.detail === 2 });
        };
        dragEnd.current?.();
        dragEnd.current = detach;
        window.addEventListener("mousemove", move);
        window.addEventListener("mouseup", up);
    };

    return (
        <div
            data-browser-stage=""
            className={cn(
                "relative flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-muted/40 p-3 transition-shadow",
                typing && "ring-2 ring-ring ring-inset",
            )}
        >
            {frame?.data_base64 ? (
                <img
                    ref={screenRef}
                    data-browser-screen=""
                    src={`data:${frame.mime_type || "image/jpeg"};base64,${frame.data_base64}`}
                    alt={frame.title || frame.url}
                    draggable={false}
                    onMouseDown={onMouseDown}
                    onMouseMove={(e) => {
                        if (e.buttons || readOnly) return;
                        window.clearTimeout(hover.current);
                        const p = point(e.clientX, e.clientY);
                        hover.current = window.setTimeout(() => p && send({ kind: "move", ...p }), 120);
                    }}
                    onMouseLeave={() => window.clearTimeout(hover.current)}
                    onContextMenu={(e) => e.preventDefault()}
                    className="block max-h-full max-w-full cursor-default rounded-sm bg-background shadow-sm select-none"
                />
            ) : (
                <span className="flex items-center gap-2 text-xs text-muted-foreground">
                    <Loader2 className="size-3.5 animate-spin" />
                    {t("browsers.takeover.connecting")}
                </span>
            )}
            {typing ? (
                <span className="pointer-events-none absolute top-2 right-3 rounded-md bg-background/90 px-2 py-0.5 text-2xs text-muted-foreground shadow-xs">
                    {t("browsers.takeover.keyboard")}
                </span>
            ) : null}
            <textarea
                ref={keys}
                data-browser-keys=""
                aria-label={t("browsers.takeover.keyboard")}
                tabIndex={-1}
                onFocus={() => setTyping(true)}
                onBlur={() => setTyping(false)}
                onKeyDown={(e) => {
                    if (e.nativeEvent.isComposing || e.key === "Process") return;
                    const combo = e.ctrlKey || e.metaKey || e.altKey;
                    // 粘贴交由 onPaste 读取剪贴板文本
                    if (combo && e.key.toLowerCase() === "v") return;
                    if (combo || PRESS_KEYS.has(e.key) || /^F\d{1,2}$/.test(e.key)) {
                        e.preventDefault();
                        send({ kind: "key", key: keyCombo(e) });
                    }
                }}
                onInput={(e) => {
                    if ((e.nativeEvent as InputEvent).isComposing) return;
                    const text = e.currentTarget.value;
                    e.currentTarget.value = "";
                    if (text) send({ kind: "type", text });
                }}
                onCompositionEnd={(e) => {
                    const text = e.data;
                    e.currentTarget.value = "";
                    if (text) send({ kind: "type", text });
                }}
                onPaste={(e) => {
                    e.preventDefault();
                    const text = e.clipboardData.getData("text/plain");
                    if (text) send({ kind: "type", text });
                }}
                className="pointer-events-none absolute bottom-0 left-0 size-px resize-none opacity-0"
            />
        </div>
    );
}
