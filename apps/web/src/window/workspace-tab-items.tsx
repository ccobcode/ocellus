import * as React from "react";
import { WindowTab } from "@/window/window-tab";

export const TAB_DRAG = "application/x-ocellus-tab";

export interface TabItem {
    key: string;
    label: string;
    hint: string;
    lead: React.ReactNode;
    active: boolean;
    dirty?: boolean;
    side?: boolean;
    shared?: boolean;
    onSelect: () => void;
    onClose?: () => void;
    menu?: React.ReactNode;
}

export function WorkspaceTabItems({
    items: list,
    onMove,
}: {
    items: () => TabItem[];
    onMove: (key: string, target: string, after: boolean) => void;
}) {
    const items = list();
    const bar = React.useRef<HTMLDivElement>(null);
    const [dragging, setDragging] = React.useState<string | null>(null);
    const [over, setOver] = React.useState<{ key: string; after: boolean } | null>(null);
    const activeKeys = items
        .filter((item) => item.active)
        .map((item) => item.key)
        .join(",");

    // biome-ignore lint/correctness/useExhaustiveDependencies: 当前标签或标签数量变化时滚动至当前标签
    React.useEffect(() => {
        bar.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" });
    }, [activeKeys, items.length]);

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

    const firstSide = items.findIndex((item) => item.side);
    return (
        <div ref={bar} data-panel-tabs data-area="editor" className="contents">
            {items.map((item, i) => (
                <React.Fragment key={item.key}>
                    {i === firstSide && i > 0 ? (
                        <span aria-hidden data-tab-group-rule className="mx-1 h-4 w-px shrink-0 bg-border" />
                    ) : null}
                    <WindowTab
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
                </React.Fragment>
            ))}
        </div>
    );
}
