import { ChevronRight, Loader2 } from "lucide-react";
import * as React from "react";
import { DesignLink } from "../provider.js";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "../ui/collapsible.js";
import { cn, selectedIn } from "../utils.js";
import { Kbd, listItemAction, rowAction, rowMeta, Tip } from "./bits.js";

export const listLineHead =
    "-mx-2 flex w-[calc(100%+1rem)] min-w-0 items-center gap-3 rounded-md px-2 py-2.5 text-left outline-none transition-colors hover:bg-fill active:bg-fill-strong focus-ring focus-visible:ring-inset";

export function ListLine({
    as = "ul",
    topBorder = false,
    className,
    children,
    ...rest
}: {
    as?: "ul" | "div";
    topBorder?: boolean;
    className?: string;
    children: React.ReactNode;
} & React.HTMLAttributes<HTMLElement>) {
    const Comp = as;
    return (
        <Comp
            data-list-line=""
            className={cn(
                "flex min-w-0 flex-col",
                topBorder
                    ? "border-t border-border [&>*]:border-b [&>*]:border-border-subtle"
                    : "[&>*+*]:border-t [&>*+*]:border-border-subtle",
                className,
            )}
            {...(rest as Record<string, unknown>)}
        >
            {children}
        </Comp>
    );
}

export function ListLineRow({
    as = "li",
    href,
    onClick,
    open: controlledOpen,
    onOpenChange,
    selected,
    onSelect,
    selectLabel,
    lead,
    title,
    sub,
    body,
    meta,
    actions,
    hideActionsWhenOpen = false,
    chevron,
    chevronSlot = false,
    align = "center",
    disabled = false,
    hint,
    children,
    className,
    triggerClassName,
    contentClassName,
    triggerProps,
    ...rest
}: {
    as?: "li" | "div";
    ref?: React.Ref<HTMLElement>;
    href?: string;
    onClick?: () => void;
    open?: boolean;
    onOpenChange?: (open: boolean) => void;
    selected?: boolean;
    onSelect?: () => void;
    selectLabel?: string;
    lead?: React.ReactNode;
    title?: React.ReactNode;
    sub?: React.ReactNode;
    body?: React.ReactNode;
    meta?: React.ReactNode;
    actions?: React.ReactNode;
    hideActionsWhenOpen?: boolean;
    chevron?: boolean;
    chevronSlot?: boolean;
    align?: "center" | "start";
    disabled?: boolean;
    hint?: string;
    children?: React.ReactNode;
    className?: string;
    triggerClassName?: string;
    contentClassName?: string;
    triggerProps?: Record<string, unknown>;
} & Omit<React.HTMLAttributes<HTMLElement>, "title" | "onClick" | "onSelect">) {
    const [uncontrolledOpen, setUncontrolledOpen] = React.useState(false);
    const isExpandable = children !== undefined || onOpenChange !== undefined;
    const isOpen = controlledOpen ?? uncontrolledOpen;
    const setOpen = (next: boolean) => {
        if (controlledOpen === undefined) setUncontrolledOpen(next);
        onOpenChange?.(next);
    };

    const selecting = onSelect !== undefined;
    const showChevron = chevron ?? isExpandable;
    const hasActions = Boolean(actions) && !selecting && !(hideActionsWhenOpen && isOpen);
    const interactive = !disabled && (selecting || Boolean(href) || Boolean(onClick) || isExpandable);

    const guardSelection = (e: React.MouseEvent<HTMLElement>) => {
        if (selectedIn(e.currentTarget)) {
            e.preventDefault();
            e.stopPropagation();
            return true;
        }
        return false;
    };

    const trailing =
        meta !== undefined || showChevron || chevronSlot ? (
            <span
                className={cn(
                    "ml-auto flex shrink-0 items-center gap-1.5 text-xs tabular-nums text-muted-foreground",
                    align === "start" && "h-[19px]",
                    hasActions && cn(rowMeta, "pointer-coarse:invisible", isOpen && "invisible"),
                )}
            >
                {meta}
                {showChevron ? (
                    <ChevronRight
                        aria-hidden
                        className={cn(
                            "size-3.5 shrink-0 text-subtle-foreground transition-transform duration-150",
                            isOpen && "rotate-90",
                        )}
                    />
                ) : chevronSlot ? (
                    <span aria-hidden className="size-3.5 shrink-0" />
                ) : null}
            </span>
        ) : null;

    const inner = (
        <>
            {lead}
            {body ?? (
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    {title !== undefined ? (
                        <span className="min-w-0 text-sm font-medium text-foreground">{title}</span>
                    ) : null}
                    {sub}
                </span>
            )}
            {trailing}
        </>
    );

    const triggerCls = cn(
        "flex min-w-0 flex-1 gap-3 rounded-md px-2 py-2.5 text-left outline-none focus-ring focus-visible:ring-inset",
        align === "start" ? "items-start" : "items-center",
        interactive && "cursor-pointer",
        disabled && "opacity-60",
        hasActions && !trailing && "pr-12",
        triggerClassName,
    );

    const trigger = selecting ? (
        <label
            data-list-line-trigger=""
            title={hint}
            className={cn(triggerCls, "has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-brand/40")}
            {...triggerProps}
        >
            <input
                type="checkbox"
                checked={Boolean(selected)}
                aria-label={selectLabel}
                onChange={onSelect}
                className="sr-only"
            />
            {inner}
        </label>
    ) : href ? (
        <DesignLink
            data-list-line-trigger=""
            href={href}
            title={hint}
            onClick={(e) => {
                if (guardSelection(e)) return;
                onClick?.();
            }}
            className={triggerCls}
            {...triggerProps}
        >
            {inner}
        </DesignLink>
    ) : isExpandable ? (
        <CollapsibleTrigger
            data-list-line-trigger=""
            title={hint}
            disabled={disabled}
            onClick={(e) => {
                if (guardSelection(e)) return;
            }}
            className={triggerCls}
            {...triggerProps}
        >
            {inner}
        </CollapsibleTrigger>
    ) : onClick ? (
        <button
            data-list-line-trigger=""
            type="button"
            title={hint}
            disabled={disabled}
            onClick={(e) => {
                if (guardSelection(e)) return;
                onClick();
            }}
            className={triggerCls}
            {...triggerProps}
        >
            {inner}
        </button>
    ) : (
        <div data-list-line-trigger="" title={hint} className={triggerCls} {...triggerProps}>
            {inner}
        </div>
    );

    const head = (
        <div
            data-list-line-head=""
            className={cn(
                "relative -mx-2 flex w-[calc(100%+1rem)] min-w-0 rounded-md transition-colors",
                interactive && "hover:bg-fill has-[[data-list-line-trigger]:active]:bg-fill-strong",
                selected && "bg-emphasis",
            )}
        >
            {trigger}
            {hasActions ? (
                <div
                    data-list-line-actions=""
                    className={cn(
                        "pointer-events-none absolute right-2 flex items-center gap-0.5",
                        align === "start" ? "top-2" : "inset-y-0",
                        rowAction,
                        "group-hover/row:pointer-events-auto group-has-[:focus-visible]/row:pointer-events-auto group-has-[[data-state=open]]/row:pointer-events-auto pointer-coarse:pointer-events-auto pointer-coarse:opacity-100",
                        isOpen && "pointer-events-auto opacity-100",
                    )}
                >
                    {actions}
                </div>
            ) : null}
        </div>
    );

    const Comp = as;
    const rowCls = cn("group/row relative min-w-0", className);

    if (isExpandable) {
        return (
            <Collapsible open={isOpen} onOpenChange={setOpen} asChild>
                <Comp data-list-line-row="" className={rowCls} {...(rest as Record<string, unknown>)}>
                    {head}
                    {children !== undefined ? (
                        <CollapsibleContent data-list-line-content="" className={cn("pt-0.5 pb-3.5", contentClassName)}>
                            {children}
                        </CollapsibleContent>
                    ) : null}
                </Comp>
            </Collapsible>
        );
    }

    return (
        <Comp data-list-line-row="" className={rowCls} {...(rest as Record<string, unknown>)}>
            {head}
        </Comp>
    );
}

