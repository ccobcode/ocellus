// 插件前端运行时加载器：经 __OCELLUS_SHARED__ 与 /plugin-runtime/ import map 向插件 bundle 共享宿主单例。

import * as Design from "@ocellus/design";
import type { LucideIcon } from "lucide-react";
import * as React from "react";
import * as ReactJsxRuntime from "react/jsx-runtime";
import * as Sonner from "sonner";
import {
    ArticleMarkdown,
    type MentionRenderer,
    pluginPath,
    SessionName,
    useWorkspaceTeamOptions,
    useWorkspaceTeams,
} from "@/agent";
import { useLocale } from "@/i18n";
import { apiFetch } from "@/lib/api";
import { touches, useFact } from "@/lib/changes";
import { emitter } from "@/lib/emitter";
import { pluginHref } from "@/lib/plugin-address";
import { useFetch } from "@/lib/use-fetch";
import { saveRow } from "@/lib/use-list";
import { useOptionLabel, useOptionSearch } from "@/lib/use-options";
import { usePluginT } from "@/plugins/i18n";
import type {
    ActionComponent,
    ActionModule,
    IconModule,
    MentionModule,
    PaneModule,
    ToolModule,
} from "@/plugins/plugin-panes";
import { usePageTitle, useWorkspaceNav } from "@/window";
import { loadPluginStyles } from "./styles";

const PluginRuntime = {
    useFetch,
    saveRow,
    useFact,
    touches,
    pluginPath,
    useWorkspaceNav,
    useLocale,
    useT: usePluginT,
    ArticleMarkdown,
    SessionName,
    useWorkspaceTeams,
    useWorkspaceTeamOptions,
    useOptionSearch,
    useOptionLabel,
    pluginHref,
    usePageTitle,
};

(window as unknown as { __OCELLUS_SHARED__: Record<string, unknown> }).__OCELLUS_SHARED__ = {
    react: React,
    "react/jsx-runtime": ReactJsxRuntime,
    sonner: Sonner,
    "@ocellus/design": Design,
    "@ocellus/runtime": PluginRuntime,
};

const assetBase = (id: string) => `/api/v1/plugins/${id}/assets`;

const panes = new Map<string, PaneModule>();
const mentions = new Map<string, MentionModule>();
const icons = new Map<string, IconModule>();
const tools = new Map<string, ToolModule>();
const actions = new Map<string, ActionModule>();

type LoadState = "loading" | "ready" | "error";
const states = new Map<string, LoadState>();
const inflight = new Map<string, Promise<void>>();
const errors = new Map<string, string>();

const changes = emitter();
export const subscribe = changes.subscribe;

interface PluginModule {
    default?: PaneModule;
    mentions?: MentionModule;
    icons?: IconModule;
    tools?: ToolModule;
    actions?: ActionModule;
}

const nativeImport = new Function("u", "return import(u)") as (url: string) => Promise<PluginModule>;

async function doLoad(id: string): Promise<void> {
    const [mod] = await Promise.all([
        nativeImport(`${assetBase(id)}/index.js`),
        loadPluginStyles(id, `${assetBase(id)}/index.css`),
    ]);
    panes.set(id, mod.default ?? {});
    mentions.set(id, mod.mentions ?? {});
    icons.set(id, mod.icons ?? {});
    tools.set(id, mod.tools ?? {});
    actions.set(id, mod.actions ?? {});
    startDevAutoReload();
}

let devReloadOn = false;
function startDevAutoReload() {
    if (devReloadOn || !import.meta.env.DEV) return;
    devReloadOn = true;
    const stamp = new Map<string, string>();
    setInterval(async () => {
        for (const id of panes.keys()) {
            try {
                const res = await apiFetch(`/api/v1/plugins/${id}/assets/index.js`, {
                    method: "HEAD",
                    cache: "no-store",
                });
                const tag = res.headers.get("last-modified") ?? res.headers.get("etag") ?? "";
                const prev = stamp.get(id);
                stamp.set(id, tag);
                if (prev !== undefined && prev !== tag) {
                    location.reload();
                    return;
                }
            } catch {
                // ignore transient rebuild errors
            }
        }
    }, 1500);
}

export function ensurePlugin(id: string): void {
    if (inflight.has(id)) return;
    states.set(id, "loading");
    errors.delete(id);
    const p = doLoad(id)
        .then(() => {
            states.set(id, "ready");
        })
        .catch((e) => {
            states.set(id, "error");
            errors.set(id, e instanceof Error ? e.message : String(e));
            inflight.delete(id);
            console.error(`[ocellus] failed to load the plugin front end: ${id}`, e);
        })
        .finally(changes.emit);
    inflight.set(id, p);
    changes.emit();
}

export function usePluginLoad(id: string): { state: LoadState | undefined; error: string | undefined } {
    const state = React.useSyncExternalStore(subscribe, () => states.get(id));
    const error = React.useSyncExternalStore(subscribe, () => errors.get(id));
    return { state, error };
}

export function usePaneEntry(plugin: string, key: string) {
    return React.useSyncExternalStore(subscribe, () => paneEntry(plugin, key));
}

export function paneEntry(plugin: string, key: string) {
    return panes.get(plugin)?.[key];
}

export function mentionRenderer(kind: string): MentionRenderer | undefined {
    const i = kind.indexOf("/");
    return i > 0 ? mentions.get(kind.slice(0, i))?.[kind.slice(i + 1)] : undefined;
}

export function pluginTools(plugin: string): ToolModule | undefined {
    return tools.get(plugin);
}

export function pluginAction(plugin: string, name: string): ActionComponent | undefined {
    return actions.get(plugin)?.[name];
}

export function pluginIcon(plugin: string, name: string): LucideIcon | undefined {
    if (!plugin || !name) return undefined;
    return icons.get(plugin)?.[name];
}
