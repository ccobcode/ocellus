import * as React from "react";
import { Switch } from "../ui/switch.js";
import { cn } from "../utils.js";

export function SwitchField({
    label,
    hint,
    checked,
    onCheckedChange,
    disabled,
    className,
}: {
    label: React.ReactNode;
    hint?: React.ReactNode;
    checked: boolean;
    onCheckedChange: (checked: boolean) => void;
    disabled?: boolean;
    className?: string;
}) {
    const id = React.useId();
    return (
        <div data-switch-field="" className={cn("flex min-w-0 items-start gap-2.5", className)}>
            <Switch id={id} checked={checked} onCheckedChange={onCheckedChange} disabled={disabled} className="mt-px" />
            <label
                htmlFor={id}
                className={cn("flex min-w-0 flex-col gap-0.5 select-none", disabled ? "opacity-50" : "cursor-pointer")}
            >
                <span className="text-sm text-foreground">{label}</span>
                {hint ? <span className="text-xs leading-relaxed text-muted-foreground">{hint}</span> : null}
            </label>
        </div>
    );
}
