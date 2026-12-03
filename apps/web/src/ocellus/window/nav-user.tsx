import {
    cn,
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuLabel,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
    listItem,
    setThemePref,
    THEME_PICKER_SHOWN,
    THEMES,
    type ThemePref,
    useThemePref,
} from "@ocellus/design";
import { Check, ChevronsUpDown, Globe, LogOut, Monitor, Moon, Sun } from "lucide-react";
import * as React from "react";
import { setLocalePref, useLocale, useT } from "@/i18n";
import { useWindowState } from "./window-state";

function usePicked() {
    const picked = React.useRef(false);
    const onCloseAutoFocus = (e: Event) => {
        if (picked.current) e.preventDefault();
        picked.current = false;
    };
    return { picked, onCloseAutoFocus };
}

function UserMenuItems({ onNavigate, picked }: { onNavigate?: () => void; picked: React.RefObject<boolean> }) {
    const locale = useLocale();
    const t = useT();
    const themePref = useThemePref();
    const { onLogout } = useWindowState();

    const pickTheme = (next: ThemePref) => {
        picked.current = true;
        setThemePref(next);
    };

    return (
        <>
            {THEME_PICKER_SHOWN && (
                <>
                    <DropdownMenuLabel>{t("theme.label")}</DropdownMenuLabel>
                    <DropdownMenuItem onSelect={() => pickTheme("system")}>
                        <Monitor className="size-3.5 text-subtle-foreground" />
                        <span className="flex-1 truncate">{t("theme.system")}</span>
                        {themePref === "system" ? <Check className="size-3.5 text-foreground" /> : null}
                    </DropdownMenuItem>
                    {THEMES.map((th) => {
                        const Icon = th.kind === "light" ? Sun : Moon;
                        return (
                            <DropdownMenuItem key={th.id} onSelect={() => pickTheme(th.id)}>
                                <Icon className="size-3.5 text-subtle-foreground" />
                                <span className="flex-1 truncate">{t(th.nameKey)}</span>
                                {themePref === th.id ? <Check className="size-3.5 text-foreground" /> : null}
                            </DropdownMenuItem>
                        );
                    })}
                    <DropdownMenuSeparator />
                </>
            )}
            <DropdownMenuLabel>{t("lang.label")}</DropdownMenuLabel>
            <DropdownMenuItem
                onSelect={() => {
                    picked.current = true;
                    setLocalePref("zh-CN");
                }}
            >
                <Globe className="size-3.5 text-subtle-foreground" />
                <span className="flex-1 truncate">{t("lang.zh")}</span>
                {locale === "zh-CN" ? <Check className="size-3.5 text-foreground" /> : null}
            </DropdownMenuItem>
            <DropdownMenuItem
                onSelect={() => {
                    picked.current = true;
                    setLocalePref("en");
                }}
            >
                <Globe className="size-3.5 text-subtle-foreground" />
                <span className="flex-1 truncate">{t("lang.en")}</span>
                {locale === "en" ? <Check className="size-3.5 text-foreground" /> : null}
            </DropdownMenuItem>
            {onLogout ? (
                <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                        variant="destructive"
                        onSelect={() => {
                            picked.current = true;
                            onNavigate?.();
                            onLogout();
                        }}
                    >
                        <LogOut className="size-3.5" />
                        <span className="flex-1 truncate">{t("user.logout")}</span>
                    </DropdownMenuItem>
                </>
            ) : null}
        </>
    );
}

export function NavUser({ onNavigate }: { onNavigate?: () => void }) {
    const t = useT();
    const { username } = useWindowState();
    const name = username || t("user.operator");
    const initial = (name.trim()[0] || "A").toUpperCase();
    const { picked, onCloseAutoFocus } = usePicked();
    return (
        <div className="mt-auto shrink-0 border-t border-border-subtle pt-1">
            <DropdownMenu modal={false}>
                <DropdownMenuTrigger
                    className={cn(
                        listItem,
                        "h-10 w-full gap-2 text-left data-[state=open]:bg-fill-strong data-[state=open]:text-foreground",
                    )}
                >
                    <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-emphasis text-xs font-semibold uppercase text-foreground">
                        {initial}
                    </span>
                    <span className="min-w-0 flex-1">
                        <span className="block truncate text-xs font-medium leading-tight text-foreground">{name}</span>
                        <span className="block truncate text-2xs leading-tight text-subtle-foreground">
                            {t("user.role")}
                        </span>
                    </span>
                    <ChevronsUpDown className="size-3.5 shrink-0 text-subtle-foreground" aria-hidden />
                </DropdownMenuTrigger>
                <DropdownMenuContent
                    side="top"
                    align="start"
                    className="w-(--radix-dropdown-menu-trigger-width)"
                    onCloseAutoFocus={onCloseAutoFocus}
                >
                    <UserMenuItems onNavigate={onNavigate} picked={picked} />
                </DropdownMenuContent>
            </DropdownMenu>
        </div>
    );
}
