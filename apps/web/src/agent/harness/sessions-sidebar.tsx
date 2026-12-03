import { ChevronRight, Plus } from "lucide-react";
import * as React from "react";
import { cn, listItem, listItemAction, listItemOn, Skeleton, type Status, Tip } from "@ocellus/design";
import { iconPlugins, RoleMark } from "@/agent/harness/role-mark";
import { SessionRow } from "@/agent/harness/session-row";
import { useSessionActions } from "@/agent/harness/session-actions";
import { buildTeamRoster, type TeamRosterItem } from "@/agent/harness/team-roster";
import { useRoles } from "@/agent/lib/client";
import { BASE_ROLE, roleLabel } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import { useEnsurePlugins } from "@/agent/plugin-port";
import { useT } from "@/i18n";
import { recallFor, rememberFor, sidebarScroll } from "@/window";

const NO_SESSIONS: AgentSession[] = [];

const COLLAPSED_GROUPS = "sidebar-collapsed";

function recallCollapsed(workspaceID: number): Set<string> {
    const v = recallFor(COLLAPSED_GROUPS, workspaceID);
    return new Set(Array.isArray(v) ? v.filter((k): k is string => typeof k === "string") : []);
}

interface SectionToggle {
    expanded: boolean;
    onToggle: () => void;
    count: number;
}

function SidebarSectionHead({
    label,
    action,
    toggle,
}: {
    label: string;
    action?: React.ReactNode;
    toggle?: SectionToggle;
}) {
    return (
        <div className="flex h-6 shrink-0 items-center gap-1 pr-1 pl-2.5">
            {toggle ? (
                <button
                    type="button"
                    aria-expanded={toggle.expanded}
                    onClick={toggle.onToggle}
                    className="group/head -ml-1.5 flex h-6 min-w-0 flex-1 items-center gap-1.5 rounded-md px-1.5 text-left text-xs font-medium text-subtle-foreground transition-colors hover:bg-fill hover:text-foreground focus-ring"
                >
                    <span className="truncate">{label}</span>
                    {toggle.expanded ? null : (
                        <span data-section-count="" className="shrink-0 tabular-nums text-subtle-foreground">
                            {toggle.count}
                        </span>
                    )}
                    <ChevronRight
                        aria-hidden
                        className={cn(
                            "size-3 shrink-0 text-subtle-foreground transition-transform group-hover/head:text-foreground",
                            toggle.expanded && "rotate-90",
                        )}
                    />
                </button>
            ) : (
                <span className="flex min-w-0 flex-1 items-center gap-1.5 truncate text-xs font-medium text-subtle-foreground">
                    {label}
                </span>
            )}
            {action}
        </div>
    );
}

