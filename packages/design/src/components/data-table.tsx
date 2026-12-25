import { ArrowDown, ArrowUp, ChevronsUpDown, type LucideIcon, MoreHorizontal } from "lucide-react";
import * as React from "react";
import { DesignLink, useDesign, useDesignT } from "../provider.js";
import { Button } from "../ui/button.js";
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from "../ui/dropdown-menu.js";
import { Skeleton } from "../ui/skeleton.js";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../ui/table.js";
import { TablePagination } from "../ui/table-pagination.js";
import { CopiedStatus, useCopied } from "../use-copied.js";
import type { ListState } from "../use-dialog-action.js";
import { cn, slots } from "../utils.js";
import { FreshDot, titleLink, WidestOf } from "./bits.js";
import { ListEmpty } from "./empty-state.js";
import type { ListLineFact } from "./list-line.js";
import { RelTime } from "./rel-time.js";

export interface Column {
    key: string;
    header?: React.ReactNode;
    srLabel?: string;
    width?: number;
    align?: "left" | "right" | "center";
    /** 排序键（见 ListState.sort），需列表提供 setSort 时生效。 */
    sort?: string;
}

function SortHeader({
    label,
    sortKey,
    sort,
    setSort,
}: {
    label: React.ReactNode;
    sortKey: string;
    sort: string;
    setSort: (sort: string) => void;
}) {
    const state = sort === sortKey ? "asc" : sort === `-${sortKey}` ? "desc" : null;
    const Icon = state === "asc" ? ArrowUp : state === "desc" ? ArrowDown : ChevronsUpDown;
    return (
        <button
            type="button"
            data-sort={state ?? "none"}
            onClick={() => setSort(state === null ? sortKey : state === "asc" ? `-${sortKey}` : "")}
            className={cn(
                "-mx-1 inline-flex items-center gap-1 rounded-sm px-1 outline-none hover:text-foreground focus-ring",
                state && "text-foreground",
            )}
        >
            {label}
            <Icon className={cn("size-3 shrink-0", !state && "text-subtle-foreground")} aria-hidden />
        </button>
    );
}

const ariaSort = (sort: string | undefined, key: string | undefined) =>
    key && sort === key ? "ascending" : key && sort === `-${key}` ? "descending" : undefined;

const MIN_FLEX = 200;

/** 详情页内表格的外框：列总宽放得下时不成滚动区，表头随整页吸附在顶栏下；放不下时才横向滚动。 */
function TableFrame({ minWidth, children }: { minWidth: number; children: React.ReactNode }) {
    const ref = React.useRef<HTMLDivElement>(null);
    const [wide, setWide] = React.useState(false);
    React.useLayoutEffect(() => {
        const box = ref.current;
        if (!box) return undefined;
        const sync = () => setWide(box.clientWidth > 0 && box.clientWidth < minWidth);
        sync();
        const seen = new ResizeObserver(sync);
        seen.observe(box);
        return () => seen.disconnect();
    }, [minWidth]);
    return (
        <div ref={ref} data-table-frame="" className={cn("relative min-w-0", wide && "overflow-x-auto [--topbar:0px]")}>
            {children}
        </div>
    );
}

/** 表体的滚动位置随历史条目保留：后退回来时，行到齐后滚回离开时的位置。 */
function useKeptScroll(rows: number) {
    const { kept } = useDesign();
    const ref = React.useRef<HTMLDivElement>(null);
    const left = React.useRef((kept.read("table.top") as number | undefined) ?? 0);
    React.useLayoutEffect(() => {
        if (!rows || !left.current || !ref.current) return;
        ref.current.scrollTop = left.current;
        left.current = 0;
    }, [rows]);
    const onScroll = (e: React.UIEvent<HTMLDivElement>) => kept.write("table.top", e.currentTarget.scrollTop);
    return { ref, onScroll };
}

