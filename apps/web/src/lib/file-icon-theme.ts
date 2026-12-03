/** VS Code 文件图标主题匹配算法 (纯函数). */

export interface FileIconMaps {
    fileNames?: Record<string, string>;
    fileExtensions?: Record<string, string>;
    folderNames?: Record<string, string>;
    folderNamesExpanded?: Record<string, string>;
    rootFolderNames?: Record<string, string>;
    rootFolderNamesExpanded?: Record<string, string>;
}

export interface FileIconThemeFile extends FileIconMaps {
    iconDefinitions: Record<string, { iconPath: string }>;
    file: string;
    folder: string;
    folderExpanded: string;
    rootFolder: string;
    rootFolderExpanded: string;
    light?: FileIconMaps;
}

export interface FileIconItem {
    /** 文件名或相对路径 (含上级目录时参与匹配, 如 .config/stylelintrc). */
    name: string;
    folder?: boolean;
    open?: boolean;
    root?: boolean;
    light?: boolean;
}

/** 按 VS Code 优先级解析图标 ID: 小写匹配, 文件依次查文件名与后缀链, 浅色主题优先查 light 表. */
export function fileIconOf(theme: FileIconThemeFile, item: FileIconItem): string {
    const parts = item.name.toLowerCase().split("/").filter(Boolean);
    const name = parts.at(-1) ?? "";
    const parent = parts.at(-2);
    const tables = item.light && theme.light ? [theme.light, theme] : [theme];
    const find = (pick: (maps: FileIconMaps) => Record<string, string> | undefined, keys: string[]) => {
        for (const key of keys) for (const maps of tables) if (pick(maps)?.[key]) return pick(maps)?.[key];
    };
    const names = parent ? [`${parent}/${name}`, name] : [name];
    if (item.folder) {
        if (item.root)
            return (
                find((m) => (item.open ? m.rootFolderNamesExpanded : m.rootFolderNames), [name]) ??
                (item.open ? theme.rootFolderExpanded : theme.rootFolder)
            );
        return (
            find((m) => (item.open ? m.folderNamesExpanded : m.folderNames), names) ??
            (item.open ? theme.folderExpanded : theme.folder)
        );
    }
    const dots = name.split(".");
    const extensions = dots.slice(1).map((_, i) => dots.slice(i + 1).join("."));
    return find((m) => m.fileNames, names) ?? find((m) => m.fileExtensions, extensions) ?? theme.file;
}
