import type { LucideIcon } from "lucide-react";
import { Slot } from "radix-ui";
import { isValidElement } from "react";
import type * as React from "react";
import { cn } from "../utils.js";

/** 全站统一的五档状态色调。 */
export type StatusTone = "neutral" | "live" | "success" | "warning" | "danger";

const BASE =
    "inline-flex h-5 w-fit shrink-0 items-center gap-1.5 text-xs leading-none whitespace-nowrap [&>svg]:pointer-events-none [&>svg]:size-3 [&>svg]:shrink-0";

const PILL = "justify-center gap-1 overflow-hidden rounded-full border border-transparent px-2";

const SIZES = {
    default: "",
    sm: "h-[18px] text-2xs [&>svg]:size-2.5",
};

/**
 * 分类标签（outline）是发丝边的胶囊；其余是状态，只有图形加文字，不铺底也不描边。
 * 越需要人处理越响：正常与停用是次级灰，运行中与待处理是正墨配彩色图形，失败连文字一起上色。
 */
const VARIANTS = {
    outline: `${PILL} border-border text-muted-foreground`,
    neutral: "text-muted-foreground",
    live: "text-foreground",
    success: "text-muted-foreground [&>svg]:text-success",
    warning: "text-foreground [&>svg]:text-warning",
    danger: "font-medium text-danger",
} satisfies Record<StatusTone | "outline", string>;

/** 计数胶囊：待处理与故障铺淡底，其余只有发丝边或浅灰底。 */
const COUNTS = {
    outline: "border-border text-muted-foreground",
    neutral: "bg-fill-strong text-muted-foreground",
    warning: "border-warning-line/40 bg-warning-subtle font-medium text-warning",
    danger: "border-danger-line/40 bg-danger-subtle font-medium text-danger",
};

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
            className={cn(
                BASE,
                VARIANTS[variant],
                SIZES[size],
                variant === "outline" && size === "sm" && "px-1.5",
                className,
            )}
            {...props}
        >
            {asChild ? null : isValidElement(Icon) ? Icon : <Icon aria-hidden />}
            {children}
        </Comp>
    );
}

/** 无图标的等宽数字计数徽标。 */
function CountBadge({
    className,
    variant = "outline",
    size = "default",
    children,
    ...props
}: Omit<BadgeProps, "icon" | "asChild" | "variant"> & { variant?: keyof typeof COUNTS }) {
    return (
        <span
            data-slot="badge"
            data-variant={variant}
            className={cn(
                BASE,
                PILL,
                COUNTS[variant],
                SIZES[size],
                size === "sm" && "px-1.5",
                "tabular-nums",
                className,
            )}
            {...props}
        >
            {children}
        </span>
    );
}

export { Badge, CountBadge };
