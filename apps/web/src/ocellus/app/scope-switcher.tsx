import {
    Command,
    CommandGroup,
    CommandInput,
    CommandItem,
    CommandList,
    cn,
    listItem,
    ListStatus,
    LiveEye,
    LogoMark,
    Popover,
    PopoverContent,
    PopoverTrigger,
} from "@ocellus/design";
import { Building2, ChevronDown, ChevronsUpDown } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import { HOME_HREF, sessionHref, sessionsFrameOf } from "@/lib/console";
import { pluginHref } from "@/lib/plugin-address";
import { Link, usePathname, useRouter } from "@/navigation";
import { consolePageOf } from "@/ocellus/app/nav";
import {
    graphOf,
    ORGANIZATION_SECTIONS,
    organizationHref,
    organizationRouteOf,
    withinOrganization,
} from "@/ocellus/app/places";
import { useOrganizationWork } from "@/ocellus/components/working-status";
import { SidebarTitle, useWorkspaceOptions, WorkspaceMark } from "@/window";

/** 组织才有的页；组织设置与全局设置只是同名。 */
const ORGANIZATION_ONLY: readonly string[] = ["recon", "settings"];

/** 换范围时停在同一页，id 为 0 表示全部组织；记录落到它所在的列表，新范围里没有的页落到概览。 */
export function samePageIn(pathname: string, id: number): string {
    const route = organizationRouteOf(pathname);
    if (route?.kind === "sessions" || sessionsFrameOf(pathname)) return sessionHref(0, id);
    if (route?.kind === "graph" || graphOf(pathname)) return withinOrganization(id, "/graph");
    if (id && route?.kind === "plugin" && !route.route.node) return pluginHref(id, route.route.plugin, route.route.key);
    const page =
        route?.kind === "section"
            ? route.tab
            : route?.kind === "detail"
              ? route.section
              : route
                ? undefined
                : consolePageOf(pathname)?.id;
    const section = ORGANIZATION_SECTIONS.find((s) => s === page);
    const kept = section && ((route && id) || !ORGANIZATION_ONLY.includes(section));
    return kept ? withinOrganization(id, `/${section}`) : id ? organizationHref(id) : HOME_HREF;
}

const tile = "size-5 rounded-sm bg-emphasis text-2xs text-foreground";

/** 展开后才挂载：组织列表与工作状态在这时读取，关闭即丢弃检索词。 */
function ScopeList({ id, onPick, onManage }: { id: number; onPick: (id: number) => void; onManage: () => void }) {
    const t = useT();
    const [query, setQuery] = React.useState("");
    const { options, total, loading, error, onQueryChange } = useWorkspaceOptions(String(id || ""));
    const work = useOrganizationWork().byOrganization;
    const row = (key: number, mark: React.ReactNode, name: string) => (
        <CommandItem
            key={key}
            value={`scope:${key}`}
            aria-current={key === id ? "true" : undefined}
            checked={key === id}
            onSelect={() => onPick(key)}
        >
            {mark}
            <span className="min-w-0 flex-1 truncate" title={name}>
                {name}
            </span>
            {work.get(key)?.working ? (
                <span title={t("organizations.status.working")} className="inline-flex shrink-0">
                    <LiveEye size={14} />
                    <span className="sr-only">{t("organizations.status.working")}</span>
                </span>
            ) : null}
        </CommandItem>
    );
    return (
        <>
            <Command label={t("scope.label")} shouldFilter={false}>
                <CommandInput
                    placeholder={t("scope.search")}
                    value={query}
                    onValueChange={(q) => {
                        setQuery(q);
                        onQueryChange(q);
                    }}
                />
                <CommandList>
                    <CommandGroup>
                        {/* 检索时只列组织，回车选中的就是第一个匹配 */}
                        {query.trim()
                            ? null
                            : row(0, <LogoMark className="size-5 shrink-0 rounded-xs" />, t("scope.all"))}
                        {options.map((o) =>
                            row(Number(o.key), <WorkspaceMark name={o.label} className={tile} />, o.label),
                        )}
                        <ListStatus error={error} shown={options.length} total={total} loading={loading} />
                    </CommandGroup>
                </CommandList>
            </Command>
            <div className="border-t border-border-subtle p-1">
                <Link
                    href="/organizations"
                    onClick={onManage}
                    className="flex items-center gap-2 rounded-sm px-1.5 py-1.5 text-sm text-muted-foreground hover:bg-fill hover:text-foreground focus-ring"
                >
                    <span className="grid size-5 shrink-0 place-items-center">
                        <Building2 className="size-4" aria-hidden />
                    </span>
                    {t("scope.manage")}
                </Link>
            </div>
        </>
    );
}