export function ListLineAction({
    icon: Icon,
    label,
    ariaLabel,
    hint,
    keyShortcuts,
    href,
    onClick,
    danger = false,
    disabled = false,
    busy = false,
    expanded,
}: {
    icon: React.ComponentType<{ className?: string }>;
    label: string;
    ariaLabel?: string;
    hint?: string;
    keyShortcuts?: string;
    href?: string;
    onClick?: (e: React.MouseEvent<HTMLElement>) => void;
    danger?: boolean;
    disabled?: boolean;
    busy?: boolean;
    expanded?: boolean;
}) {
    const tip = hint ? (
        <span className="flex items-center gap-1.5">
            {label}
            <Kbd>{hint}</Kbd>
        </span>
    ) : (
        label
    );
    const cls = cn(
        listItemAction,
        danger && "hover:text-danger",
        (disabled || busy) && "pointer-events-none opacity-50",
    );
    const glyph = busy ? <Loader2 className="size-3.5 animate-spin" /> : <Icon className="size-3.5" />;

    return (
        <Tip label={tip}>
            {href ? (
                <DesignLink href={href} aria-label={ariaLabel ?? label} onClick={onClick} className={cls}>
                    {glyph}
                </DesignLink>
            ) : (
                <button
                    type="button"
                    aria-label={ariaLabel ?? label}
                    aria-keyshortcuts={keyShortcuts}
                    aria-expanded={expanded}
                    disabled={disabled || busy}
                    onClick={onClick}
                    className={cls}
                >
                    {glyph}
                </button>
            )}
        </Tip>
    );
}

