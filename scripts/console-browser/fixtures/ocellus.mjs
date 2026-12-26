// Ocellus's fixture data: organizations, findings, resources, hosts, assets, jobs, browser sessions, and the switches
// the checks flip (`fixture`) and the requests they look at.
import { iso, usageReport, usageRow } from "./runtime.mjs";

// The Ocellus side: the signed-in operator, the organization behind workspace 101, its open findings and asset surface
/** The workspace the rule authors run in: no organization list has it. */
export const ruleLab = { id: 2147483647, name: "Rule Lab" };
export const organization = {
    id: 101,
    key: "org-a",
    name: "Workspace A",
    description: "",
    workspace_id: 101,
    created_at: iso,
    updated_at: iso,
};
// What deleting organization 101 takes with it: no bridge of its own, one network left without an owner
export const organizationDeletePreview = {
    organization,
    counts: {
        surveys_cancelled: 0,
        probes_cancelled: 0,
        resources: 1,
        findings: 4,
        paths: 14,
        memberships: 45,
        exclusions: 1253,
        bridges: 0,
        probe_settings: 0,
        survey_derivation: 0,
        ownerless_networks: 1,
        unavailable_global_bridges: 0,
    },
    items: {
        ownerless_networks: [{ id: 7, key: "private:office", kind: "private", hosts: 12 }],
        unavailable_global_bridges: [],
    },
};
const distribution = (pairs) => ({
    total: pairs.reduce((sum, [, count]) => sum + count, 0),
    items: pairs.map(([key, count]) => ({ key, count })),
});
export const ocellusOverview = {
    counts: { organizations: 1, assets: 5, paths: 0, resources: 0, findings: 6 },
    asset_stats: {
        hosts: 2,
        endpoints: 4,
        sites: 1,
        certificates: 0,
        fingerprints: 0,
        fingerprints_enabled: 0,
        seen_last_24h: 0,
        top_ports: distribution([
            ["443", 3],
            ["22", 1],
        ]),
        top_protocols: distribution([
            ["https", 3],
            ["ssh", 1],
        ]),
        top_technologies: distribution([["nginx", 2]]),
        top_countries: distribution([["US", 4]]),
    },
    expkit_count: 0,
    docker_available: false,
    browser: {
        available: true,
        containers: 1,
        max_containers: 4,
        active_sessions: 1,
    },
    docker_images: 0,
};
// Six findings of workspace 101: five open (one line each on the overview's risk ticks), one fixed
export const findings = ["critical", "high", "high", "medium", "low", "high"].map((severity, i) => ({
    id: 501 + i,
    key: `F-${501 + i}`,
    organization_id: 101,
    title: `Finding ${i + 1} ${"with a long title ".repeat(i === 0 ? 12 : 1)}`,
    severity,
    category: "injection",
    summary: "",
    status: i === 5 ? "fixed" : "confirmed",
    created_at: iso,
    updated_at: iso,
}));
// The first finding is written up in full (as GET /findings/{id} returns it): numbered sections with a table wider than a
// phone and a code block, its boundaries, derivation, two affected assets and a remark; the second has none of them
Object.assign(findings[0], {
    summary: "The order lookup evaluates its id parameter as server-side JavaScript.",
    body_md: [
        "## Overview",
        "The `id` path parameter of `/rest/track-order/:id` is concatenated into a `$where` clause.",
        "## Impact",
        "| Payload | Response | Time | Note |",
        "| --- | --- | ---: | --- |",
        "| baseline | 200 | 0.31 s | the order as stored |",
        "| always-true | 200, every order of every customer in the shop | 0.33 s | the condition is evaluated |",
        "| delay-2s | 200 | 2.03 s | **executed on the server**, `X-Response-Time: 2031ms` |",
        "## Reproduction",
        "```http",
        "GET /rest/track-order/1'%3Bsleep(2000)%3B' HTTP/1.1",
        "Host: shop.example.test",
        "```",
        "## Remediation",
        "Look orders up by id with a parameterised query.",
    ].join("\n"),
    boundaries: "shop.example.test:443 only; any signed-in customer.",
    derivation_reason: "A delay payload lengthened the response by two seconds against a 0.31 s baseline.",
    expkit_rule_id: "nosql-where-injection",
    asset_ids: [9001, 9002],
    assets: [
        {
            id: 9001,
            kind: "site",
            host: "shop.example.test",
            port: 443,
            transport: "tcp",
            label: "shop.example.test:443",
        },
        { id: 9002, kind: "endpoint", host: "203.0.113.10", port: 443, transport: "tcp", label: "203.0.113.10:443" },
    ],
    remark: "Retest after the next release.",
});
// Two resources of organization 101: one with extra fields, a remark and a stored secret (only GET
// /resources/{id}/value returns it), and a bare one
export const resourceSecret = "ssh-ed25519-PRIVATE-fixture";
export const resources = [
    {
        id: 701,
        key: "resource:701",
        organization_id: 101,
        kind: "ssh",
        title: "Shop deploy key",
        summary: "Shell as deploy on the shop host",
        address: "shop.example.test:22",
        username: "deploy",
        extra: { key_type: "ed25519", fingerprint: "SHA256:4h0w0pXl6mZ3d9B1e2Qk" },
        source: "backup archive",
        has_secret: true,
        status: "valid",
        remark: "Rotate after the engagement.",
        created_at: iso,
        updated_at: iso,
    },
    {
        id: 702,
        organization_id: 101,
        kind: "other",
        username: "svc-report",
        has_secret: false,
        status: "invalid",
        created_at: iso,
        updated_at: iso,
    },
];
/** A list page of items whose fields equal the query's filters (as the list endpoints filter). */
const filtered = (items, q, filters) => {
    const out = items.filter((it) =>
        Object.entries(filters).every(([param, field]) => !q.has(param) || String(it[field] ?? "") === q.get(param)),
    );
    return { items: out, total: out.length };
};
// Organization 101's hosts (a registered domain and an IP derived from it) and its recon: the form session 1201 of the form
// Role ocellus:recon, whose items are host registrations; `shown` is how many items it has handed in so far
const membershipEntry = (source, sources) => ({
    source,
    sources,
    created_by_kind: "user",
    created_by_id: "tester",
    created_at: iso,
});
export const reconHosts = [
    {
        id: 901,
        key: "www.example.test",
        kind: "domain",
        domain: "www.example.test",
        status: "alive",
        created_at: iso,
        updated_at: iso,
        assets: 2,
        relations: [],
        membership: membershipEntry("registered", []),
    },
    {
        id: 902,
        key: "203.0.113.10",
        kind: "ip",
        ip: "203.0.113.10",
        status: "alive",
        created_at: iso,
        updated_at: iso,
        assets: 3,
        relations: [],
        membership: membershipEntry("derived", ["www.example.test"]),
    },
];
export const reconItems = [
    { target: "api.example.test", remark: "crt.sh: SAN of a certificate issued 2026-03" },
    { target: "www.example.test", remark: "crt.sh" },
    { target: "pay.example.test", remark: "crt.sh: SAN of a certificate issued 2026-11" },
    {
        target: "203.0.113.42",
        origin_of: "pay.example.test",
        remark: "origin: direct TLS on 443 serves pay.example.test",
    },
    { target: "203.0.113.10", remark: "A record of www.example.test" },
];
export const recon = { form: null, shown: 0, streams: new Set(), seq: 0 };
export const reconForm = (status, extra = {}) => ({
    session_id: 1201,
    workspace_id: 101,
    role: "ocellus:recon",
    status,
    created_at: new Date(Date.now() - 134000).toISOString(),
    key: "target",
    schema: { type: "object" },
    items: [],
    seq: 0,
    ...extra,
});
/** The recon's form as GET /agent/forms returns it: the items handed in so far. */
export const reconRead = () => recon.form && { ...recon.form, items: reconItems.slice(0, recon.shown) };
/** One more FormAdd result in session 1201's stream: the console refetches the form. */
export const reconFrame = () => {
    const message = {
        seq: ++recon.seq,
        round: 1,
        role: "tool",
        parts: [{ type: "tool_result", tool_use_id: `fa${recon.seq}`, output: "Accepted." }],
    };
    for (const res of recon.streams)
        res.write(`data: ${JSON.stringify({ kind: "message", session_id: 1201, message })}\n\n`);
};
// One survey job and one probe job, each read on its own detail page: the survey's result and node tasks; the probe's bridge
// hop, collectors, sensitive tables (with their estimated rows), buckets and backfill
export const surveyJob = {
    id: 7101,
    organization_id: 101,
    host_id: 5001,
    host: "shop.example.test",
    created_by_kind: "session",
    created_by_id: "1011",
    status: "succeeded",
    summary: { ips: 2, cdn_ips: 0, derived: 1, assets: 3 },
    tasks: { total: 2, queued: 0, running: 0, succeeded: 2, failed: 0 },
    started_at: iso,
    finished_at: iso,
    remark: "Quarterly sweep",
    created_at: iso,
    updated_at: iso,
};
const surveyTask = (id, kind, payload, progress) => ({
    id,
    key: `${kind}:${payload.domain ?? payload.ip}`,
    kind,
    payload,
    status: "succeeded",
    node_id: 2,
    node_name: "cc-usb",
    attempts: 1,
    progress,
    result: {},
    started_at: iso,
    finished_at: iso,
    created_at: iso,
    updated_at: iso,
});
export const surveyJobDetail = {
    survey: surveyJob,
    tasks: [
        surveyTask(7111, "domain", { domain: "shop.example.test" }, {}),
        surveyTask(7112, "ip", { ip: "203.0.113.10", ports: [443] }, { scanned: 65535 }),
    ],
};
// A revoked node: it no longer runs anything and is only kept to be deleted
export const retiredNode = {
    id: 9,
    network_id: 1,
    name: "retired-runner",
    protocol: 3,
    capacity: 2,
    running: 0,
    online: false,
    needs_upgrade: false,
    status: "revoked",
    created_at: iso,
    updated_at: iso,
};
// A node that never reported: it needs attention, so the sidebar badge counts it
export const waitingNode = {
    id: 11,
    network_id: 1,
    name: "new-runner",
    protocol: 3,
    capacity: 2,
    running: 0,
    online: false,
    needs_upgrade: false,
    status: "active",
    created_at: iso,
    updated_at: iso,
};
export const probeJob = {
    id: 7201,
    organization_id: 101,
    resource_id: 701,
    resource_label: "Shop deploy key",
    resource_kind: "ssh",
    route: [
        { kind: "node", node_id: 2, label: "cc-usb" },
        { kind: "resource", resource_id: 701, address: "203.0.113.10:22", label: "Shop deploy key" },
    ],
    node_id: 2,
    node_name: "cc-usb",
    attempts: 1,
    progress: {},
    result: {
        valid: true,
        summary: "uid=0(root) on shop-1",
        collectors: [{ name: "host_info", status: "ok", summary: "Ubuntu 24.04", duration_ms: 120 }],
        db_tables: [{ schema: "shop", table: "users", est_rows: 1287, rule_key: "db-users", category: "database" }],
        buckets: [{ bucket: "shop-assets", region: "us-east-1", exposure: "public-read-list", sampled_keys: 20 }],
        networks_ensured: 1,
        assets_upserted: 4,
        hosts_registered: 1,
        resources_added: 0,
        resources_skipped: 0,
    },
    status: "succeeded",
    started_at: iso,
    finished_at: iso,
    created_at: iso,
    updated_at: iso,
};
/** The rules ledgers' rows: a global probe rule, and the global defaults and organization 101's own copy of the exclusions. */
export const probeRuleRow = {
    id: 31,
    key: "db-users",
    name: "User tables",
    kind: "db_table",
    category: "database",
    pattern: "%users%",
    spec: {},
    description: "Tables holding user accounts",
    enabled: true,
    created_at: iso,
    updated_at: iso,
};
const exclusionRow = (id, organizationID, pattern, action = "all") => ({
    id,
    organization_id: organizationID,
    kind: "domain",
    pattern,
    category: "legal",
    action,
    reason: "",
    enabled: true,
    created_at: iso,
    updated_at: iso,
});
export const exclusionRows = {
    0: [exclusionRow(61, 0, "*.gov")],
    101: [exclusionRow(62, 101, "*.gov"), exclusionRow(63, 101, "*.aliyuncs.com", "survey")],
};
// Rows for the column checks: each table's rows differ in what a merged cell would put in front of a value (an HTTP method,
// a status code or none, a transport after ports and targets of other widths, a scope or relation badge, a username, an ASN)
export const listOf = (items) => ({ items, total: items.length });
/** A one-page request (limit 200) over a server that holds more: the page keeps its items, the total says there are more. */
export const capped = (page, q) => (fixture.capped && q.get("limit") === "200" ? { ...page, total: 201 } : page);
/** One page of items by the request's limit (default 50) and offset. */
export const pageOf = (items, q) => {
    const offset = Number(q.get("offset")) || 0;
    return { items: items.slice(offset, offset + (Number(q.get("limit")) || 50)), total: items.length };
};
export const pathRows = [
    ["GET", "/api/v1/users", "List users"],
    ["POST", "/api/v1/sessions", "Sign in"],
    ["DELETE", "/api/v1/users/{id}", ""],
    ["OPTIONS", "/api/v1/orders", "CORS preflight"],
].map(([method, route, description], i) => ({
    id: 801 + i,
    key: `path-${801 + i}`,
    organization_id: 101,
    host: "api.example.test",
    port: 443,
    method,
    path: route,
    description,
    created_at: iso,
    updated_at: iso,
}));
export const resourceRows = [
    ["ssh", "Bastion", "root", "10.0.0.5:22"],
    ["aws", "Deploy key", "AKIAIOSFODNN7EXAMPLE", "s3.us-east-1.amazonaws.com"],
    ["other", "Admin console", "administrator", "https://admin.example.test"],
].map(([kind, title, username, address], i) => ({
    id: 851 + i,
    organization_id: 101,
    kind,
    title,
    username,
    address,
    source: "manual",
    has_secret: true,
    status: "valid",
    created_at: iso,
    updated_at: iso,
}));
const observed = {
    status: "alive",
    security: "",
    certificate: null,
    technologies: [],
    first_seen_at: iso,
    last_seen_at: iso,
};
const endpointRows = [
    { id: 9101, port: 22, transport: "tcp", protocol: "ssh", raw_banner: "SSH-2.0-OpenSSH_9.6" },
    { id: 9102, port: 53, transport: "udp", protocol: "dns" },
    {
        id: 9104,
        port: 8443,
        transport: "tcp",
        protocol: "https",
        security: "tls",
        http_status_code: 403,
        http_title: "Forbidden",
    },
].map((e) => ({ ...observed, ...e }));
const siteRows = [
    {
        id: 9103,
        hostname: "www.example.test",
        port: 443,
        protocol: "https",
        security: "tls",
        http_status_code: 200,
        http_title: "Example Shop",
    },
    { id: 9105, hostname: "legacy.example.test", port: 80, protocol: "http", http_title: "Under maintenance" },
].map((s) => ({ ...observed, ...s }));
export const assetRows = [
    ...endpointRows.map((e) => ({
        ...e,
        kind: "endpoint",
        host_id: 912,
        host: "203.0.113.10",
        ip: "203.0.113.10",
        organizations: [101],
    })),
    ...siteRows.map((s) => ({
        ...s,
        kind: "site",
        host_id: 911,
        host: s.hostname,
        ip: "203.0.113.10",
        transport: "tcp",
        organizations: [101],
    })),
];
const relation = (kind, direction, host_id, host) => ({
    kind,
    direction,
    host_id,
    host,
    first_seen_at: iso,
    last_seen_at: iso,
});
export const hostRows = [
    ["www.example.test", "domain", "registered", [], relation("cname", "out", 921, "edge.cdn.example.net"), [101]],
    ["203.0.113.10", "ip", "derived", ["shop.example.test"], relation("a", "in", 922, "origin.example.test"), [101]],
    ["198.51.100.7", "ip", "registered", ["api.example.test"], relation("aaaa", "in", 923, "mail.example.test"), []],
].map(([key, kind, source, sources, rel, organizations], i) => ({
    id: 911 + i,
    key,
    kind,
    [kind]: key,
    status: "alive",
    created_at: iso,
    updated_at: iso,
    assets: 2,
    relations: [rel],
    organizations,
    // The console draws a row's membership source whenever it carries one (the server adds it when the list is one organization's)
    membership: membershipEntry(source, sources),
}));
// The hosts' derivation (the hosts ledger's derivation view): in organization 101 shop.example.test resolves to
// 203.0.113.10, which www.example.test also reaches; www.example.test leads to ten more IPs (more than a host draws at
// first) and to 198.51.100.7, registered too; two seeds lead nowhere. Organization 102 has one seed.
const derivationHosts = [
    [931, "www.example.test", "domain", 2],
    [932, "shop.example.test", "domain", 0],
    [912, "203.0.113.10", "ip", 2],
    [933, "198.51.100.7", "ip", 0],
    [934, "idle-one.example.test", "domain", 0],
    [935, "idle-two.example.test", "domain", 0],
    [936, "partner.example.test", "domain", 0],
    ...Array.from({ length: 10 }, (_, i) => [940 + i, `192.0.2.${i + 1}`, "ip", 0]),
].map(([id, key, kind, assets]) => ({ id, key, kind, assets }));
let derivationClock = 0;
const derivationEntry = (organization_id, host_id, source_host_id, relations = []) => ({
    organization_id,
    host_id,
    source_host_id,
    relations,
    created_at: new Date(Date.UTC(2026, 0, 1, 0, derivationClock++)).toISOString(),
});
const derivationEntries = [
    ...[931, 932, 933, 934, 935].map((id) => derivationEntry(101, id)),
    derivationEntry(101, 912, 932, ["a"]),
    derivationEntry(101, 912, 931, ["a", "origin"]),
    derivationEntry(101, 933, 931, ["aaaa"]),
    ...Array.from({ length: 10 }, (_, i) => derivationEntry(101, 940 + i, 931, ["a"])),
    derivationEntry(102, 936),
];
export const derivationOf = (organizationID) => {
    const entries = derivationEntries.filter((e) => !organizationID || e.organization_id === organizationID);
    const ids = new Set(entries.flatMap((e) => [e.host_id, e.source_host_id ?? 0]));
    return { hosts: derivationHosts.filter((h) => ids.has(h.id)), entries };
};
export const hostDetail = {
    host: hostRows[1],
    relations: [],
    endpoints: endpointRows,
    sites: siteRows,
    related: { by_certificate: [], by_icon: [], by_asn: [] },
};
export const assetDetail = {
    asset: { ...assetRows[3] },
    host: hostRows[0],
    ips: [
        ["203.0.113.10", 64500, "Example Net", "US"],
        ["198.51.100.7", 13335, "Cloudflare, Inc.", "DE"],
        ["192.0.2.1", 7, "Tiny AS", "JP"],
    ].map(([ip, asn, asn_name, country]) => ({ ip, asn, asn_name, country, first_seen_at: iso, last_seen_at: iso })),
    related: { by_certificate: [], by_icon: [], by_asn: [] },
};
/** The global notification channels: one that delivers, and one Telegram turned away. */
export const notificationChannels = [
    {
        id: 1,
        name: "Security team",
        kind: "telegram",
        settings: { chat_id: "-1001234567890", topic_id: "7" },
        locale: "en",
        enabled: true,
        events: ["finding_found", "finding_changed", "goal_met", "work_stopped"],
        min_severity: "low",
        last_sent_at: iso,
        last_error: "",
        created_at: iso,
    },
    {
        id: 2,
        name: "On call",
        kind: "telegram",
        settings: { chat_id: "@oncall" },
        locale: "zh-CN",
        enabled: false,
        events: ["finding_found"],
        min_severity: "critical",
        last_sent_at: null,
        last_error: "Forbidden: bot was kicked from the supergroup chat",
        created_at: iso,
    },
];
// The overview's empty variant: no organizations, findings, assets, usage or sessions (switched on by the band checks)
export const fixture = {
    empty: false,
    // The server holds more than the 200 a one-page list takes (organizations, active nodes, private networks)
    capped: false,
    // Organizations besides 101, for the lists that have to cope with many
    organizations: [],
    // Organizations with a running session each, besides the overview's own one
    runningIn: [],
    // Docker's containers
    containers: [],
    // The overview counts one open intake of each kind
    openIntakes: false,
    hold: false,
    noOrgHosts: false,
    developer: false,
    realMotive: false,
    teamModels: false,
    // Skills, memories, teams and roles to read in their settings sections (fixtures/panes.mjs)
    panes: false,
    modelFaults: false,
    advancing: false,
    // Paths of reads the server answers 500
    failing: [],
};
const emptyDistribution = distribution([]);
export const emptyOverview = {
    ...ocellusOverview,
    counts: { organizations: 0, assets: 0, paths: 0, resources: 0, findings: 0 },
    asset_stats: {
        ...ocellusOverview.asset_stats,
        hosts: 0,
        endpoints: 0,
        sites: 0,
        top_ports: emptyDistribution,
        top_protocols: emptyDistribution,
        top_technologies: emptyDistribution,
        top_countries: emptyDistribution,
    },
};
export const emptyUsage = {
    ...usageReport,
    total: { ...usageRow, input_tokens: 0, cached_input_tokens: 0, output_tokens: 0, requests: 0 },
    by_bucket: [],
};
/** The overview's own reads, held back while the band checks look at the loading frames. */
export const overviewRead = (p, q) =>
    ["/api/v1/overview", "/api/v1/findings", "/api/v1/findings/summary", "/api/v1/agent/usage"].includes(p) ||
    (p === "/api/v1/agent/sessions" && q.get("top_level") === "true" && !q.has("workspace_id"));
