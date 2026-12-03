import { isTeamSession, sessionStatus } from "@/agent/lib/meta";
import type { AgentSession } from "@/agent/lib/types";
import type { Status } from "@ocellus/design";

export { isTeamSession };

export interface TeamRosterItem {
    session: AgentSession;
    /** Effective status incorporating Automator attention when stopped. */
    status: Status;
}

export interface TeamRosterGroup {
    key: string;
    teamID: number | null;
    name: string;
    items: TeamRosterItem[];
    /** Historical team session currently being viewed outside the live roster. */
    viewing: TeamRosterItem | null;
    running: number;
}

export interface TeamRoster {
    groups: TeamRosterGroup[];
    running: number;
    /** Live roster count excluding temporary viewing rows. */
    total: number;
}

export const isStandingTeamSession = (s: Pick<AgentSession, "pinned">): boolean => Boolean(s.pinned);

/** Sort tier within a team group: pinned -> running/idle -> attention. */
function rosterTier(item: TeamRosterItem): number {
    const s = item.session;
    if (s.pinned) return 0;
    if (s.status === "running" || s.status === "idle") return 1;
    return 2;
}

function compareRosterItems(a: TeamRosterItem, b: TeamRosterItem): number {
    const tierDiff = rosterTier(a) - rosterTier(b);
    if (tierDiff !== 0) return tierDiff;
    const atA = Date.parse(a.session.updated_at || a.session.created_at) || 0;
    const atB = Date.parse(b.session.updated_at || b.session.created_at) || 0;
    return atB - atA || b.session.id - a.session.id;
}

function effectiveStatus(s: AgentSession): Status {
    const own = sessionStatus(s);
    if (s.status === "running" || s.status === "idle" || own === "fail") return own;
    if (s.attention === "failed") return "fail";
    if (s.attention === "paused") return "pause";
    return own;
}

const teamKeyOf = (s: Pick<AgentSession, "team_id" | "automator_id">) =>
    s.team_id != null ? `team:${s.team_id}` : `auto:${s.automator_id ?? ""}`;

/** Builds per-team live roster (pinned, running/idle, or attention sessions) and attaches activeSession as a temporary viewing row if historical. */
export function buildTeamRoster({
    sessions,
    activeSession = null,
    hidden,
}: {
    sessions: readonly AgentSession[];
    activeSession?: AgentSession | null;
    hidden?: ReadonlySet<number>;
}): TeamRoster {
    const byTeam = new Map<string, TeamRosterGroup>();
    const included = new Set<number>();

    const ensureGroup = (s: AgentSession): TeamRosterGroup => {
        const key = teamKeyOf(s);
        let group = byTeam.get(key);
        if (!group) {
            group = {
                key,
                teamID: s.team_id ?? null,
                name: s.team_name || s.automator_id || "",
                items: [],
                viewing: null,
                running: 0,
            };
            byTeam.set(key, group);
        }
        return group;
    };

    for (const s of sessions) {
        if (s.parent_session_id != null || s.archived_at || s.deleted_at || hidden?.has(s.id) || !isTeamSession(s))
            continue;
        const own = sessionStatus(s);
        const live = s.status === "running" || s.status === "idle";
        const needsAttention = own === "fail" || Boolean(s.retry_plan) || Boolean(s.attention);
        if (!isStandingTeamSession(s) && !live && !needsAttention) continue;

        included.add(s.id);
        const group = ensureGroup(s);
        group.items.push({ session: s, status: effectiveStatus(s) });
        if (live) group.running++;
    }

    if (
        activeSession &&
        activeSession.parent_session_id == null &&
        isTeamSession(activeSession) &&
        !hidden?.has(activeSession.id) &&
        !included.has(activeSession.id)
    ) {
        const group = ensureGroup(activeSession);
        group.viewing = {
            session: activeSession,
            status: effectiveStatus(activeSession),
        };
    }

    const groups = [...byTeam.values()]
        .map((g) => ({ ...g, items: g.items.toSorted(compareRosterItems) }))
        .toSorted((a, b) => {
            if (b.running > 0 !== a.running > 0) return b.running > 0 ? 1 : -1;
            const idA = a.teamID ?? Number.MAX_SAFE_INTEGER;
            const idB = b.teamID ?? Number.MAX_SAFE_INTEGER;
            return idA - idB || a.name.localeCompare(b.name);
        });

    const running = groups.reduce((sum, g) => sum + g.running, 0);
    const total = included.size;

    return { groups, running, total };
}