export type ListLineFact =
    | string
    | {
          text: string;
          icon?: React.ComponentType<{ className?: string }>;
          href?: string;
          className?: string;
      };

/** 一条事实的图标与文本 (单行, 放不下时省略). */
function FactText({ fact }: { fact: Exclude<ListLineFact, string> }) {
    const Icon = fact.icon;
    return (
        <span className="flex min-w-0 items-center gap-1">
            {Icon ? <Icon aria-hidden className="size-3 shrink-0" /> : null}
            {fact.href ? (
                <DesignLink
                    href={fact.href}
                    data-fact-link=""
                    className="focus-ring truncate rounded-xs underline-offset-3 hover:text-foreground hover:underline"
                >
                    {fact.text}
                </DesignLink>
            ) : (
                <span className="truncate">{fact.text}</span>
            )}
        </span>
    );
}

/**
 * 以 · 分隔的一行事实. 默认与 inline 固定一行高, 放不下的省略 (列表行);
 * wrap 时按需折行且每条完整显示, 用于卡片读数等不能丢事实的位置: 每条前缀分隔符,
 * 整体左移一个分隔符宽度并裁掉, 折到行首的分隔符因此不可见.
 */
export function ListLineFacts({
    facts,
    inline = false,
    wrap = false,
    className,
}: {
    facts: Array<ListLineFact | null | undefined | false | "">;
    inline?: boolean;
    wrap?: boolean;
    className?: string;
}) {
    const seen = new Map<string, number>();
    const items = facts
        .filter((f): f is ListLineFact => Boolean(f))
        .map((f) => (typeof f === "string" ? { text: f } : f))
        .map((f) => {
            const n = seen.get(f.text) ?? 0;
            seen.set(f.text, n + 1);
            return { ...f, key: n ? `${f.text}#${n}` : f.text };
        });
    if (!items.length) return null;
    const title = items.map((f) => f.text).join(" · ");
    if (wrap)
        return (
            <span
                data-list-line-facts=""
                data-wrap=""
                title={title}
                className={cn(
                    "block min-w-0 overflow-hidden text-xs leading-4 whitespace-nowrap text-muted-foreground",
                    className,
                )}
            >
                <span className="-ml-4 flex flex-wrap items-center">
                    {items.map((fact) => (
                        <span key={fact.key} className={cn("flex max-w-full min-w-0 items-center", fact.className)}>
                            <span aria-hidden className="w-4 shrink-0 text-center text-muted-foreground/50">
                                ·
                            </span>
                            <FactText fact={fact} />
                        </span>
                    ))}
                </span>
            </span>
        );
    return (
        <span
            data-list-line-facts=""
            title={title}
            className={cn(
                "flex h-4 min-w-0 items-center gap-x-1.5 overflow-hidden text-xs leading-4 whitespace-nowrap text-muted-foreground",
                inline ? "flex-nowrap" : "w-full flex-wrap",
                className,
            )}
        >
            {items.map((fact, i) => {
                const last = i === items.length - 1;
                return (
                    <span
                        key={fact.key}
                        className={cn(
                            "flex h-4 items-center gap-1.5",
                            last ? (inline ? "min-w-0 shrink" : "min-w-[4em] flex-1 basis-0") : "shrink-0",
                            fact.className,
                        )}
                    >
                        {i ? (
                            <span aria-hidden className="shrink-0 text-muted-foreground/50">
                                ·
                            </span>
                        ) : null}
                        <FactText fact={fact} />
                    </span>
                );
            })}
        </span>
    );
}

export function ListLineDetails({
    indent = false,
    footer,
    className,
    children,
}: {
    indent?: boolean;
    footer?: React.ReactNode;
    className?: string;
    children?: React.ReactNode;
}) {
    const hasBody = React.Children.toArray(children).some(Boolean);
    return (
        <div className={cn("flex min-w-0 flex-col gap-2.5", indent && "pl-7", className)}>
            {hasBody ? <div className="flex min-w-0 flex-col gap-2">{children}</div> : null}
            {footer ? (
                <div
                    className={cn(
                        "flex flex-wrap items-center gap-2",
                        hasBody && "border-t border-border-subtle pt-2.5",
                    )}
                >
                    {footer}
                </div>
            ) : null}
        </div>
    );
}