// Findings as the API filters them (organization_id, severity, status as a list where open and closed stand for their groups,
// and host as an id or none) and pages them; the summary and the groups count what the filter keeps
const OPEN_STATUSES = ["draft", "confirmed", "dispatched", "retesting"];
const CLOSED_STATUSES = ["fixed", "accepted", "false_positive"];
const findingHosts = (f) => [...new Set((f.assets ?? []).map((a) => a.host))];
export const findingsWhere = (q) => {
    const statuses = (q.get("status") ?? "")
        .split(",")
        .filter(Boolean)
        .flatMap((s) => (s === "open" ? OPEN_STATUSES : s === "closed" ? CLOSED_STATUSES : [s]));
    const host = q.get("host");
    return (fixture.empty ? [] : findings).filter(
        (f) =>
            (!q.has("organization_id") || String(f.organization_id) === q.get("organization_id")) &&
            (!statuses.length || statuses.includes(f.status)) &&
            (!q.has("severity") || f.severity === q.get("severity")) &&
            (!q.has("category") || f.category === q.get("category")) &&
            (!host || (host === "none" ? !findingHosts(f).length : findingHosts(f).includes(host))),
    );
};
// Resources as the API filters them: q, organization_id, host_id, source_host_id, source_resource_id, type and status
export const resourcesWhere = (q) =>
    (q.has("organization_id") ? resources : [...resources, ...resourceRows]).filter(
        (c) =>
            (!q.has("organization_id") || String(c.organization_id) === q.get("organization_id")) &&
            (!q.has("host_id") || String(c.host_id ?? "") === q.get("host_id")) &&
            (!q.has("source_host_id") || String(c.source_host_id ?? "") === q.get("source_host_id")) &&
            (!q.get("q") ||
                [c.username, c.title, c.address].join(" ").toLowerCase().includes(q.get("q").toLowerCase())) &&
            (!q.has("source_resource_id") || String(c.source_resource_id ?? "") === q.get("source_resource_id")) &&
            (!q.has("kind") || c.kind === q.get("kind")) &&
            (!q.has("status") || c.status === q.get("status")),
    );
