import { CountBadge, cn, LiveEye, navItem, navItemIdle, navItemOn, navLabel } from "@ocellus/design";
import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { Link, usePathname } from "@/navigation";
import { useT } from "@/i18n";
import { type NavBadge, type NavGroup, type NavItem, navText } from "@/window/sidebar/sidebar-items";

function matchLength(pathname: string, item: NavItem): number {
    const { url, match, sections = [] } = item;
    const hit = match ? match(pathname) : pathname === url || pathname.startsWith(`${url}/`);
    return Math.max(hit ? url.length : -1, ...sections.map((section) => matchLength(pathname, section)));
}

/** 导航项；near 表示当前页在它下面的某一条里，文字转为正墨而不铺底色。 */
export function NavLink({
    href,
    active = false,
    near = false,
    onClick,
    icon: Glyph,
    label,
    badge,
}: {
    href: string;
    active?: boolean;
    near?: boolean;
    onClick?: () => void;
    icon: LucideIcon;
    label: string;
    badge?: NavBadge;
}) {
    return (
        <Link
            href={href}
            onClick={onClick}
            aria-current={active ? "page" : undefined}
            data-near={near || undefined}
            className={cn(navItem, "h-8", active ? navItemOn : navItemIdle, near && "text-foreground")}
        >
            {badge?.working ? (
                <LiveEye size={16} className="shrink-0" />
            ) : (
                <Glyph className="size-4 shrink-0" aria-hidden />
            )}
            <span className="min-w-0 flex-1 truncate text-left">{label}</span>
            {badge ? (
                <CountBadge size="sm" variant={badge.tone} title={badge.hint} data-nav-badge={badge.tone}>
                    <span aria-hidden>{badge.value}</span>
                    <span className="sr-only">{badge.hint}</span>
                </CountBadge>
            ) : null}
        </Link>
    );
}

export function NavMain({
    label,
    groups,
    under,
    near,
    onNavigate,
}: {
    label: string;
    groups: NavGroup[];
    /** 某一项下面的附属清单（组织名单）。 */
    under?: (item: NavItem) => React.ReactNode;
    /** 当前页落在某项附属清单里时，该项让出高亮。 */
    near?: string;
    onNavigate?: () => void;
}) {
    const pathname = usePathname();
    const t = useT();
    // 前缀重叠时仅高亮匹配最长的导航项
    const hits = groups
        .flatMap((group) => group.items)
        .map((item) => ({ id: item.id, length: matchLength(pathname, item) }));
    const best = hits.reduce((a, b) => (b.length > a.length ? b : a), { id: "", length: -1 });
    return (
        <nav aria-label={label} className="flex flex-col gap-3 py-1">
            {groups.map((group) => {
                const heading = group.label ? t(group.label) : undefined;
                return (
                    <section key={group.id} aria-label={heading} className="flex shrink-0 flex-col gap-0.5">
                        {heading ? <div className={navLabel}>{heading}</div> : null}
                        <div className="flex flex-col gap-px">
                            {group.items.map((item) => (
                                <React.Fragment key={item.id}>
                                    <NavLink
                                        href={item.url}
                                        active={item.id === best.id && item.id !== near}
                                        near={item.id === near}
                                        onClick={onNavigate}
                                        icon={item.icon}
                                        label={navText(item, t)}
                                        badge={item.badge}
                                    />
                                    {under?.(item)}
                                </React.Fragment>
                            ))}
                        </div>
                    </section>
                );
            })}
        </nav>
    );
}
