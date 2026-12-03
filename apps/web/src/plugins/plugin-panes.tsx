import type { LucideIcon } from "lucide-react";
import * as React from "react";
import { ListEmpty } from "@ocellus/design";
import { useOpenInWorkspace } from "@/window";
import { useT } from "@/i18n";
import {
    type MentionRenderer,
    type PluginPaneRef,
    type PluginTabRef,
    PluginBoundary,
    type PluginState,
    type PluginTools,
    providePluginHost,
    usePlugins,
} from "@/agent";
import {
    ensurePlugin,
    mentionRenderer,
    paneEntry,
    pluginAction,
    pluginIcon,
    pluginTools,
    subscribe,
    usePaneEntry,
    usePluginLoad,
} from "@/plugins/runtime";
import { cn } from "@ocellus/design";

/** 插件分区与视图挂载层: 运行时按需加载插件前端产物并提供故障边界. */

export type OpenTab = (tab: PluginTabRef) => void;

export type PaneComponent = React.ComponentType<{
    workspaceID?: number;
    openTab?: OpenTab;
    id?: string;
}>;

export interface PaneEntry {
    component: PaneComponent;
    /** 插件内部 Suspense 回退骨架. */
    loading?: PaneComponent;
    icon?: LucideIcon;
    flush?: boolean;
}

export type PaneModule = Record<string, PaneEntry>;

export type MentionModule = Record<string, MentionRenderer>;

export type IconModule = Record<string, LucideIcon>;

/** 工具渲染规格映射 (键为无前缀工具短名). */
export type ToolModule = PluginTools;

export type ActionComponent = React.ComponentType<{ workspaceID: number }>;

export type ActionModule = Record<string, ActionComponent>;

export function PluginLoading() {
    const t = useT();
    return (
        <div
            role="status"
            aria-busy="true"
            className="flex min-h-0 min-w-0 flex-1 items-center justify-center p-5 text-xs text-muted-foreground"
        >
            {t("common.loading")}
        </div>
    );
}

function PluginSurface({
    plugin,
    entryKey,
    noun,
    ...props
}: React.ComponentProps<PaneComponent> & {
    plugin: string;
    entryKey: string;
    noun: string;
}) {
    React.useEffect(() => ensurePlugin(plugin), [plugin]);
    const entry = usePaneEntry(plugin, entryKey);
    const { state, error } = usePluginLoad(plugin);
    if (error) return <ListEmpty kind="error" message={error} onRetry={() => ensurePlugin(plugin)} />;
    if (!entry)
        return state === "ready" ? (
            <ListEmpty kind="missing" noun={noun} id={`${plugin}/${entryKey}`} />
        ) : (
            <PluginLoading />
        );
    const Renderer = entry.component;
    const Loading = entry.loading;
    return (
        <PluginBoundary
            key={`${plugin}/${entryKey}/${props.workspaceID ?? ""}/${props.id ?? ""}`}
            fallback={(failure, retry) => <ListEmpty kind="error" message={failure.message} onRetry={retry} />}
        >
            <React.Suspense fallback={Loading ? <Loading {...props} /> : <PluginLoading />}>
                <Renderer {...props} />
            </React.Suspense>
        </PluginBoundary>
    );
}

function PluginPane({ pane, workspaceID }: { pane: PluginPaneRef; workspaceID: number }) {
    const t = useT();
    const open = useOpenInWorkspace();
    const openTab = React.useMemo<OpenTab | undefined>(
        () => (open ? (tab) => open({ ...tab, kind: "plugin" }) : undefined),
        [open],
    );
    return (
        <PluginSurface
            plugin={pane.plugin}
            entryKey={pane.key}
            workspaceID={workspaceID}
            openTab={openTab}
            noun={t("plugin.pane.noun")}
        />
    );
}

export const PluginPaneFrame = React.memo(function PluginPaneFrame({
    pane,
    workspaceID,
}: {
    pane: PluginPaneRef;
    workspaceID: number;
}) {
    // 产物就绪前跳过边距猜测.
    const entry = usePaneEntry(pane.plugin, pane.key);
    const flush = entry ? Boolean(entry.flush) : undefined;
    return (
        <div className={cn("@container flex min-h-0 min-w-0 flex-1 flex-col", flush === false && "p-5")}>
            <PluginPane pane={pane} workspaceID={workspaceID} />
        </div>
    );
});

export function PluginTab({ tab, workspaceID }: { tab: PluginTabRef; workspaceID: number }) {
    const t = useT();
    return (
        <section data-domain-view className="relative flex min-h-0 flex-1 flex-col">
            <PluginSurface
                plugin={tab.plugin}
                entryKey={tab.view}
                workspaceID={workspaceID}
                id={tab.id}
                noun={t("plugin.view.noun")}
            />
        </section>
    );
}

function usePluginStates(): ReadonlyMap<string, PluginState> | null {
    const installed = usePlugins().data;
    return React.useMemo(() => (installed ? new Map(installed.map((p) => [p.id, p.state])) : null), [installed]);
}

/** 按需加载运行中插件的前端产物 (状态未就绪时乐观加载). */
function useEnsureRunningPlugins(ids: readonly string[] | undefined): void {
    const states = usePluginStates();
    const key = ids?.length
        ? [...new Set(ids)]
              .filter((id) => !states || states.get(id) === "running")
              .sort()
              .join(",")
        : "";
    React.useEffect(() => {
        if (key) for (const id of key.split(",")) ensurePlugin(id);
    }, [key]);
}

/** 插件页头操作槽: 仅在插件运行且产物就绪时渲染, 故障静默降级. */
function PluginActionSlot({ plugin, name, workspaceID }: { plugin: string; name: string; workspaceID: number }) {
    const running = usePluginStates()?.get(plugin) === "running";
    React.useEffect(() => {
        if (running) ensurePlugin(plugin);
    }, [running, plugin]);
    const Action = React.useSyncExternalStore(subscribe, () => pluginAction(plugin, name));
    if (!running || !Action) return null;
    return (
        <PluginBoundary key={`${plugin}/${name}/${workspaceID}`} fallback={null}>
            <Action workspaceID={workspaceID} />
        </PluginBoundary>
    );
}

export function contributePluginHost() {
    providePluginHost({
        subscribe,
        useEnsure: useEnsureRunningPlugins,
        entryIcon: (plugin, key) => paneEntry(plugin, key)?.icon,
        entryFlush: (plugin, key) => {
            const entry = paneEntry(plugin, key);
            return entry ? Boolean(entry.flush) : undefined;
        },
        icon: pluginIcon,
        mentionRenderer,
        tools: pluginTools,
        PaneFrame: PluginPaneFrame,
        ViewTab: PluginTab,
        Action: PluginActionSlot,
    });
}
