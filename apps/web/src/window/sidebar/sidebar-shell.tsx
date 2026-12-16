import { X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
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

const DRAWER_MS = 200;

/**
 * 移动端侧栏: 全屏覆盖层, 盖住整页而不留遮罩, 由头部关闭键或 Esc 收起; 收起时 inert 以免焦点落入,
 * 并延迟 DRAWER_MS 卸载子内容以停止内部轮询并保留淡出动画.
 */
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
    const close = useRef(onClose);
    close.current = onClose;
    useEffect(() => {
        if (!open) return;
        const key = (event: KeyboardEvent) => {
            // 层内弹出的菜单或对话框先收起自身, 这一下 Esc 不连带收起侧栏
            if (event.key !== "Escape" || event.defaultPrevented) return;
            if (document.querySelector("[data-radix-popper-content-wrapper], [role=dialog]")) return;
            close.current();
        };
        document.addEventListener("keydown", key);
        return () => document.removeEventListener("keydown", key);
    }, [open]);
    return (
        <aside
            data-sidebar-drawer=""
            data-open={open ? "" : undefined}
            inert={!open}
            className={cn(
                "app-bg fixed inset-0 z-50 flex flex-col pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] transition-[opacity,translate] duration-200 ease-out md:hidden",
                open ? "translate-x-0 opacity-100" : "pointer-events-none -translate-x-4 opacity-0",
            )}
        >
            {open || shown ? (
                <>
                    {header}
                    <div className={PANEL}>{children}</div>
                </>
            ) : null}
        </aside>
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
