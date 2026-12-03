import { Check, Copy, type LucideIcon } from "lucide-react";
import * as React from "react";
import { useDesignT } from "../provider.js";
import { Button } from "../ui/button.js";
import { Tooltip, TooltipContent, TooltipTrigger } from "../ui/tooltip.js";
import { cn } from "../utils.js";

function useCopy(value: string) {
    const [done, setDone] = React.useState(false);
    const timer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    React.useEffect(
        () => () => {
            clearTimeout(timer.current);
            setDone(false);
        },
        [],
    );
    const copy = async () => {
        try {
            await navigator.clipboard.writeText(value);
        } catch {
            return;
        }
        setDone(true);
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setDone(false), 1500);
    };
    return { done, copy };
}

function CopyTrigger({
    hint,
    done,
    onCopy,
    children,
}: {
    hint: React.ReactNode;
    done: boolean;
    onCopy: () => void;
    children: React.ReactElement;
}) {
    const t = useDesignT();
    const trigger = React.useRef<HTMLButtonElement>(null);
    const pressing = React.useRef(false);
    const closeOnRelease = React.useRef(false);
    const [open, setOpen] = React.useState(false);
    return (
        <Tooltip
            open={open || done}
            onOpenChange={(next) => {
                closeOnRelease.current = !next && pressing.current;
                if (!closeOnRelease.current) setOpen(next);
            }}
        >
            <TooltipTrigger
                ref={trigger}
                asChild
                onPointerDown={() => {
                    pressing.current = true;
                    const release = (ev: PointerEvent) => {
                        pressing.current = false;
                        const over = trigger.current?.contains(document.elementFromPoint(ev.clientX, ev.clientY));
                        if (closeOnRelease.current && !over) setOpen(false);
                        closeOnRelease.current = false;
                    };
                    document.addEventListener("pointerup", release, { once: true });
                }}
                onClick={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    onCopy();
                }}
            >
                {children}
            </TooltipTrigger>
            <TooltipContent
                onPointerDownOutside={(e) => {
                    if (e.target instanceof Node && trigger.current?.contains(e.target)) e.preventDefault();
                }}
                className="max-w-[min(36rem,90vw)]"
            >
                {done ? t("copy.done") : hint}
            </TooltipContent>
        </Tooltip>
    );
}

export function CopyButton({
    value,
    label,
    className,
    icon: Icon = Copy,
}: {
    value: string;
    label?: string;
    className?: string;
    icon?: LucideIcon;
}) {
    const t = useDesignT();
    const { done, copy } = useCopy(value);
    const hint = label ?? t("copy.label");
    return (
        <CopyTrigger hint={hint} done={done} onCopy={copy}>
            <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={hint}
                className={cn("shrink-0 text-subtle-foreground hover:text-foreground", className)}
            >
                {done ? <Check className="size-3 text-success" /> : <Icon className="size-3" />}
            </Button>
        </CopyTrigger>
    );
}
