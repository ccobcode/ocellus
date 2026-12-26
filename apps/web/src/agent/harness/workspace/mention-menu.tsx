import { File, type LucideIcon } from "lucide-react";
import * as React from "react";
import { MenuEmpty } from "@ocellus/design";
import { menuContent, menuItem } from "@ocellus/design";
import type { MentionGroup, MentionItem } from "@/agent/lib/mention-search";
import { type CoreScope, isPluginKind, type MentionRef, type MentionScope } from "@/agent/lib/mentions";
import type { PluginMentionKindInfo } from "@/agent/lib/plugin-mentions";
import { mentionIcon } from "@/agent/plugin-port";
import { cn } from "@ocellus/design";
import { type T, type TKey, useT } from "@/i18n";

export const SCOPE_META: Record<CoreScope, { label: TKey; icon: LucideIcon }> = {
    file: { label: "mention.scope.file", icon: File },
};

export const REF_ICON: Record<CoreScope, LucideIcon> = {
    file: File,
};

export function scopeMeta(
    t: T,
    scope: MentionScope,
    kinds: readonly PluginMentionKindInfo[],
): { label: string; icon: LucideIcon; plugin?: string } {
    if (!isPluginKind(scope)) return { label: t(SCOPE_META[scope].label), icon: SCOPE_META[scope].icon };
    const info = kinds.find((k) => k.kind === scope);
    return {
        label: info?.label ?? scope,
        icon: mentionIcon(scope),
        plugin: info?.plugin ?? scope.slice(0, scope.indexOf("/")),
    };
}

const refIcon = (kind: MentionRef["kind"]): LucideIcon => (isPluginKind(kind) ? mentionIcon(kind) : REF_ICON[kind]);

/** 空态提示；全空表示筛选无匹配。 */
export interface MentionStatus {
    icon?: LucideIcon;
    text?: string;
}

export type MentionRow =
    { type: "scope"; scope: MentionScope } | { type: "item"; item: MentionItem; group: MentionScope };

export function mentionRows(scopes: readonly MentionScope[], groups: MentionGroup[]): MentionRow[] {
    return [
        ...scopes.map((scope): MentionRow => ({ type: "scope", scope })),
        ...groups.flatMap((g) => g.items.map((item): MentionRow => ({ type: "item", item, group: g.scope }))),
    ];
}

function sectionOf(t: T, row: MentionRow, kinds: readonly PluginMentionKindInfo[]): { label: string; plugin: string } {
    if (row.type === "scope")
        return {
            label: t("mention.types"),
            plugin: isPluginKind(row.scope) ? (scopeMeta(t, row.scope, kinds).plugin ?? "") : "",
        };
    const meta = scopeMeta(t, row.group, kinds);
    return { label: meta.label, plugin: meta.plugin ?? "" };
}

const sameSection = (a: { label: string; plugin: string }, b: { label: string; plugin: string }) =>
    a.label === b.label && a.plugin === b.plugin;

const rowKey = (r: MentionRow) =>
    r.type === "scope"
        ? `scope:${r.scope}`
        : `${r.item.ref.kind}:${"id" in r.item.ref ? r.item.ref.id : "path" in r.item.ref ? r.item.ref.path : r.item.ref.key}`;

/** 输入框上方的 @ 引用补全菜单。 */
export function MentionMenu({
    rows,
    kinds,
    active,
    status,
    onPick,
    onHover,
}: {
    rows: MentionRow[];
    kinds: readonly PluginMentionKindInfo[];
    active: number;
    /** 无候选项时的空态配置；为 null 且无行时隐藏菜单。 */
    status: MentionStatus | null;
    onPick: (row: MentionRow) => void;
    onHover: (i: number) => void;
}) {
    const t = useT();
    const list = React.useRef<HTMLDivElement>(null);
    React.useEffect(() => {
        if (active >= 0) list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
    }, [active]);
    if (rows.length === 0 && !status) return null;
    return (
        <div
            ref={list}
            role="listbox"
            aria-label={t("mention.label")}
            data-state="open"
            className={cn(menuContent, "absolute right-0 bottom-full left-0 mb-2 max-h-80 overflow-y-auto")}
        >
            {rows.length === 0 ? (
                <MenuEmpty icon={status?.icon}>{status?.text}</MenuEmpty>
            ) : (
                rows.map((row, i) => {
                    const section = sectionOf(t, row, kinds);
                    const head =
                        i === 0 || !sameSection(sectionOf(t, rows[i - 1], kinds), section) ? (
                            <div
                                role="presentation"
                                className="flex items-baseline gap-2 px-1.5 pt-1.5 pb-1 text-2xs text-subtle-foreground [&:not(:first-child)]:mt-1"
                            >
                                <span>{section.label}</span>
                                {section.plugin ? <span className="font-mono">{section.plugin}</span> : null}
                            </div>
                        ) : null;
                    const Icon =
                        row.type === "scope" ? scopeMeta(t, row.scope, kinds).icon : refIcon(row.item.ref.kind);
                    return (
                        <React.Fragment key={rowKey(row)}>
                            {head}
                            <div
                                role="option"
                                aria-selected={i === active}
                                tabIndex={-1}
                                className={cn(menuItem, "cursor-default", i === active && "bg-fill text-foreground")}
                                onMouseEnter={() => onHover(i)}
                                onMouseDown={(e) => {
                                    e.preventDefault(); // 不让输入框失焦
                                    onPick(row);
                                }}
                            >
                                <Icon className="size-3.5 shrink-0 text-subtle-foreground" />
                                {row.type === "scope" ? (
                                    <>
                                        <span className="font-mono text-sm">{row.scope}:</span>
                                        <span className="min-w-0 flex-1 truncate text-right text-2xs text-subtle-foreground">
                                            {scopeMeta(t, row.scope, kinds).label}
                                        </span>
                                    </>
                                ) : (
                                    <>
                                        <span className="min-w-0 flex-1 truncate text-sm">{row.item.label}</span>
                                        {row.item.hint ? (
                                            <span className="max-w-[40%] shrink-0 truncate text-2xs text-subtle-foreground">
                                                {row.item.hint}
                                            </span>
                                        ) : null}
                                    </>
                                )}
                            </div>
                        </React.Fragment>
                    );
                })
            )}
        </div>
    );
}
