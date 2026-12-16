import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { Button, Tip } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import { KeyHint, type ShortcutId, useShortcut } from "@/keyboard";
import { emitter } from "@/lib/emitter";
import { recall, remember } from "@/window/lib/local-memory";
import { useRightRegionWide } from "@/window/lib/use-wide";

/** 工作空间右侧互斥视图与底部面板注册表. */

/** 面板开关的外观: icon 恒定表示面板内容, 开合由按下态表达; label 按开合给出动作名. */
interface PanelToggleSpec {
    order: number;
    icon: LucideIcon;
    label: (open: boolean, t: T) => string;
}

/** 右侧互斥视图定义; 选中项持久化至本机. */
export interface WorkspaceRightView extends PanelToggleSpec {
    shortcut?: ShortcutId;
    render: (ctx: { workspaceID: number; open: boolean }) => React.ReactNode;
}

/** 底部面板定义; 首次打开后保持挂载直至切换工作空间. */
export interface WorkspaceBottomPanel extends PanelToggleSpec {
    shortcut: ShortcutId;
    render: (ctx: { workspaceID: number; open: boolean; close: () => void }) => React.ReactNode;
}

function registry<V>() {
    const items = new Map<string, V>();
    return {
        define(id: string, value: V) {
            items.set(id, value);
        },
        sorted: (): [string, V][] =>
            [...items].sort((a, b) => (a[1] as { order: number }).order - (b[1] as { order: number }).order),
    };
}

const rightViews = registry<WorkspaceRightView>();
const bottomPanels = registry<WorkspaceBottomPanel>();

export const defineWorkspaceRightView = (id: string, view: WorkspaceRightView) => rightViews.define(id, view);
export const defineWorkspaceBottomPanel = (id: string, panel: WorkspaceBottomPanel) => bottomPanels.define(id, panel);

const RIGHT_VIEW_KEY = "workspace-right-view";

const savedRightView = recall(RIGHT_VIEW_KEY);
let rightView: string | null = typeof savedRightView === "string" && savedRightView ? savedRightView : null;
const rightViewChanged = emitter();

function setRightView(next: string | null) {
    if (next === rightView) return;
    rightView = next;
    remember(RIGHT_VIEW_KEY, next ?? undefined);
    rightViewChanged.emit();
}

export function showRightView(id: string) {
    setRightView(id);
}

function toggleRightView(id: string) {
    setRightView(rightView === id ? null : id);
}

function useRightView(): string | null {
    return React.useSyncExternalStore(rightViewChanged.subscribe, () => rightView);
}

const BottomState = React.createContext<{
    workspaceID: number;
    open: ReadonlySet<string>;
    mounted: ReadonlySet<string>;
    toggle: (id: string) => void;
    close: (id: string) => void;
} | null>(null);

export function WorkspacePanels({ workspaceID, children }: { workspaceID: number; children: React.ReactNode }) {
    const [state, setState] = React.useState({ workspaceID, open: new Set<string>(), mounted: new Set<string>() });
    const current =
        state.workspaceID === workspaceID
            ? state
            : { workspaceID, open: new Set<string>(), mounted: new Set<string>() };
    const toggle = React.useCallback(
        (id: string) =>
            setState((prev) => {
                const base =
                    prev.workspaceID === workspaceID
                        ? prev
                        : { workspaceID, open: new Set<string>(), mounted: new Set<string>() };
                const open = new Set(base.open);
                if (open.has(id)) open.delete(id);
                else open.add(id);
                return { workspaceID, open, mounted: new Set([...base.mounted, id]) };
            }),
        [workspaceID],
    );
    const close = React.useCallback(
        (id: string) =>
            setState((prev) => {
                if (!prev.open.has(id)) return prev;
                const open = new Set(prev.open);
                open.delete(id);
                return { ...prev, open };
            }),
        [],
    );
    const value = React.useMemo(
        () => ({ workspaceID, open: current.open, mounted: current.mounted, toggle, close }),
        [workspaceID, current.open, current.mounted, toggle, close],
    );
    return <BottomState.Provider value={value}>{children}</BottomState.Provider>;
}

