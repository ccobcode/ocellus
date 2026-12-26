import { CountBadge, cn, LiveEye } from "@ocellus/design";
import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { Link } from "@/navigation";
import type { NavBlock, NavEntry } from "@/window/sidebar/sidebar-items";

const TONES = ["danger", "warning", "live"] as const;

/** 图标右上角只放一个标记，取最要紧的：故障，待处理，运行中，最后才是数量。整块一项时不写数字，数字在顶栏的标签上。 */
function RailMark({ entries, hintID }: { entries: NavEntry[]; hintID: string }) {
    const badges = entries.flatMap((e) => (e.badge ? [e.badge] : []));
    const counts = entries.flatMap((e) => (e.count?.value ? [e.count] : []));
    const tone = TONES.find((tone) => badges.some((b) => b.tone === tone));
    const live = tone === "live" || entries.some((e) => e.live);
    const one = entries.length === 1;
    const hint = entries.flatMap((e) =>
        [e.badge?.hint, e.count?.value ? e.count.hint : undefined, e.live]
            .filter((text) => text !== undefined)
            .map((text) => (one ? text : `${e.label} · ${text}`)),
    );
    if (!hint.length) return null;
    return (
        <span
            data-nav-badge={tone ?? (live ? "live" : "count")}
            title={hint.join("\n")}
            className="absolute top-1 left-1/2 ml-2 flex"
        >
            {tone === "danger" || tone === "warning" ? (
                one ? (
                    <CountBadge size="sm" variant={tone} aria-hidden>
                        {badges[0].value}
                    </CountBadge>
                ) : (
                    <span
                        aria-hidden
                        className={cn(
                            "mt-0.5 size-2 rounded-full",
                            tone === "danger" ? "bg-danger-solid" : "bg-warning-solid",
                        )}
                    />
                )
            ) : live ? (
                <LiveEye size={14} />
            ) : (
                <span
                    aria-hidden
                    className={cn(
                        "min-w-4 rounded-full bg-inverse px-1 text-center text-[11px] leading-4 font-semibold tabular-nums text-inverse-foreground",
                        counts[0].value > 99 && "-ml-1.5",
                    )}
                >
                    {counts[0].value > 99 ? "99+" : counts[0].value}
                </span>
            )}
            <span id={hintID} className="sr-only">
                {hint.join(", ")}
            </span>
        </span>
    );
}

function RailLink({
    href,
    on,
    icon: Glyph,
    label,
    name,
    entries,
}: {
    href: string;
    on: boolean;
    icon?: LucideIcon;
    label: string;
    name: string;
    entries: NavEntry[];
}) {
    const hintID = React.useId();
    return (
        <Link
            href={href}
            aria-current={on ? "page" : undefined}
            aria-label={label === name ? undefined : name}
            aria-describedby={label === name ? undefined : hintID}
            title={label === name ? undefined : name}
            className={cn(
                "relative flex h-13.5 w-16 shrink-0 flex-col items-center justify-center gap-1 rounded-xl px-1 text-2xs leading-3.5 outline-none transition-colors focus-ring focus-visible:ring-inset",
                on
                    ? "bg-background font-semibold text-foreground"
                    : "text-muted-foreground hover:bg-fill hover:text-foreground",
            )}
        >
            {Glyph ? <Glyph aria-hidden className="size-5 shrink-0" strokeWidth={1.75} /> : null}
            <span className="max-w-full truncate">{label}</span>
            <RailMark entries={entries} hintID={hintID} />
        </Link>
    );
}

/**
 * 常驻的窄栏：图标加短名。首块的页面各占一项；其余每块一项，块内的页面在顶栏排成标签，
 * 点一块回到上次在其中停留的那一页，头一次到第一页。
 */
export function NavRail({ label, blocks, current }: { label: string; blocks: NavBlock[]; current?: string }) {
    const nav = React.useRef<HTMLElement>(null);
    const left = React.useRef(new Map<string, string>());
    const here = blocks.find((block) => block.items.some((item) => item.id === current));
    React.useEffect(() => {
        if (here && current) left.current.set(here.id, current);
    }, [here, current]);
    // 窗口矮到放不下时窄栏自行滚动，当前项总在可见范围内；插件的一项晚到会把它推下去，随高度变化再滚一次
    // biome-ignore lint/correctness/useExhaustiveDependencies: 换页后重新定位
    React.useEffect(() => {
        const el = nav.current;
        if (!el) return;
        const watch = new ResizeObserver(() =>
            el.querySelector('[aria-current="page"]')?.scrollIntoView({ block: "nearest" }),
        );
        for (const child of [el, ...el.children]) watch.observe(child);
        return () => watch.disconnect();
    }, [current, blocks.length]);
    return (
        <nav
            ref={nav}
            aria-label={label}
            className="relative flex min-h-0 w-full flex-1 flex-col items-center gap-1 overflow-y-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
        >
            {blocks.map((block) => {
                if (!block.label)
                    return (
                        <div key={block.id} data-nav-block={block.id} className="mb-2.5 flex flex-col gap-1">
                            {block.items.map((item) => (
                                <RailLink
                                    key={item.id}
                                    href={item.url}
                                    on={item.id === current}
                                    icon={item.icon}
                                    label={item.short ?? item.label}
                                    name={item.label}
                                    entries={[item]}
                                />
                            ))}
                        </div>
                    );
                const last = block === here ? current : left.current.get(block.id);
                const page = block.items.find((item) => item.id === last) ?? block.items[0];
                return (
                    <div key={block.id} data-nav-block={block.id} className={cn(block.foot && "mt-auto")}>
                        <RailLink
                            href={page.url}
                            on={block === here}
                            icon={block.icon}
                            label={block.short ?? block.label}
                            name={block.label}
                            entries={block.items}
                        />
                    </div>
                );
            })}
        </nav>
    );
}
