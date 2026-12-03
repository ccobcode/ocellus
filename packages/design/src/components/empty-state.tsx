import { AlertCircle, ChevronRight, HelpCircle, Inbox, type LucideIcon, RefreshCw, SearchX, X } from "lucide-react";
import type * as React from "react";
import { sentence } from "../i18n.js";
import { DesignLink, useDesignT } from "../provider.js";
import { Button } from "../ui/button.js";
import { cn } from "../utils.js";

const EMPTY_SIZE = {
    default: {
        box: "gap-3 px-6 py-12",
        tile: "size-14 rounded-2xl",
        glyph: "size-7",
        title: "text-sm",
        hint: "text-xs",
    },
    sm: { box: "gap-2 px-4 py-6", tile: "size-9 rounded-xl", glyph: "size-4.5", title: "text-xs", hint: "text-2xs" },
};

type EmptySize = keyof typeof EMPTY_SIZE;

export function EmptyState({
    icon: Glyph,
    tone,
    size = "default",
    title,
    hint,
    code,
    className,
    children,
}: {
    icon: LucideIcon;
    tone?: "error";
    size?: EmptySize;
    title: React.ReactNode;
    hint?: React.ReactNode;
    code?: React.ReactNode;
    className?: string;
    children?: React.ReactNode;
}) {
    const s = EMPTY_SIZE[size];
    return (
        <div className={cn("my-auto flex flex-col items-center justify-center text-center", s.box, className)}>
            <span
                className={cn(
                    "flex shrink-0 items-center justify-center",
                    s.tile,
                    tone === "error" ? "bg-danger-subtle text-danger" : "bg-brand-subtle text-brand-text",
                )}
            >
                <Glyph className={s.glyph} strokeWidth={1.5} aria-hidden />
            </span>
            <div className="flex max-w-md flex-col items-center">
                <p className={cn("font-medium text-foreground", s.title)}>{title}</p>
                {hint && <p className={cn("mt-1 max-w-sm text-balance text-subtle-foreground", s.hint)}>{hint}</p>}
                {code && (
                    <div className="mt-2.5 w-full max-w-md rounded-lg border border-border bg-muted/60 px-3 py-2 text-center">
                        <code className="block select-all break-all text-center font-mono text-xs leading-relaxed text-muted-foreground">
                            {code}
                        </code>
                    </div>
                )}
            </div>
            {children && <div className="mt-2 flex items-center gap-2">{children}</div>}
        </div>
    );
}

/** 段内单行空状态 (行高 40px); loading 时在原位渲染骨架线. */
export function BandEmpty({
    glyph,
    action,
    loading = false,
    className,
    children,
}: {
    glyph?: React.ReactNode;
    action?: React.ReactNode;
    loading?: boolean;
    className?: string;
    children?: React.ReactNode;
}) {
    return (
        <div
            data-band-empty={loading ? undefined : ""}
            role={loading ? undefined : "status"}
            aria-busy={loading || undefined}
            className={cn("flex min-h-10 min-w-0 items-center gap-3 text-sm text-muted-foreground", className)}
        >
            {glyph && !loading ? (
                <span className="flex size-6 shrink-0 items-center justify-center">{glyph}</span>
            ) : null}
            {loading ? (
                <span className="skeleton h-2 w-2/5" />
            ) : (
                <>
                    <span className="min-w-0 truncate">{children}</span>
                    {action}
                </>
            )}
        </div>
    );
}

export function EmptyAction({
    href,
    onClick,
    children,
}: {
    href?: string;
    onClick?: () => void;
    children: React.ReactNode;
}) {
    const cls =
        "group/action focus-ring inline-flex shrink-0 cursor-pointer items-center gap-0.5 rounded-sm text-foreground";
    const body = (
        <>
            {children}
            <ChevronRight
                aria-hidden
                className="size-3.5 text-subtle-foreground transition-transform group-hover/action:translate-x-0.5 group-hover/action:text-foreground"
            />
        </>
    );
    return href ? (
        <DesignLink href={href} className={cls}>
            {body}
        </DesignLink>
    ) : (
        <button type="button" onClick={onClick} className={cls}>
            {body}
        </button>
    );
}

