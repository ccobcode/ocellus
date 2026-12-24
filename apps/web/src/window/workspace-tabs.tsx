import { Maximize2, Minimize2, X } from "lucide-react";
import * as React from "react";
import { Button, ContextMenuItem, ContextMenuSeparator, Tip, useCopied } from "@ocellus/design";
import { useT } from "@/i18n";
import { KeyHint, useShortcut } from "@/keyboard";
import { cn } from "@ocellus/design";
import { recallFor, rememberFor } from "@/window/lib/local-memory";
import { PageTitle } from "@/window/page-title";
import {
    hrefOfTab,
    keyOfTab,
    type OpenInWorkspace,
    tabKind,
    tabMenuGroups,
    tabOfHref,
    type WorkspaceTab,
} from "@/window/tab-host";
import { NewWindowTabButton } from "@/window/window-tab";
import { type TabItem, WorkspaceTabItems } from "@/window/workspace-tab-items";

export interface WorkspaceTabs {
    tabs: WorkspaceTab[];
    /** 侧栏正在展示的标签；侧栏收起时为空。 */
    activeKey: string | null;
    active: WorkspaceTab | null;
    open: OpenInWorkspace;
    close: (which: (tab: WorkspaceTab) => boolean) => void;
    /** 开合侧栏：再打开时回到上次的标签，一个标签也没有时开新标签。 */
    toggle: () => void;
    full: boolean;
    pane: React.ReactNode;
}

interface RememberedTabs {
    tabs: WorkspaceTab[];
    last: string | null;
}

function restoreTabs(workspaceID: number): RememberedTabs {
    const saved = recallFor("content-tabs", workspaceID) as Partial<RememberedTabs> | undefined;
    const tabs = (Array.isArray(saved?.tabs) ? saved.tabs : []).filter(
        (tab): tab is WorkspaceTab =>
            Boolean(tab) &&
            typeof (tab as { kind?: unknown }).kind === "string" &&
            tabKind(tab as WorkspaceTab) !== undefined,
    );
    return { tabs, last: typeof saved?.last === "string" ? saved.last : null };
}

/**
 * 会话侧栏的标签：打开哪一个由地址的 ?side= 决定（side 传入，onSide 写回），故后退即收起，链接可直接分享；
 * 标签清单按工作空间存于本机。看过的标签在侧栏收起后仍挂载，未保存的改动不丢。
 */