/**
 * 台账表格：占满页面余下的高度，只有表体滚动（纵横同一个滚动区），表头吸在表体顶端，分页钉在页面底端。
 * 外层的 LedgerLayout 见到 data-table="fill" 即占满视口；两者之间的容器须是 min-h-0 flex-1 的纵向 flex。
 */
export function DataTable({
    columns,
    list,
    children,
    empty,
    skeletonRows = 8,
    className,
}: {
    columns: Column[];
    list: ListState<unknown>;
    children?: React.ReactNode;
    empty: React.ReactNode;
    skeletonRows?: number;
    className?: string;
}) {
    const { loading, error } = list;
    const frame = useKeptScroll(list.items.length);
    const isEmpty = list.items.length === 0;
    const minWidth = columns.reduce((sum, c) => sum + (c.width ?? MIN_FLEX), 0);
    const skeleton = loading && isEmpty && !error;
    const status =
        error && isEmpty ? (
            <ListEmpty kind="error" message={error} onRetry={list.reload} />
        ) : !loading && isEmpty ? (
            empty
        ) : null;

    return (
        <div data-table="fill" className={cn("-mx-2 flex min-h-40 min-w-0 flex-1 flex-col", className)}>
            <div
                data-table-frame=""
                {...frame}
                className="relative flex min-h-0 flex-1 flex-col overflow-auto scroll-y [--topbar:0px]"
            >
                <Table style={{ minWidth }} className="shrink-0">
                    <colgroup>
                        {columns.map((c) => (
                            <col key={c.key} style={c.width ? { width: c.width } : undefined} />
                        ))}
                    </colgroup>
                    <TableHeader>
                        <TableRow className="h-8 [&>td]:border-b-0">
                            {columns.map((c) => (
                                <TableHead
                                    key={c.key}
                                    aria-sort={list.setSort ? ariaSort(list.sort, c.sort) : undefined}
                                    className={cn(
                                        c.align === "right" && "text-right",
                                        c.align === "center" && "text-center",
                                    )}
                                >
                                    {c.sort && list.setSort ? (
                                        <SortHeader
                                            label={c.header}
                                            sortKey={c.sort}
                                            sort={list.sort ?? ""}
                                            setSort={list.setSort}
                                        />
                                    ) : (
                                        (c.header ?? (c.srLabel ? <span className="sr-only">{c.srLabel}</span> : null))
                                    )}
                                </TableHead>
                            ))}
                        </TableRow>
                    </TableHeader>
                    <TableBody className={cn(loading && !skeleton && !isEmpty && "opacity-60 transition-opacity")}>
                        {skeleton
                            ? slots(skeletonRows).map(({ key, at: i }) => (
                                  <TableRow key={key}>
                                      {columns.map((c, k) => (
                                          <td key={c.key} className="px-3 py-2">
                                              <Skeleton
                                                  className="h-3"
                                                  style={{
                                                      width: c.width
                                                          ? Math.max(
                                                                16,
                                                                Math.min(c.width - 24, 28 + ((k * 37 + i * 13) % 60)),
                                                            )
                                                          : `${35 + ((i * 17 + k * 7) % 45)}%`,
                                                  }}
                                              />
                                          </td>
                                      ))}
                                  </TableRow>
                              ))
                            : children}
                    </TableBody>
                </Table>
                {status ? (
                    <div className="sticky left-0 flex min-h-60 w-full flex-1 items-center justify-center">
                        {status}
                    </div>
                ) : null}
            </div>
            {/* 空表已有说明，不再写一行 “共 0 条”；滚到底时分页的顶线与末行的底线重合 */}
            {list.total > 0 || skeleton ? (
                <TablePagination
                    page={list.page}
                    pageSize={list.pageSize}
                    total={list.total}
                    onPageChange={list.setPage}
                    onPageSizeChange={list.setPageSize}
                    loading={skeleton}
                    className="relative -mt-px bg-transparent px-2"
                />
            ) : null}
        </div>
    );
}

