import { Command as CommandPrimitive } from "cmdk";
import { CheckIcon, SearchIcon } from "lucide-react";
import type * as React from "react";
import { MenuEmpty } from "../components/empty-state.js";
import { cn } from "../utils.js";
import { menuRow } from "./dropdown-menu.js";

function Command({ className, ...props }: React.ComponentProps<typeof CommandPrimitive>) {
    return (
        <CommandPrimitive
            data-slot="command"
            className={cn(
                "flex h-full min-h-0 w-full min-w-0 max-w-full max-h-[var(--radix-popover-content-available-height)] flex-col overflow-hidden rounded-md bg-transparent text-popover-foreground",
                className,
            )}
            {...props}
        />
    );
}

function CommandInput({ className, ...props }: React.ComponentProps<typeof CommandPrimitive.Input>) {
    return (
        <div
            data-slot="command-input-wrapper"
            className="flex h-9 min-w-0 max-w-full shrink-0 items-center gap-2 border-b px-2.5"
        >
            <SearchIcon className="size-4 shrink-0 opacity-50" />
            <CommandPrimitive.Input
                data-slot="command-input"
                className={cn(
                    "flex h-full min-w-0 max-w-full flex-1 rounded-md bg-transparent text-ellipsis text-sm outline-hidden placeholder:text-subtle-foreground disabled:cursor-not-allowed disabled:opacity-50",
                    className,
                )}
                {...props}
            />
        </div>
    );
}

function CommandList({ className, ...props }: React.ComponentProps<typeof CommandPrimitive.List>) {
    return (
        <CommandPrimitive.List
            data-slot="command-list"
            className={cn(
                "min-h-0 max-h-[300px] min-w-0 max-w-full flex-1 scroll-py-1 p-1 overflow-x-hidden overflow-y-auto",
                className,
            )}
            {...props}
        />
    );
}

function CommandEmpty({ children, ...props }: React.ComponentProps<typeof CommandPrimitive.Empty>) {
    return (
        <CommandPrimitive.Empty data-slot="command-empty" {...props}>
            <MenuEmpty>{children}</MenuEmpty>
        </CommandPrimitive.Empty>
    );
}

function CommandGroup({ className, ...props }: React.ComponentProps<typeof CommandPrimitive.Group>) {
    return (
        <CommandPrimitive.Group
            data-slot="command-group"
            className={cn(
                "min-w-0 max-w-full text-foreground [&:not(:first-child)]:mt-2 [&_[cmdk-group-heading]]:px-1.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground",
                className,
            )}
            {...props}
        />
    );
}

/** checked 有值时行尾留出对勾的位置，选中的行加重并打勾；不传是没有选中态的行（命令）。 */
function CommandItem({
    className,
    checked,
    children,
    ...props
}: React.ComponentProps<typeof CommandPrimitive.Item> & { checked?: boolean }) {
    return (
        <CommandPrimitive.Item
            data-slot="command-item"
            aria-checked={checked}
            className={cn(
                menuRow,
                "w-full overflow-hidden data-[disabled=true]:pointer-events-none data-[disabled=true]:opacity-50 data-[selected=true]:bg-fill data-[selected=true]:text-foreground aria-checked:font-medium [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4 [&_svg:not([class*='text-'])]:text-muted-foreground",
                className,
            )}
            {...props}
        >
            {children}
            {checked === undefined ? null : (
                <span className="size-4 shrink-0">{checked && <CheckIcon className="size-4 text-foreground" />}</span>
            )}
        </CommandPrimitive.Item>
    );
}

export { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList };
