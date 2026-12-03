import { type PluginMentionKindInfo, type PluginTabRef, type PluginViewInfo, paneIcon, pluginViews } from "@/agent";
import { defineTabKind, screenTitle } from "@/window";
import { PluginTab } from "./plugin-panes";
import { pluginTabKey, withShared } from "./tab-identity";

declare module "@/window/tab-host" {
    interface WorkspaceTabMap {
        plugin: PluginTabRef;
    }
    interface ScreenEnv {
        pluginKinds: PluginMentionKindInfo[];
        pluginViews: PluginViewInfo[];
    }
}

const matches = (pattern: string, key: string) => {
    try {
        return new RegExp(pattern).test(key);
    } catch {
        return false;
    }
};

export function contributePluginTabs() {
    defineTabKind("plugin", {
        key: pluginTabKey,
        shared: (tab) => Boolean(tab.shared),
        // 打开时固化 shared 标记随标签持久, 避免重载前身份漂移.
        normalize: (tab) => withShared(tab, pluginViews()),
        title: (tab) => tab.title,
        icon: (tab) => {
            const Icon = paneIcon({ plugin: tab.plugin, key: tab.view });
            return <Icon className="size-4" />;
        },
        render: (tab, ctx) => <PluginTab tab={tab} workspaceID={ctx.workspaceID} />,
        screen: (tab, env) => {
            const kind = env.pluginKinds.find(
                (k) => k.plugin === tab.plugin && k.view === tab.view && k.pattern && matches(k.pattern, tab.id),
            );
            if (kind) return `- @{${kind.kind}:${tab.id}}${screenTitle(tab.title)}`;
            const label = env.pluginViews.find((v) => v.plugin === tab.plugin && v.key === tab.view)?.label ?? tab.view;
            // i18n-allow: 给模型看的屏幕文字不译 (见 @docs/internals/i18n.md)
            return `- 插件 ${tab.plugin} 的${label}${screenTitle(tab.title)}${tab.id ? ` (id ${tab.id})` : ""}`;
        },
    });
}
