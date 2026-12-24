import { type LucideIcon, MoreHorizontal } from "lucide-react";
import * as React from "react";
import { DesignLink, useDesign } from "../provider.js";
import { Button } from "../ui/button.js";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "../ui/dropdown-menu.js";
import { cn } from "../utils.js";
import { pageTitle } from "./bits.js";
import { type MaybeAction, MoreMenuItems, type RowAction } from "./data-table.js";

export interface PageHeaderProps {
    title: React.ReactNode;
    actions?: React.ReactNode;
    children?: React.ReactNode;
    /** 标题下的一句说明：这一页管什么（窄屏隐藏）；分区页都写，换页时正文起点不变。 */
    description?: React.ReactNode;
    className?: string;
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

/** 页头更多菜单（"⋯"），复用 RowAction 分组规则；无有效项时隐藏。 */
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

/** 同组页面的链接行（SectionTabs），由外框按地址给出；有它时页头以它为标题，页名不再另写一遍。 */
export const PageSections = React.createContext<React.ReactNode>(null);

/** 页头：标题与操作一行，说明在标题下方；随整页滚动。放不进一行时操作整组落到下一行。 */
export function PageHeader({ title, actions, children, description, className }: PageHeaderProps) {
    const sections = React.useContext(PageSections);
    return (
        <header data-page-header="" className={cn("flex shrink-0 flex-col gap-3", className)}>
            <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-2">
                <div className={cn("min-w-0 flex-1", sections ? "basis-auto" : "basis-48")}>
                    {sections}
                    <h1 className={sections ? "sr-only" : cn(pageTitle, "truncate text-foreground")}>{title}</h1>
                    {/* 说明不参与定宽，长短不影响操作是否换行 */}
                    {description ? (
                        <p
                            data-page-description=""
                            className="mt-1 w-0 min-w-full truncate text-sm text-muted-foreground max-md:hidden"
                        >
                            {description}
                        </p>
                    ) : null}
                </div>
                {actions && (
                    <div className="flex max-w-full flex-wrap items-center gap-2 max-md:has-[input]:w-full [&>*]:max-w-full">
                        {actions}
                    </div>
                )}
            </div>
            {children}
        </header>
    );
}
