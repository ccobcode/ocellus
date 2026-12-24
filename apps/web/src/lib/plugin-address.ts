import { workspaceHref } from "./console";

/** 插件页面在组织下的地址：分区 /organizations/<id>/plugins/<插件>/<分区>，条目视图再加一段条目标识。 */
export interface PluginRoute {
    workspaceID: number;
    plugin: string;
    /** 分区键；带 node 时为视图键。 */
    key: string;
    node?: string;
}

export const pluginHref = (workspaceID: number, plugin: string, key: string, node?: string): string =>
    `/organizations/${workspaceID}/plugins/${[plugin, key, ...(node ? [node] : [])].map(encodeURIComponent).join("/")}`;

/** 分区的地址；pane 为 <插件>/<分区>，其余（overview）指组织概览。 */
export function paneHref(workspaceID: number, pane: string): string {
    const [plugin, key] = pane.split("/");
    return key ? pluginHref(workspaceID, plugin, key) : workspaceHref(workspaceID);
}

export function pluginRouteOf(pathname: string): PluginRoute | null {
    const m = /^\/organizations\/(\d+)\/plugins\/([^/]+)\/([^/]+)(?:\/([^/]+))?\/?$/.exec(pathname);
    if (!m) return null;
    const [plugin, key, node] = m.slice(2).map((part) => part && decodeURIComponent(part));
    return { workspaceID: Number(m[1]), plugin, key, ...(node ? { node } : {}) };
}
