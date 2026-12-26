// @ocellus/design: the shared paper-and-ink etched design system of Ocellus.

// Provider
export { DesignLink, DesignProvider, type CodeHighlightToken, useDesign, useKeptState } from "./provider.js";

// Theme store
export {
    DEFAULT_THEME_PREF,
    SYSTEM_THEMES,
    THEMES,
    THEME_PICKER_SHOWN,
    applyTheme,
    emitThemeChange,
    onThemeApply,
    setThemePref,
    subscribeTheme,
    themeById,
    useDark,
    useTheme,
    useThemePref,
    type Theme,
    type ThemeId,
    type ThemePref,
} from "./theme.js";

// Utilities, formatting & locale helpers
export { attachScrollActivity, cn, isHttpUrl, selectedIn, slots } from "./utils.js";
export {
    EMPTY_TEXT,
    formatAgo,
    formatBytes,
    formatClock,
    formatCompact,
    formatPercent,
    formatDuration,
    formatNumber,
    formatRelative,
    formatSpan,
    formatTime,
    formatTimeTZ,
    sentence,
    translateDesign,
} from "./i18n.js";
export { useNow } from "./use-now.js";
export { useDialogAction, useLocalList, type DialogResult, type ListState, type Paged } from "./use-dialog-action.js";
export { ansiLines, ansiTokens, stripAnsi } from "./ansi.js";
export { codeLanguage, detectCodeLanguage } from "./code-language.js";
export { searchKeywords } from "./keywords.js";
export { simplePairs, splitFrontmatter } from "./frontmatter.js";
export {
    rehypePluginsFor,
    remarkPluginsFor,
    resolveSrcset,
    type MarkdownSource,
    type ResolveUrl,
} from "./markdown-pipeline.js";

