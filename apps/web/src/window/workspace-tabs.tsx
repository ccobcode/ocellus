import * as React from "react";
import { ContextMenuItem, ContextMenuSeparator, useCopied } from "@ocellus/design";
import { useT } from "@/i18n";
import { useShortcut } from "@/keyboard";
import { cn } from "@ocellus/design";
import { recallFor, rememberFor } from "@/window/lib/local-memory";
import { forgetTabs, hasWantedTab, notePlace, onWantedTab, takeWantedTab } from "@/window/lib/places";
import { keyOfTab, type OpenInWorkspace, tabKind, tabMenuGroups, type WorkspaceTab } from "@/window/tab-host";
import { TitlebarNewTab, TitlebarTabs } from "@/window/titlebar-status";
import { wantsOwnTab } from "@/window/own-tab";
import { NewWindowTabButton } from "@/window/window-tab";
import { TAB_DRAG, type TabItem, WorkspaceTabItems } from "@/window/workspace-tab-items";

export interface WorkspaceTabs {
    tabs: WorkspaceTab[];
    activeKey: string | null;
    active: WorkspaceTab | null;
    open: OpenInWorkspace;
    close: (which: (tab: WorkspaceTab) => boolean) => void;
    strip: React.ReactNode;
    panes: React.ReactNode;
    main: React.ReactNode;
    /** 主体当前展示独立内容标签 (隐藏工作空间主视图). */
    mainActive: boolean;
    dropZone: React.HTMLAttributes<HTMLElement>;
    dropHint: React.ReactNode;
}

export interface WorkspaceViews {
    location: string;
    focusSeq?: number;
    describe: (location: string) => { title: string; icon: React.ReactNode };
}

const VIEW = "view";

interface RememberedTabs {
    tabs: WorkspaceTab[];
    own: number[];
    main: number | null;
    side: number | null;
    hidden: boolean;
}

function restoreTabs(workspaceID: number) {
    const saved = recallFor("content-tabs", workspaceID) as Partial<RememberedTabs> | undefined;
    const tabs = (Array.isArray(saved?.tabs) ? saved.tabs : []).filter(
        (tab): tab is WorkspaceTab => Boolean(tab) && typeof (tab as { kind?: unknown }).kind === "string",
    );
    const keyAt = (i: unknown) => (typeof i === "number" && tabs[i] ? keyOfTab(tabs[i]) : null);
    return {
        tabs,
        own: new Set((Array.isArray(saved?.own) ? saved.own : []).flatMap((i) => keyAt(i) ?? [])),
        main: keyAt(saved?.main),
        side: keyAt(saved?.side),
        hidden: saved?.hidden === true,
    };
}

/**
 * 工作空间内容标签管理: 维护独立标签 (主区) 与副栏标签 (分栏), 经 local-memory 按工作空间持久化.
 * 支持 pane.toggle (⌘\) 收展副栏, 拖拽分组及历史标签恢复.
 */
