import { BookOpen, Command, type LucideIcon } from "lucide-react";

export function commandIcon(name: string): LucideIcon {
    switch (name) {
        case "compact":
        case "loop":
        case "bug":
            return Command;
        default:
            return BookOpen;
    }
}

export const commandChipIconClass = "mr-[0.2em] size-[0.95em] shrink-0 self-center text-subtle-foreground";
