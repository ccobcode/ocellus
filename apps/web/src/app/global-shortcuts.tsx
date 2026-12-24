import { useRouter } from "@/navigation";
import { useShortcut } from "@/keyboard";
import { deleteWordBackward } from "@/keyboard/editing";
import { SHORTCUTS_URL, settingsItem } from "@/window/sidebar/sidebar-items";

/** 控制台全局快捷键（命令面板开关在 CommandPalette 中绑定）。 */
export function GlobalShortcuts() {
    const router = useRouter();
    useShortcut("settings.open", () => {
        // 已在设置内也拦截按键，避免触发浏览器设置
        if (!window.location.pathname.startsWith(settingsItem.url)) router.push(settingsItem.url);
    });
    useShortcut("shortcuts.show", () => router.push(SHORTCUTS_URL));
    useShortcut("input.deleteWordBackward", (_event, context) => deleteWordBackward(context.target));
    return null;
}
