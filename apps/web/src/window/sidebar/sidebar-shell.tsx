import { X } from "lucide-react";
import { useEffect, useState } from "react";
import type * as React from "react";
import { Button, cn } from "@ocellus/design";
import { useT } from "@/i18n";

const PANEL = "flex min-h-0 flex-1 flex-col p-2";

export const sidebarScroll = "-mx-2 flex min-h-0 flex-1 flex-col scroll-y-center";

export const sidebarHeaderBand = "flex h-11 shrink-0 items-center gap-1.5 px-2 [&_[data-slot=button]]:h-6";

export function SidebarHeader({ action, children }: { action?: React.ReactNode; children: React.ReactNode }) {
    return (
        <div data-sidebar-header className={sidebarHeaderBand}>
            <div className="flex min-w-0 flex-1 items-center gap-1.5">{children}</div>
            {action}
        </div>
    );
}

export function SidebarTitle({ children }: { children: React.ReactNode }) {
    return (
        <span data-sidebar-title className="min-w-0 truncate text-sm font-medium tracking-tight text-foreground">
            {children}
        </span>
    );
}

export function SidebarPanel({ header, children }: { header?: React.ReactNode; children: React.ReactNode }) {
    return (
        <div
            data-left-sidebar
            className="hidden w-(--sidebar-width) shrink-0 overflow-hidden border-r border-border md:flex"
        >
            <aside className="app-bg flex w-[calc(var(--sidebar-width)-1px)] shrink-0 flex-col">
                {header}
                <div className={PANEL}>{children}</div>
            </aside>
        </div>
    );
}

const DRAWER_MS = 300;

/** 移动端抽屉侧栏: 关闭后延迟 DRAWER_MS 卸载子内容以停止内部轮询并保留滑出动画. */
export function SidebarDrawer({
    open,
    onClose,
    header,
    children,
}: {
    open: boolean;
    onClose: () => void;
    header?: React.ReactNode;
    children: React.ReactNode;
}) {
    const [shown, setShown] = useState(open);
    useEffect(() => {
        if (open) {
            setShown(true);
            return;
        }
        const timer = setTimeout(() => setShown(false), DRAWER_MS);
        return () => clearTimeout(timer);
    }, [open]);
    return (
        <>
            {open && (
                <div
                    role="presentation"
                    aria-hidden="true"
                    onClick={onClose}
                    className="fixed inset-0 z-40 bg-black/40 transition-opacity md:hidden"
                />
            )}
            <aside
                className={cn(
                    "popover-surface fixed inset-y-2 left-2 z-50 flex w-[260px] flex-col rounded-lg transition-transform duration-300 ease-spring md:hidden",
                    open ? "translate-x-0" : "-translate-x-[110%]",
                )}
            >
                {open || shown ? (
                    <>
                        {header}
                        <div className={PANEL}>{children}</div>
                    </>
                ) : null}
            </aside>
        </>
    );
}

export function SidebarCloseButton({ onClick }: { onClick: () => void }) {
    const t = useT();
    return (
        <Button
            variant="ghost"
            size="icon-xs"
            onClick={onClick}
            aria-label={t("nav.close")}
            className="text-subtle-foreground"
        >
            <X />
        </Button>
    );
}
