import { draftHref, workspaceHref } from "@/lib/console";
import { MessageSquareText } from "lucide-react";
import { scopeMeta } from "@/agent/harness/workspace/mention-menu";
import { useRoles, useSessions } from "@/agent/lib/client";
import type { PluginMentionKind } from "@/agent/lib/mentions";
import { BASE_ROLE, roleLabel, sessionName } from "@/agent/lib/meta";
import {
    mentionHref,
    type PluginMentionEntry,
    searchPluginMentions,
    usePluginMentionKinds,
} from "@/agent/lib/plugin-mentions";
import type { AgentSession } from "@/agent/lib/types";
import { useT } from "@/i18n";
import { formatRelative } from "@ocellus/design";
import { useAsync } from "@/lib/use-fetch";
import {
    definePaletteMode,
    definePaletteSource,
    type PaletteContext,
    type PaletteRow,
    openHref,
    pick,
    searchOrder,
    useWorkspaceSearch,
    WorkspaceMark,
} from "@/window";
import { useNow } from "@ocellus/design";

const LIMIT = { plugin: 4, session: 6 };
const PLUGIN_SPACES = 3;

interface PluginHit extends PluginMentionEntry {
    kind: PluginMentionKind;
    workspaceID: number;
}

/** 并发检索各工作空间的插件引用条目，单项失败降级为空列表。 */
async function searchPlugins(key: string, signal: AbortSignal) {
    const [q, spaces, kinds] = JSON.parse(key) as [string, number[], PluginMentionKind[]];
    const lists = await Promise.all(
        spaces.flatMap((workspaceID) =>
            kinds.map((kind) =>
                searchPluginMentions(workspaceID, kind, q, LIMIT.plugin, signal).then(
                    (items): PluginHit[] => items.map((it) => ({ ...it, kind, workspaceID })),
                    (): PluginHit[] => [],
                ),
            ),
        ),
    );
    return { data: lists.flat() };
}

/** 声明了 pattern 的种类（如短编号）只认整个编号，查询不像编号时不检索，免得按标题再把其他分组的条目列一遍。 */
const codeShaped = (pattern: string | undefined, query: string) => {
    if (!pattern) return true;
    try {
        return new RegExp(pattern).test(query);
    } catch {
        return false;
    }
};

function usePluginGroups(ctx: PaletteContext) {
    const t = useT();
    const kinds = usePluginMentionKinds().filter((k) => k.view && codeShaped(k.pattern, ctx.query));
    const spaces = searchOrder(
        ctx.workspaceID,
        ctx.workspaces.map((w) => w.id),
        PLUGIN_SPACES,
    );
    const plugins = useAsync<PluginHit[]>(
        ctx.query && spaces.length && kinds.length
            ? JSON.stringify([ctx.query, spaces, kinds.map((k) => k.kind)])
            : null,
        searchPlugins,
        { keepPrevious: true },
    );
    return {
        busy: plugins.loading,
        groups: ctx.query
            ? kinds.map((k, i) => {
                  const meta = scopeMeta(t, k.kind, kinds);
                  const rows = (plugins.data ?? [])
                      .filter((h) => h.kind === k.kind)
                      .map((h): PaletteRow => ({
                          value: `ref:${h.workspaceID}:${h.kind}:${h.key}`,
                          workspaceID: h.workspaceID,
                          icon: meta.icon,
                          title: h.label,
                          hint: [h.hint, ctx.where(h.workspaceID)],
                          href: mentionHref(kinds, h.workspaceID, h.kind, h.key) ?? workspaceHref(h.workspaceID),
                      }));
                  return {
                      heading: meta.label,
                      source: meta.plugin,
                      order: 40 + i / 100,
                      rows: pick(rows, "", ctx.workspaceID, LIMIT.plugin),
                  };
              })
            : [],
    };
}

function useSessionGroups(ctx: PaletteContext) {
    const t = useT();
    const now = useNow();
    const switching = ctx.mode === "switchSession";
    const sessions = useSessions(
        switching
            ? {
                  workspace_id: ctx.workspaceID || undefined,
                  q: ctx.query || undefined,
                  archived: false,
                  order: "user_input",
                  limit: 100,
              }
            : ctx.query
              ? { q: ctx.query, limit: 12 }
              : null,
    );
    const roles = useRoles();
    const roleName = (role: string) => roles.data?.find((r) => r.name === role)?.display_name || roleLabel(role);
    const exclude = switching ? (ctx.origin?.sessionID ?? 0) : 0;
    const rows = (sessions.data?.items ?? [])
        .filter((s) => s.id !== exclude)
        .map((s: AgentSession): PaletteRow => ({
            value: `session:${s.id}`,
            workspaceID: s.workspace_id,
            icon: MessageSquareText,
            title: sessionName(t, s),
            hint: [roleName(s.role), ctx.where(s.workspace_id), formatRelative(t, s.match?.at ?? s.updated_at, now)],
            snippet: s.match?.snippet,
            href: openHref("session", s.workspace_id, s.id),
        }));
    return {
        busy: sessions.loading,
        groups:
            switching || ctx.query
                ? [
                      {
                          heading: t("palette.group.sessions"),
                          order: 900,
                          rows: pick(rows, "", ctx.workspaceID, switching ? 100 : LIMIT.session),
                      },
                  ]
                : [],
    };
}

function useNewSessionGroups(ctx: PaletteContext) {
    const t = useT();
    const found = useWorkspaceSearch(ctx.query);
    const byID = new Map(found.map((w) => [w.id, w]));
    const ids = found.map((w) => w.id);
    const rows = searchOrder(ctx.workspaceID, ids, ids.length)
        .flatMap((id) => {
            const w = byID.get(id);
            return w ? [w] : [];
        })
        .map((w): PaletteRow => ({
            value: `new:${w.id}`,
            workspaceID: w.id,
            icon: <WorkspaceMark name={w.name} />,
            title: w.name,
            hint: [w.description],
            href: draftHref(BASE_ROLE, w.id),
        }));
    return { groups: [{ heading: t("palette.newSession.workspaces"), order: 0, rows }] };
}

/** agent 领域登记的命令面板来源与模式（见 @docs/architecture.md）。 */
export function contributeAgentPalette() {
    definePaletteSource("agent.plugin-entries", { modes: ["all"], use: usePluginGroups });
    definePaletteSource("agent.sessions", { modes: ["all", "switchSession"], use: useSessionGroups });
    definePaletteSource("agent.new-session", { modes: ["newSession"], use: useNewSessionGroups });
    definePaletteMode("newSession", {
        shortcut: "workspace.pick",
        placeholder: (t) => t("palette.newSession.placeholder"),
    });
    definePaletteMode("switchSession", {
        shortcut: "session.switch",
        placeholder: (t) => t("session.switch.placeholder"),
    });
}
