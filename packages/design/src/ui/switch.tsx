import { Switch as SwitchPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";

function Switch({ className, ...props }: React.ComponentProps<typeof SwitchPrimitive.Root>) {
    return (
        <SwitchPrimitive.Root
            data-slot="switch"
            className={cn(
                "peer inline-flex h-[18px] w-8 shrink-0 items-center rounded-full border border-transparent transition-colors outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:bg-primary data-[state=unchecked]:bg-input",
                className,
            )}
            {...props}
        >
            <SwitchPrimitive.Thumb
                data-slot="switch-thumb"
                className="pointer-events-none block size-3.5 rounded-full bg-white ring-0 transition-transform data-[state=checked]:bg-primary-foreground duration-150 ease-out data-[state=checked]:translate-x-[15px] data-[state=unchecked]:translate-x-px"
            />
        </SwitchPrimitive.Root>
    );
}

export { Switch };
