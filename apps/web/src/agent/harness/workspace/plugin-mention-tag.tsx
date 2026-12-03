import * as React from "react";
import type { PluginMentionKind } from "@/agent/lib/mentions";
import { type PluginMentionKindInfo, usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { type RefEntry, useRefEntry } from "@/agent/lib/refs";
import { PluginBoundary, useMentionRenderer } from "@/agent/plugin-port";
import { cn } from "@ocellus/design";
import { FeedWorkspace } from "./attachments";
import { chipLinkClass, missingRefChipClass, refChipAtClass, refChipClass, refChipLabelClass } from "./mention-tags";
import { mentionTab, registerMentionView } from "./mention-views";
import { useOpenInWorkspace } from "@/window";
import { useT } from "@/i18n";

/** 已向 mention-views 注册的插件种类与视图键映射, 用于去重. */
const registered = new Map<string, string>();

function registerViews(kinds: readonly PluginMentionKindInfo[]) {
    for (const k of kinds) {
        const view = k.view;
        if (!view || registered.get(k.kind) === view) continue;
        registered.set(k.kind, view);
        registerMentionView(k.kind, (ref, label) =>
            "key" in ref ? { kind: "plugin", plugin: k.plugin, view, id: ref.key, title: label } : null,
        );
    }
}

/** 获取插件引用种类并将其声明的视图同步注册到 mention-views. */
export function useMentionViews(): readonly PluginMentionKindInfo[] {
    const kinds = usePluginMentionKinds();
    registerViews(kinds);
    return kinds;
}

export const pluginMarkSlotClass = "mr-[0.2em] inline-flex shrink-0 items-center self-center empty:hidden";

/** 渲染插件自定义 Mark (异常由 PluginBoundary 兜底), 未提供时回退为种类图标. */
export function PluginMark({
    kind,
    entryKey,
    entry,
}: {
    kind: PluginMentionKind;
    entryKey: string;
    entry: RefEntry | null;
}) {
    // 细粒度订阅, 插件前端加载后仅重渲对应种类的记号
    const renderer = useMentionRenderer(kind);
    const Mark = renderer?.Mark;
    if (Mark) {
        return (
            <PluginBoundary fallback={null}>
                <Mark entryKey={entryKey} entry={entry ? { ...entry, key: entryKey } : null} />
            </PluginBoundary>
        );
    }
    const Icon = renderer?.icon;
    return Icon ? <Icon aria-hidden className="mr-1 size-[0.95em] shrink-0 text-subtle-foreground" /> : null;
}

/** 插件条目引用标签 "@{plugin/kind:key}", 声明了视图时点击在右侧文件区打开. */
export function PluginMentionTag({ kind, entryKey }: { kind: PluginMentionKind; entryKey: string }) {
    const workspaceID = React.useContext(FeedWorkspace);
    const t = useT();
    const openInWorkspace = useOpenInWorkspace();
    const kinds = useMentionViews();
    const { entry, missing } = useRefEntry(workspaceID, kind, entryKey);
    const kindLabel = kinds.find((k) => k.kind === kind)?.label ?? kind;
    const label = entry?.label || entryKey;
    const title = missing
        ? t("mention.pluginMissing", { kind: kindLabel, key: entryKey })
        : [kindLabel, entry?.hint, label].filter(Boolean).join(" · ");
    const body = (
        <>
            {missing ? null : (
                <span aria-hidden className={pluginMarkSlotClass}>
                    <PluginMark kind={kind} entryKey={entryKey} entry={entry} />
                </span>
            )}
            <span aria-hidden className={refChipAtClass}>
                @
            </span>
            <span className={refChipLabelClass}>{label}</span>
        </>
    );
    const tab = openInWorkspace && !missing ? mentionTab({ kind, key: entryKey }, label) : null;
    if (!openInWorkspace || !tab) {
        return (
            <span title={title} className={missing ? missingRefChipClass : refChipClass}>
                {body}
            </span>
        );
    }
    return (
        <button
            type="button"
            title={title}
            onClick={() => openInWorkspace(tab)}
            className={cn(refChipClass, chipLinkClass)}
        >
            {body}
        </button>
    );
}