// Radix UI primitives
export { Alert, AlertDescription, AlertTitle } from "./ui/alert.js";
export { Badge, CountBadge, type BadgeProps, type BadgeVariant, type StatusTone } from "./ui/badge.js";
export { Button, type ButtonProps } from "./ui/button.js";
export { Checkbox } from "./ui/checkbox.js";
export { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./ui/collapsible.js";
export { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "./ui/command.js";
export {
    ContextMenu,
    ContextMenuContent,
    ContextMenuItem,
    ContextMenuSeparator,
    ContextMenuTrigger,
} from "./ui/context-menu.js";
export {
    Dialog,
    DialogAlert,
    DialogBody,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogOverlay,
    DialogPane,
    DialogPortal,
    DialogTitle,
    ShortcutHint,
} from "./ui/dialog.js";
export {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuLabel,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
    menuContent,
    menuItem,
    menuSeparator,
} from "./ui/dropdown-menu.js";
export { useFocusReturn } from "./ui/focus-return.js";
export { HoverCard, HoverCardContent, HoverCardTrigger } from "./ui/hover-card.js";
export {
    Input,
    InputGroup,
    InputGroupAddon,
    InputGroupButton,
    InputGroupDivider,
    InputGroupInput,
    control,
} from "./ui/input.js";
export { Label } from "./ui/label.js";
export { Popover, PopoverContent, PopoverTrigger } from "./ui/popover.js";
export {
    SELECT_EMPTY_VALUE,
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
    selectTrigger,
} from "./ui/select.js";
export { Skeleton } from "./ui/skeleton.js";
export { Toaster } from "./ui/sonner.js";
export { Switch } from "./ui/switch.js";
export { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "./ui/table.js";
export { TablePagination, type TablePaginationProps } from "./ui/table-pagination.js";
export { Textarea } from "./ui/textarea.js";
export { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "./ui/tooltip.js";

// Etched visual primitives & composite components
export { Band, BandAside, BandColumns, Bands, Readout } from "./components/band.js";
export { BarList, type DistributionItem } from "./components/bar-list.js";
export {
    fillPage,
    FOLD_LINES,
    Fold,
    FreshDot,
    Kbd,
    panePage,
    StatusBadge,
    StatusGlyph,
    Tip,
    card,
    chipButton,
    chipOn,
    choiceCard,
    composerSurface,
    initialTile,
    itemHover,
    listItem,
    listItemAction,
    listItemOn,
    navItem,
    navItemIdle,
    navItemLead,
    navItemOn,
    page,
    pane,
    paneHead,
    paneList,
    rowAction,
    rowMeta,
    searchWidth,
    statusLabel,
    tabCloseFocus,
    tabFocus,
    cellLink,
    textLink,
    titleLink,
    WidestOf,
    type Status,
} from "./components/bits.js";
export { CodeBlock } from "./components/code-block.js";
export { CodeFrame, type CodeFrameFile } from "./components/code-frame.js";
export { ConfirmDialog } from "./components/confirm-dialog.js";
export { CopyAction, CopyButton, CopyTitle } from "./components/copy-button.js";
export { CopiedStatus, useCopied } from "./use-copied.js";
export {
    ActionsCell,
    DataRow,
    DataTable,
    type MaybeAction,
    SimpleTable,
    TextCell,
    TimeCell,
    TitleCell,
    type Column,
    type RowAction,
} from "./components/data-table.js";
export { SkeletonLines } from "./components/detail-skeleton.js";
export {
    BandEmpty,
    EmptyAction,
    EmptyRow,
    EmptyState,
    InlineError,
    ListEmpty,
    MenuEmpty,
} from "./components/empty-state.js";
export { ClosedEye, EyeGauge, LiveEye, StillEye } from "./components/eye.js";
export { Field } from "./components/field.js";
export { FilterBar, FilterPills, FilterSearchSelect, FilterSelect, type PillOption } from "./components/filter-bar.js";
export { FormDialog, type FormDialogTabs } from "./components/form-dialog.js";
export { Frontmatter } from "./components/frontmatter.js";
export { FilterRow, LedgerLayout, type LedgerLayoutProps, type LedgerSlot } from "./components/ledger-layout.js";
export {
    ListLine,
    ListLineAction,
    ListLineDetails,
    ListLineFacts,
    ListLineRow,
    listLineHead,
    type ListLineFact,
} from "./components/list-line.js";
export { LogoMark } from "./components/logo.js";
export { Markdown, MarkdownBody, codeOf, type MdSize } from "./components/markdown.js";
export { OverflowText } from "./components/overflow-text.js";
export { HeaderAction, HeaderMenu, PageHeader, type PageHeaderProps } from "./components/page-header.js";
export { CardRowsSkeleton, DividedRowsSkeleton, PageLoading, PaneSkeleton } from "./components/page-skeleton.js";
export { type SectionTab, SectionTabs } from "./components/section-tabs.js";
export { RelTime } from "./components/rel-time.js";
export { RiskTicks, type RiskTick } from "./components/risk-ticks.js";
export { ListStatus, SearchSelect, type SearchOption } from "./components/search-select.js";
export { Segmented, type SegmentedOption } from "./components/segmented.js";
export { SeverityBar, SeverityLegend } from "./components/severity-bar.js";
export { CheckGroup, ChoiceGroup, type ChoiceOption } from "./components/choice-group.js";
export { SwitchField } from "./components/switch-field.js";
export { Tabs, TabsContent, TabsList, TabsTrigger } from "./components/tabs.js";
export {
    CategoryTag,
    EnabledBadge,
    SeverityBadge,
    SourceTag,
    normalizeSeverity,
    severityLabelKey,
    type Severity,
    type Source,
} from "./components/status.js";
export { ThinkingFeather } from "./components/thinking-feather.js";
export { LinkBaseContext, OpenLinkContext, WebLink, useContentUrls } from "./components/web-link.js";
export {
    GraphScene,
    type GraphCallbacks,
    type GraphInsets,
    type GraphConfig,
    type GraphLink,
    type GraphNode,
    type GraphPhysicsLink,
    type GraphShape,
    type GraphSnapshot,
    type GraphStub,
    type GraphView,
} from "./graph3d/scene.js";
export {
    GraphFrame,
    GraphHead,
    GraphHeadRow,
    GraphHeadSub,
    GraphSkeleton,
    GraphStage,
    GraphToolButton,
    GraphTools,
    graphCard,
    graphStageMessage,
} from "./components/graph-frame.js";
