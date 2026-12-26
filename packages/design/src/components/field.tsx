import type * as React from "react";
import { Label } from "../ui/label.js";
import { cn } from "../utils.js";

export function Field({
    label,
    htmlFor,
    required,
    hint,
    error,
    className,
    right,
    children,
}: {
    label: React.ReactNode;
    htmlFor?: string;
    required?: boolean;
    hint?: React.ReactNode;
    error?: React.ReactNode;
    className?: string;
    right?: React.ReactNode;
    children: React.ReactNode;
}) {
    return (
        <div className={cn("flex min-w-0 max-w-full flex-col gap-1", className)}>
            <div className="flex min-w-0 items-baseline justify-between gap-2">
                <Label htmlFor={htmlFor} required={required}>
                    {label}
                </Label>
                {right ? (
                    <span className="min-w-0 max-w-[50%] truncate text-xs leading-4 text-muted-foreground">
                        {right}
                    </span>
                ) : null}
            </div>
            {children}
            {error ? (
                <p className="min-w-0 max-w-full text-xs wrap-anywhere text-destructive">{error}</p>
            ) : hint ? (
                <p className="min-w-0 max-w-full text-xs wrap-anywhere text-muted-foreground">{hint}</p>
            ) : null}
        </div>
    );
}
