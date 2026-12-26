// The mock API's reads: the runtime's routes, then Ocellus's (ocellusAPI).
import { paneReads } from "./panes.mjs";
import {
    assetDetail,
    assetRows,
    derivationOf,
    emptyUsage,
    fixture,
    hostDetail,
    hostRows,
    listOf,
    organization,
    pathRows,
    reconHosts,
    reconRead,
    ruleLab,
    surveyJob,
    surveyJobDetail,
} from "./ocellus.mjs";
import { ocellusAPI } from "./ocellus-api.mjs";
import {
    FINGERPRINT_SNAPSHOT_SHA,
    expkitAuthorForm,
    fingerprintAuthorForm,
    fingerprintIntakeCountsRead,
    fingerprintIntakes,
    fingerprintIntakesRead,
    fingerprintRows,
    fingerprintSnapshot,
} from "./rules.mjs";
import {
    authorMessages,
    authorSession,
    catalogTeams,
    child,
    childMessages,
    completedTeamSession,
    failedRequests,
    failedTeamSession,
    fileContent,
    gitRepos,
    gitStatus,
    historyMessages,
    historySession,
    iso,
    listedFiles,
    liveMessages,
    liveSession,
    messages,
    mockPluginPanes,
    mockPlugins,
    motiveTeam,
    opsTeam,
    page,
    pausedTeamSession,
    plannerSession,
    residentSession,
    rewritten,
    runtimeSettings,
    session,
    tableDocument,
    tableMessages,
    tableSession,
    colorMessages,
    colorSession,
    fallbackFailed,
    fallbackMessages,
    fallbackSession,
    faultProviders,
    teamModelProviders,
    teamModelRoles,
    teamSession,
    teamSessionMessages,
    turnIndex,
    turnMessages,
    turnSession,
    usageReport,
    workerSessionA,
    workerSessionB,
    workspace,
    motiveConfig,
    workspaceEnv,
    workspaceEnvironment,
} from "./runtime.mjs";

