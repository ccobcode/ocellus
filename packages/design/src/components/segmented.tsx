import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { cn } from "../utils.js";

export interface SegmentedOption<T extends string> {
    value: T;
    label: string;
    icon?: LucideIcon;
    count?: number | string;
    separator?: boolean;
}

export function Segmented<T extends string>({
    value,
    options,
    onChange,
    ariaLabel,
    className,
    disabled,
}: {
    value: T;
    options: SegmentedOption<T>[];
    onChange: (v: T) => void;
    ariaLabel: string;
    className?: string;
    disabled?: boolean;
}) {
    return (
        <fieldset
            data-segmented=""
            disabled={disabled}
            className={cn(
                "m-0 inline-flex min-h-8 w-fit min-w-0 max-w-full items-center gap-0.5 overflow-x-auto rounded-full bg-muted p-0.5 disabled:opacity-45 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden",
                className,
            )}
        >
            <legend className="sr-only">{ariaLabel}</legend>
            {options.map((o) => {
                const active = o.value === value;
                const Icon = o.icon;
                return (
                    <React.Fragment key={o.value}>
                        {o.separator && <span aria-hidden className="mx-0.5 h-4 w-px shrink-0 bg-border" />}
                        <button
                            type="button"
                            aria-pressed={active}
                            onClick={() => onChange(o.value)}
                            className={cn(
                                "inline-flex h-7 shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-full px-3 text-xs font-medium transition-colors duration-150 outline-none focus-ring",
                                active
                                    ? "bg-background text-foreground"
                                    : "text-muted-foreground hover:bg-fill hover:text-foreground",
                            )}
                        >
                            {Icon && <Icon className="size-3.5 shrink-0" />}
                            {o.label}
                            {o.count != null && (
                                <span className="text-xs font-normal tabular-nums text-subtle-foreground">
                                    {o.count}
                                </span>
                            )}
                        </button>
                    </React.Fragment>
                );
            })}
        </fieldset>
    );
}
