import { CheckIcon, ChevronDownIcon } from "lucide-react";
import { Select as SelectPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";
import { menuContent, menuItem, menuNote } from "./dropdown-menu.js";
import { control } from "./input.js";

const Select = SelectPrimitive.Root;
const SELECT_EMPTY_VALUE = "__ocellus_select_empty__";

const SelectValue = SelectPrimitive.Value;

/** 下拉触发器共用样式（SearchSelect 与 FilterSearchSelect 复用）；打开时与聚焦时同一道品牌色边框。 */
const selectTrigger = cn(
    control,
    "flex h-8 min-h-8 w-full min-w-0 max-w-full items-center justify-between gap-2 pl-2.5 pr-2 data-[state=open]:border-ring text-left text-sm whitespace-nowrap data-[placeholder]:text-subtle-foreground [&>span:first-child]:min-w-0 [&>span:first-child]:truncate",
);

function SelectTrigger({ className, children, ...props }: React.ComponentProps<typeof SelectPrimitive.Trigger>) {
    return (
        <SelectPrimitive.Trigger data-slot="select-trigger" className={cn(selectTrigger, className)} {...props}>
            {children}
            <SelectPrimitive.Icon asChild>
                <ChevronDownIcon className="size-4 shrink-0 opacity-50" />
            </SelectPrimitive.Icon>
        </SelectPrimitive.Trigger>
    );
}

function SelectContent({
    className,
    children,
    position = "popper",
    align = "start",
    sideOffset = 4,
    ...props
}: React.ComponentProps<typeof SelectPrimitive.Content>) {
    return (
        <SelectPrimitive.Portal>
            <SelectPrimitive.Content
                data-slot="select-content"
                className={cn(
                    menuContent,
                    "relative max-h-[min(24rem,var(--radix-select-content-available-height,calc(100dvh-1rem)))] w-(--radix-select-trigger-width) p-0",
                    className,
                )}
                position={position}
                align={align}
                sideOffset={sideOffset}
                {...props}
            >
                <SelectPrimitive.Viewport className="p-1">{children}</SelectPrimitive.Viewport>
            </SelectPrimitive.Content>
        </SelectPrimitive.Portal>
    );
}

/** note 是行尾的附注（计数），只在列表里出现，不进触发器。 */
function SelectItem({
    className,
    children,
    note,
    ...props
}: React.ComponentProps<typeof SelectPrimitive.Item> & { note?: React.ReactNode }) {
    return (
        <SelectPrimitive.Item
            data-slot="select-item"
            className={cn(
                menuItem,
                "w-full data-[state=checked]:font-medium [&>[data-slot=select-item-text]]:min-w-0 [&>[data-slot=select-item-text]]:flex-1 [&>[data-slot=select-item-text]]:truncate",
                className,
            )}
            {...props}
        >
            <SelectPrimitive.ItemText
                data-slot="select-item-text"
                title={typeof children === "string" ? children : undefined}
            >
                {children}
            </SelectPrimitive.ItemText>
            {note != null && <span className={menuNote}>{note}</span>}
            <span className="size-4 shrink-0">
                <SelectPrimitive.ItemIndicator>
                    <CheckIcon className="size-4" />
                </SelectPrimitive.ItemIndicator>
            </span>
        </SelectPrimitive.Item>
    );
}

export { SELECT_EMPTY_VALUE, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, selectTrigger };
