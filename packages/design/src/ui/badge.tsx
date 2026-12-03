import type { LucideIcon } from "lucide-react";
import { Slot } from "radix-ui";
import { isValidElement } from "react";
import type * as React from "react";
import { cn } from "../utils.js";

/** 全站统一的五档状态色调. */
export type StatusTone = "neutral" | "live" | "success" | "warning" | "danger";

export const TONE_TEXT: Record<StatusTone, string> = {
    neutral: "text-muted-foreground",
    live: "text-live",
    success: "text-success",
    warning: "text-warning",
    danger: "text-danger",
};

/** 胶囊标签样式: 彩色变体仅用于 StatusTone, 描述性标签用 outline; 纯数字计数见 CountBadge. */
const BASE =
    "inline-flex h-5 w-fit shrink-0 items-center justify-center gap-1 overflow-hidden rounded-full border border-transparent px-2 text-xs leading-none font-medium whitespace-nowrap transition-[color,box-shadow] focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40 [&>svg]:pointer-events-none [&>svg]:size-3 [&>svg]:shrink-0";

const SIZES = {
    default: "",
    sm: "h-[18px] gap-1 px-1.5 text-2xs [&>svg]:size-2.5",
};

const VARIANTS = {
    outline: "border-border text-foreground [a&]:hover:bg-accent [a&]:hover:text-accent-foreground",
    neutral: "bg-secondary text-muted-foreground [a&]:hover:bg-secondary/90",
    live: "bg-live-subtle text-live border-live/25",
    success: "bg-success-subtle text-success border-success-line/40",
    warning: "bg-warning-subtle text-warning border-warning-line/40",
    danger: "bg-danger-subtle text-danger border-danger-line/40",
} satisfies Record<StatusTone | "outline", string>;

export type BadgeVariant = keyof typeof VARIANTS;

export interface BadgeProps extends React.ComponentProps<"span"> {
    variant?: BadgeVariant;
    size?: keyof typeof SIZES;
    icon: LucideIcon | React.ReactElement;
    asChild?: boolean;
}

function Badge({
    className,
    variant = "outline",
    size = "default",
    icon: Icon,
    asChild = false,
    children,
    ...props
}: BadgeProps) {
    const Comp = asChild ? Slot.Root : "span";

    return (
        <Comp
            data-slot="badge"
            data-variant={variant}
            className={cn(BASE, VARIANTS[variant], SIZES[size], className)}
            {...props}
        >
            {asChild ? null : isValidElement(Icon) ? Icon : <Icon aria-hidden />}
            {children}
        </Comp>
    );
}

/** 无图标的等宽数字计数徽标. */
function CountBadge({
    className,
    variant = "outline",
    size = "default",
    children,
    ...props
}: Omit<BadgeProps, "icon" | "asChild">) {
    return (
        <span
            data-slot="badge"
            data-variant={variant}
            className={cn(BASE, VARIANTS[variant], SIZES[size], "tabular-nums", className)}
            {...props}
        >
            {children}
        </span>
    );
}

export { Badge, CountBadge };
