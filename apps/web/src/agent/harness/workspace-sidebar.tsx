import { House, type LucideIcon } from "lucide-react";
import { type NavBadge, NavLink, NavSection, sidebarScroll } from "@/window";
import { cn } from "@ocellus/design";
import { paneIcon, paneKey, type PluginPaneRef } from "@/agent/plugin-port";
import { useT } from "@/i18n";
import { usePlugins } from "@/agent/lib/client";
import { workspaceHref } from "@/lib/console";

export interface WorkspaceNavItem {
    key: string;
    label: string;
    icon: LucideIcon;
    href: string;
    /** 合并在同一入口下的额外视图键. */
    keys?: readonly string[];
    /** 下钻替换整个左栏 (如进入会话子页). */
    drill?: boolean;
}

export interface WorkspaceNavGroup {
    key: string;
    label?: string;
    items: WorkspaceNavItem[];
}

const NO_ITEMS: WorkspaceNavItem[] = [];
const NO_GROUPS: WorkspaceNavGroup[] = [];
const NO_PANES: PluginPaneRef[] = [];
const NO_BADGES: Readonly<Record<string, NavBadge | undefined>> = {};
const noop = () => {};

/** 工作空间导航左栏: 概览 + 顶层项 + 宿主业务分组 + 按插件分组的插件分区. */
export function WorkspaceSidebar({
    workspaceID = 0,
    activeKey = "overview",
    covered = false,
    topItems = NO_ITEMS,
    hostGroups = NO_GROUPS,
    pluginPanes = NO_PANES,
    onFocusView = noop,
    onNavigate,
    badges = NO_BADGES,
}: {
    workspaceID?: number;
    activeKey?: string;
    /** 主体被独立标签遮盖时取消行高亮. */
    covered?: boolean;
    topItems?: WorkspaceNavItem[];
    hostGroups?: WorkspaceNavGroup[];
    pluginPanes?: PluginPaneRef[];
    onFocusView?: () => void;
    onNavigate?: () => void;
    badges?: Readonly<Record<string, NavBadge | undefined>>;
}) {
    const t = useT();
    const plugins = usePlugins();
    const pluginGroups: { plugin: string; label: string; panes: PluginPaneRef[] }[] = [];
    for (const p of pluginPanes) {
        const group = pluginGroups.find((g) => g.plugin === p.plugin);
        if (group) group.panes.push(p);
        else
            pluginGroups.push({
                plugin: p.plugin,
                label: plugins.data?.find((x) => x.id === p.plugin)?.name || p.plugin,
                panes: [p],
            });
    }

    const navItem = (item: WorkspaceNavItem) => (
        <NavLink
            key={item.key}
            href={item.href}
            active={!covered && (activeKey === item.key || Boolean(item.keys?.includes(activeKey)))}
            onClick={() => {
                onFocusView();
                onNavigate?.();
            }}
            icon={item.icon}
            label={item.label}
            badge={badges[item.key]}
            drill={item.drill}
        />
    );
    const overview: WorkspaceNavItem = {
        key: "overview",
        label: t("pane.overview"),
        icon: House,
        href: workspaceHref(workspaceID),
    };

    return (
        <nav aria-label={t("workspace.panes")} className={cn(sidebarScroll, "gap-3 py-1")}>
            <NavSection>{[overview, ...topItems].map(navItem)}</NavSection>

            {hostGroups.map((group) =>
                group.items.length > 0 ? (
                    <NavSection key={group.key} label={group.label}>
                        {group.items.map(navItem)}
                    </NavSection>
                ) : null,
            )}

            {pluginGroups.map((group) => (
                <NavSection key={group.plugin} label={group.label}>
                    {group.panes.map((p) =>
                        navItem({
                            key: paneKey(p),
                            label: p.label,
                            icon: paneIcon(p),
                            href: workspaceHref(workspaceID, new URLSearchParams([["tab", paneKey(p)]]).toString()),
                        }),
                    )}
                </NavSection>
            ))}
        </nav>
    );
}
