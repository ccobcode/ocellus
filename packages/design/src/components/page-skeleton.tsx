import { useDesignT } from "../provider.js";
import { Skeleton } from "../ui/skeleton.js";
import { cn, slots } from "../utils.js";
import { page } from "./bits.js";
import { ListLine } from "./list-line.js";
import { PageHeader } from "./page-header.js";

function HeaderSkeleton({ actions = 1 }: { actions?: number }) {
    return (
        <PageHeader
            title={<Skeleton className="inline-block h-3 w-28 align-middle" />}
            description={<Skeleton className="inline-block h-3 w-48 align-middle" />}
            actions={
                actions > 0
                    ? slots(actions).map(({ key }) => <Skeleton key={key} className="h-8 w-16 rounded-md" />)
                    : undefined
            }
        />
    );
}

export function PageLoading({ actions = 0 }: { actions?: number }) {
    const t = useDesignT();
    return (
        <div className={page} aria-busy="true">
            <span className="sr-only">{t("common.loading")}</span>
            <HeaderSkeleton actions={actions} />
        </div>
    );
}

const widths = ["w-2/3", "w-1/2", "w-3/5", "w-2/5"];

export function CardRowsSkeleton({ rows = 4, avatar }: { rows?: number; avatar?: boolean }) {
    return (
        <ListLine as="div" topBorder aria-busy="true">
            {slots(rows).map(({ key, at: i }) => (
                <div key={key} className="flex items-center gap-3 py-2.5">
                    {avatar ? (
                        <>
                            <Skeleton className="size-8 shrink-0 rounded-md" />
                            <span className="flex min-w-0 flex-1 flex-col">
                                <span className="flex h-[18px] items-center">
                                    <Skeleton className="h-3 w-32" />
                                </span>
                                <span className="flex h-4 items-center">
                                    <Skeleton className="h-2.5 w-24" />
                                </span>
                            </span>
                        </>
                    ) : (
                        <span className="flex h-5 min-w-0 flex-1 items-center gap-3">
                            <Skeleton className="h-4 w-12 shrink-0 rounded-sm" />
                            <Skeleton className={cn("h-3", widths[i % widths.length])} />
                        </span>
                    )}
                </div>
            ))}
        </ListLine>
    );
}

export function DividedRowsSkeleton({ rows = 6 }: { rows?: number }) {
    return (
        <ul className="border-t border-border" aria-busy="true">
            {slots(rows).map(({ key, at: i }) => (
                <li
                    key={key}
                    className={cn("flex h-[38px] items-center gap-3", i > 0 && "border-t border-border-subtle")}
                >
                    <Skeleton className="h-3 w-24 shrink-0" />
                    <Skeleton className={cn("h-3", widths[i % widths.length])} />
                    <span className="flex-1" />
                    <Skeleton className="h-3 w-12 shrink-0" />
                </li>
            ))}
        </ul>
    );
}