export function SimpleTable({
    columns,
    className,
    children,
}: {
    columns: Column[];
    className?: string;
    children: React.ReactNode;
}) {
    const minWidth = columns.reduce((sum, c) => sum + (c.width ?? MIN_FLEX), 0);
    // 全定宽列时固定总宽，含弹性列时铺满容器
    const fixed = columns.every((c) => c.width);
    return (
        <div data-table="" className={cn("-mx-2", className)}>
            <TableFrame minWidth={minWidth}>
                <Table style={fixed ? { width: minWidth } : { minWidth }}>
                    <colgroup>
                        {columns.map((c) => (
                            <col key={c.key} style={c.width ? { width: c.width } : undefined} />
                        ))}
                    </colgroup>
                    <TableHeader>
                        <TableRow className="h-8">
                            {columns.map((c) => (
                                <TableHead
                                    key={c.key}
                                    className={cn(
                                        c.align === "right" && "text-right",
                                        c.align === "center" && "text-center",
                                    )}
                                >
                                    {c.header ?? (c.srLabel ? <span className="sr-only">{c.srLabel}</span> : null)}
                                </TableHead>
                            ))}
                        </TableRow>
                    </TableHeader>
                    <TableBody>{children}</TableBody>
                </Table>
            </TableFrame>
        </div>
    );
}

/** 台账行（整行不可点，跳转走 TitleCell 或行尾操作）。 */
export function DataRow(props: Omit<React.ComponentProps<"tr">, "onClick">) {
    return <TableRow {...props} />;
}

const TITLE = "block max-w-full truncate text-left text-sm text-foreground";
const TITLE_LINK = cn(TITLE, titleLink);

/** 表格主列；lead 放定宽图标以对齐标题，facts 合并进 title 悬停提示。 */
export function TitleCell({
    lead,
    fresh,
    title,
    hint,
    href,
    onOpen,
    facts,
}: {
    lead?: React.ReactNode;
    fresh?: boolean;
    title: React.ReactNode;
    hint?: string;
    href?: string;
    onOpen?: () => void;
    facts?: Array<ListLineFact | null | undefined | false | "">;
}) {
    const full =
        [
            hint ?? (typeof title === "string" ? title : undefined),
            ...(facts ?? []).flatMap((f) => (f ? [typeof f === "string" ? f : f.text] : [])),
        ]
            .filter(Boolean)
            .join("\n") || undefined;
    return (
        <TableCell className="max-w-0">
            <div data-title-cell="" className="flex min-w-0 items-center gap-3">
                {lead ? (
                    <span className="relative flex shrink-0">
                        {lead}
                        {fresh ? <FreshDot className="-top-0.5 -right-0.5" /> : null}
                    </span>
                ) : null}
                <div className="flex min-w-0 flex-1">
                    {href ? (
                        <DesignLink data-title="" href={href} title={full} className={TITLE_LINK}>
                            {title}
                        </DesignLink>
                    ) : onOpen ? (
                        <button data-title="" type="button" title={full} onClick={onOpen} className={TITLE_LINK}>
                            {title}
                        </button>
                    ) : (
                        <span data-title="" title={full} className={TITLE}>
                            {title}
                        </span>
                    )}
                </div>
            </div>
        </TableCell>
    );
}

export function TextCell({
    className,
    hint,
    children,
}: {
    className?: string;
    hint?: string;
    children: React.ReactNode;
}) {
    return (
        <TableCell className="max-w-0">
            <span title={hint} className={cn("block truncate text-xs text-muted-foreground", className)}>
                {children}
            </span>
        </TableCell>
    );
}

export function TimeCell({ at }: { at?: string | null }) {
    return (
        <TableCell className="max-w-0">
            <RelTime value={at} />
        </TableCell>
    );
}

