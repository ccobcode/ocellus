import { settingsItem } from "@/window/sidebar/sidebar-items";

export const inSettings = (pathname: string) =>
    pathname === settingsItem.url || pathname.startsWith(`${settingsItem.url}/`);
