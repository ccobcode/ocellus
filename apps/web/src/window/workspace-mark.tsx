import { cn } from "@ocellus/design";

const monogram = (name: string) => Array.from(name.trim())[0]?.toUpperCase() ?? "#";

export function WorkspaceMark({ name, className }: { name: string; className?: string }) {
    return (
        <span
            aria-hidden
            data-workspace-mark
            className={cn(
                "inline-grid size-4 shrink-0 place-items-center text-xs leading-none font-semibold",
                className,
            )}
        >
            {monogram(name)}
        </span>
    );
}
