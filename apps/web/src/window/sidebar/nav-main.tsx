import { cn, navItem, navItemIdle, navItemLead, navItemOn } from "@ocellus/design";
import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { Link } from "@/navigation";
import { NavMarks } from "@/window/sidebar/nav-marks";
import type { NavBadge, NavBlock, NavEntry } from "@/window/sidebar/sidebar-items";

function NavLink({
    href,
    active = false,
    lead,
    onClick,
    icon: Glyph,
    label,
    badge,
    count,
    live,
}: {
    href: string;
    active?: boolean;
    /** 首块的项：正墨加重，行高多一档。 */
    lead: boolean;
    onClick?: () => void;
    icon: LucideIcon;
    label: string;
    badge?: NavBadge;
    count?: NavEntry["count"];
    live?: string;
}) {
    return (
        <Link
            href={href}
            onClick={onClick}
            aria-current={active ? "page" : undefined}
            className={cn(
                navItem,
                lead ? "h-8 font-medium" : "h-7 max-md:h-8",
                active ? navItemOn : lead ? navItemLead : navItemIdle,
            )}
        >
            <Glyph className="size-4 shrink-0" aria-hidden />
            <span className="min-w-0 flex-1 truncate text-left">{label}</span>
            <NavMarks badge={badge} count={count} live={live} />
        </Link>
    );
}

/** 窄屏抽屉里的导航：每个页面各占一行，逐块平铺，current 为当前页。首块最常用，没有小标题，正墨加重；其余各块有小标题，淡墨、行距收紧。 */
export function NavMain({
    label,
    blocks,
    current,
    onNavigate,
}: {
    label: string;
    blocks: NavBlock[];
    current?: string;
    onNavigate?: () => void;
}) {
    const nav = React.useRef<HTMLElement>(null);
    // 导航比窗口高时把当前项滚入可见范围；插件分区晚到会把它推下去，随高度变化再滚一次
    // biome-ignore lint/correctness/useExhaustiveDependencies: 换页后重新定位
    React.useEffect(() => {
        const el = nav.current;
        if (!el) return;
        const watch = new ResizeObserver(() =>
            el.querySelector('[aria-current="page"]')?.scrollIntoView({ block: "nearest" }),
        );
        watch.observe(el);
        return () => watch.disconnect();
    }, [current]);
    return (
        <nav ref={nav} aria-label={label} className="flex shrink-0 flex-col gap-3.5 py-1">
            {blocks.map((block) => (
                <section
                    key={block.id}
                    data-nav-block={block.id}
                    aria-label={block.label}
                    className="flex shrink-0 flex-col gap-px"
                >
                    {block.label ? (
                        <div data-nav-label="" className="flex h-6 items-center px-2.5 text-2xs text-subtle-foreground">
                            <span className="truncate">{block.label}</span>
                        </div>
                    ) : null}
                    {block.items.map(({ id, url, ...item }) => (
                        <NavLink
                            key={id}
                            href={url}
                            active={id === current}
                            lead={!block.label}
                            onClick={onNavigate}
                            {...item}
                        />
                    ))}
                </section>
            ))}
        </nav>
    );
}
