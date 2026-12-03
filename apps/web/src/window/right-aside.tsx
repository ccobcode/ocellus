import * as React from "react";
import { createPortal } from "react-dom";
import { Tip } from "@ocellus/design";
import { Button } from "@ocellus/design";
import { KeyHint, type ShortcutId } from "@/keyboard";
import { useRightRegionWide } from "@/window/lib/use-wide";
import { cn } from "@ocellus/design";

const FilesRegion = React.createContext<{
    target: HTMLDivElement | null;
    setOpen: (id: string, open: boolean) => void;
    anyOpen: boolean;
} | null>(null);

export function RightRegion({ children, notices }: { children: React.ReactNode; notices: React.ReactNode }) {
    const [target, setTarget] = React.useState<HTMLDivElement | null>(null);
    const [opened, setOpened] = React.useState<string[]>([]);
    const setOpen = React.useCallback((id: string, open: boolean) => {
        setOpened((prev) =>
            open === prev.includes(id) ? prev : open ? [...prev, id] : prev.filter((item) => item !== id),
        );
    }, []);
    const filesOpen = opened.length > 0;
    const context = React.useMemo(() => ({ target, setOpen, anyOpen: filesOpen }), [target, setOpen, filesOpen]);
    return (
        <FilesRegion.Provider value={context}>
            <div className="relative flex min-h-0 w-full min-w-0 flex-1">
                {children}
                <aside
                    id="right-region"
                    data-layout-region="right"
                    data-open={filesOpen || undefined}
                    className={cn(
                        "relative flex min-h-0 w-0 shrink-0 transition-[width] duration-500 ease-spring-soft motion-reduce:transition-none",
                        filesOpen && "lg:w-(--right-width)",
                    )}
                >
                    <div
                        className={cn(
                            "app-bg invisible flex w-(--right-width) shrink-0 flex-col overflow-hidden",
                            filesOpen && "lg:visible",
                        )}
                    >
                        <div ref={setTarget} className="flex min-h-0 flex-1 flex-col" />
                    </div>
                    <div className="pointer-events-none absolute top-2 right-2 z-50 flex max-h-[calc(100%-1rem)] w-[320px] max-w-[calc(100vw-16px)] flex-col">
                        {notices}
                    </div>
                </aside>
            </div>
        </FilesRegion.Provider>
    );
}

/** 经 portal 挂载至右侧区域容器; 切换他视图时隐藏保留状态. */
export function RightAside({
    open,
    className,
    children,
    ...props
}: { open: boolean } & React.ComponentProps<"section">) {
    const region = React.useContext(FilesRegion);
    const setOpen = region?.setOpen;
    const id = React.useId();
    React.useLayoutEffect(() => {
        setOpen?.(id, open);
        return () => setOpen?.(id, false);
    }, [id, open, setOpen]);
    return region?.target
        ? createPortal(
              <section
                  {...props}
                  className={cn("flex min-h-0 flex-1 flex-col p-2", !open && region.anyOpen && "hidden", className)}
              >
                  {children}
              </section>,
              region.target,
          )
        : null;
}

export function RightAsideHeader({ title, children }: { title: React.ReactNode; children?: React.ReactNode }) {
    return (
        <div className="flex h-10 shrink-0 items-center gap-0.5 pr-1 pl-2.5">
            <h2 className="flex min-w-0 flex-1 items-center gap-1.5 text-sm font-medium text-foreground">{title}</h2>
            {children}
        </div>
    );
}

export function RegionToggle({
    open,
    onToggle,
    disabled,
    label,
    shortcut,
    children,
}: {
    open: boolean;
    onToggle: () => void;
    disabled?: boolean;
    label: string;
    shortcut?: ShortcutId;
    children: React.ReactNode;
}) {
    const wide = useRightRegionWide();
    return (
        <div className="flex shrink-0">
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
                    disabled={disabled || !wide}
                    onClick={onToggle}
                    className="text-subtle-foreground hover:text-foreground aria-pressed:text-foreground"
                >
                    {children}
                </Button>
            </Tip>
        </div>
    );
}