function useBottomState() {
    const state = React.useContext(BottomState);
    if (!state) throw new Error("WorkspacePanels is required");
    return state;
}

/** 工作空间面板开关 (底部面板与右侧视图共用一种按钮). */
function PanelToggle({
    spec,
    open,
    onToggle,
    disabled,
    shortcut,
}: {
    spec: PanelToggleSpec;
    open: boolean;
    onToggle: () => void;
    disabled: boolean;
    shortcut?: ShortcutId;
}) {
    const t = useT();
    const label = spec.label(open, t);
    const Icon = spec.icon;
    return (
        <Tip
            label={
                shortcut ? (
                    <>
                        {label} <KeyHint id={shortcut} />
                    </>
                ) : (
                    label
                )
            }
        >
            <Button
                variant="ghost"
                size="icon-xs"
                aria-label={label}
                aria-pressed={open}
                disabled={disabled}
                onClick={onToggle}
                className="text-subtle-foreground hover:text-foreground aria-pressed:bg-fill aria-pressed:text-foreground"
            >
                <Icon aria-hidden className="size-4" />
            </Button>
        </Tip>
    );
}

function BottomToggle({ id, panel }: { id: string; panel: WorkspaceBottomPanel }) {
    const { workspaceID, open, mounted, toggle } = useBottomState();
    const disabled = workspaceID <= 0;
    useShortcut(panel.shortcut, () => (disabled ? false : toggle(id)));
    return (
        <PanelToggle
            spec={panel}
            open={open.has(id) && mounted.has(id)}
            onToggle={() => toggle(id)}
            disabled={disabled}
            shortcut={panel.shortcut}
        />
    );
}

/** 右侧视图只在右栏能展开的宽度 (lg 起) 给出开关, 更窄时不留一个点不动的按钮. */
function RightToggle({ id, view }: { id: string; view: WorkspaceRightView }) {
    const { workspaceID } = useBottomState();
    const visible = useRightView() === id;
    const wide = useRightRegionWide();
    const disabled = workspaceID <= 0;
    useShortcut(view.shortcut, () => (disabled ? false : toggleRightView(id)));
    if (!wide) return null;
    return (
        <PanelToggle
            spec={view}
            open={visible}
            onToggle={() => toggleRightView(id)}
            disabled={disabled}
            shortcut={view.shortcut}
        />
    );
}

export function WorkspacePanelToggles() {
    const items = [
        ...bottomPanels
            .sorted()
            .map(([id, panel]) => ({ id, order: panel.order, node: <BottomToggle key={id} id={id} panel={panel} /> })),
        ...rightViews
            .sorted()
            .map(([id, view]) => ({ id, order: view.order, node: <RightToggle key={id} id={id} view={view} /> })),
    ].sort((a, b) => a.order - b.order);
    return <>{items.map((item) => item.node)}</>;
}

export function WorkspaceBottomPanels() {
    const { workspaceID, open, mounted, close } = useBottomState();
    if (workspaceID <= 0) return null;
    return (
        <>
            {bottomPanels
                .sorted()
                .map(([id, panel]) =>
                    mounted.has(id) ? (
                        <React.Fragment key={`${workspaceID}:${id}`}>
                            {panel.render({ workspaceID, open: open.has(id), close: () => close(id) })}
                        </React.Fragment>
                    ) : null,
                )}
        </>
    );
}

export function WorkspaceRightViews({ workspaceID }: { workspaceID: number }) {
    const current = useRightView();
    return (
        <>
            {rightViews.sorted().map(([id, view]) => (
                <React.Fragment key={id}>{view.render({ workspaceID, open: current === id })}</React.Fragment>
            ))}
        </>
    );
}