export const api = (p, q) => {
    if (fixture.panes && p in paneReads) return paneReads[p];
    const ocellus = ocellusAPI(p, q);
    if (ocellus !== undefined) return ocellus;
    if (p === "/api/v1/fingerprints")
        return { items: fingerprintRows.map((r) => ({ ...r })), total: fingerprintRows.length };
    if (p === "/api/v1/fingerprints/intakes") return fingerprintIntakesRead(q);
    if (p === "/api/v1/fingerprints/intakes/counts") return fingerprintIntakeCountsRead(q);
    if (p === "/api/v1/fingerprints/intakes/901") return { ...fingerprintIntakes[0] };
    if (p === "/api/v1/fingerprints/intakes/901/snapshot")
        return { sha256: FINGERPRINT_SNAPSHOT_SHA, items: [fingerprintSnapshot()] };
    const fpDetailMatch = p.match(/^\/api\/v1\/fingerprints\/(\d+)$/);
    if (fpDetailMatch) {
        const fid = Number(fpDetailMatch[1]);
        const found = fingerprintRows.find((r) => r.id === fid);
        if (found) return { ...found };
    }
    if (p === "/api/v1/agent/forms") return q.get("role") === "ocellus:recon" ? reconRead() : null;
    if (p === "/api/v1/agent/forms/1301") return expkitAuthorForm;
    if (p === "/api/v1/agent/forms/1302") return fingerprintAuthorForm;
    // The global lists of the column checks; an organization's own lists stay as they were
    const global = !q.has("organization_id");
    if (p === "/api/v1/paths" && (global || q.get("organization_id") === "101")) return listOf(pathRows);
    if (p === "/api/v1/assets" && q.has("host")) return listOf(assetRows.filter((a) => a.host === q.get("host")));
    if (p === "/api/v1/assets" && global) return listOf(assetRows);
    if (p === "/api/v1/assets" && q.get("organization_id") === "101")
        return listOf(assetRows.filter((a) => !q.has("kind") || a.kind === q.get("kind")));
    if (p === "/api/v1/hosts" && global) return listOf(hostRows);
    if (p === "/api/v1/assets/9103") return assetDetail;
    if (p === "/api/v1/assets/9001")
        return { ...assetDetail, asset: { ...assetDetail.asset, id: 9001, host: "shop.example.test", port: 443 } };
    if (p === "/api/v1/hosts/203.0.113.10") return hostDetail;
    if (p === "/api/v1/hosts/derivation") return derivationOf(Number(q.get("organization_id") ?? 0));
    if (p === "/api/v1/agent/failed-requests" && !q.has("session_id")) return listOf(failedRequests);
    if (p === "/api/v1/agent/failed-requests" && q.get("session_id") === "1019") return listOf(fallbackFailed);
    if (/^\/api\/v1\/agent\/failed-requests\/8[1-3]$/.test(p))
        return fallbackFailed.find((f) => p.endsWith(`/${f.id}`));
    // Organization 101's hosts by root domain: a domain under its last two labels, an IP under the domain it was derived from
    const orgHosts = () =>
        fixture.noOrgHosts
            ? []
            : reconHosts.filter(
                  (h) =>
                      q.get("organization_id") === "101" &&
                      (!q.has("kind") || h.kind === q.get("kind")) &&
                      (!q.has("source") || h.membership.source === q.get("source")),
              );
    const apexOf = (h) => {
        const domain = h.kind === "domain" ? h.key : h.membership.sources[0];
        return domain ? domain.split(".").slice(-2).join(".") : "none";
    };
    if (p === "/api/v1/hosts/groups") {
        const hosts = orgHosts();
        const groups = new Map();
        for (const h of hosts) {
            const g = groups.get(apexOf(h)) ?? { key: apexOf(h), hosts: 0, domains: 0, ips: 0, assets: 0 };
            g.hosts += 1;
            g[h.kind === "domain" ? "domains" : "ips"] += 1;
            g.assets += h.assets;
            groups.set(g.key, g);
        }
        const totals = {
            hosts: hosts.length,
            domains: hosts.filter((h) => h.kind === "domain").length,
            ips: hosts.filter((h) => h.kind === "ip").length,
            with_assets: hosts.filter((h) => h.assets > 0).length,
            unsurveyed: hosts.filter((h) => !h.scanned_at && !h.probed_at).length,
            assets: hosts.reduce((n, h) => n + h.assets, 0),
            asns: [{ key: "AS64500", label: "Example Net", hosts: 1 }],
            countries: [{ key: "US", hosts: 1 }],
        };
        return { items: [...groups.values()], totals };
    }
    if (p === "/api/v1/hosts") {
        const items = orgHosts().filter((h) => !q.has("apex") || apexOf(h) === q.get("apex"));
        return { items: items.slice(0, Number(q.get("limit") ?? 50)), total: items.length };
    }
    if (p === "/api/v1/surveys" && global) return listOf([surveyJob]);
    if (p === "/api/v1/surveys/7101") return surveyJobDetail;
    if (p === "/api/v1/surveys") return { items: [], total: 0 };
    if (/\/sessions\/1014\/messages$/.test(p)) return page(tableMessages);
    if (/\/sessions\/1018\/messages$/.test(p)) return page(colorMessages);
    if (/\/sessions\/1019\/messages$/.test(p)) return page(fallbackMessages);
    if (/\/sessions\/1015\/messages$/.test(p)) return page(turnMessages);
    if (/\/sessions\/1015\/turns$/.test(p)) return turnIndex;
    if (/\/sessions\/1016\/messages$/.test(p)) return page(liveMessages);
    if (/\/sessions\/1094\/messages$/.test(p)) return page([{ ...teamSessionMessages[0], session_id: 1094 }]);
    if (/\/sessions\/1095\/messages$/.test(p)) return page([{ ...teamSessionMessages[0], session_id: 1095 }]);
    if (/\/sessions\/1096\/messages$/.test(p)) return page([{ ...teamSessionMessages[0], session_id: 1096 }]);
    if (/\/sessions\/1097\/messages$/.test(p)) return page([{ ...teamSessionMessages[0], session_id: 1097 }]);
    if (/\/sessions\/1098\/messages$/.test(p))
        return page([{ ...teamSessionMessages[0], session_id: 1098, meta: { input: "user" } }]);
    if (/\/sessions\/1101\/messages$/.test(p)) return page([{ ...teamSessionMessages[0], session_id: 1101 }]);
    if (/\/sessions\/1102\/messages$/.test(p)) return page([{ ...teamSessionMessages[0], session_id: 1102 }]);
    if (/\/sessions\/1099\/messages$/.test(p)) return page(teamSessionMessages);
    if (/\/sessions\/1016$/.test(p)) return liveSession;
    if (/\/sessions\/1017\/turns$/.test(p))
        return historyMessages
            .filter((msg) => msg.meta?.input === "user")
            .map((msg) => ({ seq: msg.seq, text: msg.parts[0].text }));
    if (/\/sessions\/1017$/.test(p)) return historySession;
    if (/\/sessions\/1094$/.test(p)) return pausedTeamSession;
    if (/\/sessions\/1095$/.test(p)) return residentSession;
    if (/\/sessions\/1096$/.test(p)) return failedTeamSession;
    if (/\/sessions\/1097$/.test(p)) return completedTeamSession;
    if (/\/sessions\/1098$/.test(p)) return plannerSession;
    if (/\/sessions\/1101$/.test(p)) return workerSessionA;
    if (/\/sessions\/1102$/.test(p)) return workerSessionB;
    if (/\/sessions\/1099$/.test(p)) return teamSession;
    if (/\/sessions\/1015$/.test(p)) return turnSession;
    if (/\/sessions\/1014$/.test(p)) return tableSession;
    if (/\/sessions\/1018$/.test(p)) return colorSession;
    if (/\/sessions\/1019$/.test(p)) return fallbackSession;
    if (/\/sessions\/1301$/.test(p)) return authorSession;
    // Names by number: a session's title, an organization's name; null for one that is gone
    if (p === "/api/v1/agent/refs") {
        const sessions = new Map([session, child, authorSession].map((s) => [`session:${s.id}`, s.title]));
        const workspaces = new Map(
            [organization, ruleLab, ...fixture.organizations].map((o) => [`workspace:${o.id}`, o.name]),
        );
        return {
            refs: Object.fromEntries(
                q.getAll("ref").map((ref) => {
                    const label = sessions.get(ref) ?? workspaces.get(ref);
                    return [ref, label === undefined ? null : { label }];
                }),
            ),
        };
    }
    if (/\/sessions\/1301\/messages$/.test(p)) return page(authorMessages);
    if (p === "/api/v1/agent/usage") return fixture.empty ? emptyUsage : usageReport;
    if (p === "/api/v1/agent/teams") return catalogTeams;
    if (p === "/api/v1/agent/workspaces/101/teams") return [opsTeam, motiveTeam];
    if (p === "/api/v1/agent/plugins") return mockPluginPanes;
    if (p === "/api/v1/plugins/installed") return mockPlugins;
    if (p === "/api/v1/editor/workspaces/101/file" && q.get("path") === "/project/tables.md")
        return { path: "/project/tables.md", size: tableDocument.length, content: tableDocument };
    if (p === "/api/v1/editor/workspaces/101/files") return listedFiles(q.get("path"));
    if (p === "/api/v1/editor/workspaces/101/git/repos") return gitRepos;
    if (p === "/api/v1/editor/workspaces/101/git/status") return gitStatus;
    if (p === "/api/v1/editor/workspaces/101/git/base")
        return {
            repo: "/project",
            path: q.get("path").replace("/project/", ""),
            tracked: true,
            ignored: false,
            content: fileContent(q.get("path")),
        };
    if (p === "/api/v1/editor/workspaces/101/file") {
        const content = fileContent(q.get("path"));
        return { path: q.get("path"), size: content.length, content };
    }
    if (/\/sessions\/1011\/messages$/.test(p)) return page(messages);
    if (/\/sessions\/1012\/messages$/.test(p)) return page(childMessages);
    if (/\/sessions\/1012$/.test(p)) return child;
    if (/\/sessions\/1011\/rewrite$/.test(p) || /\/sessions\/1013$/.test(p)) return rewritten;
    if (p === "/api/v1/workspaces") return { items: [workspace], total: 1 };
    if (p === "/api/v1/workspaces/101") return workspace;
    if (p.endsWith("/directory"))
        return {
            path: "/project",
            ocellus: "/ocellus/workspaces/101",
            paths: ["/project"],
            chosen: true,
            exists: true,
        };
    if (p === "/api/v1/editor/workspaces/101/env") return workspaceEnv;
    if (p === "/api/v1/editor/workspaces/101/environment") return workspaceEnvironment;
    if (p === "/api/v1/plugins/motive/workspaces/101/config") return motiveConfig;
    // The sessions frame's sidebar (/sessions): the top-level sessions outside the host's workspaces (unlisted: the Rule Lab's,
    // none of an organization), each with its workspace's name, paged by limit and offset (sixty more after the author's, so the
    // sidebar loads them in batches as it scrolls)
    if (
        p === "/api/v1/agent/sessions" &&
        q.get("top_level") === "true" &&
        q.get("unlisted") === "true" &&
        !q.has("workspace_id")
    ) {
        const named = [
            { ...authorSession, workspace_name: "Rule Lab" },
            ...Array.from({ length: 60 }, (_, i) => ({
                ...authorSession,
                id: 3001 + i,
                root_session_id: 3001 + i,
                title: `Earlier session ${i + 1}`,
                workspace_name: "Rule Lab",
            })),
        ];
        const all =
            q.get("archived") === "true"
                ? []
                : named.filter((s) => !q.has("status") || q.get("status").split(",").includes(s.status));
        const offset = Number(q.get("offset")) || 0;
        const items = all.slice(offset, offset + (Number(q.get("limit")) || 100));
        return { items, total: all.length };
    }
    if (p.endsWith("/sessions")) {
        // The overview's running sessions across workspaces (its readout); the list holds the recent top-level ones
        if (
            q.get("top_level") === "true" &&
            !["workspace_id", "origin", "pinned", "archived", "deleted"].some((k) => q.has(k))
        ) {
            const items = (
                fixture.empty
                    ? []
                    : [
                          liveSession,
                          session,
                          ...fixture.runningIn.map((id) => ({ ...liveSession, id: 5000 + id, workspace_id: id })),
                      ]
            ).filter((s) => !q.has("status") || q.get("status").split(",").includes(s.status));
            return { items, total: items.length };
        }
        if (q.get("pinned") === "true") return { items: [plannerSession, residentSession], total: 2 };
        if (q.get("origin") === "team") {
            const items = fixture.advancing
                ? [
                      plannerSession,
                      residentSession,
                      workerSessionA,
                      workerSessionB,
                      pausedTeamSession,
                      failedTeamSession,
                      teamSession,
                      completedTeamSession,
                  ]
                : [
                      plannerSession,
                      residentSession,
                      pausedTeamSession,
                      failedTeamSession,
                      teamSession,
                      completedTeamSession,
                  ];
            return { items, total: items.length };
        }
        // The sessions of one status (an organization's live badge counts the running ones): the two workers while advancing
        if (q.has("status")) {
            const items = [session, teamSession, ...(fixture.advancing ? [workerSessionA, workerSessionB] : [])].filter(
                (s) => q.get("status").split(",").includes(s.status),
            );
            return { items, total: items.length };
        }
        // Return both user and background team sessions to prove the sidebar filters out team sessions client-side too
        return { items: [session, teamSession], total: 2 };
    }
    if (/\/sessions\/1011$/.test(p)) return session;
    if (p.endsWith("/overview"))
        return {
            workspace: { total: 1, running: 0, running_ids: [], experts: 0 },
            session: { failed: 0 },
        };
    if (p.endsWith("/activity"))
        return {
            by_workspace: [],
            latest: [],
            live: fixture.advancing
                ? [
                      {
                          session_id: 1101,
                          workspace_id: 101,
                          title: "Worker A run",
                          role: "motive:executor",
                          status: "running",
                          waiting: false,
                          queued: false,
                          round_started_at: iso,
                          team_id: 2,
                          team_name: "Research Team",
                          label: "task:411:1",
                          pinned: false,
                          planner_session_id: 1098,
                          planner_title: "Release readiness plan",
                          planner_role: "motive:planner",
                      },
                      {
                          session_id: 1102,
                          workspace_id: 101,
                          title: "Worker B run",
                          role: "motive:executor",
                          status: "running",
                          waiting: false,
                          queued: false,
                          round_started_at: iso,
                          team_id: 2,
                          team_name: "Research Team",
                          label: "task:412:1",
                          pinned: false,
                          planner_session_id: 1098,
                          planner_title: "Release readiness plan",
                          planner_role: "motive:planner",
                      },
                  ]
                : [],
            rounds: [],
        };
    if (p.endsWith("/unread-count")) return { count: 0 };
    if (p === "/api/v1/agent/settings") return { settings: runtimeSettings, defaults: runtimeSettings };
    if (p === "/api/v1/agent/roles")
        return [
            {
                name: "agent",
                display_name: "Sentinel",
                icon: "",
                description: "",
                prompt: "",
                tools: [],
                skills: [],
                max_turns: -1,
                round_timeout_ms: 1_800_000,
                model: "",
                thinking: "",
                effort: "",
            },
            ...(fixture.teamModels ? teamModelRoles : []),
        ];
    if (p === "/api/v1/agent/providers" && fixture.teamModels) return teamModelProviders;
    if (p === "/api/v1/agent/providers" && fixture.modelFaults) return faultProviders;
    if (p === "/api/v1/plugins/motive/workspaces/101/nodes/00000000-0000-4000-8000-0000000000a1")
        return {
            id: "00000000-0000-4000-8000-0000000000a1",
            code: "g1",
            kind: "goal",
            title: "Map the external perimeter",
            status: "open",
            created_at: iso,
            updated_at: iso,
        };
    // Motive's goals: one open goal of the research team, so a new goal can pick it as its parent
    if (p === "/api/v1/plugins/motive/workspaces/101/goals")
        return {
            items: [
                {
                    id: "00000000-0000-4000-8000-0000000000a1",
                    code: "g1",
                    team_id: 2,
                    title: "Map the external perimeter",
                    remark: "",
                    status: "open",
                    tasks_total: 0,
                    tasks_active: 0,
                    sub_goals: 0,
                    created_at: iso,
                    updated_at: iso,
                },
            ],
        };
    return [];
};
