import { Tooltip as TooltipPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";
import { returningFocus } from "./focus-return.js";

function TooltipProvider({ delayDuration = 200, ...props }: React.ComponentProps<typeof TooltipPrimitive.Provider>) {
    return <TooltipPrimitive.Provider data-slot="tooltip-provider" delayDuration={delayDuration} {...props} />;
}

function Tooltip({ ...props }: React.ComponentProps<typeof TooltipPrimitive.Root>) {
    return <TooltipPrimitive.Root data-slot="tooltip" {...props} />;
}

function TooltipTrigger({ onFocus, ...props }: React.ComponentProps<typeof TooltipPrimitive.Trigger>) {
    return (
        <TooltipPrimitive.Trigger
            data-slot="tooltip-trigger"
            onFocus={(e) => {
                onFocus?.(e);
                // 浮层关闭把焦点还给触发钮时不弹提示, 否则提示会一直挂到失焦
                if (returningFocus()) e.preventDefault();
            }}
            {...props}
        />
    );
}

function TooltipContent({
    className,
    sideOffset = 4,
    children,
    ...props
}: React.ComponentProps<typeof TooltipPrimitive.Content>) {
    return (
        <TooltipPrimitive.Portal>
            <TooltipPrimitive.Content
                data-slot="tooltip-content"
                sideOffset={sideOffset}
                className={cn(
                    "z-50 w-fit max-w-[min(20rem,calc(100vw-1rem))] rounded-md bg-foreground px-2.5 py-1 text-xs wrap-anywhere text-background animate-in fade-in-0 data-[state=closed]:animate-out data-[state=closed]:fade-out-0",
                    className,
                )}
                {...props}
            >
                <div className="min-w-0 max-w-full max-h-[min(20rem,calc(var(--radix-tooltip-content-available-height,100dvh)-1rem))] overflow-y-auto wrap-anywhere">
                    {children}
                </div>
                <TooltipPrimitive.Arrow className="z-50 size-2 translate-y-[calc(-50%_-_1px)] rotate-45 rounded-2xs bg-foreground fill-foreground" />
            </TooltipPrimitive.Content>
        </TooltipPrimitive.Portal>
    );
}

export { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger };
