import type * as React from "react";
import { cn } from "../utils.js";

const BASE =
    "relative grid w-full grid-cols-[0_minmax(0,1fr)] items-start gap-y-0.5 rounded-xl px-3.5 py-2.5 text-sm has-[>svg]:grid-cols-[calc(var(--spacing)*4)_minmax(0,1fr)] has-[>svg]:gap-x-2.5 [&>svg]:size-4 [&>svg]:translate-y-0.5 [&>svg]:text-current";

const VARIANTS = {
    default: "bg-sidebar text-foreground",
    info: "bg-info-subtle text-info *:data-[slot=alert-description]:text-info/90",
    warning: "bg-warning-subtle text-warning *:data-[slot=alert-description]:text-warning/90",
    destructive: "bg-danger-subtle text-danger *:data-[slot=alert-description]:text-danger/90",
};

function Alert({
    className,
    variant = "default",
    ...props
}: React.ComponentProps<"div"> & { variant?: keyof typeof VARIANTS }) {
    return <div data-slot="alert" role="alert" className={cn(BASE, VARIANTS[variant], className)} {...props} />;
}

function AlertTitle({ className, ...props }: React.ComponentProps<"div">) {
    return (
        <div
            data-slot="alert-title"
            className={cn("col-start-2 line-clamp-1 min-h-4 font-medium tracking-tight", className)}
            {...props}
        />
    );
}

function AlertDescription({ className, ...props }: React.ComponentProps<"div">) {
    return (
        <div
            data-slot="alert-description"
            className={cn(
                "col-start-2 grid min-w-0 grid-cols-[minmax(0,1fr)] justify-items-start gap-1 text-sm wrap-anywhere text-muted-foreground [&_p]:leading-relaxed [&>*]:max-w-full",
                className,
            )}
            {...props}
        />
    );
}

export { Alert, AlertDescription, AlertTitle };
