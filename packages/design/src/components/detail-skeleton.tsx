import { cn, slots } from "../utils.js";

const LINE_WIDTHS = ["w-2/3", "w-1/2", "w-3/5"];

export function SkeletonLines({ lines = 3, className }: { lines?: number; className?: string }) {
    return (
        <div className={cn("flex flex-col gap-3", className)} aria-busy="true">
            {slots(lines).map(({ key, at }) => (
                <span key={key} className={cn("skeleton h-2", LINE_WIDTHS[at % LINE_WIDTHS.length])} />
            ))}
        </div>
    );
}
