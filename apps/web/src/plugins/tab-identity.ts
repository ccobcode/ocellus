import type { PluginTabRef, PluginViewInfo } from "@/agent";

/** 插件标签唯一键 (依赖随标签持久化的 shared 标记, 独立于插件前端加载状态). */
export const pluginTabKey = (tab: PluginTabRef): string =>
    tab.shared ? `p:${tab.plugin}/${tab.view}` : `p:${tab.plugin}/${tab.view}/${tab.id}`;

/** 按服务端视图清单补全 shared 标记 (清单未就绪时为 false). */
export const withShared = <T extends PluginTabRef>(tab: T, views: readonly PluginViewInfo[] | undefined): T => ({
    ...tab,
    shared: Boolean(views?.some((v) => v.plugin === tab.plugin && v.key === tab.view && v.shared_tab)),
});
