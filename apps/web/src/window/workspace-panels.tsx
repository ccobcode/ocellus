import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { Button, Tip } from "@ocellus/design";
import { type T, useT } from "@/i18n";
import { KeyHint, type ShortcutId, useShortcut } from "@/keyboard";

/** 工作空间底部面板的注册表与开关。 */

/** 面板开关的外观：icon 恒定表示面板内容，开合由按下态表达；label 按开合给出动作名。 */
export interface PanelSpec {
    order: number;
    icon: LucideIcon;
    label: (open: boolean, t: T) => string;
    shortcut?: ShortcutId;
}

/** 底部面板定义；首次打开后保持挂载直至切换工作空间。 */
export interface WorkspaceBottomPanel extends PanelSpec {
    render: (ctx: { workspaceID: number; open: boolean; close: () => void }) => React.ReactNode;
}

export function registry<V extends PanelSpec>() {
    const items = new Map<string, V>();
    return {
        define: (id: string, value: V) => void items.set(id, value),
        has: (id: string) => items.has(id),
        sorted: () => [...items].sort(([, a], [, b]) => a.order - b.order),
    };
}

const bottomPanels = registry<WorkspaceBottomPanel>();

export const defineWorkspaceBottomPanel = bottomPanels.define;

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

/** 面板开关（底部面板与副栏视图共用一种按钮）。 */
export function PanelToggle({
    spec,
    open,
    onToggle,
    disabled,
}: {
    spec: PanelSpec;
    open: boolean;
    onToggle: () => void;
    disabled: boolean;
}) {
    const t = useT();
    const label = spec.label(open, t);
    const Icon = spec.icon;
    return (
        <Tip
            label={
                <>
                    {label} {spec.shortcut ? <KeyHint id={spec.shortcut} /> : null}
                </>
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
        />
    );
}

export function WorkspacePanelToggles() {
    return bottomPanels.sorted().map(([id, panel]) => <BottomToggle key={id} id={id} panel={panel} />);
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
