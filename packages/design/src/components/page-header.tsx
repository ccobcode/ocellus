import { ArrowLeft, type LucideIcon, MoreHorizontal } from "lucide-react";
import * as React from "react";
import { DesignLink, useDesign } from "../provider.js";
import { Button } from "../ui/button.js";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "../ui/dropdown-menu.js";
import { cn } from "../utils.js";
import { chromeSurface } from "./bits.js";
import { type MaybeAction, MoreMenuItems, type RowAction } from "./data-table.js";

export interface PageHeaderProps {
    title: React.ReactNode;
    actions?: React.ReactNode;
    leading?: React.ReactNode;
    children?: React.ReactNode;
    /** true 回退历史 (兜底 "/"), 字符串指定兜底地址, 函数自定义处理. */
    back?: boolean | string | (() => void);
    backLabel?: React.ReactNode;
    /** 替代标题位置的标签组 (SectionTabs), 原 title 转为 sr-only. */
    sections?: React.ReactNode;
    /** 根页面标题下方副说明 (窄屏隐藏). */
    description?: React.ReactNode;
    className?: string;
}

function BackPill({ back, label }: { back: true | string | (() => void); label?: React.ReactNode }) {
    const { t } = useDesign();
    return (
        <BackButton
            fallback={typeof back === "string" ? back : undefined}
            onClick={typeof back === "function" ? back : undefined}
            label={label ?? t("common.back")}
            className={chromeSurface}
        />
    );
}

export function BackButton({
    fallback,
    label,
    className,
    onClick,
    ...props
}: {
    fallback?: string;
    label?: React.ReactNode;
    className?: string;
    onClick?: () => void;
} & Omit<React.ComponentProps<typeof Button>, "onClick" | "children" | "variant" | "size">) {
    const { router, t } = useDesign();
    const ref = React.useRef<HTMLButtonElement>(null);

    const back = onClick ?? (() => router.back(fallback || "/"));

    return (
        <Button
            ref={ref}
            variant="ghost"
            size={label ? "sm" : "icon-xs"}
            onClick={back}
            aria-label={typeof label === "string" ? label : t("common.back.label")}
            title={t("common.back")}
            className={cn(
                label
                    ? "h-8 shrink-0 gap-1.5 rounded-full px-3 text-xs font-medium text-muted-foreground hover:text-foreground"
                    : "-ml-1 size-7 shrink-0 text-muted-foreground hover:text-foreground",
                className,
            )}
            {...props}
        >
            <ArrowLeft className="size-3.5 shrink-0" />
            {label}
        </Button>
    );
}

export function HeaderAction({
    icon: Icon,
    children,
    primary = false,
    href,
    spin = false,
    className,
    ...props
}: {
    icon: LucideIcon;
    children: React.ReactNode;
    primary?: boolean;
    href?: string;
    spin?: boolean;
} & Omit<React.ComponentProps<typeof Button>, "variant" | "size" | "asChild" | "children">) {
    const body = (
        <>
            <Icon className={cn("size-3.5", spin && "animate-spin")} aria-hidden />
            {children}
        </>
    );
    const variant = primary ? "default" : "outline";
    return href ? (
        <Button size="sm" variant={variant} className={cn("text-xs", className)} asChild {...props}>
            <DesignLink href={href}>{body}</DesignLink>
        </Button>
    ) : (
        <Button size="sm" variant={variant} className={cn("text-xs", className)} {...props}>
            {body}
        </Button>
    );
}

/** 页头更多菜单 ("⋯"), 复用 RowAction 分组规则; 无有效项时隐藏. */
export function HeaderMenu({ items }: { items: MaybeAction[] }) {
    const { t } = useDesign();
    const shown = items.filter((a): a is RowAction => !!a);
    if (shown.length === 0) return null;
    return (
        <DropdownMenu>
            <DropdownMenuTrigger asChild>
                <Button
                    variant="outline"
                    size="sm"
                    aria-label={t("common.more")}
                    title={t("common.more")}
                    className="px-2"
                >
                    <MoreHorizontal className="size-3.5" aria-hidden />
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-44">
                <MoreMenuItems items={shown} />
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

export function PageTitle({
    title,
    search,
    actions,
    back,
    backLabel,
    as: Heading = "h1",
    className,
}: Omit<PageHeaderProps, "children" | "leading" | "description"> & { as?: "h1" | "h2"; search?: React.ReactNode }) {
    return (
        <div className={cn("flex min-h-8 min-w-0 items-center gap-2.5", search && "shrink-0 flex-wrap", className)}>
            {back ? <BackPill back={back} label={backLabel} /> : null}
            <div className={cn("flex min-w-0 items-baseline gap-2.5", search ? "flex-auto" : "flex-1")}>
                <Heading
                    className={cn(
                        "truncate font-semibold tracking-tight text-foreground",
                        search ? "text-xl" : "max-w-[60%] shrink-0 text-lg",
                    )}
                >
                    {title}
                </Heading>
            </div>
            {search || actions ? (
                <div
                    className={cn(
                        "flex shrink-0 flex-wrap items-center justify-end gap-2 [&>*]:max-w-full",
                        search ? "ml-auto min-w-0 shrink max-md:w-full" : "max-w-[60%]",
                    )}
                >
                    {search ? <div className="min-w-36 shrink max-md:w-full md:w-55">{search}</div> : null}
                    {actions}
                </div>
            ) : null}
        </div>
    );
}

/** 页头; 窄屏吸顶并带底边, 紧邻 Bands 时隐藏底边避免双线. */
export function PageHeader({
    title,
    actions,
    leading,
    children,
    back,
    backLabel,
    sections,
    description,
    className,
}: PageHeaderProps) {
    return (
        <header
            data-page-header=""
            className={cn(
                "sticky top-0 z-10 flex shrink-0 flex-col gap-2 border-b border-border-subtle bg-background px-5 py-3.5 md:static md:z-auto md:gap-3 md:border-0 md:pt-5 md:pb-0",
                "[&:has(+[data-bands])]:border-b-transparent",
                className,
            )}
        >
            <div className="flex min-h-8 min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-2 md:flex-nowrap md:items-center md:gap-2.5">
                <div className="flex min-w-0 flex-1 basis-80 flex-col gap-0.5 md:basis-auto md:flex-row md:items-baseline md:gap-2.5">
                    <div className="flex min-w-0 items-center gap-2 md:max-w-[60%] md:shrink-0 md:gap-2.5">
                        {leading}
                        {back ? <BackPill back={back} label={backLabel} /> : null}
                        {sections ? (
                            <>
                                {sections}
                                <h1 className="sr-only">{title}</h1>
                            </>
                        ) : (
                            <h1 className="min-w-0 truncate text-xl font-semibold tracking-tight text-foreground">
                                {title}
                            </h1>
                        )}
                    </div>
                </div>
                {/* 为标题预留 12rem 后其余宽度归操作区, 避免不同系统字体下过早折行 */}
                {actions && (
                    <div className="flex max-w-full flex-wrap items-center gap-2 md:max-w-[calc(100%-12rem)] md:shrink-0 md:justify-end [&>*]:max-w-full">
                        {actions}
                    </div>
                )}
            </div>
            {description ? (
                <p data-page-description="" className="-mt-1.5 truncate text-sm text-muted-foreground max-md:hidden">
                    {description}
                </p>
            ) : null}
            {children}
        </header>
    );
}
