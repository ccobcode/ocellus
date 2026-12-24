import * as React from "react";
import type { T } from "@/i18n";

/** 工作空间内容标签注册表（各领域经 declaration merging 扩展 WorkspaceTabMap）。 */
// biome-ignore lint/suspicious/noEmptyInterface: 各领域经 declaration merging 往里加自己的标签种类
export interface WorkspaceTabMap {}

export type WorkspaceTab = { [K in keyof WorkspaceTabMap]: { kind: K } & WorkspaceTabMap[K] }[keyof WorkspaceTabMap];
export type TabOf<K extends keyof WorkspaceTabMap> = { kind: K } & WorkspaceTabMap[K];

export interface TabContext {
    workspaceID: number;
    key: string;
    active: boolean;
    retitle: (title: string) => void;
    replace: (tab: WorkspaceTab) => void;
    close: () => void;
    setDirty: (dirty: boolean) => void;
}

// biome-ignore lint/suspicious/noEmptyInterface: 插件宿主经 declaration merging 加插件的引用种类与视图
export interface ScreenEnv {}

const SCREEN_TITLE_CHARS = 60;

export function screenTitle(title?: string): string {
    const one = (title ?? "").replace(/\s+/g, " ").trim();
    if (!one) return "";
    return ` "${one.length > SCREEN_TITLE_CHARS ? `${one.slice(0, SCREEN_TITLE_CHARS - 1)}…` : one}"`;
}

export interface TabKind<K extends keyof WorkspaceTabMap> {
    key: (tab: TabOf<K>) => string;
    /** 多实例是否共用同一标签（切内容时标题原位淡入）。 */
    shared?: (tab: TabOf<K>) => boolean;
    /** 内容自己的页面地址；有地址的标签可在新标签页打开，也可由 defineTabLink 从地址还原。 */
    href?: (tab: TabOf<K>, workspaceID: number) => string | null;
    title: (tab: TabOf<K>, t: T) => string;
    /** 同名标签的括号区分后缀。 */
    detail?: (tab: TabOf<K>, label: string) => string;
    hint?: (tab: TabOf<K>) => string;
    icon: (tab: TabOf<K>, label: string) => React.ReactNode;
    render: (tab: TabOf<K>, ctx: TabContext) => React.ReactNode;
    /** 打开前规整标签数据（如补全绝对路径）。 */
    normalize?: (tab: TabOf<K>, dir: { path: string; home?: string }) => TabOf<K>;
    /** 注入模型上下文的屏幕描述行；省略则不计入屏幕状态。 */
    screen?: (tab: TabOf<K>, env: ScreenEnv) => string;
}

type AnyKind = TabKind<keyof WorkspaceTabMap>;
const kinds = new Map<string, AnyKind>();

export function defineTabKind<K extends keyof WorkspaceTabMap>(kind: K, def: TabKind<K>) {
    kinds.set(kind, def as unknown as AnyKind);
}

export const tabKind = (tab: WorkspaceTab): AnyKind | undefined => kinds.get(tab.kind);

export const keyOfTab = (tab: WorkspaceTab): string => tabKind(tab)?.key(tab as never) ?? `${tab.kind}:`;

type LinkTab = (href: string, workspaceID: number) => WorkspaceTab | null;
const links = new Map<string, LinkTab>();

/** 登记某类页面地址对应的副栏标签：会话内点到这类链接时就地在副栏打开，而不离开会话；内容须在本工作空间下打开而地址属于别处时返回 null。 */
export function defineTabLink(id: string, link: LinkTab) {
    links.set(id, link);
}

export function tabOfHref(href: string, workspaceID: number): WorkspaceTab | null {
    for (const link of links.values()) {
        const tab = link(href, workspaceID);
        if (tab) return tab;
    }
    return null;
}

export const hrefOfTab = (tab: WorkspaceTab, workspaceID: number): string | null =>
    tabKind(tab)?.href?.(tab as never, workspaceID) ?? null;

export interface TabMenuItem {
    label: string;
    onSelect: () => void;
    disabled?: boolean;
}

export interface TabMenuContext {
    workspaceID: number;
    dir: { path: string; home?: string };
    t: T;
    /** 复制文本到剪贴板，失败由菜单宿主统一通知（菜单随点击收起，成功无处就地回报）。 */
    copy: (text: string) => Promise<boolean>;
}

export interface TabMenuGroup {
    order: number;
    items: (tab: WorkspaceTab, ctx: TabMenuContext) => TabMenuItem[];
}

const menus = new Map<string, TabMenuGroup>();

export function defineTabMenu(id: string, group: TabMenuGroup) {
    menus.set(id, group);
}

export const tabMenuGroups = (tab: WorkspaceTab, ctx: TabMenuContext): TabMenuItem[][] =>
    [...menus.values()]
        .sort((a, b) => a.order - b.order)
        .map((group) => group.items(tab, ctx))
        .filter((items) => items.length > 0);

/** 在会话副栏打开标签；仅会话页提供，其余页面各有地址，直接跳转。 */
export type OpenInWorkspace = (tab: WorkspaceTab) => void;

export const WorkspaceOpen = React.createContext<OpenInWorkspace | null>(null);

export function useOpenInWorkspace(): OpenInWorkspace | null {
    return React.useContext(WorkspaceOpen);
}

export const ActiveTabContext = React.createContext<WorkspaceTab | null>(null);

export function useActiveTab(): WorkspaceTab | null {
    return React.useContext(ActiveTabContext);
}
