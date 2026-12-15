import { ChevronLeft, ChevronRight } from "lucide-react";
import { formatNumber } from "../i18n.js";
import { useDesignT } from "../provider.js";
import { cn } from "../utils.js";
import { Button } from "./button.js";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "./select.js";

export interface TablePaginationProps {
    page: number;
    pageSize: number;
    total: number;
    onPageChange: (page: number) => void;
    onPageSizeChange?: (pageSize: number) => void;
    pageSizeOptions?: number[];
    compact?: boolean;
    /** 首次加载还没有总数: 总数处显示占位, 不写 "共 0 条". */
    loading?: boolean;
    className?: string;
}

function pageItems(page: number, pages: number): (number | "gap-l" | "gap-r")[] {
    if (pages <= 7) return Array.from({ length: pages }, (_, i) => i + 1);
    if (page <= 4) return [1, 2, 3, 4, 5, "gap-r", pages];
    if (page >= pages - 3) return [1, "gap-l", pages - 4, pages - 3, pages - 2, pages - 1, pages];
    return [1, "gap-l", page - 1, page, page + 1, "gap-r", pages];
}

export function TablePagination({
    page,
    pageSize,
    total,
    onPageChange,
    onPageSizeChange,
    pageSizeOptions = [10, 20, 50, 100],
    compact,
    loading,
    className,
}: TablePaginationProps) {
    const t = useDesignT();
    const pages = Math.max(1, Math.ceil(total / pageSize));
    const from = total === 0 ? 0 : (page - 1) * pageSize + 1;
    const to = Math.min(page * pageSize, total);

    return (
        <div
            data-pagination=""
            className={cn(
                "@container flex h-11 shrink-0 items-center gap-2 border-t border-border-subtle bg-card px-4",
                className,
            )}
        >
            {loading ? (
                <span aria-hidden className="skeleton h-2 w-14" />
            ) : (
                <span className="min-w-0 truncate text-xs tabular-nums text-subtle-foreground">
                    {t("pagination.total", { total: formatNumber(total) })}
                    {total > 0 && !compact && (
                        <span className="ml-2 @max-sm:hidden">
                            {t("pagination.range", { from: formatNumber(from), to: formatNumber(to) })}
                        </span>
                    )}
                </span>
            )}
            <div className="flex-1" />
            {onPageSizeChange && !compact && (
                <Select
                    value={String(pageSize)}
                    onValueChange={(value) => {
                        onPageSizeChange(Number(value));
                        onPageChange(1);
                    }}
                >
                    <SelectTrigger
                        aria-label={t("pagination.pageSize")}
                        className="h-7 min-h-7 w-auto pl-2 pr-2 text-xs tabular-nums @max-md:hidden"
                    >
                        <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                        {pageSizeOptions.map((opt) => (
                            <SelectItem key={opt} value={String(opt)}>
                                {t("pagination.perPage", { count: opt })}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            )}
            <nav aria-label={t("pagination.label")} className="flex items-center gap-1">
                <Button
                    variant="ghost"
                    size="icon-xs"
                    onClick={() => onPageChange(page - 1)}
                    disabled={page <= 1}
                    aria-label={t("pagination.prev")}
                    className="text-subtle-foreground"
                >
                    <ChevronLeft />
                </Button>
                <span className={cn("min-w-12 text-center text-xs tabular-nums", !compact && "@md:hidden")}>
                    {page} / {pages}
                </span>
                <span className={cn("flex items-center gap-1", compact ? "hidden" : "@max-md:hidden")}>
                    {pageItems(page, pages).map((it) =>
                        typeof it === "number" ? (
                            <Button
                                key={it}
                                variant={it === page ? "secondary" : "ghost"}
                                size="xs"
                                aria-pressed={it === page}
                                aria-current={it === page ? "page" : undefined}
                                onClick={() => onPageChange(it)}
                                className="min-w-6 px-1.5 tabular-nums text-xs"
                            >
                                {it}
                            </Button>
                        ) : (
                            <span key={it} className="min-w-6 text-center text-xs text-subtle-foreground" aria-hidden>
                                …
                            </span>
                        ),
                    )}
                </span>
                <Button
                    variant="ghost"
                    size="icon-xs"
                    onClick={() => onPageChange(page + 1)}
                    disabled={page >= pages}
                    aria-label={t("pagination.next")}
                    className="text-subtle-foreground"
                >
                    <ChevronRight />
                </Button>
            </nav>
        </div>
    );
}
