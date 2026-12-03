import { Brand, Button } from "@ocellus/design";
import { Menu, Search } from "lucide-react";
import * as React from "react";
import { useT } from "@/i18n";
import { MainCard } from "@/window";
import { openCommandPalette } from "@/window/command-palette";
import { SettingsSidebar } from "./settings-sidebar";

export default function SettingsShell({ children }: Readonly<{ children: React.ReactNode }>) {
    const t = useT();
    const [navOpen, setNavOpen] = React.useState(false);

    return (
        <>
            <SettingsSidebar open={navOpen} onClose={() => setNavOpen(false)} />
            <MainCard name="settings">
                <header className="flex h-11 shrink-0 items-center gap-2 border-b border-border-subtle px-3 md:hidden">
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        onClick={() => setNavOpen(true)}
                        aria-label={t("nav.open")}
                        className="text-subtle-foreground"
                    >
                        <Menu className="size-4" />
                    </Button>
                    <Brand icon={false} />
                    <div className="flex-1" />
                    <Button
                        variant="ghost"
                        size="icon-xs"
                        onClick={openCommandPalette}
                        aria-label={t("nav.quickSearch")}
                        className="text-subtle-foreground"
                    >
                        <Search className="size-4" />
                    </Button>
                </header>
                <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">{children}</div>
            </MainCard>
        </>
    );
}
