import type * as React from "react";
import { cn } from "../utils.js";
import { control } from "./input.js";

function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
    return (
        <textarea
            data-slot="textarea"
            className={cn(
                control,
                "block min-h-16 max-h-48 w-full min-w-0 max-w-full shrink-0 resize-y overflow-y-auto text-ellipsis whitespace-pre-wrap wrap-anywhere px-2.5 py-1.5 field-sizing-content placeholder-shown:overflow-x-hidden",
                className,
            )}
            {...props}
        />
    );
}

export { Textarea };
