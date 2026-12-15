import { BackButton, chromeSurface } from "@ocellus/design";
import { useT } from "@/i18n";
import { useShortcut } from "@/keyboard";
import { hasExitGuard } from "@/lib/exit-guard";
import { useRouter } from "@/navigation";
import { NavMain } from "@/window/sidebar/nav-main";
import { settingsSections } from "@/window/sidebar/sidebar-items";
import {
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarPanel,
    sidebarScroll,
} from "@/window/sidebar/sidebar-shell";
import { useWindowState } from "@/window/window-state";

export function SettingsSidebar({ open, onClose }: { open: boolean; onClose: () => void }) {
    const router = useRouter();
    const t = useT();
    const { stored } = useWindowState();
    useShortcut("nav.close", () => (open ? onClose() : false));
    useShortcut("page.return", () => (hasExitGuard() ? false : router.closeLayer(stored.settingsFrom)));

    const header = (mobile: boolean) => (
        <SidebarHeader
            action={
                mobile ? (
                    <>
                        <span className="rounded-full bg-fill px-1.5 py-0.5 tabular-nums text-2xs font-medium text-subtle-foreground">
                            v{__OCELLUS_VERSION__}
                        </span>
                        <SidebarCloseButton onClick={onClose} />
                    </>
                ) : undefined
            }
        >
            {/* 关闭设置层回到进入前的页面 (不一定是哪一页), 所以写 "返回" 而不是层名 */}
            <BackButton
                label={t("common.back")}
                onClick={() => {
                    router.closeLayer(stored.settingsFrom);
                    if (mobile) onClose();
                }}
                className={chromeSurface}
            />
        </SidebarHeader>
    );
    const nav = (mobile: boolean) => (
        <div className={sidebarScroll}>
            <NavMain groups={settingsSections} onNavigate={mobile ? onClose : undefined} />
        </div>
    );

    return (
        <>
            <SidebarPanel header={header(false)}>{nav(false)}</SidebarPanel>
            <SidebarDrawer open={open} onClose={onClose} header={header(true)}>
                {nav(true)}
            </SidebarDrawer>
        </>
    );
}
