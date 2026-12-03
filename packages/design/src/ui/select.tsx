import { CheckIcon, ChevronDownIcon } from "lucide-react";
import { Select as SelectPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";
import { control } from "./input.js";

const Select = SelectPrimitive.Root;
const SELECT_EMPTY_VALUE = "__ocellus_select_empty__";

const SelectValue = SelectPrimitive.Value;

/** 下拉触发器共用样式 (FilterSearchSelect 复用). */
const selectTrigger = cn(
    control,
    "flex h-8 min-h-8 w-full min-w-0 max-w-full items-center justify-between gap-2 pl-2.5 pr-2 focus-visible:border-ring text-left text-sm whitespace-nowrap data-[placeholder]:text-subtle-foreground [&>span:first-child]:min-w-0 [&>span:first-child]:truncate",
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
    ...props
}: React.ComponentProps<typeof SelectPrimitive.Content>) {
    return (
        <SelectPrimitive.Portal>
            <SelectPrimitive.Content
                data-slot="select-content"
                className={cn(
                    "relative z-50 max-h-[min(24rem,var(--radix-select-content-available-height,calc(100dvh-1rem)))] w-(--radix-select-trigger-width) min-w-[8rem] max-w-[calc(100vw-1rem)] overflow-hidden rounded-xl popover-surface p-1 text-popover-foreground",
                    className,
                )}
                position={position}
                align={align}
                {...props}
            >
                <SelectPrimitive.Viewport className="p-1">{children}</SelectPrimitive.Viewport>
            </SelectPrimitive.Content>
        </SelectPrimitive.Portal>
    );
}

function SelectItem({ className, children, ...props }: React.ComponentProps<typeof SelectPrimitive.Item>) {
    return (
        <SelectPrimitive.Item
            data-slot="select-item"
            className={cn(
                "relative flex w-full min-w-0 max-w-full items-center gap-2 rounded-md py-1.5 pl-2 pr-8 text-sm outline-none select-none focus:bg-muted focus:text-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&>[data-slot=select-item-text]]:min-w-0 [&>[data-slot=select-item-text]]:flex-1 [&>[data-slot=select-item-text]]:truncate",
                className,
            )}
            {...props}
        >
            <span className="absolute right-2 flex size-3.5 items-center justify-center">
                <SelectPrimitive.ItemIndicator>
                    <CheckIcon className="size-4" />
                </SelectPrimitive.ItemIndicator>
            </span>
            <SelectPrimitive.ItemText
                data-slot="select-item-text"
                title={typeof children === "string" ? children : undefined}
            >
                {children}
            </SelectPrimitive.ItemText>
        </SelectPrimitive.Item>
    );
}

export { SELECT_EMPTY_VALUE, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, selectTrigger };
