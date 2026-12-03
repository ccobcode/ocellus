import { type LucideIcon, type LucideProps, Puzzle } from "lucide-react";
import * as React from "react";
import type { PluginTools } from "@/agent/feed/registries/tools";
import type { PluginMentionEntry } from "@/agent/lib/plugin-mentions";

/** agent 侧插件宿主接口 (见 @docs/architecture.md): 启动时经 providePluginHost 注入, 按项订阅避免全量重渲. */

export interface PluginPaneRef {
    plugin: string;
    key: string;
    label: string;
}

/** 插件视图标签实例引用; shared 标记所有实例复用同一标签页 (对应清单 views[].sharedTab). */
export interface PluginTabRef {
    plugin: string;
    view: string;
    id: string;
    title: string;
    shared?: boolean;
}

/** 插件为 @ 引用提供的渲染器; Mark 必须纯渲染 (无副作用与点击交互). */
export interface MentionRenderer {
    icon?: LucideIcon;
    Mark?: React.ComponentType<{ entryKey: string; entry: PluginMentionEntry | null }>;
}

/** 插件宿主适配器: 提供注册表订阅与按项读取接口 (未加载时返回 undefined). */
export interface PluginHost {
    subscribe: (onChange: () => void) => () => void;
    useEnsure: (ids: readonly string[] | undefined) => void;
    entryIcon: (plugin: string, key: string) => LucideIcon | undefined;
    /** 分区是否铺满纸面; 插件未加载时为 undefined. */
    entryFlush: (plugin: string, key: string) => boolean | undefined;
    icon: (plugin: string, name: string) => LucideIcon | undefined;
    mentionRenderer: (kind: string) => MentionRenderer | undefined;
    tools: (plugin: string) => PluginTools | undefined;
    PaneFrame: React.ComponentType<{ pane: PluginPaneRef; workspaceID: number }>;
    ViewTab: React.ComponentType<{ tab: PluginTabRef; workspaceID: number }>;
    Action: React.ComponentType<{ plugin: string; name: string; workspaceID: number }>;
}

const none: PluginHost = {
    subscribe: () => () => {},
    useEnsure: () => {},
    entryIcon: () => undefined,
    entryFlush: () => undefined,
    icon: () => undefined,
    mentionRenderer: () => undefined,
    tools: () => undefined,
    PaneFrame: () => null,
    ViewTab: () => null,
    Action: () => null,
};

let host = none;

/** 注入插件宿主实现并返回撤销函数. */
export function providePluginHost(next: PluginHost): () => void {
    host = next;
    return () => {
        if (host === next) host = none;
    };
}

export const paneKey = (p: Pick<PluginPaneRef, "plugin" | "key">): string => `${p.plugin}/${p.key}`;

export const findPane = (panes: PluginPaneRef[], pane: string): PluginPaneRef | undefined =>
    panes.find((p) => paneKey(p) === pane);

export const useEnsurePlugins = (ids: readonly string[] | undefined): void => host.useEnsure(ids);

const useHostItem = <T>(read: () => T): T => React.useSyncExternalStore(host.subscribe, read, read);

export const usePaneIcon = (p: Pick<PluginPaneRef, "plugin" | "key">) =>
    useHostItem((): LucideIcon => host.entryIcon(p.plugin, p.key) ?? Puzzle);
export const usePluginIcon = (plugin: string, name: string | undefined) =>
    useHostItem(() => (plugin && name ? host.icon(plugin, name) : undefined));
export const useMentionRenderer = (kind: string) => useHostItem(() => host.mentionRenderer(kind));
export const usePaneFlush = (pane: PluginPaneRef | undefined) =>
    useHostItem(() => (pane ? host.entryFlush(pane.plugin, pane.key) : undefined));
export const usePluginTools = (plugin: string) => useHostItem(() => (plugin ? host.tools(plugin) : undefined));

/** 返回按键缓存的自订阅图标组件, 插件加载后仅该图标局部重渲. */
function subscribedIcon(key: string, cache: Map<string, LucideIcon>, use: () => LucideIcon): LucideIcon {
    let Icon = cache.get(key);
    if (!Icon) {
        Icon = React.forwardRef<SVGSVGElement, LucideProps>(function PluginIcon(props, ref) {
            return React.createElement(use(), { ...props, ref });
        });
        cache.set(key, Icon);
    }
    return Icon;
}

const paneIcons = new Map<string, LucideIcon>();
export const paneIcon = (p: Pick<PluginPaneRef, "plugin" | "key">): LucideIcon => {
    const ref = { plugin: p.plugin, key: p.key };
    return subscribedIcon(paneKey(p), paneIcons, () => usePaneIcon(ref));
};

const mentionIcons = new Map<string, LucideIcon>();
export const mentionIcon = (kind: string): LucideIcon =>
    subscribedIcon(kind, mentionIcons, () => useMentionRenderer(kind)?.icon ?? Puzzle);

export function PluginPaneFrame(props: { pane: PluginPaneRef; workspaceID: number }) {
    return React.createElement(host.PaneFrame, props);
}

export function PluginTab(props: { tab: PluginTabRef; workspaceID: number }) {
    return React.createElement(host.ViewTab, props);
}

/** 插件组件错误边界, 出错时渲染 fallback 并支持函数形式的 retry 重置. */
export class PluginBoundary extends React.Component<
    {
        fallback: React.ReactNode | ((error: Error, retry: () => void) => React.ReactNode);
        children: React.ReactNode;
    },
    { error: Error | null }
> {
    state: { error: Error | null } = { error: null };
    static getDerivedStateFromError(error: unknown) {
        return { error: error instanceof Error ? error : new Error(String(error)) };
    }
    retry = () => this.setState({ error: null });
    render() {
        const { error } = this.state;
        if (!error) return this.props.children;
        const { fallback } = this.props;
        return typeof fallback === "function" ? fallback(error, this.retry) : fallback;
    }
}

export function PluginAction(props: { plugin: string; name: string; workspaceID: number }) {
    return React.createElement(host.Action, props);
}
