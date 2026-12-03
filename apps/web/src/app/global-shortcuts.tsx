import * as React from "react";
import { usePathname, useRouter, useSearchParams } from "@/navigation";
import { useShortcut } from "@/keyboard";
import { deleteWordBackward } from "@/keyboard/editing";
import { goBack, notePlace } from "@/window/lib/places";
import { workspaceIDOf } from "@/lib/console";
import { inSettings } from "@/window/settings-layer";
import { useWindowState } from "@/window/window-state";
import { SHORTCUTS_URL, settingsItem } from "@/window/sidebar/sidebar-items";

/** 控制台全局快捷键 (命令面板开关在 CommandPalette 中绑定). */
export function GlobalShortcuts() {
    const router = useRouter();
    const { update } = useWindowState();
    const pathname = usePathname();
    const query = useSearchParams().toString();
    React.useEffect(() => {
        const href = `${pathname}${query ? `?${query}` : ""}`;
        notePlace({ href, workspaceID: workspaceIDOf(pathname), tab: null });
        if (!inSettings(pathname)) {
            update((s) => (s.settingsFrom === href ? s : { ...s, settingsFrom: href }));
        }
    }, [pathname, query, update]);
    useShortcut("page.back", () => goBack(router.push));
    useShortcut("settings.open", () => {
        // 已在设置内也拦截按键, 避免触发浏览器设置
        if (!window.location.pathname.startsWith(settingsItem.url)) router.push(settingsItem.url);
    });
    useShortcut("shortcuts.show", () => router.push(SHORTCUTS_URL));
    useShortcut("input.deleteWordBackward", (_event, context) => deleteWordBackward(context.target));
    return null;
}
