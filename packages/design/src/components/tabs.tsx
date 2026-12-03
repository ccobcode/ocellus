import { Tabs as TabsPrimitive } from "radix-ui";
import type * as React from "react";
import { cn } from "../utils.js";

/** 面板标签页 (Radix Tabs); variant 支持 line(下划线) 与 frame(框顶栏). */
export function Tabs({
    value,
    onValueChange,
    className,
    children,
    ...props
}: Omit<React.ComponentProps<typeof TabsPrimitive.Root>, "value" | "onValueChange" | "defaultValue"> & {
    value: string;
    onValueChange: (value: string) => void;
}) {
    return (
        <TabsPrimitive.Root value={value} onValueChange={onValueChange} className={cn("min-w-0", className)} {...props}>
            {children}
        </TabsPrimitive.Root>
    );
}

export function TabsList({
    variant = "line",
    ariaLabel,
    className,
    children,
}: {
    variant?: "line" | "frame";
    ariaLabel: string;
    className?: string;
    children: React.ReactNode;
}) {
    return (
        <TabsPrimitive.List
            aria-label={ariaLabel}
            data-tabs={variant}
            className={cn(
                "group/tabs flex min-w-0 items-center overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden",
                variant === "line" ? "gap-5" : "flex-wrap gap-1",
                className,
            )}
        >
            {children}
        </TabsPrimitive.List>
    );
}

export function TabsTrigger({
    value,
    count,
    className,
    children,
}: {
    value: string;
    count?: number | string;
    className?: string;
    children: React.ReactNode;
}) {
    return (
        <TabsPrimitive.Trigger
            value={value}
            className={cn(
                "flex shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap outline-none transition-colors focus-ring disabled:cursor-not-allowed disabled:opacity-50",
                "group-data-[tabs=line]/tabs:h-8 group-data-[tabs=line]/tabs:rounded-t-sm group-data-[tabs=line]/tabs:border-b-2 group-data-[tabs=line]/tabs:border-transparent group-data-[tabs=line]/tabs:text-sm group-data-[tabs=line]/tabs:font-medium group-data-[tabs=line]/tabs:text-muted-foreground group-data-[tabs=line]/tabs:hover:text-foreground group-data-[tabs=line]/tabs:data-[state=active]:border-foreground group-data-[tabs=line]/tabs:data-[state=active]:text-foreground",
                "group-data-[tabs=frame]/tabs:rounded-md group-data-[tabs=frame]/tabs:px-2.5 group-data-[tabs=frame]/tabs:py-1 group-data-[tabs=frame]/tabs:text-xs group-data-[tabs=frame]/tabs:text-muted-foreground group-data-[tabs=frame]/tabs:hover:text-foreground group-data-[tabs=frame]/tabs:data-[state=active]:bg-background group-data-[tabs=frame]/tabs:data-[state=active]:font-medium group-data-[tabs=frame]/tabs:data-[state=active]:text-foreground group-data-[tabs=frame]/tabs:data-[state=active]:shadow-2xs",
                className,
            )}
        >
            {children}
            {count != null ? (
                <span className="text-xs font-normal tabular-nums text-subtle-foreground">{count}</span>
            ) : null}
        </TabsPrimitive.Trigger>
    );
}

export function TabsContent({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Content>) {
    return <TabsPrimitive.Content className={cn("min-w-0 outline-none", className)} {...props} />;
}
