import { clsx } from "clsx";
import { Loader2 } from "lucide-react";
import { Slot } from "radix-ui";
import { Children, type ComponentProps } from "react";
import { cn } from "../utils.js";

const BASE =
    "inline-flex min-w-0 max-w-full shrink-0 items-center overflow-hidden justify-center gap-2 rounded-md text-sm font-medium whitespace-nowrap transition-colors outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 cursor-pointer disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4";

const VARIANTS = {
    default: "bg-primary text-primary-foreground hover:bg-primary/90",
    destructive:
        "bg-destructive text-white hover:bg-destructive/90 focus-visible:ring-destructive/20 dark:bg-destructive/60 dark:focus-visible:ring-destructive/40",
    outline:
        "border bg-background hover:bg-accent hover:text-accent-foreground dark:border-input dark:bg-input/30 dark:hover:bg-input/50",
    secondary: "bg-secondary text-secondary-foreground hover:bg-secondary/80",
    ghost: "hover:bg-accent hover:text-accent-foreground dark:hover:bg-accent/50",
    link: "text-primary transition-opacity hover:opacity-80",
};

const SIZES = {
    default: "h-9 px-4 py-2 has-[>svg]:px-3",
    xs: "h-6 gap-1 rounded-md px-2 text-xs has-[>svg]:px-1.5 [&_svg:not([class*='size-'])]:size-3",
    sm: "h-8 gap-1.5 rounded-md px-3 has-[>svg]:px-2.5",
    lg: "h-10 rounded-md px-6 has-[>svg]:px-4",
    icon: "size-8 rounded-md",
    "icon-xs": "size-6 rounded-md [&_svg:not([class*='size-'])]:size-3",
    "icon-md": "size-7 rounded-lg",
    "icon-sm": "size-8",
    "icon-lg": "size-10",
};

interface ButtonStyle {
    variant?: keyof typeof VARIANTS;
    size?: keyof typeof SIZES;
    muted?: boolean;
}

function buttonClass({
    variant = "default",
    size = "default",
    muted,
    className,
}: ButtonStyle & { className?: string }) {
    return clsx(BASE, VARIANTS[variant], SIZES[size], muted && "text-subtle-foreground", className);
}

export interface ButtonProps extends ComponentProps<"button">, ButtonStyle {
    asChild?: boolean;
    busy?: boolean;
}

function Button({
    className,
    variant = "default",
    size = "default",
    asChild = false,
    busy = false,
    muted = false,
    children,
    disabled,
    type,
    ...props
}: ButtonProps) {
    const Comp = asChild ? Slot.Root : "button";

    return (
        <Comp
            data-slot="button"
            data-variant={variant}
            data-size={size}
            disabled={disabled || busy}
            aria-busy={busy || undefined}
            type={asChild ? undefined : (type ?? "button")}
            className={cn(buttonClass({ variant, size, muted, className }))}
            {...props}
        >
            {asChild ? (
                children
            ) : (
                <>
                    {busy && <Loader2 className="animate-spin" />}
                    {Children.map(children, (child) =>
                        typeof child === "number" || (typeof child === "string" && child.trim()) ? (
                            <span className="min-w-0 truncate" title={String(child)}>
                                {child}
                            </span>
                        ) : (
                            child
                        ),
                    )}
                </>
            )}
        </Comp>
    );
}

export { Button };