export function useWorkspaceTabs(
    workspaceID: number,
    {
        dir,
        blank,
        side,
        onSide,
    }: {
        dir: { path: string; home?: string };
        blank: () => WorkspaceTab;
        side: string | null;
        onSide: (key: string | null, history: "push" | "replace") => void;
    },
): WorkspaceTabs {
    const t = useT();
    const { copy } = useCopied();
    const [restored] = React.useState(() => restoreTabs(workspaceID));
    // 有页面地址的标签以地址作参数值，链接换一台机器也能还原；其余以标签键作值
    const sideOf = React.useCallback(
        (tab: WorkspaceTab) => hrefOfTab(tab, workspaceID) ?? keyOfTab(tab),
        [workspaceID],
    );
    const [tabs, setTabs] = React.useState<WorkspaceTab[]>(restored.tabs);
    const [dirty, setDirtyMap] = React.useState<Record<string, boolean>>({});
    const [full, setFull] = React.useState(false);
    const last = React.useRef(restored.last);
    if (side) last.current = side;

    const active = (side && tabs.find((tab) => sideOf(tab) === side)) || null;
    const activeKey = active ? keyOfTab(active) : null;
    const latest = React.useRef({ tabs, onSide, side });
    latest.current = { tabs, onSide, side };

    // biome-ignore lint/correctness/useExhaustiveDependencies: side 变化时记下最近看的标签
    React.useEffect(() => {
        rememberFor("content-tabs", workspaceID, {
            tabs,
            last: last.current,
        } satisfies RememberedTabs);
    }, [workspaceID, tabs, side]);

    const { path, home } = dir;
    const normalize = React.useCallback(
        (tab: WorkspaceTab): WorkspaceTab =>
            (tabKind(tab)?.normalize?.(tab as never, { path, home }) as WorkspaceTab | undefined) ?? tab,
        [path, home],
    );
    const put = React.useCallback((tab: WorkspaceTab) => {
        const key = keyOfTab(tab);
        setTabs((prev) => {
            const i = prev.findIndex((x) => keyOfTab(x) === key);
            if (i === -1) return [...prev, tab];
            const next = prev.slice();
            next[i] = tab;
            return next;
        });
    }, []);
    // 地址指向的标签不在清单里（他人分享的链接，后退到已关闭或已换内容的标签）时按地址还原，还原不出的去掉该参数
    React.useEffect(() => {
        if (!side || latest.current.tabs.some((tab) => sideOf(tab) === side)) return;
        const tab = tabOfHref(side);
        if (tab) put(normalize(tab));
        else latest.current.onSide(null, "replace");
    }, [side, sideOf, normalize, put]);
    const open = React.useCallback(
        (asked: WorkspaceTab) => {
            const tab = normalize(asked);
            put(tab);
            const at = sideOf(tab);
            if (latest.current.side !== at) latest.current.onSide(at, "push");
        },
        [normalize, put, sideOf],
    );
    const retitle = React.useCallback((key: string, title: string) => {
        if (!title) return;
        setTabs((prev) => {
            const i = prev.findIndex((x) => keyOfTab(x) === key);
            const tab = prev[i];
            if (!tab || !("title" in tab) || tab.title === title) return prev;
            const next = prev.slice();
            next[i] = { ...tab, title } as WorkspaceTab;
            return next;
        });
    }, []);
    const setDirty = React.useCallback((key: string, value: boolean) => {
        setDirtyMap((prev) => (Boolean(prev[key]) === value ? prev : { ...prev, [key]: value }));
    }, []);
    const replace = (key: string, asked: WorkspaceTab) => {
        const tab = normalize(asked);
        const nextKey = keyOfTab(tab);
        const shown = tabs.find((x) => keyOfTab(x) === key);
        setTabs((prev) => {
            const at = prev.findIndex((x) => keyOfTab(x) === key);
            if (at === -1) return prev;
            if (nextKey !== key && prev.some((x) => keyOfTab(x) === nextKey)) return prev.filter((_, i) => i !== at);
            const next = prev.slice();
            next[at] = tab;
            return next;
        });
        if (shown && side === sideOf(shown)) onSide(sideOf(tab), "replace");
    };
    const closeTabs = (drop: ReadonlySet<string>) => {
        const keys = tabs.map(keyOfTab);
        // 与地址同在一次过渡里生效，避免侧栏先空一帧再换成相邻标签
        React.startTransition(() => {
            setTabs(tabs.filter((x) => !drop.has(keyOfTab(x))));
            setDirtyMap((prev) => Object.fromEntries(Object.entries(prev).filter(([key]) => !drop.has(key))));
        });
        if (!activeKey || !drop.has(activeKey)) return;
        const at = keys.indexOf(activeKey);
        const next =
            tabs.slice(at + 1).find((x) => !drop.has(keyOfTab(x))) ??
            tabs.slice(0, at).findLast((x) => !drop.has(keyOfTab(x)));
        last.current = next ? sideOf(next) : null;
        onSide(last.current, "replace");
    };
    const closeTab = (key: string) => closeTabs(new Set([key]));
    const onMove = (key: string, target: string, after: boolean) =>
        setTabs((prev) => {
            const tab = prev.find((x) => keyOfTab(x) === key);
            if (!tab) return prev;
            const rest = prev.filter((x) => keyOfTab(x) !== key);
            const at = rest.findIndex((x) => keyOfTab(x) === target);
            if (at < 0) return prev;
            rest.splice(after ? at + 1 : at, 0, tab);
            return rest;
        });
    // 保持 close 引用稳定供外部句柄调用
    const closeRef = React.useRef<(which: (tab: WorkspaceTab) => boolean) => void>(() => {});
    closeRef.current = (which) => {
        const drop = tabs.filter(which).map(keyOfTab);
        if (drop.length) closeTabs(new Set(drop));
    };
    const close = React.useCallback((which: (tab: WorkspaceTab) => boolean) => closeRef.current(which), []);
    const toggle = () => {
        if (side) onSide(null, "replace");
        else if (tabs.length === 0) open(blank());
        else onSide(sideOf(tabs.find((x) => sideOf(x) === last.current) ?? tabs[tabs.length - 1]), "push");
    };
    useShortcut("pane.toggle", toggle);

    const keys = tabs.map(keyOfTab);
    const labels = new Map(tabs.map((tab) => [keyOfTab(tab), tabKind(tab)?.title(tab as never, t) ?? ""] as const));
    const item = (label: string, onSelect: () => void, disabled = false) => (
        <ContextMenuItem key={label} disabled={disabled} onSelect={onSelect}>
            {label}
        </ContextMenuItem>
    );
    const items = tabs.flatMap((tab): TabItem[] => {
        const kind = tabKind(tab);
        if (!kind) return [];
        const key = keyOfTab(tab);
        const label = labels.get(key) ?? "";
        const same = [...labels.values()].filter((l) => l === label).length > 1;
        const detail = same ? kind.detail?.(tab as never, label) : "";
        const others = keys.filter((k) => k !== key);
        const right = keys.slice(keys.indexOf(key) + 1);
        const href = hrefOfTab(tab, workspaceID);
        const groups = tabMenuGroups(tab, { workspaceID, dir, t, copy });
        return [
            {
                key,
                label: `${label}${detail ? ` (${detail})` : ""}`,
                hint: kind.hint?.(tab as never) ?? label,
                lead: kind.icon(tab as never, label),
                active: activeKey === key,
                dirty: Boolean(dirty[key]),
                shared: Boolean(kind.shared?.(tab as never)),
                onSelect: () => (activeKey === key ? undefined : onSide(sideOf(tab), "replace")),
                onClose: () => closeTab(key),
                menu: (
                    <>
                        {item(t("tabs.menu.close"), () => closeTab(key))}
                        {item(t("tabs.menu.closeOthers"), () => closeTabs(new Set(others)), others.length === 0)}
                        {item(t("tabs.menu.closeRight"), () => closeTabs(new Set(right)), right.length === 0)}
                        {item(t("tabs.menu.closeAll"), () => closeTabs(new Set(keys)))}
                        {href ? (
                            <>
                                <ContextMenuSeparator />
                                {item(t("tabs.menu.newWindow"), () => void window.open(href, "_blank", "noopener"))}
                                {item(
                                    t("common.copyLink"),
                                    () => void copy(new URL(href, window.location.origin).href),
                                )}
                            </>
                        ) : null}
                        {groups.map((group, i) => (
                            // biome-ignore lint/suspicious/noArrayIndexKey: 登记的组按 order 排，次序即身份
                            <React.Fragment key={i}>
                                <ContextMenuSeparator />
                                {group.map((g) => item(g.label, g.onSelect, g.disabled))}
                            </React.Fragment>
                        ))}
                    </>
                ),
            },
        ];
    });

    const seen = React.useRef(new Set<string>());
    if (activeKey) seen.current.add(activeKey);
    const Resize = full ? Minimize2 : Maximize2;
    const control = "text-subtle-foreground hover:text-foreground";
    const pane = (
        <>
            <div className="flex h-11 shrink-0 items-center gap-0.5 border-b border-border-subtle px-2">
                <div
                    role="tablist"
                    aria-label={t("window.paneTabs")}
                    className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
                >
                    <WorkspaceTabItems items={items} onMove={onMove} />
                    <NewWindowTabButton onClick={() => open(blank())} />
                </div>
                <Tip label={t(full ? "pane.restore" : "pane.expand")}>
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t(full ? "pane.restore" : "pane.expand")}
                        aria-pressed={full}
                        onClick={() => setFull(!full)}
                        className={cn(control, "@max-[40rem]/split:hidden")}
                    >
                        <Resize aria-hidden className="size-3.5" />
                    </Button>
                </Tip>
                <Tip
                    label={
                        <>
                            {t("pane.close")} <KeyHint id="pane.toggle" />
                        </>
                    }
                >
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t("pane.close")}
                        onClick={() => onSide(null, "replace")}
                        className={control}
                    >
                        <X aria-hidden className="size-4" />
                    </Button>
                </Tip>
            </div>
            {tabs.map((tab) => {
                const key = keyOfTab(tab);
                if (!seen.current.has(key)) return null;
                const visible = key === activeKey;
                return (
                    <div
                        key={key}
                        role="tabpanel"
                        data-area="editor"
                        hidden={!visible}
                        className={cn(
                            "flex min-h-0 flex-1 flex-col overflow-x-hidden overflow-y-auto [--page-h:100%] [--topbar:0px]",
                            !visible && "hidden",
                        )}
                    >
                        <TabTitle tab={key} retitle={retitle}>
                            {tabKind(tab)?.render(tab as never, {
                                workspaceID,
                                key,
                                active: visible,
                                retitle: (title) => retitle(key, title),
                                replace: (next) => replace(key, next),
                                close: () => closeTab(key),
                                setDirty: (value) => setDirty(key, value),
                            })}
                        </TabTitle>
                    </div>
                );
            })}
        </>
    );
    return { tabs, activeKey, active, open, close, toggle, full, pane };
}

/** 标签内页面回报的标题即标签名。 */
function TabTitle({
    tab,
    retitle,
    children,
}: {
    tab: string;
    retitle: (key: string, title: string) => void;
    children: React.ReactNode;
}) {
    const set = React.useCallback((title: string) => retitle(tab, title), [tab, retitle]);
    return <PageTitle.Provider value={set}>{children}</PageTitle.Provider>;
}
