import * as React from "react";
import type { PluginMentionKind } from "@/agent/lib/mentions";
import { mentionHref, usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { type RefEntry, useRefEntry } from "@/agent/lib/refs";
import { PluginBoundary, useMentionRenderer } from "@/agent/plugin-port";
import { cn } from "@ocellus/design";
import { FeedWorkspace } from "./attachments";
import { chipLinkClass, missingRefChipClass, refChipAtClass, refChipClass, refChipLabelClass } from "./mention-tags";
import { useT } from "@/i18n";
import { Link } from "@/navigation";

export const pluginMarkSlotClass = "mr-[0.2em] inline-flex shrink-0 items-center self-center empty:hidden";

/** 渲染插件自定义 Mark（异常由 PluginBoundary 兜底），未提供时回退为种类图标。 */
export function PluginMark({
    kind,
    entryKey,
    entry,
}: {
    kind: PluginMentionKind;
    entryKey: string;
    entry: RefEntry | null;
}) {
    // 细粒度订阅，插件前端加载后仅重渲对应种类的记号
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

/** 插件条目引用标签 "@{plugin/kind:key}"，种类声明了视图时链接到条目自己的页面。 */
export function PluginMentionTag({ kind, entryKey }: { kind: PluginMentionKind; entryKey: string }) {
    const workspaceID = React.useContext(FeedWorkspace);
    const t = useT();
    const kinds = usePluginMentionKinds();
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
    const href = missing ? null : mentionHref(kinds, workspaceID, kind, entryKey);
    if (!href) {
        return (
            <span title={title} className={missing ? missingRefChipClass : refChipClass}>
                {body}
            </span>
        );
    }
    return (
        <Link href={href} title={title} className={cn(refChipClass, chipLinkClass)}>
            {body}
        </Link>
    );
}
