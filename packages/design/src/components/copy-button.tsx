import { Check, Copy, type LucideIcon } from "lucide-react";
import * as React from "react";
import { useDesignT } from "../provider.js";
import { Button } from "../ui/button.js";
import { Tooltip, TooltipContent, TooltipTrigger } from "../ui/tooltip.js";
import { CopiedStatus, useCopied } from "../use-copied.js";
import { cn } from "../utils.js";
import { HeaderAction } from "./page-header.js";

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
    const { copied, copy } = useCopied();
    const done = copied !== null;
    const hint = label ?? t("copy.label");
    return (
        <CopyTrigger hint={hint} done={done} onCopy={() => void copy(value)}>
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

/** 页头的复制操作: 复制成功时按钮图标就地换成对勾, 文案与宽度不变; value 可异步取得, 取不到 (null) 时不复制. */
export function CopyAction({
    value,
    primary,
    children,
}: {
    value: string | (() => Promise<string | null>);
    primary?: boolean;
    children: React.ReactNode;
}) {
    const { copied, copy } = useCopied();
    return (
        <>
            <HeaderAction
                icon={copied === null ? Copy : Check}
                primary={primary}
                onClick={async () => {
                    const text = typeof value === "string" ? value : await value();
                    if (text !== null) await copy(text);
                }}
            >
                {children}
            </HeaderAction>
            <CopiedStatus copied={copied !== null} />
        </>
    );
}

/**
 * 记录的标题: 单行截断, 所在行长短标题等高; 悬停 (原生提示) 看全文, 点击复制全文.
 * 复制成功时标题后的对勾亮起; 对勾位常驻 (未复制时不可见), 亮起不挤动标题与同行元素.
 */
export function CopyTitle({ text, className }: { text: string; className?: string }) {
    const { copied, copy } = useCopied();
    return (
        <>
            <button
                type="button"
                title={text}
                onClick={() => void copy(text)}
                className={cn(
                    "focus-ring inline-flex min-w-0 max-w-full cursor-copy items-center gap-1.5 rounded-xs text-left",
                    className,
                )}
            >
                <span className="min-w-0 truncate">{text}</span>
                <Check
                    aria-hidden
                    className={cn("size-[0.85em] shrink-0 text-success", copied === null && "invisible")}
                />
            </button>
            <CopiedStatus copied={copied !== null} />
        </>
    );
}
