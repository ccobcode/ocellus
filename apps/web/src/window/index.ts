// window 领域门面（见 @docs/architecture.md）。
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
export { useDeveloper, usePlatformWorkspace } from "./lib/user";
export {
    createWorkspace,
    updateWorkspace,
    useWorkspaceDetail,
    useWorkspaceNames,
    useWorkspaceOptions,
    useWorkspaceSearch,
    useWorkspaces,
} from "./lib/workspace-list";
export {
    SidebarCloseButton,
    SidebarDrawer,
    SidebarHeader,
    SidebarPanel,
    SidebarTitle,
    sidebarScroll,
} from "./sidebar/sidebar-shell";
export { SettingForm, SettingRow, useSettingDraft } from "./setting-form";
export { defineSideView, SideView, SideViewHeader } from "./side-views";
export { Split } from "./split";
export {
    ActiveTabContext,
    defineTabKind,
    defineTabLink,
    defineTabMenu,
    hrefOfTab,
    keyOfTab,
    type ScreenEnv,
    screenTitle,
    tabKind,
    tabOfHref,
    useActiveTab,
    useOpenInWorkspace,
    WorkspaceOpen,
    type WorkspaceTab,
} from "./tab-host";
export { WorkspaceFilter, WorkspaceSelect } from "./workspace-filter";
export { WorkspaceMark } from "./workspace-mark";
export { useWorkspaceNav, WorkspaceNavProvider } from "./workspace-nav";
export {
    defineWorkspaceBottomPanel,
    WorkspaceBottomPanels,
    WorkspacePanels,
    WorkspacePanelToggles,
} from "./workspace-panels";
export { useWorkspaceTabs } from "./workspace-tabs";
export { type PageParent, PageTitle, usePageTitle } from "./page-title";
