import * as React from "react";
import { emitter } from "@/lib/emitter";
import { type FileIconItem, type FileIconThemeFile, fileIconOf } from "@/lib/file-icon-theme";
import { cn } from "@ocellus/design";

/** 基于 Material Icon Theme 的文件图标; 深浅色差异图标随暗色主题类切换显示. */
interface LoadedTheme {
    file: FileIconThemeFile;
    icons: Record<string, string>;
}

let loaded: LoadedTheme | null = null;
const themeLoaded = emitter();
// 异步加载图标清单, 就绪前渲染占位框.
void import("./icon-themes/material-icon-theme").then(async ({ manifestURL, icons }) => {
    const file = (await (await fetch(manifestURL)).json()) as FileIconThemeFile;
    loaded = { file, icons };
    themeLoaded.emit();
});

const urlOf = (theme: LoadedTheme, id: string) => {
    const path = theme.file.iconDefinitions[id]?.iconPath ?? "";
    return theme.icons[path.slice(path.lastIndexOf("/") + 1)];
};

export function FileIcon({ className, ...item }: Omit<FileIconItem, "light"> & { className?: string }) {
    const theme = React.useSyncExternalStore(themeLoaded.subscribe, () => loaded);
    const box = cn("size-4 shrink-0", className);
    if (!theme) return <span aria-hidden className={box} />;
    const dark = urlOf(theme, fileIconOf(theme.file, item));
    const light = urlOf(theme, fileIconOf(theme.file, { ...item, light: true }));
    if (light === dark) return <img src={dark} alt="" draggable={false} className={box} />;
    return (
        <>
            <img src={light} alt="" draggable={false} className={cn(box, "dark:hidden")} />
            <img src={dark} alt="" draggable={false} className={cn(box, "hidden dark:block")} />
        </>
    );
}
