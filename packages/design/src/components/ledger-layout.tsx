import { RefreshCw } from "lucide-react";
import type * as React from "react";
import { useDesignT } from "../provider.js";
import { cn } from "../utils.js";
import { page, pageScroll } from "./bits.js";
import type { MaybeAction } from "./data-table.js";
import { HeaderAction, HeaderMenu, PageHeader, type PageHeaderProps } from "./page-header.js";

/** 台账工具栏 data-ledger-slot 名称, 供浏览器布局测试校验控件顺序. */
export type LedgerSlot =
    "tabs" | "search" | "graph" | "refresh" | "actions" | "menu" | "create" | "organization" | "filters" | "selection";

/** display: contents 包装器, 仅标出 data-ledger-slot 而不影响布局. */
function Slot({ name, children }: { name: LedgerSlot; children: React.ReactNode }) {
    if (children == null || children === false) return null;
    return (
        <div data-ledger-slot={name} className="contents">
            {children}
        </div>
    );
}

/** 左右分布的筛选行 (start 放切换, end 放下拉筛选). */
export function FilterRow({ start, end }: { start?: React.ReactNode; end?: React.ReactNode }) {
    return (
        <div data-filter-row="" className="flex shrink-0 flex-wrap items-center justify-between gap-2">
            <div data-filter-row-start="" className="flex flex-wrap items-center gap-2">
                {start}
            </div>
            <div data-filter-row-end="" className="ml-auto flex flex-wrap items-center gap-2">
                {end}
            </div>
        </div>
    );
}

export interface LedgerLayoutProps extends Omit<React.ComponentProps<"div">, "title" | "children"> {
    title: React.ReactNode;
    description?: React.ReactNode;
    leading?: React.ReactNode;
    back?: PageHeaderProps["back"];
    backLabel?: React.ReactNode;
    search?: React.ReactNode;
    graph?: React.ReactNode;
    /** 页头多页标签 (SectionTabs), 传入时原 title 转为 sr-only. */
    sections?: React.ReactNode;
    refresh?: { loading: boolean; reload: () => void };
    /** 外露的单个次要操作; 其余次要操作放入 menu. */
    actions?: React.ReactNode;
    /** 页头更多菜单项 (位于 actions 之后, create 之前). */
    menu?: MaybeAction[];
    /** 唯一实心主操作, 排在最末. */
    create?: React.ReactNode;
    /** 左侧视图与分段切换. */
    tabs?: React.ReactNode;
    /** 组织筛选, 排在下拉筛选首位. */
    organizationFilter?: React.ReactNode;
    filters?: React.ReactNode;
    selection?: React.ReactNode;
    notice?: React.ReactNode;
    /** 启用整页滚动 (用于读数与分区页). */
    scroll?: boolean;
    children: React.ReactNode;
}

/** 按固定槽位次序组装页头右侧控件, LedgerLayout 与 GraphHeadRow 共用. */
export function ledgerHeadActions({
    search,
    graph,
    refresh,
    actions,
    menu,
    create,
    refreshLabel,
}: Pick<LedgerLayoutProps, "search" | "graph" | "refresh" | "actions" | "menu" | "create"> & {
    refreshLabel: React.ReactNode;
}) {
    const reload = refresh ? (
        <HeaderAction icon={RefreshCw} spin={refresh.loading} onClick={refresh.reload}>
            {refreshLabel}
        </HeaderAction>
    ) : null;
    const more = menu?.some(Boolean) ? <HeaderMenu items={menu} /> : null;
    if (!(search || graph || reload || actions || more || create)) return null;
    return (
        <>
            <Slot name="search">{search}</Slot>
            <Slot name="graph">{graph}</Slot>
            <Slot name="refresh">{reload}</Slot>
            <Slot name="actions">{actions}</Slot>
            <Slot name="menu">{more}</Slot>
            <Slot name="create">{create}</Slot>
        </>
    );
}

export function LedgerFilterRow({
    tabs,
    organizationFilter,
    filters,
    selection,
}: Pick<LedgerLayoutProps, "tabs" | "organizationFilter" | "filters" | "selection">) {
    if (!tabs && !organizationFilter && !filters && !selection) return null;
    return (
        <FilterRow
            start={<Slot name="tabs">{tabs}</Slot>}
            end={
                <>
                    <Slot name="organization">{organizationFilter}</Slot>
                    <Slot name="filters">{filters}</Slot>
                    <Slot name="selection">{selection}</Slot>
                </>
            }
        />
    );
}

/** 统一台账页版式: 页头 (固定槽位顺序) + 提示条 + 筛选行 + 列表正文. */
export function LedgerLayout({
    title,
    description,
    leading,
    back,
    backLabel,
    search,
    graph,
    sections,
    refresh,
    actions,
    menu,
    create,
    tabs,
    organizationFilter,
    filters,
    selection,
    notice,
    scroll = false,
    className,
    children,
    ...rest
}: LedgerLayoutProps) {
    const t = useDesignT();
    return (
        <div className={cn(scroll ? pageScroll : page, className)} {...rest}>
            <PageHeader
                leading={leading}
                back={back}
                backLabel={backLabel}
                title={title}
                description={description}
                sections={sections}
                actions={ledgerHeadActions({
                    search,
                    graph,
                    refresh,
                    actions,
                    menu,
                    create,
                    refreshLabel: t("common.refresh"),
                })}
            />
            {notice}
            <LedgerFilterRow
                tabs={tabs}
                organizationFilter={organizationFilter}
                filters={filters}
                selection={selection}
            />
            {children}
        </div>
    );
}
