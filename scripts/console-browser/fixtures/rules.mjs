// Rule fixtures: the Expkit catalog and intakes, the fingerprint rules and intakes, the author forms and snapshots.
import { assetRows, pageOf } from "./ocellus.mjs";
import { iso } from "./runtime.mjs";

export const sampleBuiltinSource = {
    id: "sample-builtin-check",
    builtin: true,
    image: "ocellus-sandbox:latest",
    profile_yaml: [
        "version: 2",
        "id: sample-builtin-check",
        "name: Sample Built-in Rule",
        "description: Read-only built-in fingerprint verification rule",
        "severity: high",
        "category: injection",
        'entrypoint: ["python3", "/rule/main.py"]',
        "target:",
        "  type: url",
        "  description: Target web application URL",
        "  schemes: [http, https]",
    ].join("\n"),
    files: [
        {
            path: "main.py",
            content: [
                "import sys",
                "from urllib.request import urlopen",
                "",
                "def check(target: str) -> int:",
                "    print('old check', target)",
                "    return 0",
                "",
            ].join("\n"),
            executable: true,
        },
    ],
};
export const expkitSources = new Map([["sample-builtin-check", sampleBuiltinSource]]);
export const expkitCatalog = {
    items: [
        {
            id: "sample-builtin-check",
            name: "Sample Built-in Rule",
            description: "Read-only built-in fingerprint verification rule",
            builtin: true,
            severity: "high",
            category: "injection",
            tags: ["sample", "builtin"],
            fingerprint: 'http.body.title="SampleApp"',
            has_payload: false,
            schemes: ["http", "https"],
            image: "ocellus-sandbox:latest",
            image_ready: true,
            timeout: 30,
        },
        {
            id: "sample-custom-rule",
            name: "Sample Custom Rule",
            description: "User-provided custom rule in runtime/expkit/rules",
            builtin: false,
            severity: "medium",
            category: "broken-access-control",
            tags: ["custom"],
            fingerprint: 'http.body.title="DemoSvc"',
            has_payload: true,
            payload_required: false,
            schemes: ["http"],
            image: "ocellus-sandbox:latest",
            image_ready: false,
            timeout: 60,
        },
    ],
    total: 2,
    broken: [{ id: "bad-draft-rule", error: "profile.yaml: missing required field target" }],
};
export const expkitIntakes = [
    {
        id: 801,
        expkit_rule_id: "sample-builtin-check",
        title: "Improve SampleApp injection check",
        rationale: "Cover variant response header seen during assessment",
        vulnerability: "SampleApp reflects unsanitized query parameter into SQL expression",
        fingerprint_hint: 'http.body.title="SampleApp"',
        reproduction_md: "GET /search?q=1' OR '1'='1 HTTP/1.1",
        target_hint: "https://target.example",
        source_organization_id: 101,
        source_session_id: 1011,
        source_finding_id: 501,
        source_asset_ids: [9001],
        status: "pending",
        form_session_id: 0,
        review_note: "",
        installed_sha256: "",
        created_at: iso,
        updated_at: iso,
    },
];
export const expkitAuthorForm = {
    session_id: 1301,
    workspace_id: 2147483647,
    role: "ocellus:expkit-author",
    status: "done",
    created_at: iso,
    ended_at: iso,
    key: "id",
    schema: {},
    items: [
        {
            id: "sample-builtin-check",
            profile_yaml: sampleBuiltinSource.profile_yaml.replace(
                "Read-only built-in fingerprint verification rule",
                "Generalized SampleApp check learned from intake #801",
            ),
            files: [{ path: "main.py", content: "print('learned check')\n", executable: false }],
            notes: "Validated schema and dry-ran against local reproducer (exit 0 and exit 2).",
        },
    ],
    seq: 4,
};
// The draft the Expkit Author handed in last, as the server reads it for review: the draft, its sha256 and its validation
export const EXPKIT_SNAPSHOT_SHA = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789";
export const expkitSnapshot = () => {
    const draft = expkitAuthorForm.items.at(-1);
    const entry = { ...expkitCatalog.items[0], id: draft.id, builtin: false };
    return {
        draft,
        validation: {
            valid: true,
            entry,
            detail: {
                ...entry,
                entrypoint: ["python3", "/rule/main.py"],
                target: { type: "url", description: "Target web application URL", schemes: ["http", "https"] },
                ports: [],
            },
            content_sha256: EXPKIT_SNAPSHOT_SHA,
            existing: draft.id === "sample-builtin-check" ? sampleBuiltinSource : undefined,
            warnings:
                draft.id === "sample-builtin-check"
                    ? [{ code: "override_builtin", message: "Matches built-in rule" }]
                    : [],
            matched_assets: 3,
        },
    };
};
// The intake ledgers as the server answers them: any keyword of q matches one of the searched fields or the #id, status is a
// comma list, and the per-status counts follow the keyword alone
const intakeMatches = (row, fields, q) => {
    const words = (q.get("q") ?? "").toLowerCase().split(/\s+/).filter(Boolean);
    const hay = [...fields.map((f) => String(row[f] ?? "")), `#${row.id}`].map((s) => s.toLowerCase());
    return words.length === 0 || words.some((w) => hay.some((h) => h.includes(w)));
};
// What the ledgers asked the server, in order: {what: "list" | "counts", query}
export const intakeAsks = [];
const intakeList = (rows, fields, q) => {
    intakeAsks.push({ what: "list", query: q.toString() });
    const status = (q.get("status") ?? "").split(",").filter(Boolean);
    const hit = rows.filter((r) => intakeMatches(r, fields, q) && (status.length === 0 || status.includes(r.status)));
    return pageOf(
        hit.map((r) => ({ ...r })),
        q,
    );
};
const intakeCounts = (rows, fields, q) => {
    intakeAsks.push({ what: "counts", query: q.toString() });
    const counts = { pending: 0, authoring: 0, installed: 0, rejected: 0 };
    for (const r of rows) if (intakeMatches(r, fields, q)) counts[r.status] += 1;
    return counts;
};
const EXPKIT_INTAKE_FIELDS = ["expkit_rule_id", "title", "vulnerability", "rationale", "fingerprint_hint"];
export const expkitIntakesRead = (q) => intakeList(expkitIntakes, EXPKIT_INTAKE_FIELDS, q);
export const expkitIntakeCountsRead = (q) => intakeCounts(expkitIntakes, EXPKIT_INTAKE_FIELDS, q);
export const fingerprintRows = [
    {
        id: 301,
        key: "sample-app",
        name: "SampleApp",
        category: "app",
        rule_dsl: 'http.header="X-Sample-App" && http.body.title="SampleApp"',
        description: "Identifies SampleApp HTTP header and HTML title",
        enabled: true,
        created_at: iso,
        updated_at: iso,
    },
];
export const fingerprintIntakes = [
    {
        id: 901,
        fingerprint_key: "sample-app",
        name: "SampleApp",
        category: "app",
        rationale: "Cover SampleApp v2 console header variant",
        evidence_md: "HTTP/1.1 200 OK\nX-Sample-App: v2\n<title>SampleApp Console</title>",
        dsl_hint: 'http.header="X-Sample-App" && http.body.title="SampleApp Console"',
        source_organization_id: 101,
        source_session_id: 1011,
        source_asset_ids: [9001],
        status: "pending",
        form_session_id: 0,
        review_note: "",
        installed_fingerprint_id: 0,
        created_at: iso,
        updated_at: iso,
    },
];
export const fingerprintAuthorForm = {
    session_id: 1302,
    workspace_id: 2147483647,
    role: "ocellus:fingerprint-author",
    status: "done",
    created_at: iso,
    ended_at: iso,
    key: "name",
    schema: {},
    items: [
        {
            name: "SampleApp",
            category: "app",
            rule_dsl:
                'http.header="X-Sample-App" && (http.body.title="SampleApp" || http.body.title="SampleApp Console")',
            description: "Generalized SampleApp v1/v2 console fingerprint",
            enabled: true,
            notes: "Checked syntax and tightened header+title pair to avoid false positives.",
        },
    ],
    seq: 3,
};
// The draft the Fingerprint Author handed in last, as the server reads it for review
export const FINGERPRINT_SNAPSHOT_SHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";
export const fingerprintSnapshot = () => {
    const draft = fingerprintAuthorForm.items.at(-1);
    const existing = fingerprintRows.find((r) => r.name.toLowerCase() === draft.name.toLowerCase());
    const key = draft.name
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, "-")
        .replace(/^-|-$/g, "");
    return {
        draft,
        validation: {
            valid: true,
            normalized: {
                id: existing?.id ?? 0,
                key,
                name: draft.name,
                category: draft.category || "app",
                rule_dsl: draft.rule_dsl,
                description: draft.description ?? "",
                enabled: draft.enabled ?? true,
                status: (draft.enabled ?? true) ? "active" : "disabled",
                created_at: iso,
                updated_at: iso,
            },
            existing,
            warnings: existing
                ? [{ code: "override_existing", message: `Fingerprint ${existing.name} already exists` }]
                : [],
            matched_assets: 1,
            sample_assets: assetRows.slice(0, 1),
        },
    };
};
const FINGERPRINT_INTAKE_FIELDS = ["name", "fingerprint_key", "category", "rationale", "dsl_hint"];
export const fingerprintIntakesRead = (q) => intakeList(fingerprintIntakes, FINGERPRINT_INTAKE_FIELDS, q);
export const fingerprintIntakeCountsRead = (q) => intakeCounts(fingerprintIntakes, FINGERPRINT_INTAKE_FIELDS, q);
