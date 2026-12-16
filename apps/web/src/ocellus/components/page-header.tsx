import { Button, PageHeader as DesignPageHeader, type PageHeaderProps } from "@ocellus/design";
import { Menu } from "lucide-react";
import * as React from "react";
import { upLeavesForElsewhere } from "@/navigation";
import { useT } from "@/i18n";
import { useMobileNavOpen } from "@/ocellus/window";

/** 标记页面运行于独立标签内 (如组织子页), 页头隐藏返回胶囊. */
export const OwnTab = React.createContext(false);

/** 独立标签的改名回调 (组织子页): 详情页头加载到实体后以其标题回填标签名. */
export const RetitleTab = React.createContext<((title: string) => void) | undefined>(undefined);

export function PageHeader({ leading, back, backLabel, ...props }: PageHeaderProps) {
    const t = useT();
    if (React.useContext(OwnTab)) back = undefined;
    return (
        <DesignPageHeader
            leading={
                <>
                    <MobileNavButton />
                    {leading}
                </>
            }
            back={back}
            backLabel={typeof back === "string" ? backPillLabel(t, back, backLabel) : (backLabel ?? t("nav.back"))}
            {...props}
        />
    );
}

export function MobileNavButton() {
    const t = useT();
    const openMobileNav = useMobileNavOpen();
    return openMobileNav ? (
        <Button
            variant="ghost"
            size="icon-xs"
            onClick={openMobileNav}
            aria-label={t("nav.open")}
            className="-ml-1 size-7 shrink-0 text-muted-foreground hover:text-foreground md:hidden"
        >
            <Menu className="size-4" />
        </Button>
    ) : null;
}

export const backPillLabel = <L extends React.ReactNode = string>(
    t: ReturnType<typeof useT>,
    back: string,
    label?: L,
): L | string => (upLeavesForElsewhere(back) ? t("nav.back") : (label ?? t("nav.back")));
