// window 领域门面 (见 @docs/architecture.md).
export { definePaletteMode, definePaletteSource, type PaletteContext, type PaletteRow } from "./command-palette";
export { deliverNotice, readMarker, useNotifyPrefs, writeMarker } from "./lib/notify";
export {
    advance,
    baseline,
    type Coalescer,
    coalescer,
    type Notice,
    type NotifyItem,
    type NotifyKind,
    type Places,
    summarize,
} from "./lib/notify-core";
export { recallFor, rememberFor } from "./lib/local-memory";
export { openHref, pick, searchOrder } from "./lib/quick-open";
export { useWide } from "./lib/use-wide";
export { useDeveloper } from "./lib/user";
export {
    createWorkspace,
    updateWorkspace,
    useWorkspaceDetail,
    useWorkspaceNames,
    useWorkspaceSearch,
    useWorkspaces,
} from "./lib/workspace-list";
export { FrameMotion, MainCard, PageMotion } from "./page-motion";
export { RightAside, RightAsideHeader } from "./right-aside";
export {
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarPanel,
    SidebarTitle,
    sidebarScroll,
} from "./sidebar/sidebar-shell";
export { NavItemBody, NavLink, NavSection } from "./sidebar/nav-main";
export type { NavBadge } from "./sidebar/sidebar-items";
export { Split } from "./split";
export {
    ActiveTabContext,
    defineTabKind,
    defineTabMenu,
    keyOfTab,
    type ScreenEnv,
    screenTitle,
    tabKind,
    useActiveTab,
    useOpenInWorkspace,
    WorkspaceOpen,
    type WorkspaceTab,
} from "./tab-host";
export { TitlebarActions, useTitlebarTabsAnchor } from "./titlebar-status";
export { WorkspaceFilter, WorkspaceSelect } from "./workspace-filter";
export { WorkspaceMark } from "./workspace-mark";
export { useWorkspaceNav, type WorkspaceNav, WorkspaceNavContext } from "./workspace-nav";
export {
    defineWorkspaceBottomPanel,
    defineWorkspaceRightView,
    showRightView,
    WorkspaceBottomPanels,
    WorkspacePanels,
    WorkspacePanelToggles,
    WorkspaceRightViews,
} from "./workspace-panels";
export { useWorkspaceTabs } from "./workspace-tabs";