export function useWorkspaceTabs(
    workspaceID: number,
    { dir, blank, views }: { dir: { path: string; home?: string }; blank: () => WorkspaceTab; views: WorkspaceViews },
): WorkspaceTabs {
    const t = useT();
    const { copy } = useCopied();
    const [restored] = React.useState(() => restoreTabs(workspaceID));
    const [tabs, setTabs] = React.useState<WorkspaceTab[]>(restored.tabs);
    const [own, setOwn] = React.useState<ReadonlySet<string>>(restored.own);
    const [activeSide, setActiveSide] = React.useState<string | null>(restored.side);
    const [activeMain, setActiveMain] = React.useState<string | null>(restored.main);
    const [dirty, setDirtyMap] = React.useState<Record<string, boolean>>({});
    const [hidden, setHidden] = React.useState(restored.hidden);
    const [place, setPlace] = React.useState({ location: views.location, tab: restored.main ?? VIEW });
    const setCurrent = React.useCallback(
        (next: string | ((tab: string) => string)) =>
            setPlace((p) => {
                const tab = typeof next === "function" ? next(p.tab) : next;
                return tab === p.tab ? p : { ...p, tab };
            }),
        [],
    );
    const showMain = React.useCallback(
        (key: string | null) => {
            setActiveMain(key);
            setCurrent(key ?? VIEW);
        },
        [setCurrent],
    );
    const showSide = React.useCallback(
        (key: string) => {
            setActiveSide(key);
            setHidden(false);
            setCurrent(key);
        },
        [setCurrent],
    );
    const latest = React.useRef({ tabs, own });
    latest.current = { tabs, own };
    const showTab = React.useCallback(
        (key: string) => {
            const { tabs: now, own: owned } = latest.current;
            if (key === VIEW) showMain(null);
            else if (!now.some((x) => keyOfTab(x) === key)) return false;
            else if (owned.has(key)) showMain(key);
            else showSide(key);
            return true;
        },
        [showMain, showSide],
    );
    // 须置于下方 takeWantedTab effect 之前 (按声明顺序执行), 并在等待切签期间跳过记录.
    React.useEffect(() => {
        if (hasWantedTab(workspaceID)) return;
        const href = place.location.startsWith("/")
            ? place.location
            : `${window.location.pathname}${place.location ? `?${place.location}` : ""}`;
        notePlace({
            href,
            workspaceID,
            tab: place.tab,
        });
    }, [workspaceID, place]);
    const shownLocation = React.useRef(views.location);
    React.useEffect(() => {
        const wanted = takeWantedTab(workspaceID);
        if (shownLocation.current === views.location && wanted === null) return;
        shownLocation.current = views.location;
        if (wanted === null || !showTab(wanted)) showMain(null);
        setPlace((p) => (p.location === views.location ? p : { ...p, location: views.location }));
    }, [workspaceID, views.location, showTab, showMain]);
    // 重复点击当前会话/分区时通过递增 focusSeq 显式退回主视图.
    const shownFocusSeq = React.useRef(views.focusSeq);
    React.useEffect(() => {
        if (shownFocusSeq.current === views.focusSeq) return;
        shownFocusSeq.current = views.focusSeq;
        showMain(null);
    }, [views.focusSeq, showMain]);
    React.useEffect(
        () =>
            onWantedTab(() => {
                const wanted = takeWantedTab(workspaceID);
                if (wanted !== null) showTab(wanted);
            }),
        [workspaceID, showTab],
    );
    React.useEffect(() => {
        const keys = tabs.map(keyOfTab);
        const at = (key: string | null) => (key === null || !keys.includes(key) ? null : keys.indexOf(key));
        rememberFor("content-tabs", workspaceID, {
            tabs,
            own: keys.flatMap((key, i) => (own.has(key) ? [i] : [])),
            main: at(activeMain),
            side: at(activeSide),
            hidden,
        } satisfies RememberedTabs);
    }, [workspaceID, tabs, own, activeMain, activeSide, hidden]);
    const setDirty = React.useCallback((key: string, value: boolean) => {
        setDirtyMap((prev) => (Boolean(prev[key]) === value ? prev : { ...prev, [key]: value }));
    }, []);
    const { path, home } = dir;
    const normalize = React.useCallback(
        (tab: WorkspaceTab): WorkspaceTab =>
            (tabKind(tab)?.normalize?.(tab as never, { path, home }) as WorkspaceTab | undefined) ?? tab,
        [path, home],
    );
    const open = React.useCallback(
        (tab: WorkspaceTab, own?: boolean) => {
            tab = normalize(tab);
            const key = keyOfTab(tab);
            const { tabs: now, own: owned } = latest.current;
            const exists = now.some((x) => keyOfTab(x) === key);
            setTabs((prev) => {
                const i = prev.findIndex((x) => keyOfTab(x) === key);
                if (i === -1) return [...prev, tab];
                const next = prev.slice();
                next[i] = tab;
                return next;
            });
            const independent = exists ? owned.has(key) : (own ?? wantsOwnTab());
            if (independent) {
                if (!exists) setOwn((prev) => new Set(prev).add(key));
                showMain(key);
            } else showSide(key);
        },
        [normalize, showMain, showSide],
    );
    const retitle = (key: string, title: string) =>
        setTabs((prev) => {
            const i = prev.findIndex((x) => keyOfTab(x) === key);
            const tab = prev[i];
            if (!tab || !("title" in tab) || tab.title === title) return prev;
            const next = prev.slice();
            next[i] = { ...tab, title } as WorkspaceTab;
            return next;
        });
    const replace = (key: string, tab: WorkspaceTab) => {
        tab = normalize(tab);
        const nextKey = keyOfTab(tab);
        const existing = tabs.find((x) => keyOfTab(x) === nextKey);
        setTabs((prev) => {
            const at = prev.findIndex((x) => keyOfTab(x) === key);
            if (at === -1) return prev;
            if (prev.some((x) => keyOfTab(x) === nextKey)) return prev.filter((_, i) => i !== at);
            const next = prev.slice();
            next[at] = tab;
            return next;
        });
        const independent = existing ? own.has(nextKey) : own.has(key);
        setOwn((prev) => {
            const next = new Set(prev);
            next.delete(key);
            if (independent) next.add(nextKey);
            return next;
        });
        if (independent) setActiveMain(nextKey);
        else setActiveSide(nextKey);
        setCurrent((c) => (c === key ? nextKey : c));
        forgetTabs(workspaceID, new Set([key]));
    };
    const keys = tabs.map(keyOfTab);
    const mainKeys = keys.filter((k) => own.has(k));
    const sideKeys = keys.filter((k) => !own.has(k));
    const closeTabs = (drop: ReadonlySet<string>) => {
        const neighbor = (list: string[], current: string | null) => {
            if (!current || !drop.has(current)) return current;
            const at = list.indexOf(current);
            return (
                list.slice(at + 1).find((k) => !drop.has(k)) ?? list.slice(0, at).findLast((k) => !drop.has(k)) ?? null
            );
        };
        const nextMain = neighbor(mainKeys, activeMain);
        const nextSide = neighbor(sideKeys, activeSide);
        setActiveMain(nextMain);
        setActiveSide(nextSide);
        setCurrent((c) => (!drop.has(c) ? c : own.has(c) ? (nextMain ?? VIEW) : (nextSide ?? nextMain ?? VIEW)));
        forgetTabs(workspaceID, drop);
        setTabs(tabs.filter((x) => !drop.has(keyOfTab(x))));
        setOwn(new Set([...own].filter((k) => !drop.has(k))));
        setDirtyMap((prev) => Object.fromEntries(Object.entries(prev).filter(([key]) => !drop.has(key))));
    };
    const closeTab = (key: string) => closeTabs(new Set([key]));
    /** 在主区与副栏间迁移标签; 含未保存改动时跳过以防重挂载丢失状态. */
    const move = (key: string, independent: boolean) => {
        if (dirty[key]) return;
        setOwn((prev) => {
            const next = new Set(prev);
            if (independent) next.add(key);
            else next.delete(key);
            return next;
        });
        if (independent) {
            showMain(key);
            if (activeSide === key) setActiveSide(sideKeys.find((k) => k !== key) ?? null);
        } else {
            showSide(key);
            if (activeMain === key) setActiveMain(null);
        }
    };
    const onMove = (key: string, target: string, after: boolean) => {
        if (key === VIEW) return;
        const independent = target === VIEW || own.has(target);
        if (independent !== own.has(key) && !dirty[key]) move(key, independent);
        if (target === VIEW) return;
        setTabs((prev) => {
            const tab = prev.find((x) => keyOfTab(x) === key);
            if (!tab) return prev;
            const rest = prev.filter((x) => keyOfTab(x) !== key);
            const at = rest.findIndex((x) => keyOfTab(x) === target);
            if (at < 0) return prev;
            rest.splice(after ? at + 1 : at, 0, tab);
            return rest;
        });
    };
    const [dropHalf, setDropHalf] = React.useState<"left" | "right" | null>(null);
    const dropZone: React.HTMLAttributes<HTMLElement> = {
        onDragOver: (e) => {
            if (!e.dataTransfer.types.includes(TAB_DRAG)) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
            const box = e.currentTarget.getBoundingClientRect();
            const half = e.clientX > box.left + box.width / 2 ? "right" : "left";
            if (half !== dropHalf) setDropHalf(half);
        },
        onDragLeave: (e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropHalf(null);
        },
        onDrop: (e) => {
            const key = e.dataTransfer.getData(TAB_DRAG);
            const half = dropHalf;
            setDropHalf(null);
            if (!key || key === VIEW || !half) return;
            e.preventDefault();
            move(key, half === "left");
        },
    };
    const dropHint = dropHalf ? (
        <div
            aria-hidden
            className={cn(
                "pointer-events-none absolute inset-y-0 z-40 w-1/2 bg-brand/5 ring-2 ring-brand/40 ring-inset",
                dropHalf === "right" ? "right-0" : "left-0",
            )}
        />
    ) : null;
    // 保持 close 引用稳定供外部句柄调用.
    const closeRef = React.useRef<(which: (tab: WorkspaceTab) => boolean) => void>(() => {});
    closeRef.current = (which) => {
        const drop = tabs.filter(which).map(keyOfTab);
        if (drop.length) closeTabs(new Set(drop));
    };
    const close = React.useCallback((which: (tab: WorkspaceTab) => boolean) => closeRef.current(which), []);
    useShortcut("pane.toggle", () => {
        if (sideKeys.length === 0) open(blank());
        else {
            if (!hidden && place.tab !== VIEW && !own.has(place.tab)) setCurrent(activeMain ?? VIEW);
            setHidden(!hidden);
        }
    });

    const byKey = new Map(tabs.map((tab) => [keyOfTab(tab), tab]));
    const labels = new Map(
        tabs.flatMap((tab) => {
            const kind = tabKind(tab);
            return kind ? [[keyOfTab(tab), kind.title(tab as never, t)] as const] : [];
        }),
    );
    const contentItem = (key: string): TabItem | null => {
        const tab = byKey.get(key);
        const kind = tab && tabKind(tab);
        if (!tab || !kind) return null;
        const label = labels.get(key) ?? "";
        const same = [...labels.values()].filter((l) => l === label).length > 1;
        const detail = same ? kind.detail?.(tab as never, label) : "";
        const independent = own.has(key);
        const order = [...mainKeys, ...sideKeys];
        const others = order.filter((k) => k !== key);
        const right = order.slice(order.indexOf(key) + 1);
        const item = (label: string, onSelect: () => void, disabled = false) => (
            <ContextMenuItem key={label} disabled={disabled} onSelect={onSelect}>
                {label}
            </ContextMenuItem>
        );
        return {
            key,
            label: `${label}${detail ? ` (${detail})` : ""}`,
            hint: kind.hint?.(tab as never) ?? label,
            lead: kind.icon(tab as never, label),
            active: independent ? activeMain === key : activeSide === key && !hidden,
            dirty: Boolean(dirty[key]),
            side: !independent,
            shared: Boolean(kind.shared?.(tab as never)),
            onSelect: independent ? () => showMain(key) : () => showSide(key),
            onClose: () => closeTab(key),
            menu: (
                <>
                    {item(t("tabs.menu.close"), () => closeTab(key))}
                    {item(t("tabs.menu.closeOthers"), () => closeTabs(new Set(others)), others.length === 0)}
                    {item(t("tabs.menu.closeRight"), () => closeTabs(new Set(right)), right.length === 0)}
                    {item(t("tabs.menu.closeAll"), () => closeTabs(new Set(order)))}
                    <ContextMenuSeparator />
                    {independent
                        ? item(t("tabs.menu.toSide"), () => move(key, false), Boolean(dirty[key]))
                        : item(t("tabs.menu.toOwn"), () => move(key, true), Boolean(dirty[key]))}
                    {tabMenuGroups(tab, { workspaceID, dir, t, copy }).map((group, i) => (
                        // biome-ignore lint/suspicious/noArrayIndexKey: 登记的组按 order 排, 次序即身份
                        <React.Fragment key={i}>
                            <ContextMenuSeparator />
                            {group.map((g) => item(g.label, g.onSelect, g.disabled))}
                        </React.Fragment>
                    ))}
                </>
            ),
        };
    };
    const viewItem = (): TabItem => {
        const { title, icon } = views.describe(views.location);
        return {
            key: VIEW,
            label: title,
            hint: title,
            lead: icon,
            active: activeMain === null,
            shared: true,
            onSelect: () => showMain(null),
        };
    };
    const contentItems = [...mainKeys, ...sideKeys].flatMap((key) => {
        const item = contentItem(key);
        return item ? [item] : [];
    });
    const items = () => [viewItem(), ...contentItems];
    const strip = (
        <>
            <TitlebarTabs>
                <WorkspaceTabItems items={items} onMove={onMove} />
            </TitlebarTabs>
            <TitlebarNewTab>
                <NewWindowTabButton onClick={() => open(blank())} />
            </TitlebarNewTab>
        </>
    );

    const render = (tab: WorkspaceTab, visible: boolean) => {
        const key = keyOfTab(tab);
        return (
            <div
                key={key}
                role="tabpanel"
                hidden={!visible}
                className={cn("flex min-h-0 flex-1 flex-col", !visible && "hidden")}
            >
                {tabKind(tab)?.render(tab as never, {
                    workspaceID,
                    key,
                    active: visible,
                    retitle: (title) => retitle(key, title),
                    replace: (next) => replace(key, next),
                    close: () => closeTab(key),
                    setDirty: (value) => setDirty(key, value),
                })}
            </div>
        );
    };
    const sideTabs = tabs.filter((tab) => !own.has(keyOfTab(tab)));
    const mainTabs = tabs.filter((tab) => own.has(keyOfTab(tab)));
    const panes =
        sideTabs.length > 0 && !hidden ? (
            <div data-area="editor" className="flex min-h-0 flex-1 flex-col overflow-hidden bg-background">
                {sideTabs.map((tab) => render(tab, keyOfTab(tab) === activeSide))}
            </div>
        ) : null;
    const main =
        mainTabs.length > 0 ? (
            <div
                data-area="editor"
                hidden={activeMain === null}
                className={cn(
                    "flex min-h-0 flex-1 flex-col overflow-hidden bg-background",
                    activeMain === null && "hidden",
                )}
            >
                {mainTabs.map((tab) => render(tab, keyOfTab(tab) === activeMain))}
            </div>
        ) : null;
    const activeKey = activeMain ?? activeSide;
    const active = tabs.find((tab) => keyOfTab(tab) === activeKey) ?? null;
    return {
        tabs,
        activeKey,
        active,
        open,
        close,
        strip,
        panes,
        main,
        mainActive: activeMain !== null,
        dropZone,
        dropHint,
    };
}
