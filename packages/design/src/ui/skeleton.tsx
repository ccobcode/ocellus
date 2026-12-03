import { cn } from "../utils.js";

/** 骨架屏占位块 (样式见 styles/base.css 的 skeleton 工具类). */
function Skeleton({ className, ...props }: React.ComponentProps<"span">) {
    return <span data-slot="skeleton" aria-hidden className={cn("skeleton rounded-md", className)} {...props} />;
}

export { Skeleton };
