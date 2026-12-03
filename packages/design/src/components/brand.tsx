import { useDesignT } from "../provider.js";
import { cn } from "../utils.js";
import { LogoMark } from "./logo.js";

export function Brand({ className, icon = true, label }: { className?: string; icon?: boolean; label?: string }) {
    const t = useDesignT();
    return (
        <div className={cn("flex min-w-0 items-center gap-2", className)}>
            {icon ? <LogoMark className="size-5 shrink-0 rounded-xs" /> : null}
            <span className="truncate text-base font-medium tracking-tight text-foreground">
                {label ?? t("app.brand")}
            </span>
        </div>
    );
}
