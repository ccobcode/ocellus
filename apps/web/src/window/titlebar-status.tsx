import * as React from "react";
import { createPortal } from "react-dom";
import { useWide } from "@/window/lib/use-wide";

type SlotName = "workspace" | "tabs" | "new";
const Slot = React.createContext<{
    targets: Partial<Record<SlotName, HTMLDivElement | null>>;
    setTarget: (name: SlotName, target: HTMLDivElement | null) => void;
    anchor: HTMLElement | null;
    setAnchor: (anchor: HTMLElement | null) => void;
} | null>(null);

export function TitlebarProvider({ children }: { children: React.ReactNode }) {
    const [targets, setTargets] = React.useState<Partial<Record<SlotName, HTMLDivElement | null>>>({});
    const [anchor, setAnchor] = React.useState<HTMLElement | null>(null);
    const setTarget = React.useCallback((name: SlotName, target: HTMLDivElement | null) => {
        setTargets((current) => (current[name] === target ? current : { ...current, [name]: target }));
    }, []);
    const value = React.useMemo(() => ({ targets, setTarget, anchor, setAnchor }), [targets, setTarget, anchor]);
    return <Slot.Provider value={value}>{children}</Slot.Provider>;
}

/** 登记当前可见工作空间主体作为顶栏标签条对齐锚点 (Activity 隐藏时随 cleanup 自动注销). */
export function useTitlebarTabsAnchor(ref: React.RefObject<HTMLElement | null>, open: boolean) {
    const setAnchor = React.useContext(Slot)?.setAnchor;
    React.useLayoutEffect(() => {
        if (!setAnchor || !open || !ref.current) return;
        const el = ref.current;
        setAnchor(el);
        return () => setAnchor(null);
    }, [setAnchor, open, ref]);
}

export function useTitlebarTabsBox(frame: React.RefObject<HTMLElement | null>) {
    const anchor = React.useContext(Slot)?.anchor ?? null;
    const [box, setBox] = React.useState<{ left: number; width: number } | null>(null);
    React.useLayoutEffect(() => {
        const el = frame.current;
        if (!anchor || !el) {
            setBox(null);
            return;
        }
        const measure = () => {
            const a = anchor.getBoundingClientRect();
            const f = el.getBoundingClientRect();
            setBox((before) => {
                const next = { left: Math.round(a.left - f.left), width: Math.round(a.width) };
                return before?.left === next.left && before.width === next.width ? before : next;
            });
        };
        measure();
        const observer = new ResizeObserver(measure);
        observer.observe(anchor);
        observer.observe(el);
        window.addEventListener("resize", measure);
        return () => {
            observer.disconnect();
            window.removeEventListener("resize", measure);
        };
    }, [anchor, frame]);
    return box;
}

export function TitlebarOutlet({ name, className }: { name: SlotName; className?: string }) {
    const setTarget = React.useContext(Slot)?.setTarget;
    const ref = React.useCallback((node: HTMLDivElement | null) => setTarget?.(name, node), [name, setTarget]);
    return <div ref={ref} data-titlebar-slot={name} className={className} />;
}

/** 宽屏经 portal 投射至顶栏插槽, 窄屏原地渲染. */
function TitlebarContent({ name, children }: { name: SlotName; children: React.ReactNode }) {
    const target = React.useContext(Slot)?.targets[name];
    const wide = useWide();
    return wide ? (target ? createPortal(children, target) : null) : children;
}
export const TitlebarTabs = ({ children }: { children: React.ReactNode }) => (
    <TitlebarContent name="tabs">{children}</TitlebarContent>
);
export const TitlebarActions = ({ children }: { children: React.ReactNode }) => (
    <TitlebarContent name="workspace">
        <div className="flex shrink-0 items-center gap-0.5">{children}</div>
    </TitlebarContent>
);

export const TitlebarNewTab = ({ children }: { children: React.ReactNode }) => (
    <TitlebarContent name="new">{children}</TitlebarContent>
);
