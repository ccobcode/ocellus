import { Kbd } from "@ocellus/design";

export function KeyHints({ items }: { items: [keys: string[], label: string][] }) {
    return (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-subtle-foreground max-md:hidden pointer-coarse:hidden">
            {items.map(([keys, label]) => (
                <span key={label} className="inline-flex items-center gap-1">
                    {keys.map((k) => (
                        <Kbd key={k}>{k}</Kbd>
                    ))}
                    {label}
                </span>
            ))}
        </div>
    );
}
