import * as React from "react";
import { Plus, X } from "lucide-react";
import { Button, listItemOn } from "@ocellus/design";
import { ContextMenu, ContextMenuContent, ContextMenuTrigger } from "@ocellus/design";
import { Tip } from "@ocellus/design";
import { OverflowText } from "@ocellus/design";
import { useT } from "@/i18n";
import { cn } from "@ocellus/design";

export function WindowTab({
    label,
    hint,
    lead,
    active,
    dirty = false,
    shared = false,
    onSelect,
    onClose,
    menu,
    drop,
    dragProps,
}: {
    label: string;
    hint: string;
    lead: React.ReactNode;
    active: boolean;
    dirty?: boolean;
    shared?: boolean;
    onSelect: () => void;
    onClose?: () => void;
    menu?: React.ReactNode;
    drop?: "before" | "after";
    dragProps?: React.HTMLAttributes<HTMLDivElement>;
}) {
    const t = useT();
    const text = React.useRef<HTMLSpanElement>(null);
    const shown = React.useRef(label);
    React.useEffect(() => {
        const before = shown.current;
        shown.current = label;
        if (!shared || before === label || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
        text.current?.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 280, easing: "ease-out" });
    }, [label, shared]);
    const tab = (
        <div
            {...dragProps}
            data-active={active || undefined}
            className={cn(
                "window-tab group/tab relative flex h-8 w-max min-w-28 max-w-60 shrink grow-0 items-center rounded-lg transition-colors",
                active ? listItemOn : "text-muted-foreground hover:bg-fill hover:text-foreground",
            )}
        >
            {drop ? (
                <span
                    aria-hidden
                    className={cn(
                        "pointer-events-none absolute top-1.5 bottom-1.5 z-20 w-0.5 rounded-full bg-brand",
                        drop === "before" ? "-left-px" : "-right-px",
                    )}
                />
            ) : null}
            <button
                type="button"
                role="tab"
                aria-selected={active}
                title={hint}
                onClick={onSelect}
                onAuxClick={(e) => {
                    if (e.button === 1 && onClose) {
                        e.preventDefault();
                        onClose();
                    }
                }}
                className={cn(
                    "relative flex h-full min-w-0 flex-auto items-center justify-start gap-2 rounded-lg text-left text-sm focus-ring focus-visible:ring-inset",
                    "pl-2.5",
                    onClose ? "pr-1" : "pr-2.5",
                )}
            >
                <span data-tab-icon aria-hidden className="grid size-4 shrink-0 place-items-center">
                    {lead}
                </span>
                {/* 关闭键没露出来时名称用满它的位置；百分比宽度不计入标签的固有宽度，故露出前后标签不变宽 */}
                <span className="min-w-0 flex-auto">
                    <span
                        ref={text}
                        data-tab-label
                        className={cn(
                            "flex",
                            onClose &&
                                !active &&
                                !dirty &&
                                "w-[calc(100%+1.625rem)] group-hover/tab:w-full group-has-[:focus-visible]/tab:w-full",
                        )}
                    >
                        <OverflowText title={label} />
                    </span>
                </span>
            </button>
            {onClose ? (
                <button
                    type="button"
                    aria-label={t(dirty ? "tabs.closeDirty" : "window.tab.close", { name: label })}
                    onClick={onClose}
                    className={cn(
                        "relative mr-1.5 grid size-5 shrink-0 place-items-center rounded-md text-subtle-foreground transition-[color,opacity] hover:bg-fill-strong hover:text-foreground focus-ring",
                        !active &&
                            !dirty &&
                            "opacity-0 group-hover/tab:opacity-100 group-has-[:focus-visible]/tab:opacity-100",
                    )}
                >
                    {dirty ? (
                        <span className="size-2 rounded-full bg-brand group-hover/tab:hidden group-has-[:focus-visible]/tab:hidden" />
                    ) : null}
                    <X
                        className={cn(
                            "size-3.5",
                            dirty && "hidden group-hover/tab:block group-has-[:focus-visible]/tab:block",
                        )}
                        strokeWidth={2}
                        aria-hidden
                    />
                </button>
            ) : null}
        </div>
    );
    if (!menu) return tab;
    return (
        <ContextMenu modal={false}>
            <ContextMenuTrigger asChild>{tab}</ContextMenuTrigger>
            <ContextMenuContent className="w-52">{menu}</ContextMenuContent>
        </ContextMenu>
    );
}

export function NewWindowTabButton({ onClick }: { onClick: () => void }) {
    const t = useT();
    return (
        <div className="flex h-8 shrink-0 items-center px-1">
            <Tip label={t("tabs.new")}>
                <Button
                    variant="ghost"
                    size="icon-md"
                    aria-label={t("tabs.new")}
                    onClick={onClick}
                    className="rounded-lg text-muted-foreground"
                >
                    <Plus className="size-4" />
                </Button>
            </Tip>
        </div>
    );
}
