import { ChevronDown } from "lucide-react";
import * as React from "react";
import {
    Button,
    cn,
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuTrigger,
    Tip,
} from "@ocellus/design";
import { useT } from "@/i18n";
import { useElementState } from "@/lib/use-element-state";
import { WindowTab } from "@/window/window-tab";

export const TAB_DRAG = "application/x-ocellus-tab";

export interface TabItem {
    key: string;
    label: string;
    hint: string;
    lead: React.ReactNode;
    active: boolean;
    dirty?: boolean;
    shared?: boolean;
    onSelect: () => void;
    onClose?: () => void;
    menu?: React.ReactNode;
}

/** 一行标签：当前标签总在可见范围内，放不下时横向滚动，并给出列着全部标签的菜单。 */
export function WorkspaceTabItems({
    items,
    onMove,
}: {
    items: TabItem[];
    onMove: (key: string, target: string, after: boolean) => void;
}) {
    const t = useT();
    const bar = React.useRef<HTMLDivElement>(null);
    const labels = items.map((item) => item.label).join("\n");
    const crowded = useElementState(bar, (el) => el.scrollWidth > el.clientWidth, labels);
    const [dragging, setDragging] = React.useState<string | null>(null);
    const [over, setOver] = React.useState<{ key: string; after: boolean } | null>(null);
    const activeKeys = items
        .filter((item) => item.active)
        .map((item) => item.key)
        .join(",");

    // biome-ignore lint/correctness/useExhaustiveDependencies: 换了当前标签，或这一行放得下与否有变时，滚动至当前标签
    React.useEffect(() => {
        bar.current?.querySelector("[data-active]")?.scrollIntoView({ block: "nearest", inline: "nearest" });
    }, [activeKeys, labels, crowded]);

    const end = () => {
        setDragging(null);
        setOver(null);
    };
    const dragProps = (key: string): React.HTMLAttributes<HTMLDivElement> => ({
        draggable: true,
        onDragStart: (e) => {
            e.dataTransfer.setData(TAB_DRAG, key);
            e.dataTransfer.effectAllowed = "move";
            setDragging(key);
        },
        onDragEnd: end,
        onDragOver: (e) => {
            if (!dragging || dragging === key) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
            const box = e.currentTarget.getBoundingClientRect();
            const after = e.clientX > box.left + box.width / 2;
            if (over?.key !== key || over.after !== after) setOver({ key, after });
        },
        onDragLeave: (e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver((o) => (o?.key === key ? null : o));
        },
        onDrop: (e) => {
            e.preventDefault();
            const from = e.dataTransfer.getData(TAB_DRAG) || dragging;
            if (from && from !== key) onMove(from, key, over?.key === key ? over.after : false);
            end();
        },
    });

    return (
        <>
            <div
                ref={bar}
                role="tablist"
                aria-label={t("window.paneTabs")}
                className="flex min-w-0 items-center gap-0.5 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
            >
                {items.map((item) => (
                    <WindowTab
                        key={item.key}
                        label={item.label}
                        hint={item.hint}
                        lead={item.lead}
                        active={item.active}
                        dirty={item.dirty}
                        shared={item.shared}
                        onSelect={item.onSelect}
                        onClose={item.onClose}
                        menu={item.menu}
                        drop={over?.key === item.key ? (over.after ? "after" : "before") : undefined}
                        dragProps={dragProps(item.key)}
                    />
                ))}
            </div>
            {crowded ? (
                <DropdownMenu modal={false}>
                    <Tip label={t("tabs.all")}>
                        <DropdownMenuTrigger asChild>
                            <Button
                                variant="ghost"
                                size="icon-xs"
                                aria-label={t("tabs.all")}
                                className="text-subtle-foreground hover:text-foreground"
                            >
                                <ChevronDown aria-hidden className="size-4" />
                            </Button>
                        </DropdownMenuTrigger>
                    </Tip>
                    <DropdownMenuContent align="end" className="max-h-96 w-72">
                        {items.map((item) => (
                            <DropdownMenuItem key={item.key} title={item.hint} onSelect={item.onSelect}>
                                <span aria-hidden className="grid size-4 shrink-0 place-items-center">
                                    {item.lead}
                                </span>
                                <span className={cn("min-w-0 flex-1 truncate", item.active && "font-medium")}>
                                    {item.label}
                                </span>
                            </DropdownMenuItem>
                        ))}
                    </DropdownMenuContent>
                </DropdownMenu>
            ) : null}
        </>
    );
}
