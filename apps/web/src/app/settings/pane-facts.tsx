import type * as React from "react";
import { cn } from "@ocellus/design";

export interface PaneFact {
    label: string;
    value: React.ReactNode;
    mono?: boolean;
}

export function PaneFacts({
    facts,
    className,
}: {
    facts: Array<PaneFact | null | undefined | false | "">;
    className?: string;
}) {
    const items = facts.filter((f): f is PaneFact => !!f && f.value !== "" && f.value != null);
    if (items.length === 0) return null;
    return (
        <dl data-pane-facts="" className={cn("flex flex-wrap gap-x-8 gap-y-3 text-xs", className)}>
            {items.map((f) => (
                <div key={f.label} className="flex min-w-0 max-w-full flex-col items-start gap-1">
                    <dt className="text-subtle-foreground">{f.label}</dt>
                    <dd
                        className={cn(
                            "flex min-h-[18px] min-w-0 max-w-full items-center break-words text-foreground select-text",
                            f.mono && "font-mono",
                        )}
                    >
                        {f.value}
                    </dd>
                </div>
            ))}
        </dl>
    );
}
