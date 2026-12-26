import { useDesign } from "../provider.js";
import { cn } from "../utils.js";

export function LogoMark({ className }: { className?: string }) {
    const { brandIconSrc } = useDesign();
    return <img src={brandIconSrc} alt="" aria-hidden className={cn(className)} />;
}
