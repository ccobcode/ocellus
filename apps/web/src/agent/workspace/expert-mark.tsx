import { cn } from "@ocellus/design";

export function ExpertMark({ className }: { className?: string }) {
    return (
        <svg aria-hidden viewBox="0 0 24 24" className={cn("size-3 shrink-0", className)}>
            <rect width="24" height="24" rx="5.25" className="fill-inverse" />
            <g
                fill="none"
                strokeWidth={2.2}
                strokeLinecap="round"
                strokeLinejoin="round"
                className="stroke-inverse-foreground"
            >
                <circle cx="12" cy="9.25" r="3" />
                <path d="M6.75 18.25c.85-2.75 2.95-4.25 5.25-4.25s4.4 1.5 5.25 4.25" />
            </g>
        </svg>
    );
}