/** 会话左栏 (/sessions 与组织会话子页共用): 展示活跃团队组与用户会话组, 多组时支持按工作空间折叠并保留当前选中行. */
export function SessionsSidebar({
    workspaceID = 0,
    items,
    total = 0,
    onMore,
    teamSessions = NO_SESSIONS,
    activeSession = null,
    showWorkspace = false,
    activeRootSessionID,
    covered = false,
    drafting,
    onSelect,
    onNewSession,
    onChanged,
    onDeleted,
    onNavigate,
}: {
    workspaceID?: number;
    items: AgentSession[] | null;
    total?: number;
    onMore?: () => void;
    teamSessions?: readonly AgentSession[];
    /** 当前查看的历史团队会话超出活跃花名册时临时附于所属团队组末. */
    activeSession?: AgentSession | null;
    showWorkspace?: boolean;
    activeRootSessionID: number;
    /** 主体被独立标签遮盖时取消行高亮. */
    covered?: boolean;
    drafting: boolean;
    onSelect: (session: AgentSession) => void;
    onNewSession: () => void;
    onChanged: () => void;
    onDeleted?: (id: number) => void;
    onNavigate?: () => void;
}) {
    const t = useT();
    const roles = useRoles();
    const roleName = (role: string) => roles.data?.find((r) => r.name === role)?.display_name || roleLabel(role);
    const roleIcon = (role: string) => roles.data?.find((r) => r.name === role)?.icon;
    useEnsurePlugins(iconPlugins(roles.data));
    const { hidden, run } = useSessionActions({ onChanged, onRemoved: onDeleted && ((s) => onDeleted(s.id)) });
    const shown = (items ?? []).filter((s) => !hidden.has(s.id));
    const roster = buildTeamRoster({ sessions: teamSessions, activeSession, hidden });
    const more = onMore !== undefined && items !== null && items.length < total;

    const foldable = roster.groups.length > 0;
    const [collapsed, setCollapsed] = React.useState(() => recallCollapsed(workspaceID));
    const toggleGroup = (key: string) => {
        const next = new Set(collapsed);
        if (!next.delete(key)) next.add(key);
        setCollapsed(next);
        rememberFor(COLLAPSED_GROUPS, workspaceID, next.size > 0 ? [...next] : undefined);
    };
    const isOpen = (key: string) => !foldable || !collapsed.has(key);
    const current = (s: AgentSession) => !covered && !drafting && s.id === activeRootSessionID;
    const sessionsOpen = isOpen("sessions");

    // 末尾骨架进入视口前 200px 时触发翻页, 每次加载后重新观察以适配高屏
    const end = React.useRef<HTMLDivElement>(null);
    const loaded = items?.length ?? 0;
    React.useEffect(() => {
        const el = end.current;
        if (!el || !more || !loaded || !onMore) return;
        const seen = new IntersectionObserver(([e]) => e.isIntersecting && onMore(), { rootMargin: "200px" });
        seen.observe(el);
        return () => seen.disconnect();
    }, [more, onMore, loaded]);

    const skeleton = (widths: number[]) =>
        widths.map((w) => (
            <span key={w} className="flex h-8 items-center px-2.5">
                <Skeleton className="h-3" style={{ width: `${w}%` }} />
            </span>
        ));

    const create = () => {
        onNewSession();
        onNavigate?.();
    };

    const row = (s: AgentSession, statusOverride?: Status) => (
        <SessionRow
            key={s.id}
            session={s}
            selected={current(s)}
            identity={
                showWorkspace
                    ? [roleName(s.role), s.workspace_name || `#${s.workspace_id}`].join(" · ")
                    : roleName(s.role)
            }
            icon={
                s.role === BASE_ROLE && !s.archived_at ? undefined : <RoleMark role={s.role} icon={roleIcon(s.role)} />
            }
            statusOverride={statusOverride}
            onSelect={(picked) => {
                onSelect(picked);
                onNavigate?.();
            }}
            onChanged={onChanged}
            onRun={run}
        />
    );
    const teamRow = ({ session, status }: TeamRosterItem) => row(session, status);

    return (
        <nav aria-label={t("workspace.sessions")} className={cn(sidebarScroll, "gap-3 py-1")}>
            {roster.groups.map((group) => {
                const title = group.name || t("workspace.team.title");
                const open = isOpen(group.key);
                const rows = open ? group.items : group.items.filter((item) => current(item.session));
                const viewing = group.viewing && (open || current(group.viewing.session)) ? group.viewing : null;
                return (
                    <section
                        key={group.key}
                        aria-label={title}
                        data-team-roster={group.key}
                        className="flex shrink-0 flex-col gap-px"
                    >
                        <SidebarSectionHead
                            label={title}
                            toggle={{
                                expanded: open,
                                onToggle: () => toggleGroup(group.key),
                                count: group.items.length,
                            }}
                            action={
                                group.running > 0 ? (
                                    <span data-team-running="" className="pr-1.5 text-2xs tabular-nums text-live">
                                        {t("workspace.team.running", { count: group.running })}
                                    </span>
                                ) : undefined
                            }
                        />
                        {rows.map(teamRow)}
                        {viewing ? (
                            <div
                                data-team-viewing=""
                                className={cn(rows.length > 0 && "mt-1 border-t border-border-subtle pt-1")}
                            >
                                {teamRow(viewing)}
                            </div>
                        ) : null}
                    </section>
                );
            })}

            <section aria-label={t("workspace.sessions")} className="flex shrink-0 flex-col gap-px">
                <SidebarSectionHead
                    label={t("workspace.sessions")}
                    toggle={
                        foldable && shown.length > 0
                            ? { expanded: sessionsOpen, onToggle: () => toggleGroup("sessions"), count: shown.length }
                            : undefined
                    }
                    action={
                        shown.length > 0 || drafting ? (
                            <Tip label={t("session.new")}>
                                <button
                                    type="button"
                                    aria-label={t("session.new")}
                                    onClick={create}
                                    className={listItemAction}
                                >
                                    <Plus className="size-3.5" />
                                </button>
                            </Tip>
                        ) : undefined
                    }
                />
                {drafting ? (
                    <div
                        aria-current={covered ? undefined : "page"}
                        className={cn(listItem, !covered && listItemOn, "h-8 gap-2 pr-1")}
                    >
                        <span className="min-w-0 flex-1 truncate">{t("session.draft")}</span>
                    </div>
                ) : items !== null && shown.length === 0 ? (
                    <button type="button" onClick={create} className={cn(listItem, "h-8")}>
                        <Plus className="size-4 shrink-0" aria-hidden />
                        <span className="truncate">{t("session.new")}</span>
                    </button>
                ) : null}
                {items === null ? (
                    sessionsOpen ? (
                        <div className="flex flex-col gap-px" aria-busy="true">
                            {skeleton([60, 80, 45, 70])}
                        </div>
                    ) : null
                ) : (
                    (sessionsOpen ? shown : shown.filter(current)).map((s) => row(s))
                )}
                {more && sessionsOpen ? (
                    <div ref={end} data-sessions-more="" className="flex flex-col gap-px" aria-busy="true">
                        {skeleton([55, 75])}
                    </div>
                ) : null}
            </section>
        </nav>
    );
}
