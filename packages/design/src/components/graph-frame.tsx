import * as React from "react";
import { useDesignT } from "../provider.js";
import { Skeleton } from "../ui/skeleton.js";
import { cn } from "../utils.js";
import { fillPage } from "./bits.js";
import type { MaybeAction } from "./data-table.js";
import { LedgerFilterRow, ledgerHeadActions } from "./ledger-layout.js";
import { PageHeader } from "./page-header.js";

/** 关系图页面外框（@container）；GraphHead 通过 --graph-head 同步高度供浮层与空态避让。 */
export function GraphFrame({
    footer,
    className,
    children,
    ...props
}: React.ComponentProps<"div"> & { footer?: React.ReactNode }) {
    return (
        <div
            data-graph-frame=""
            className={cn(
                "@container flex min-h-[28rem] min-w-0 flex-1 flex-col overflow-hidden outline-none",
                fillPage,
                className,
            )}
            {...props}
        >
            <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">{children}</div>
            {footer}
        </div>
    );
}

export function GraphStage({ className, ...props }: React.ComponentProps<"div">) {
    return <div data-graph-stage="" className={cn("absolute inset-0 overflow-hidden", className)} {...props} />;
}

export const graphStageMessage = "flex h-full flex-col pt-[calc(var(--graph-head,4.5rem)+1.5rem)]";

/** 右上角详情浮层卡片样式，避让页头（--graph-head）与右下角工具组。 */
export const graphCard =
    "border border-border-strong bg-background absolute top-[calc(var(--graph-head,4.5rem)+0.75rem)] right-5 z-20 flex max-h-[calc(100%-var(--graph-head,4.5rem)-6.25rem)] max-w-[calc(100%-2.5rem)] flex-col overflow-hidden rounded-xl";

/** 画布上方页头容器；floating 时透传指针仅控件响应，并将自身高度写入外框 --graph-head。 */
export function GraphHead({ floating = true, children }: { floating?: boolean; children: React.ReactNode }) {
    const ref = React.useRef<HTMLElement>(null);
    React.useLayoutEffect(() => {
        const head = ref.current;
        const frame = head?.closest<HTMLElement>("[data-graph-frame]");
        if (!head || !frame) return undefined;
        const sync = () => frame.style.setProperty("--graph-head", `${head.offsetHeight}px`);
        sync();
        const seen = new ResizeObserver(sync);
        seen.observe(head);
        return () => {
            seen.disconnect();
            frame.style.removeProperty("--graph-head");
        };
    }, []);
    return (
        <div
            ref={ref as React.Ref<HTMLDivElement>}
            data-graph-head=""
            className={cn(
                "relative z-10 flex shrink-0 flex-col",
                floating
                    ? "pointer-events-none [&_a]:pointer-events-auto [&_button]:pointer-events-auto [&_fieldset]:pointer-events-auto [&_input]:pointer-events-auto [&_[role=listbox]]:pointer-events-auto [&_[data-graph-head-scroll]]:pointer-events-auto"
                    : "pb-2.5",
            )}
        >
            {children}
        </div>
    );
}

/** 关系图页头与筛选行，复用台账栏位次序（ledgerHeadActions / LedgerFilterRow）。 */
export function GraphHeadRow({
    title,
    description,
    search,
    actions,
    menu,
    create,
    tabs,
    organizationFilter,
    filters,
}: {
    title: React.ReactNode;
    description: React.ReactNode;
    search?: React.ReactNode;
    actions?: React.ReactNode;
    menu?: MaybeAction[];
    create?: React.ReactNode;
    tabs?: React.ReactNode;
    organizationFilter?: React.ReactNode;
    filters?: React.ReactNode;
}) {
    const t = useDesignT();
    return (
        <>
            <PageHeader
                className="px-5 pt-5"
                title={title}
                description={description}
                actions={ledgerHeadActions({ search, actions, menu, create, refreshLabel: t("common.refresh") })}
            />
            {tabs || organizationFilter || filters ? (
                <div className="mx-5 mt-4">
                    <LedgerFilterRow tabs={tabs} organizationFilter={organizationFilter} filters={filters} />
                </div>
            ) : null}
        </>
    );
}

export function GraphHeadSub({ children }: { children: React.ReactNode }) {
    return (
        <div
            data-graph-head-scroll=""
            className="mt-2.5 overflow-x-auto overflow-y-hidden px-5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
        >
            {children}
        </div>
    );
}

export function GraphTools({ hint, children }: { hint?: React.ReactNode; children: React.ReactNode }) {
    return (
        <>
            {hint ? (
                <p className="pointer-events-none absolute right-5 bottom-15 z-[5] rounded-lg bg-background/90 px-2 py-1 text-xs text-muted-foreground">
                    {hint}
                </p>
            ) : null}
            <div
                data-graph-tools=""
                className="border border-border-strong bg-background absolute right-5 bottom-5 z-[5] flex divide-x divide-border overflow-hidden rounded-xl"
            >
                {children}
            </div>
        </>
    );
}

export function GraphToolButton({
    label,
    active,
    onClick,
    children,
}: {
    label: string;
    active?: boolean;
    onClick: () => void;
    children: React.ReactNode;
}) {
    return (
        <button
            type="button"
            title={label}
            aria-label={label}
            aria-pressed={active}
            onClick={onClick}
            className="grid size-8 place-items-center text-muted-foreground transition-colors hover:bg-fill hover:text-foreground aria-pressed:bg-fill-strong aria-pressed:text-foreground [&_svg]:size-[15px]"
        >
            {children}
        </button>
    );
}

export function GraphSkeleton({
    title,
    description,
    footer,
}: {
    title: React.ReactNode;
    description: React.ReactNode;
    footer?: React.ReactNode;
}) {
    return (
        <GraphFrame aria-busy="true" footer={footer}>
            <Skeleton className="absolute inset-0 rounded-none" />
            <GraphHead>
                <GraphHeadRow title={title} description={description} />
            </GraphHead>
        </GraphFrame>
    );
}
