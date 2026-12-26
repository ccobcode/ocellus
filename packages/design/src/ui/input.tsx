import type * as React from "react";
import { cn } from "../utils.js";

/** 输入类控件共用基础外观。聚焦时边线换成品牌色；组合框（图标，按钮与输入框同在一个边框里）由里面的输入框带动。 */
export const control =
    "rounded-md border border-input bg-background text-sm transition-[color,box-shadow,border-color] outline-none placeholder:text-subtle-foreground focus-visible:border-ring has-[input:focus-visible]:border-ring disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-danger";

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
    return (
        <input
            type={type}
            data-slot="input"
            className={cn(control, "h-8 min-h-8 w-full min-w-0 max-w-full text-ellipsis px-2.5", className)}
            {...props}
        />
    );
}

function InputGroup({ className, ...props }: React.ComponentProps<"div">) {
    return (
        <div
            data-slot="input-group"
            className={cn(
                control,
                "flex h-8 min-h-8 w-full min-w-0 max-w-full items-center has-[input[aria-invalid=true]]:border-danger",
                className,
            )}
            {...props}
        />
    );
}

function InputGroupInput({ className, ...props }: React.ComponentProps<"input">) {
    return (
        <input
            data-slot="input-group-input"
            className={cn(
                "h-full w-full min-w-0 max-w-full flex-1 text-ellipsis bg-transparent px-2.5 outline-none placeholder:text-subtle-foreground disabled:cursor-not-allowed",
                className,
            )}
            {...props}
        />
    );
}

function InputGroupAddon({ className, children, ...props }: React.ComponentProps<"span">) {
    const text = typeof children === "string" || typeof children === "number";
    return (
        <span
            data-slot="input-group-addon"
            className={cn(
                "flex h-full min-w-0 shrink-0 items-center gap-0.5 px-2.5 text-xs whitespace-nowrap text-subtle-foreground has-[button]:px-1",
                text ? "max-w-[50%]" : "max-w-full",
                className,
            )}
            {...props}
        >
            {text ? (
                <span className="min-w-0 truncate" title={String(children)}>
                    {children}
                </span>
            ) : (
                children
            )}
        </span>
    );
}

function InputGroupButton({ className, type = "button", ...props }: React.ComponentProps<"button">) {
    return (
        <button
            type={type}
            data-slot="input-group-button"
            className={cn(
                "inline-flex h-6 min-w-6 items-center justify-center gap-1 rounded-sm px-1 text-xs text-subtle-foreground outline-none hover:bg-fill-strong hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/40 disabled:pointer-events-none disabled:opacity-40 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3.5",
                className,
            )}
            {...props}
        />
    );
}

function InputGroupDivider({ className }: { className?: string }) {
    return <span aria-hidden className={cn("h-4 w-px shrink-0 bg-border", className)} />;
}

export { Input, InputGroup, InputGroupAddon, InputGroupButton, InputGroupDivider, InputGroupInput };
