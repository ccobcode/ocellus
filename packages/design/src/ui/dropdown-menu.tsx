import { DropdownMenu as DropdownMenuPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";

/** 菜单与下拉共用的外框、行与分隔线：圆角 8px 套 4px，与 6px 的控件同级；行内文字离外缘 11px，与 32px 高的触发器里的文字对齐。 */
export const menuContent =
    "z-50 min-w-[8rem] max-w-[calc(100vw-1rem)] overflow-hidden rounded-lg popover-surface p-1 text-popover-foreground";
/** 行的几何，不含状态：cmdk 的行总带 data-disabled="false"，状态由各原语自己写。 */
export const menuRow =
    "relative flex min-w-0 max-w-full items-center gap-2 rounded-sm px-1.5 py-1.5 text-sm outline-none select-none";
export const menuItem = cn(
    menuRow,
    "focus:bg-fill focus:text-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50 data-[inset]:pl-7.5 data-[variant=destructive]:text-destructive data-[variant=destructive]:focus:bg-destructive/10",
);
export const menuSeparator = "-mx-1 my-1 h-px bg-border";
/** 行尾的附注（计数）。 */
export const menuNote = "shrink-0 text-xs font-normal tabular-nums text-subtle-foreground";

const DropdownMenu = DropdownMenuPrimitive.Root;
const DropdownMenuTrigger = DropdownMenuPrimitive.Trigger;

function DropdownMenuContent({
    className,
    sideOffset = 4,
    ...props
}: React.ComponentProps<typeof DropdownMenuPrimitive.Content>) {
    return (
        <DropdownMenuPrimitive.Portal>
            <DropdownMenuPrimitive.Content
                data-slot="dropdown-menu-content"
                sideOffset={sideOffset}
                className={cn(menuContent, className)}
                {...props}
            />
        </DropdownMenuPrimitive.Portal>
    );
}

function DropdownMenuItem({
    className,
    inset,
    variant = "default",
    ...props
}: React.ComponentProps<typeof DropdownMenuPrimitive.Item> & {
    inset?: boolean;
    variant?: "default" | "destructive";
}) {
    return (
        <DropdownMenuPrimitive.Item
            data-slot="dropdown-menu-item"
            data-inset={inset}
            data-variant={variant}
            className={cn(menuItem, className)}
            {...props}
        />
    );
}

function DropdownMenuLabel({ className, ...props }: React.ComponentProps<typeof DropdownMenuPrimitive.Label>) {
    return (
        <DropdownMenuPrimitive.Label
            data-slot="dropdown-menu-label"
            className={cn("px-1.5 py-1 text-2xs font-medium text-subtle-foreground", className)}
            {...props}
        />
    );
}

function DropdownMenuSeparator({ className, ...props }: React.ComponentProps<typeof DropdownMenuPrimitive.Separator>) {
    return (
        <DropdownMenuPrimitive.Separator
            data-slot="dropdown-menu-separator"
            className={cn(menuSeparator, className)}
            {...props}
        />
    );
}

export {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuLabel,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
};