const TRIGGER = {
    name: "-ml-2 flex h-8 min-w-0 max-w-60 shrink-0 items-center gap-1.5 rounded-md px-2 text-base font-semibold text-foreground outline-none transition-colors hover:bg-fill focus-ring data-[state=open]:bg-fill",
    row: cn(listItem, "h-9 w-full gap-2 px-2.5 text-left data-[state=open]:bg-fill"),
};

/** 窄栏顶上的方块：全部组织时是产品标志，一个组织时是它的首字。点它回到首页（全部组织的概览），切换在顶栏的名字上。 */
export function ScopeMark({ id, name }: { id: number; name?: string }) {
    const t = useT();
    return (
        <Link
            href={HOME_HREF}
            data-scope={id}
            aria-label={t("scope.home")}
            title={t("scope.home")}
            className="shrink-0 rounded-xl outline-none transition-opacity hover:opacity-80 focus-ring"
        >
            {id ? (
                <WorkspaceMark
                    name={name ?? "#"}
                    className="size-10 rounded-xl bg-inverse text-md text-inverse-foreground"
                />
            ) : (
                <LogoMark className="size-10 rounded-xl" />
            )}
        </Link>
    );
}

/** 写明正在看全部组织还是哪一个组织，点开切换：宽屏是顶栏最左的名字（name），窄屏在抽屉的头部（row）。 */
export function ScopeSwitcher({
    id,
    name,
    variant,
    onNavigate,
}: {
    id: number;
    name?: string;
    variant: keyof typeof TRIGGER;
    onNavigate?: () => void;
}) {
    const t = useT();
    const router = useRouter();
    const pathname = usePathname();
    const [open, setOpen] = React.useState(false);
    const shown = id ? (name ?? `#${id}`) : t("scope.all");
    const leave = () => {
        setOpen(false);
        onNavigate?.();
    };
    return (
        <Popover open={open} onOpenChange={setOpen}>
            <PopoverTrigger
                data-scope={id}
                aria-label={t("scope.switch", { name: shown })}
                title={id ? shown : undefined}
                className={TRIGGER[variant]}
            >
                {variant === "name" ? (
                    <>
                        <span className="truncate">{shown}</span>
                        <ChevronDown className="size-4 shrink-0 text-subtle-foreground" aria-hidden />
                    </>
                ) : (
                    <>
                        {id ? (
                            <WorkspaceMark name={name ?? "#"} className={tile} />
                        ) : (
                            <LogoMark className="size-5 shrink-0 rounded-xs" />
                        )}
                        <span className="flex min-w-0 flex-1">
                            <SidebarTitle>{shown}</SidebarTitle>
                        </span>
                        <ChevronsUpDown className="size-3.5 shrink-0 text-subtle-foreground" aria-hidden />
                    </>
                )}
            </PopoverTrigger>
            <PopoverContent
                align="start"
                className="w-(--radix-popover-trigger-width) min-w-72 overflow-hidden rounded-xl p-0"
            >
                <ScopeList
                    id={id}
                    onManage={leave}
                    onPick={(next) => {
                        leave();
                        if (next !== id) router.push(samePageIn(pathname, next));
                    }}
                />
            </PopoverContent>
        </Popover>
    );
}
