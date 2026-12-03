import { Popover as PopoverPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";
import { useFocusReturn } from "./focus-return.js";

const Popover = PopoverPrimitive.Root;
const PopoverTrigger = PopoverPrimitive.Trigger;

function PopoverContent({
    className,
    align = "center",
    sideOffset = 4,
    onOpenAutoFocus,
    onCloseAutoFocus,
    ...props
}: React.ComponentProps<typeof PopoverPrimitive.Content>) {
    const focus = useFocusReturn({ onOpenAutoFocus, onCloseAutoFocus });
    return (
        <PopoverPrimitive.Portal>
            <PopoverPrimitive.Content
                data-slot="popover-content"
                align={align}
                sideOffset={sideOffset}
                className={cn(
                    "z-50 w-72 min-w-0 max-w-[calc(100vw-1rem)] max-h-[min(32rem,var(--radix-popover-content-available-height,calc(100dvh-2rem)))] overflow-x-hidden overflow-y-auto rounded-2xl popover-surface p-4 text-popover-foreground outline-none",
                    className,
                )}
                {...props}
                {...focus}
            />
        </PopoverPrimitive.Portal>
    );
}

export { Popover, PopoverContent, PopoverTrigger };
