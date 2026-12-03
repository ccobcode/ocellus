import { cn } from "@ocellus/design";
import * as React from "react";
import { useT } from "@/i18n";
import { sidebarHeaderBand } from "./sidebar/sidebar-shell";
import { TitlebarOutlet, useTitlebarTabsBox } from "./titlebar-status";

const TITLEBAR_BUTTONS = "[&_[data-slot=button]>svg]:size-4! [&_[data-slot=button]]:h-6 [&_[data-size^=icon]]:w-6";

const TAB_INSET = 10;
function stripStyle(box: { left: number; width: number }): React.CSSProperties {
    const left = Math.max(TAB_INSET, box.left + TAB_INSET);
    return {
        marginLeft: left,
        width: Math.max(0, box.left + box.width - TAB_INSET - left),
        maxWidth: `calc(100% - ${left + TAB_INSET}px)`,
    };
}

export function WindowTitlebar({ leading }: { leading: React.ReactNode }) {
    const t = useT();

    const listRef = React.useRef<HTMLDivElement>(null);
    React.useLayoutEffect(() => {
        const list = listRef.current;
        if (!list) return;
        const wheel = (event: WheelEvent) => {
            if (
                event.ctrlKey ||
                Math.abs(event.deltaX) >= Math.abs(event.deltaY) ||
                list.scrollWidth <= list.clientWidth
            )
                return;
            event.preventDefault();
            list.scrollLeft +=
                event.deltaY * (event.deltaMode === 1 ? 32 : event.deltaMode === 2 ? list.clientWidth : 1);
        };
        list.addEventListener("wheel", wheel, { passive: false });
        return () => {
            list.removeEventListener("wheel", wheel);
        };
    }, []);
    const frame = React.useRef<HTMLDivElement>(null);
    const box = useTitlebarTabsBox(frame);

    return (
        <div data-window-titlebar className="hidden h-11 shrink-0 items-stretch md:flex">
            <div
                data-titlebar-region="left"
                data-sidebar-header
                className={cn(
                    sidebarHeaderBand,
                    "min-w-max border-r border-border md:w-[calc(var(--rail-width)+var(--sidebar-width))]",
                )}
            >
                <div className="flex min-w-0 flex-1 items-center gap-1.5">{leading}</div>
            </div>
            <div
                ref={frame}
                data-titlebar-region="center"
                className={cn("relative flex min-w-0 flex-1 items-center", TITLEBAR_BUTTONS)}
            >
                <div
                    role="tablist"
                    aria-label={t("window.paneTabs")}
                    className="flex min-w-0 items-center"
                    style={box ? stripStyle(box) : undefined}
                >
                    <div
                        ref={listRef}
                        data-window-tabstrip
                        className="flex min-w-0 shrink items-center gap-0.5 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
                    >
                        <TitlebarOutlet name="tabs" className="contents" />
                    </div>
                    <TitlebarOutlet name="new" className="flex shrink-0 items-center" />
                </div>
            </div>
            <div
                data-titlebar-region="right"
                className={cn(
                    "flex min-w-max shrink-0 items-center justify-end px-2 lg:group-has-[[data-layout-region=right][data-open]]/console:w-(--right-width)",
                    TITLEBAR_BUTTONS,
                )}
            >
                <div
                    data-titlebar-capsule
                    className="flex max-w-[55vw] min-w-0 items-center gap-0.5 overflow-x-auto [scrollbar-width:none] [&>:empty]:hidden [&:not(:has(button))]:hidden"
                >
                    <TitlebarOutlet name="workspace" className="flex shrink-0 items-center gap-0.5" />
                </div>
            </div>
        </div>
    );
}