const countBy = (items, key) => items.reduce((m, it) => ({ ...m, [key(it)]: (m[key(it)] ?? 0) + 1 }), {});
export const findingSummary = (q) => {
    const items = findingsWhere(q);
    const open = items.filter((f) => OPEN_STATUSES.includes(f.status));
    const assets = open.flatMap((f) => f.assets ?? []);
    return {
        total: items.length,
        severities: countBy(items, (f) => f.severity),
        categories: countBy(items, (f) => f.category),
        statuses: countBy(items, (f) => f.status),
        open: countBy(open, (f) => f.severity),
        open_hosts: new Set(assets.map((a) => a.host)).size,
        open_assets: new Set(assets.map((a) => a.id)).size,
        open_organizations: new Set(open.map((f) => f.organization_id)).size,
    };
};
export const findingGroups = (q) => {
    const by = q.get("by");
    const groups = new Map();
    const put = (key, label, f) => {
        const g = groups.get(key) ?? { key, label, total: 0, severities: {} };
        g.total += 1;
        g.severities[f.severity] = (g.severities[f.severity] ?? 0) + 1;
        groups.set(key, g);
    };
    for (const f of findingsWhere(q)) {
        if (by === "severity") put(f.severity, f.severity, f);
        else if (by === "organization") put(String(f.organization_id), organization.name, f);
        else if (findingHosts(f).length) for (const h of findingHosts(f)) put(h, h, f);
        else put("none", "none", f);
    }
    const rank = ["critical", "high", "medium", "low"];
    const worst = (g) => rank.findIndex((s) => g.severities[s]);
    return {
        items: [...groups.values()].sort((a, b) =>
            by === "severity"
                ? rank.indexOf(a.key) - rank.indexOf(b.key)
                : (a.key === "none") - (b.key === "none") || worst(a) - worst(b) || b.total - a.total,
        ),
    };
};
// The sort each ledger read last asked for ("" when none): the column-header sort cycle is checked against it.
export const sortsAsked = new Map();
/** 资产 Graph 读过的中心与组的页（key，是否组的页，查询）。 */
export const graphReads = [];
export const organizationSearches = [];
// Every list request a picker's search box sends (a q and a limit), as {path, q, limit}: the dynamic picker table reads it.
export const optionSearches = [];
// A managed browser session of organization 101 and the frame its screen returns: a 1280x800 picture (an SVG, so the image
// keeps the viewport's size), two tabs, the second one active
export const browserSession = {
    id: 41,
    organization_id: 101,
    name: "portal",
    origin: "https://portal.example.test",
    cookie_names: ["sid", "csrf"],
    current_url: "https://portal.example.test/login",
    active_tab_id: "t2",
    ttl_sec: 300,
    last_active_at: iso,
    status: "active",
    controller: "session",
    created_at: iso,
    updated_at: iso,
};
// A hibernated and a closed session beside it: what each row offers depends on its state
export const browserSessions = [
    browserSession,
    { ...browserSession, id: 42, name: "admin", active_tab_id: "", status: "hibernated" },
    { ...browserSession, id: 43, name: "old", cookie_names: [], current_url: "", active_tab_id: "", status: "closed" },
];
// The console's browser reads: single-frame screens asked and live streams opened
export const browserReads = { screens: 0, streams: 0 };
export const browserFrame = {
    tab_id: "t2",
    url: "https://portal.example.test/login",
    title: "Portal sign-in",
    width: 1280,
    height: 800,
    mime_type: "image/svg+xml",
    data_base64: Buffer.from(
        '<svg xmlns="http://www.w3.org/2000/svg" width="1280" height="800"><rect width="1280" height="800" fill="#eee"/></svg>',
    ).toString("base64"),
    tabs: [
        { tab_id: "t1", url: "https://portal.example.test/", active: false },
        { tab_id: "t2", url: "https://portal.example.test/login", active: true },
    ],
    cookie_names: ["sid", "csrf"],
};