/** 菜单/行尾操作项：href 走链接（外链新标签打开），否则走 onSelect；danger 分组排末尾。 */
export interface RowAction {
    label: string;
    icon?: LucideIcon;
    onSelect?: () => void;
    href?: string;
    /** 复制这段文本：行尾按钮就地换成 "已复制"（宽度不变），菜单项复制后随菜单收起；成功不弹通知。 */
    copy?: string;
    danger?: boolean;
    disabled?: boolean;
}

export type MaybeAction = RowAction | null | false | undefined;

const linkTarget = (href: string) =>
    /^https?:\/\//.test(href) ? { target: "_blank", rel: "noreferrer noopener" } : undefined;

export function MoreMenuItems({ items }: { items: RowAction[] }) {
    const { copy } = useCopied();
    const safe = items.filter((a) => !a.danger);
    const danger = items.filter((a) => a.danger);
    const item = (a: RowAction) => {
        const body = (
            <>
                {a.icon ? <a.icon className="size-3.5" aria-hidden /> : null}
                {a.label}
            </>
        );
        return a.href ? (
            <DropdownMenuItem key={a.label} asChild disabled={a.disabled}>
                <DesignLink href={a.href} {...linkTarget(a.href)}>
                    {body}
                </DesignLink>
            </DropdownMenuItem>
        ) : (
            <DropdownMenuItem
                key={a.label}
                disabled={a.disabled}
                variant={a.danger ? "destructive" : "default"}
                onSelect={() => (a.copy === undefined ? a.onSelect?.() : void copy(a.copy))}
            >
                {body}
            </DropdownMenuItem>
        );
    };
    return (
        <>
            {safe.map(item)}
            {safe.length > 0 && danger.length > 0 ? <DropdownMenuSeparator /> : null}
            {danger.map(item)}
        </>
    );
}

function CopyRowButton({ label, value, disabled }: { label: string; value: string; disabled?: boolean }) {
    const t = useDesignT();
    const { copied, copy } = useCopied();
    return (
        <>
            <Button
                variant="ghost"
                size="xs"
                disabled={disabled}
                onClick={(event) => {
                    event.stopPropagation();
                    void copy(value);
                }}
            >
                <WidestOf of={[label, t("copy.done")]}>{copied === null ? label : t("copy.done")}</WidestOf>
            </Button>
            <CopiedStatus copied={copied !== null} />
        </>
    );
}

/** 行尾操作列：主操作按钮 + 更多菜单（无菜单项时保留等宽占位以对齐各行）；阻止冒泡避免触发行点击。 */
export function ActionsCell({ primary, more = [] }: { primary?: MaybeAction; more?: MaybeAction[] }) {
    const t = useDesignT();
    const items = more.filter((a): a is RowAction => !!a);
    const stop = (event: React.SyntheticEvent) => event.stopPropagation();
    return (
        <TableCell>
            <div data-row-actions="" className="flex items-center justify-end gap-1">
                {primary ? (
                    primary.href ? (
                        <Button variant="ghost" size="xs" asChild>
                            <DesignLink href={primary.href} onClick={stop} {...linkTarget(primary.href)}>
                                {primary.label}
                            </DesignLink>
                        </Button>
                    ) : primary.copy !== undefined ? (
                        <CopyRowButton label={primary.label} value={primary.copy} disabled={primary.disabled} />
                    ) : (
                        <Button
                            variant="ghost"
                            size="xs"
                            disabled={primary.disabled}
                            onClick={(event) => {
                                event.stopPropagation();
                                primary.onSelect?.();
                            }}
                        >
                            {primary.label}
                        </Button>
                    )
                ) : null}
                {items.length > 0 ? (
                    <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="icon-xs" muted aria-label={t("common.more")} onClick={stop}>
                                <MoreHorizontal className="size-3.5" aria-hidden />
                            </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end" className="min-w-40" onClick={stop}>
                            <MoreMenuItems items={items} />
                        </DropdownMenuContent>
                    </DropdownMenu>
                ) : (
                    <span aria-hidden className="size-6 shrink-0" />
                )}
            </div>
        </TableCell>
    );
}
