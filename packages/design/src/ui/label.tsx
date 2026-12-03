import * as React from "react";
import { cn } from "../utils.js";

export const Label = React.forwardRef<
    HTMLLabelElement,
    React.LabelHTMLAttributes<HTMLLabelElement> & { required?: boolean }
>(({ className, required, children, ...props }, ref) => (
    // biome-ignore lint/a11y/noLabelWithoutControl: 由调用方以 htmlFor 关联控件
    <label
        ref={ref}
        className={cn(
            "block min-w-0 max-w-full wrap-anywhere text-xs font-medium leading-4 text-foreground",
            className,
        )}
        {...props}
    >
        {children}
        {required && (
            <span className="ml-0.5 text-destructive" aria-hidden>
                *
            </span>
        )}
    </label>
));
Label.displayName = "Label";