export function ListEmpty(
    props: { size?: EmptySize | "line"; className?: string } & (
        | { kind: "never"; noun: string; hint?: React.ReactNode; action?: React.ReactNode; icon?: LucideIcon }
        | { kind: "filtered"; query?: string; onClear?: () => void }
        | { kind: "error"; message?: string; onRetry?: () => void }
        | { kind: "missing"; noun: string; id?: string; hint?: React.ReactNode; action?: React.ReactNode }
    ),
) {
    const t = useDesignT();
    const { size, className } = props;
    if (size === "line") return <ListEmptyLine {...props} />;
    switch (props.kind) {
        case "never":
            return (
                <EmptyState
                    icon={props.icon ?? Inbox}
                    size={size}
                    title={t("list.never", { noun: props.noun })}
                    hint={props.hint}
                    className={className}
                >
                    {props.action}
                </EmptyState>
            );
        case "filtered":
            return (
                <EmptyState
                    icon={SearchX}
                    size={size}
                    title={t("list.filtered.title")}
                    code={props.query ? t("list.filtered.query", { query: props.query }) : undefined}
                    className={className}
                >
                    {props.onClear && (
                        <Button variant="secondary" size="sm" onClick={props.onClear}>
                            <X className="size-3.5" />
                            {t("list.filtered.clear")}
                        </Button>
                    )}
                </EmptyState>
            );
        case "error":
            return (
                <EmptyState
                    icon={AlertCircle}
                    tone="error"
                    size={size}
                    title={t("list.error.title")}
                    code={props.message}
                    className={className}
                >
                    {props.onRetry && (
                        <Button variant="outline" size="sm" onClick={props.onRetry}>
                            <RefreshCw className="size-3.5" />
                            {t("common.retry")}
                        </Button>
                    )}
                </EmptyState>
            );
        case "missing":
            return (
                <EmptyState
                    icon={HelpCircle}
                    size={size}
                    title={sentence(t("list.missing", { noun: props.noun }))}
                    hint={props.hint}
                    code={props.id}
                    className={className}
                >
                    {props.action}
                </EmptyState>
            );
    }
}

function ListEmptyLine(props: React.ComponentProps<typeof ListEmpty>) {
    const t = useDesignT();
    const { className } = props;
    switch (props.kind) {
        case "never":
            return (
                <BandEmpty action={props.action} className={className}>
                    {t("list.never", { noun: props.noun })}
                </BandEmpty>
            );
        case "filtered":
            return (
                <BandEmpty
                    glyph={<SearchX className="size-4 text-subtle-foreground" aria-hidden />}
                    action={
                        props.onClear && <EmptyAction onClick={props.onClear}>{t("list.filtered.clear")}</EmptyAction>
                    }
                    className={className}
                >
                    {props.query ? t("list.filtered.query", { query: props.query }) : t("list.filtered.title")}
                </BandEmpty>
            );
        case "error":
            return (
                <BandEmpty
                    glyph={<AlertCircle className="size-4 text-danger" aria-hidden />}
                    action={props.onRetry && <EmptyAction onClick={props.onRetry}>{t("common.retry")}</EmptyAction>}
                    className={className}
                >
                    <span title={props.message}>
                        {props.message ? t("list.error.inline", { message: props.message }) : t("list.error.title")}
                    </span>
                </BandEmpty>
            );
        case "missing":
            return (
                <BandEmpty action={props.action} className={className}>
                    {sentence(t("list.missing", { noun: props.noun }))}
                </BandEmpty>
            );
    }
}

export function EmptyRow({
    icon: Glyph,
    title,
    className,
    children,
}: {
    icon: LucideIcon;
    title?: string;
    className?: string;
    children: React.ReactNode;
}) {
    return (
        <div
            title={title}
            className={cn(
                "flex h-8 min-w-0 shrink-0 items-center gap-2 rounded-lg border border-dashed border-border px-2.5 text-xs text-subtle-foreground",
                className,
            )}
        >
            <Glyph className="size-3.5 shrink-0" aria-hidden />
            <span className="min-w-0 truncate">{children}</span>
        </div>
    );
}

export function MenuEmpty({
    icon: Glyph = SearchX,
    className,
    children,
}: {
    icon?: LucideIcon;
    className?: string;
    children?: React.ReactNode;
}) {
    const t = useDesignT();
    return (
        <div
            role="status"
            className={cn(
                "flex flex-col items-center justify-center gap-1.5 px-3 py-5 text-center text-xs text-subtle-foreground",
                className,
            )}
        >
            <Glyph className="size-4" strokeWidth={1.75} aria-hidden />
            <span className="text-balance">{children ?? t("list.filtered.title")}</span>
        </div>
    );
}

export function InlineError({
    message,
    onRetry,
    className,
}: {
    message: string;
    onRetry?: () => void;
    className?: string;
}) {
    const t = useDesignT();
    return (
        <p role="alert" className={cn("text-xs text-danger", className)}>
            {t("list.error.inline", { message })}
            {onRetry && (
                <>
                    {" "}
                    <button
                        type="button"
                        onClick={onRetry}
                        className="cursor-pointer text-brand-text underline underline-offset-2 hover:opacity-80"
                    >
                        {t("common.retry")}
                    </button>
                </>
            )}
        </p>
    );
}
