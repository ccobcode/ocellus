import type * as React from "react";
import { cn, selectedIn } from "../utils.js";

/** 刻线表格原语: 首列 sticky 吸附, 行底色经 --row-bg 下发给单元格以确保吸附首列与同行同步换色. */
function Table({ className, ...props }: React.ComponentProps<"table">) {
    return (
        <table
            data-slot="table"
            className={cn(
                "isolate w-full table-fixed border-separate border-spacing-0 text-sm",
                "[&_th:first-child]:sticky [&_th:first-child]:left-0 [&_th:first-child]:z-20 [&_td:first-child]:sticky [&_td:first-child]:left-0 [&_td:first-child]:z-[1]",
                "max-md:[&_th:first-child]:shadow-[1px_0_0_var(--border)] max-md:[&_td:first-child]:shadow-[1px_0_0_var(--border)]",
                "[&_th:first-child]:pl-2 [&_td:first-child]:pl-2 [&_th:last-child]:pr-2 [&_td:last-child]:pr-2",
                className,
            )}
            {...props}
        />
    );
}

function TableHeader({ className, ...props }: React.ComponentProps<"thead">) {
    return <thead data-slot="table-header" className={className} {...props} />;
}

function TableBody({ className, ...props }: React.ComponentProps<"tbody">) {
    return <tbody data-slot="table-body" className={className} {...props} />;
}

/** 展开态禁用单元格颜色过渡, 避免表头行与详情行换色不同步闪烁. */
function TableRow({
    className,
    expanded,
    onClick,
    ...props
}: React.ComponentProps<"tr"> & {
    expanded?: boolean;
}) {
    const handleClick = onClick
        ? (e: React.MouseEvent<HTMLTableRowElement>) => {
              const target = e.target as HTMLElement | null;
              if (target?.closest("a, button, input, textarea, select, [role='button'], [data-prevent-row-click]")) {
                  return;
              }
              if (selectedIn(e.currentTarget)) return;
              onClick(e);
          }
        : undefined;

    return (
        <tr
            data-slot="table-row"
            data-state={expanded ? "expanded" : undefined}
            className={cn(
                "[--row-bg:var(--color-background)] hover:[--row-bg:var(--color-row-hover)]",
                "data-[state=expanded]:[--row-bg:var(--color-muted)] data-[state=expanded]:[&>td]:transition-none",
                "h-10",
                onClick && "cursor-pointer",
                "[&>td]:border-b [&>td]:border-border-subtle",
                className,
            )}
            onClick={handleClick}
            {...props}
        />
    );
}

function TableHead({ className, ...props }: React.ComponentProps<"th">) {
    return (
        <th
            data-slot="table-head"
            className={cn(
                "sticky top-0 z-10 h-8 whitespace-nowrap border-b border-border bg-background px-3 text-left align-middle text-xs font-normal text-muted-foreground",
                className,
            )}
            {...props}
        />
    );
}

function TableCell({ className, ...props }: React.ComponentProps<"td">) {
    return (
        <td
            data-slot="table-cell"
            className={cn(
                "overflow-hidden text-ellipsis whitespace-nowrap bg-(--row-bg) px-3 py-1.5 align-middle text-sm transition-colors select-text",
                className,
            )}
            {...props}
        />
    );
}

export { Table, TableBody, TableCell, TableHead, TableHeader, TableRow };
