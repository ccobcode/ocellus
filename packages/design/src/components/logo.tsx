import { useDesign } from "../provider.js";
import { cn } from "../utils.js";

export function LogoMark({ src, className }: { src?: string; className?: string }) {
    const { brandIconSrc } = useDesign();
    return <img src={src ?? brandIconSrc} alt="" aria-hidden className={cn(className)} />;
}
