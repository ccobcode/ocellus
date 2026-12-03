import { AlertCircle, Loader2 } from "lucide-react";
import * as React from "react";
import { type MentionGroup, useMentionSearch } from "@/agent/lib/mention-search";
import { isPluginKind, MENTION_SCOPES, type MentionScope, mentionQuery } from "@/agent/lib/mentions";
import { type PluginMentionKindInfo, usePluginMentionChips, usePluginMentionKinds } from "@/agent/lib/plugin-mentions";
import { useWorkspaceSkills } from "@/agent/lib/skills";
import type { AgentSession } from "@/agent/lib/types";
import { type T, useT } from "@/i18n";
import { matchesShortcut } from "@/keyboard";
import { MentionMenu, type MentionRow, type MentionStatus, mentionRows, scopeMeta } from "./mention-menu";
import type { PromptEditorHandle } from "./prompt-editor";
import { filterCommands, type SlashCommand, SlashMenu, slashQuery } from "./slash-menu";

const builtinCommands = (t: T): SlashCommand[] => [
    {
        name: "compact",
        args: t("slash.compact.args"),
        hint: t("slash.compact.hint"),
        kind: "send",
        source: "builtin",
        idleOnly: true,
    },
    {
        name: "loop",
        args: t("slash.loop.args"),
        hint: t("slash.loop.hint"),
        kind: "send",
        source: "builtin",
    },
    { name: "bug", hint: t("slash.bug.hint"), kind: "action", source: "builtin" },
];

/** 管理编辑区的 / 指令与 @ 引用补全菜单及标签数据; 首条输入仅保留 /loop, 子会话无 /loop. */
export function usePromptMenus({
    session,
    text,
    caret,
    off,
    firstInput,
    running,
    editor,
    onAction,
}: {
    session: Pick<AgentSession, "workspace_id" | "role" | "parent_session_id">;
    text: string;
    caret: number;
    off: boolean;
    firstInput: boolean;
    running: boolean;
    editor: React.RefObject<PromptEditorHandle | null>;
    /** 触发动作类指令 (如 /bug) 时的回调, 调用前已从编辑区移除指令文本. */
    onAction?: (name: string) => void;
}) {
    const t = useT();
    const skills = useWorkspaceSkills(session.workspace_id);
    const child = session.parent_session_id != null;
    const commands = React.useMemo<SlashCommand[]>(() => {
        const visible = (skills.data ?? []).filter((s) => !s.error && s.roles.includes(session.role));
        const builtin = builtinCommands(t).filter((c) =>
            firstInput ? c.name === "loop" : !(child && c.name === "loop"),
        );
        return [
            ...builtin,
            ...visible.map((s) => ({
                name: s.name,
                args: t("slash.skill.args"),
                hint: s.description,
                kind: "send" as const,
                source: "skill" as const,
            })),
        ];
    }, [skills.data, session.role, firstInput, child, t]);
    const [active, setActive] = React.useState(0);
    const [dismissed, setDismissed] = React.useState<string | null>(null);
    const slash = off ? null : slashQuery(text, caret);
    const matches = slash && slash.token !== dismissed ? filterCommands(commands, slash.query) : [];
    const pluginKinds = usePluginMentionKinds();
    const pluginScopes = React.useMemo(() => pluginKinds.map((k) => k.kind), [pluginKinds]);
    const mention = off || matches.length > 0 ? null : mentionQuery(text, caret, pluginScopes);
    const mentionKey = mention ? `@${mention.start}` : null;
    const mentionOpen = mention !== null && mentionKey !== dismissed;
    const plugins = usePluginMentionChips(session.workspace_id, text);
    const search = useMentionSearch(mentionOpen, mention?.scope ?? null, mention?.query ?? "", {
        workspaceID: session.workspace_id,
        kinds: pluginKinds,
    });
    // 未指定 scope 时匹配类型前缀, 插件类型同时支持完整名与短名
    const scopes: MentionScope[] =
        mentionOpen && !mention.scope
            ? [...MENTION_SCOPES, ...pluginScopes].filter((s) => {
                  const q = mention.query.toLowerCase();
                  return s.startsWith(q) || (isPluginKind(s) && s.slice(s.indexOf("/") + 1).startsWith(q));
              })
            : [];
    const mentionItems = mentionOpen ? mentionRows(scopes, search.groups) : [];
    const mentionStatus =
        !mentionOpen || mentionItems.length > 0
            ? null
            : mentionEmpty(t, mention.scope, mention.query, search.loading, search.groups, pluginKinds);
    const size = matches.length || mentionItems.length;
    const open = size > 0;
    const sentNames = React.useMemo(
        () => new Set(commands.filter((c) => c.kind === "send").map((c) => c.name)),
        [commands],
    );

    const pick = (c: SlashCommand) => {
        if (!slash) return;
        setActive(0);
        const end = slash.token.length + (text[slash.token.length] === " " ? 1 : 0);
        editor.current?.replace(0, end, c.kind === "action" ? null : { kind: "command", name: c.name });
        if (c.kind === "action") onAction?.(c.name);
    };

    const pickMention = (row: MentionRow) => {
        if (!mention) return;
        setActive(0);
        editor.current?.replace(
            mention.start,
            caret,
            row.type === "scope" ? `@${row.scope}:` : { kind: "mention", ref: row.item.ref, label: row.item.label },
        );
    };

    const onKey = (e: KeyboardEvent): boolean => {
        if (!open) return false;
        const context = { suggestions: true };
        const step = matchesShortcut(e, "completion.next", context)
            ? 1
            : matchesShortcut(e, "completion.previous", context)
              ? -1
              : 0;
        if (step) {
            e.preventDefault();
            setActive((i) => (Math.min(i, size - 1) + step + size) % size);
            return true;
        }
        if (matchesShortcut(e, "completion.accept", context) || matchesShortcut(e, "completion.complete", context)) {
            e.preventDefault();
            const i = Math.min(active, size - 1);
            if (matches.length > 0) pick(matches[i]);
            else pickMention(mentionItems[i]);
            return true;
        }
        if (matchesShortcut(e, "completion.dismiss", context)) {
            e.preventDefault();
            setDismissed(matches.length > 0 ? (slash?.token ?? null) : mentionKey);
            return true;
        }
        return false;
    };

    const menus = (
        <>
            <SlashMenu
                items={matches}
                active={Math.min(active, matches.length - 1)}
                running={running}
                onPick={pick}
                onHover={setActive}
            />
            <MentionMenu
                rows={mentionItems}
                kinds={pluginKinds}
                active={Math.min(active, mentionItems.length - 1)}
                status={mentionStatus}
                onPick={pickMention}
                onHover={setActive}
            />
        </>
    );

    return {
        open,
        menus,
        onKey,
        reset: () => setActive(0),
        chips: { plugins, commands: sentNames },
    };
}

function mentionEmpty(
    t: T,
    scope: MentionScope | null,
    query: string,
    loading: boolean,
    groups: MentionGroup[],
    kinds: readonly PluginMentionKindInfo[],
): MentionStatus {
    const meta = scope ? scopeMeta(t, scope, kinds) : null;
    const label = meta?.label ?? t("mention.label");
    if (loading) return { icon: Loader2, text: t("mention.searching") };
    const error = scope ? groups.find((g) => g.scope === scope)?.error : undefined;
    if (error) return { icon: AlertCircle, text: t("mention.failed", { label, error }) };
    if (!query.trim()) return { icon: meta?.icon, text: t("mention.none", { label }) };
    return {};
}
