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
import { Check, ChevronsUpDown, Globe, LogOut, Monitor, Moon, Settings, Sun } from "lucide-react";
import * as React from "react";
import { setLocalePref, useLocale, useT } from "@/i18n";
import { KeyHint } from "@/keyboard";
import { Link } from "@/navigation";
import { settingsItem } from "@/window/sidebar/sidebar-items";

export interface Account {
    username: string;
    onLogout: () => void;
}

function usePicked() {
    const picked = React.useRef(false);
    const onCloseAutoFocus = (e: Event) => {
        if (picked.current) e.preventDefault();
        picked.current = false;
    };
    return { picked, onCloseAutoFocus };
}

function UserMenuItems({
    onLogout,
    onNavigate,
    picked,
}: {
    onLogout: () => void;
    onNavigate?: () => void;
    picked: React.RefObject<boolean>;
}) {
    const locale = useLocale();
    const t = useT();
    const themePref = useThemePref();

    const pickTheme = (next: ThemePref) => {
        picked.current = true;
        setThemePref(next);
    };

    return (
        <>
            <DropdownMenuItem
                asChild
                onSelect={() => {
                    picked.current = true;
                    onNavigate?.();
                }}
            >
                <Link href={settingsItem.url}>
                    <Settings className="size-3.5 text-subtle-foreground" />
                    <span className="flex-1 truncate">{t("user.settings")}</span>
                    <KeyHint id="settings.open" className="text-xs" />
                </Link>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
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
            <p className="px-2 pt-1 pb-0.5 text-2xs text-subtle-foreground tabular-nums">
                Ocellus v{__OCELLUS_VERSION__}
            </p>
        </>
    );
}

/** 账号菜单：窄栏底部只有头像（rail），抽屉里写出名字。 */
export function NavUser({ account, rail, onNavigate }: { account: Account; rail?: boolean; onNavigate?: () => void }) {
    const t = useT();
    const name = account.username || t("user.operator");
    const initial = (name.trim()[0] || "A").toUpperCase();
    const { picked, onCloseAutoFocus } = usePicked();
    const menu = <UserMenuItems onLogout={account.onLogout} onNavigate={onNavigate} picked={picked} />;
    if (rail)
        return (
            <DropdownMenu modal={false}>
                <DropdownMenuTrigger
                    aria-label={name}
                    title={name}
                    className="grid size-8 shrink-0 place-items-center rounded-full bg-background text-xs font-semibold uppercase text-foreground outline-none transition-colors hover:bg-emphasis focus-ring data-[state=open]:bg-emphasis"
                >
                    {initial}
                </DropdownMenuTrigger>
                {/* 头像在 76px 的窄栏里居中，右缘到纸边 22px，再让 4px：菜单落在纸的左下角内，左与下留白相同，不压住窄栏的字 */}
                <DropdownMenuContent
                    side="right"
                    sideOffset={26}
                    align="end"
                    className="w-56"
                    onCloseAutoFocus={onCloseAutoFocus}
                >
                    <DropdownMenuLabel className="truncate">{name}</DropdownMenuLabel>
                    {menu}
                </DropdownMenuContent>
            </DropdownMenu>
        );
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
                    {menu}
                </DropdownMenuContent>
            </DropdownMenu>
        </div>
    );
}
