import { CountBadge, cn, LiveEye, navItem, navItemIdle, navItemOn, navLabel } from "@ocellus/design";
import { ChevronRight, type LucideIcon } from "lucide-react";
import type * as React from "react";
import { Link, usePathname } from "@/navigation";
import { useT } from "@/i18n";
import { type NavBadge, type NavGroup, type NavItem, navText } from "@/window/sidebar/sidebar-items";

function matchLength(pathname: string, item: NavItem): number {
    if (item.sections) return Math.max(-1, ...item.sections.map((section) => matchLength(pathname, section)));
    const { url, match } = item;
    const hit = match ? match(pathname) : pathname === url || pathname.startsWith(`${url}/`);
    return hit ? url.length : -1;
}

export function NavItemBody({
    icon: Glyph,
    label,
    badge,
    drill,
}: {
    icon: LucideIcon;
    label: string;
    badge?: NavBadge;
    drill?: boolean;
}) {
    return (
        <>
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
            {drill ? (
                <ChevronRight
                    aria-hidden
                    className="size-3.5 shrink-0 text-subtle-foreground transition-transform group-hover/nav:translate-x-0.5 group-hover/nav:text-foreground"
                />
            ) : null}
        </>
    );
}

export function NavLink({
    href,
    active = false,
    onClick,
    icon,
    label,
    badge,
    drill,
}: {
    href: string;
    active?: boolean;
    onClick?: () => void;
    icon: LucideIcon;
    label: string;
    badge?: NavBadge;
    drill?: boolean;
}) {
    return (
        <Link
            href={href}
            onClick={onClick}
            aria-current={active ? "page" : undefined}
            className={cn(navItem, "group/nav h-8", active ? navItemOn : navItemIdle)}
        >
            <NavItemBody icon={icon} label={label} badge={badge} drill={drill} />
        </Link>
    );
}

export function NavSection({ label, children }: { label?: string; children: React.ReactNode }) {
    return (
        <section aria-label={label} className="flex shrink-0 flex-col gap-0.5">
            {label ? <div className={navLabel}>{label}</div> : null}
            <div className="flex flex-col gap-px">{children}</div>
        </section>
    );
}

export function NavMain({ groups: all, onNavigate }: { groups: NavGroup[]; onNavigate?: () => void }) {
    const pathname = usePathname();
    const t = useT();
    const groups = all.filter((group) => group.items.length > 0);
    // 前缀重叠时仅高亮匹配最长的导航项。
    let activeID: string | null = null;
    let activeLen = -1;
    for (const group of groups) {
        for (const item of group.items) {
            const len = matchLength(pathname, item);
            if (len > activeLen) {
                activeLen = len;
                activeID = item.id;
            }
        }
    }
    return (
        <nav aria-label={t("nav.label")} className="flex flex-col gap-3 py-1">
            {groups.map((group) => (
                <NavSection key={group.id} label={group.label ? t(group.label) : undefined}>
                    {group.items.map((item) => (
                        <NavLink
                            key={item.id}
                            href={item.url}
                            active={item.id === activeID}
                            onClick={onNavigate}
                            icon={item.icon}
                            label={navText(item, t)}
                            badge={item.badge}
                            drill={item.drill}
                        />
                    ))}
                </NavSection>
            ))}
        </nav>
    );
}
