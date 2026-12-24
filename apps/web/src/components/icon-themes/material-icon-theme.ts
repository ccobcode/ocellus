import manifest from "material-icon-theme/dist/material-icons.json?url";

/** Material Icon Theme 静态清单与按文件名索引的图标地址映射。 */
export const manifestURL = manifest;

const svgs = import.meta.glob<string>("../../../node_modules/material-icon-theme/icons/*.svg", {
    query: "?no-inline",
    import: "default",
    eager: true,
});
export const icons: Record<string, string> = Object.fromEntries(
    Object.entries(svgs).map(([path, url]) => [path.slice(path.lastIndexOf("/") + 1), url]),
);
