import { HeaderAction, ListEmpty, page } from "@ocellus/design";
import { House } from "lucide-react";
import { useT } from "@/i18n";
import { HOME_HREF } from "@/lib/console";
import { usePathname } from "@/navigation";

/** 地址没有对应页面。 */
export function PageMissing({ href = HOME_HREF, label }: { href?: string; label?: string }) {
    const t = useT();
    return (
        <div data-page-missing="" className={page}>
            <ListEmpty
                kind="missing"
                noun={t("page.missing.noun")}
                id={usePathname()}
                action={
                    <HeaderAction icon={House} primary href={href}>
                        {label ?? t("nav.overview")}
                    </HeaderAction>
                }
            />
        </div>
    );
}
