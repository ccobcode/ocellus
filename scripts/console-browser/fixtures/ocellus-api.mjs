// Ocellus's mock API: answers /api/v1/* reads of the Ocellus domain from the fixtures.
import {
    browserFrame,
    browserReads,
    browserSession,
    browserSessions,
    capped,
    emptyOverview,
    exclusionRows,
    findingGroups,
    findingSummary,
    findings,
    findingsWhere,
    fixture,
    graphReads,
    listOf,
    notificationChannels,
    ocellusOverview,
    organization,
    organizationDeletePreview,
    organizationSearches,
    pageOf,
    probeJob,
    probeRuleRow,
    resourceSecret,
    resources,
    resourcesWhere,
    retiredNode,
    sortsAsked,
    waitingNode,
} from "./ocellus.mjs";
import {
    EXPKIT_SNAPSHOT_SHA,
    expkitCatalog,
    expkitIntakeCountsRead,
    expkitIntakes,
    expkitIntakesRead,
    expkitSnapshot,
    expkitSources,
    sampleBuiltinSource,
} from "./rules.mjs";
import { iso } from "./runtime.mjs";

export const ocellusAPI = (p, q) => {
    sortsAsked.set(p, q.get("sort") ?? "");
    if (p === "/api/v1/auth/me") return { username: "tester" };
    if (p === "/api/v1/browser-sessions") return listOf(browserSessions);
    if (p === "/api/v1/browser-sessions/41") return browserSession;
    if (p === "/api/v1/browser-sessions/41/screen") {
        browserReads.screens++;
        return browserFrame;
    }
    if (p === "/api/v1/runtime/info") return { username: "tester", developer: fixture.developer };
    // The capped fixture also has Docker up, so the Infrastructure badge shows the nodes' (Docker's takes its place)
    if (p === "/api/v1/overview")
        return fixture.empty
            ? emptyOverview
            : fixture.capped
              ? { ...ocellusOverview, docker_available: true }
              : fixture.openIntakes
                ? { ...ocellusOverview, fingerprint_intakes_open: 1, expkit_intakes_open: 1 }
                : ocellusOverview;
    if (p === "/api/v1/organizations") {
        // A page of organizations: a filter's options search them by name, the ledger pages them, the sidebar takes 200.
        organizationSearches.push(q.toString());
        const needle = (q.get("q") ?? "").toLowerCase();
        const all = fixture.empty ? [] : [organization, ...fixture.organizations];
        return capped(
            pageOf(
                all.filter((o) => o.name.toLowerCase().includes(needle)),
                q,
            ),
            q,
        );
    }
    // The organizations ledger's readout: organization 101 has a survey running, so it is working
    if (p === "/api/v1/organizations/activity")
        return fixture.empty ? [] : [{ organization_id: 101, running_jobs: 1, last_activity_at: iso }];
    if (p === "/api/v1/organizations/101") return organization;
    const other = fixture.organizations.find((o) => p === `/api/v1/organizations/${o.id}`);
    if (other) return other;
    if (p === "/api/v1/organizations/101/delete-preview") return organizationDeletePreview;
    if (p === "/api/v1/organizations/101/mcp-tokens")
        return listOf([{ id: 1, organization_id: 101, name: "claude-code", created_at: iso }]);
    if (p === "/api/v1/notification-channels") return listOf(notificationChannels);
    if (p === "/api/v1/findings/summary") return findingSummary(q);
    if (p === "/api/v1/findings/groups") return findingGroups(q);
    if (p === "/api/v1/findings") {
        const items = findingsWhere(q);
        const limit = Number(q.get("limit")) || 50;
        const offset = Number(q.get("offset")) || 0;
        return { items: items.slice(offset, offset + limit), total: items.length, limit, offset };
    }
    const finding = /^\/api\/v1\/findings\/(\d+)$/.exec(p);
    if (finding) return findings.find((f) => f.id === Number(finding[1])) ?? null;
    if (p === "/api/v1/resources/groups") {
        const by = q.get("by");
        const groups = new Map();
        for (const c of resourcesWhere(q)) {
            const key = by === "status" ? c.status : c.kind;
            const g = groups.get(key) ?? { key, label: key, total: 0, statuses: {} };
            g.total += 1;
            g.statuses[c.status] = (g.statuses[c.status] ?? 0) + 1;
            groups.set(key, g);
        }
        return { items: [...groups.values()] };
    }
    if (p === "/api/v1/resources") return listOf(resourcesWhere(q));
    const resource = /^\/api\/v1\/resources\/(\d+)(\/value)?$/.exec(p);
    if (resource) {
        const c = resources.find((it) => it.id === Number(resource[1])) ?? null;
        return c && resource[2] ? { ...c, password: resourceSecret } : c;
    }
    if (p === "/api/v1/docker")
        return {
            status: { socket: "", available: false, containers_running: 0, containers_total: 0, images_total: 0 },
            images: [],
            containers: fixture.containers,
        };
    // Motive's Graph: a goal with its host, and a task in it that produced a library entry
    if (p === "/api/v1/plugins/motive/workspaces/101/graph")
        return {
            version: "1",
            truncated: false,
            nodes: [
                { kind: "goal", id: "g1", title: "Map the perimeter", state: "open", created_at: 1764300000 },
                { kind: "host", id: "h1", title: "203.0.113.10", state: "", created_at: 1764300100 },
                {
                    kind: "task",
                    id: "t1",
                    title: "Scan the perimeter hosts",
                    state: "in_progress",
                    created_at: 1764300200,
                    meta: { spec: JSON.stringify({ goalID: "g1" }) },
                },
                { kind: "library", id: "k1", title: "Admin panel on 8080", state: "valid", created_at: 1764300300 },
            ],
            edges: [
                {
                    edge_id: "e1",
                    source_node_type: "goal",
                    source_node_id: "g1",
                    rel: "has_host",
                    target_node_type: "host",
                    target_node_id: "h1",
                },
                {
                    edge_id: "e2",
                    source_node_type: "task",
                    source_node_id: "t1",
                    rel: "produces",
                    target_node_type: "library",
                    target_node_id: "k1",
                },
            ],
        };
    // The unified network & asset topology snapshot for the Asset Graph: node -> bridge -> public/private planes ->
    // hosts/resources/assets/findings, plus an unreachable plane, a provenance-contrasted resource and an unlocated one.
    if (p === "/api/v1/graph/topology") {
        graphReads.push({ key: "topology", links: false, q: q.toString() });
        const organizationID = Number(q.get("organization_id") ?? "0") || 0;
        return {
            organization_id: organizationID,
            organization: organizationID > 0 ? { id: organizationID, key: "acme", name: "Acme" } : undefined,
            unlocated_resources: 1,
            nodes: [{ id: 2, name: "cc-usb", network_id: 1, online: true, status: "active" }],
            bridges: [
                {
                    id: 10,
                    name: "corp-jump",
                    organization_id: 101,
                    is_default: false,
                    effective_default: false,
                    tun: false,
                    enabled: true,
                    ready: true,
                    hops: [
                        { kind: "node", node_id: 2, label: "cc-usb" },
                        {
                            kind: "resource",
                            resource_id: 701,
                            label: "root@203.0.113.10:22",
                            address: "203.0.113.10:22",
                        },
                    ],
                    reach: [1, 2],
                },
            ],
            networks: [
                {
                    id: 1,
                    key: "public",
                    kind: "public",
                    name: "Public",
                    hosts: 2,
                    resources: 2,
                    plan: {
                        reachable: true,
                        mode: "direct",
                        target_network_id: 1,
                        target_network: "public",
                        entry_node_id: 2,
                        entry_node_name: "cc-usb",
                        entry_network_id: 1,
                        entry_network: "public",
                        route: [],
                        summary: "Direct",
                    },
                },
                {
                    id: 2,
                    key: "private:corp-vpc",
                    kind: "private",
                    name: "Corp VPC",
                    organization_id: 101,
                    hosts: 1,
                    resources: 0,
                    plan: {
                        reachable: true,
                        mode: "bridge",
                        bridge_id: 10,
                        bridge_name: "corp-jump",
                        target_network_id: 2,
                        target_network: "private:corp-vpc",
                        entry_node_id: 2,
                        entry_node_name: "cc-usb",
                        entry_network_id: 1,
                        entry_network: "public",
                        route: [
                            { kind: "node", node_id: 2, label: "cc-usb" },
                            {
                                kind: "resource",
                                resource_id: 701,
                                label: "root@203.0.113.10:22",
                                address: "203.0.113.10:22",
                            },
                        ],
                        summary: "Via corp-jump",
                    },
                },
                {
                    id: 3,
                    key: "private:isolated",
                    kind: "private",
                    name: "Isolated DMZ",
                    organization_id: 101,
                    hosts: 0,
                    resources: 0,
                    plan: {
                        reachable: false,
                        mode: "unreachable",
                        target_network_id: 3,
                        target_network: "private:isolated",
                        entry_network_id: 0,
                        entry_network: "",
                        route: [],
                        summary: "Unreachable",
                        reason: "no active node or bridge reaches private:isolated",
                    },
                },
            ],
            hosts: [
                {
                    id: 912,
                    key: "203.0.113.10",
                    kind: "ip",
                    network_id: 1,
                    attached_network_ids: [2],
                    assets: 14,
                },
                {
                    id: 7002,
                    key: "shop.example.test",
                    kind: "domain",
                    network_id: 1,
                    assets: 0,
                },
                {
                    id: 920,
                    key: "10.20.0.10",
                    kind: "ip",
                    network_id: 2,
                    assets: 0,
                },
            ],
            resources: [
                {
                    id: 701,
                    organization_id: 101,
                    kind: "ssh",
                    label: "root@203.0.113.10:22",
                    address: "203.0.113.10:22",
                    status: "valid",
                    host_id: 912,
                    network_id: 1,
                    foothold: true,
                },
                {
                    id: 702,
                    organization_id: 101,
                    kind: "aws",
                    label: "AKIA-DEMO",
                    status: "valid",
                    network_id: 1,
                    source_resource_id: 701,
                    source_host_id: 912,
                    source_method: "process_env",
                },
                {
                    id: 703,
                    organization_id: 101,
                    kind: "mysql",
                    label: "backup@10.88.0.5:3306",
                    address: "10.88.0.5:3306",
                    status: "valid",
                    source_resource_id: 701,
                },
            ],
            assets: [
                {
                    id: 9103,
                    host_id: 912,
                    kind: "endpoint",
                    label: "203.0.113.10:22",
                    detail: "ssh",
                    status: "alive",
                },
                {
                    id: 9104,
                    host_id: 912,
                    kind: "endpoint",
                    label: "203.0.113.10:8080",
                    detail: "Admin",
                    status: "dead",
                },
            ],
            // Organization 102 has no finding on its graph
            findings: [
                {
                    id: 8,
                    organization_id: 101,
                    title: "Weak SSH password",
                    severity: "high",
                    status: "confirmed",
                    category: "authentication-failures",
                    asset_ids: [9103],
                },
            ].filter(() => organizationID !== 102),
        };
    }
    // A page of one group of a node's neighbours (the topology's "+N" rings): the IP 203.0.113.10 has 14 assets, the
    // topology draws two of them first
    const graphLinks = p.match(/^\/api\/v1\/graph\/([a-z]+)\/(\d+)\/links$/);
    if (graphLinks) {
        const n = (kind, id, type, label, extra = {}) => ({
            key: `${kind}:${id}`,
            kind,
            id,
            type,
            label,
            status: "active",
            children: 0,
            ...extra,
        });
        const assets = [
            n("asset", 9103, "endpoint", "203.0.113.10:22", { detail: "ssh", status: "alive", children: 1 }),
            n("asset", 9104, "endpoint", "203.0.113.10:8080", { detail: "Admin", status: "dead" }),
            ...Array.from({ length: 12 }, (_, i) =>
                n("asset", 9110 + i, "endpoint", `203.0.113.10:${9000 + i}`, { status: "alive" }),
            ),
        ];
        const pages = { "host:912 out.has_asset": assets };
        const key = `${graphLinks[1]}:${graphLinks[2]}`;
        graphReads.push({ key, links: true, q: q.toString() });
        const all = pages[`${key} ${q.get("dir")}.${q.get("rel")}`];
        if (!all) return undefined;
        const offset = Number(q.get("offset") ?? 0);
        return { total: all.length, nodes: all.slice(offset, offset + 12) };
    }
    if (p === "/api/v1/networks/merge-preview")
        return {
            source: {
                id: 3,
                key: "lan:host:902",
                kind: "private",
                name: "Discovered LAN (#902)",
                organization_id: 101,
                cidr: "10.20.1.0/24",
                hosts: 2,
                bridges: 1,
                created_at: iso,
                updated_at: iso,
            },
            target: {
                id: 2,
                key: "private:corp-vpc",
                kind: "private",
                name: "Corp VPC",
                organization_id: 101,
                cidr: "10.20.0.0/16",
                hosts: 3,
                bridges: 1,
                created_at: iso,
                updated_at: iso,
            },
            direct_move_count: 1,
            rewrite_examples: [{ from: "lan:host:902/10.20.1.99", to: "private:corp-vpc/10.20.1.99" }],
            conflicts: [
                { source_host_id: 951, target_host_id: 952, address: "10.20.1.50", source_assets: 1, target_assets: 2 },
            ],
            resources_rebound: 1,
        };
    if (p === "/api/v1/networks") {
        // The server's order: the global public plane, then private planes, newest first; filtered by kind and ids.
        const kinds = q.get("kind")?.split(",");
        const ids = q.get("ids")?.split(",").map(Number);
        const planes = [
            {
                id: 1,
                key: "public",
                kind: "public",
                name: "Public",
                hosts: 2,
                bridges: 0,
                created_at: iso,
                updated_at: iso,
            },
            {
                id: 3,
                key: "lan:host:902",
                kind: "private",
                name: "Discovered LAN (#902)",
                organization_id: 101,
                cidr: "10.20.1.0/24",
                hosts: 2,
                bridges: 1,
                created_at: iso,
                updated_at: iso,
            },
            {
                id: 2,
                key: "private:corp-vpc",
                kind: "private",
                name: "Corp VPC",
                organization_id: 101,
                cidr: "10.20.0.0/16",
                hosts: 3,
                bridges: 1,
                created_at: iso,
                updated_at: iso,
            },
        ];
        return capped(
            pageOf(
                planes.filter((n) => (!kinds || kinds.includes(n.kind)) && (!ids || ids.includes(n.id))),
                q,
            ),
            q,
        );
    }
    const sampleProxyBridge = {
        id: 1,
        organization_id: 0,
        reach: [1],
        reach_networks: [{ id: 1, key: "public", name: "Public" }],
        name: "corp-proxy",
        hops: [{ kind: "proxy", proxy_url: "socks5h://198.51.100.10:1080", label: "socks5h://198.51.100.10:1080" }],
        is_default: false,
        tun: false,
        expose: false,
        generation: 1,
        enabled: true,
        gateway_user: "0.corp-proxy",
        ready: true,
        created_at: iso,
        updated_at: iso,
    };
    if (p === "/api/v1/bridges/health")
        return {
            listen_addr: "127.0.0.1:10680",
            listening: true,
            connected_nodes: 0,
            enabled_bridges: 1,
            exposed_bridges: 0,
        };
    if (p === "/api/v1/bridges/effective") {
        const oid = Number(q.get("organization_id") ?? "0") || 0;
        return {
            organization_id: oid,
            inherited: oid > 0,
        };
    }
    if (p === "/api/v1/bridges") return { items: [sampleProxyBridge], total: 1 };
    if (p === "/api/v1/nodes")
        return capped(listOf(q.get("status") === "active" ? (fixture.capped ? [waitingNode] : []) : [retiredNode]), q);
    if (p === "/api/v1/probes/preview")
        return {
            reachable: true,
            mode: "direct",
            target_network_id: 1,
            target_network: "public",
            entry_node_id: 2,
            entry_node_name: "cc-usb",
            entry_network: "public",
            route: [],
            summary: "Direct",
        };
    if (p === "/api/v1/probes" && !q.has("organization_id") && !q.has("resource_id")) return listOf([probeJob]);
    if (p === "/api/v1/probes" && q.get("organization_id") === "101" && !q.has("resource_id"))
        return listOf([probeJob]);
    if (p === "/api/v1/probes/7201") return probeJob;
    if (p === "/api/v1/probe-rules") return listOf([probeRuleRow]);
    if (p === "/api/v1/exclusions") return listOf(exclusionRows[Number(q.get("organization_id")) || 0] ?? []);
    if (p === "/api/v1/probes") return { items: [], total: 0 };
    if (p === "/api/v1/expkit/rules") return expkitCatalog;
    if (p === "/api/v1/expkit/intakes") return expkitIntakesRead(q);
    if (p === "/api/v1/expkit/intakes/counts") return expkitIntakeCountsRead(q);
    if (p === "/api/v1/expkit/intakes/801") return { ...expkitIntakes[0] };
    if (p === "/api/v1/expkit/intakes/801/snapshot") return { sha256: EXPKIT_SNAPSHOT_SHA, items: [expkitSnapshot()] };
    const expkitSourceMatch = p.match(/^\/api\/v1\/expkit\/rules\/([^/]+)\/source$/);
    if (expkitSourceMatch) {
        const rid = decodeURIComponent(expkitSourceMatch[1]);
        if (expkitSources.has(rid)) return expkitSources.get(rid);
        return sampleBuiltinSource;
    }
    if (p.startsWith("/api/v1/expkit/rules/")) {
        const rid = decodeURIComponent(p.slice("/api/v1/expkit/rules/".length));
        if (rid === "sample-builtin-check")
            return {
                ...expkitCatalog.items[0],
                entrypoint: ["python3", "/rule/main.py"],
                target: { type: "url", description: "Target web application URL", schemes: ["http", "https"] },
                env: [{ name: "API_TOKEN", required: false, default: "" }],
                ports: [{ name: "oob", protocol: "tcp" }],
            };
        const found = expkitCatalog.items.find((it) => it.id === rid);
        if (found)
            return {
                ...found,
                entrypoint: ["python3", "/rule/main.py"],
                target: { type: "url", description: "Target web application URL", schemes: ["http", "https"] },
                env: [],
                ports: [],
            };
    }
    return undefined;
};
