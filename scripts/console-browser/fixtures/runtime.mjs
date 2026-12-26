// The runtime's fixture data: the workspace, sessions and their messages, teams, usage and settings.

export const iso = new Date().toISOString();
// The organization's settings page writes these and reads them back: environment variables and sandbox overrides (none:
// they follow Settings) and Motive's task limit
export const workspaceEnv = { env: null, global: "" };
export const workspaceEnvironment = {
    environment: { mode: null, image: null, prompt: null },
    global_mode: "local",
    global_image: "",
};
export const motiveConfig = { max_task_concurrency: 12 };
export const workspace = { id: 101, name: "Workspace A", description: "", created_at: iso, updated_at: iso };
export const session = {
    id: 1011,
    workspace_id: 101,
    title: "Console checks",
    root_session_id: 1011,
    parent_session_id: null,
    depth: 0,
    role: "agent",
    status: "idle",
    model: "",
    thinking: "",
    effort: "",
    rounds_started: 1,
    rounds_done: 1,
    end_reason: "natural",
    created_at: iso,
    updated_at: iso,
    automator_id: null,
    team_id: null,
    team_name: "",
};
export const opsTeam = {
    id: 1,
    workspace_id: 101,
    key: "ops:runner",
    name: "Ops Runner",
    automator_id: "ops:runner",
    plugin: "ops",
    template: "",
    description: "Plugin task runner",
    available: true,
    roles: ["ops:worker"],
    role_overrides: {},
    has_templates: false,
    running_sessions: 0,
    session_count: 1,
    created_at: iso,
    updated_at: iso,
};
export const motiveTeam = {
    id: 2,
    workspace_id: 101,
    key: "motive:automator/generic",
    name: "Research Team",
    automator_id: "motive:automator",
    plugin: "motive",
    template: "generic",
    description: "Multi-expert research team",
    available: true,
    roles: ["motive:planner", "motive:executor"],
    role_overrides: {},
    has_templates: true,
    running_sessions: 0,
    session_count: 0,
    created_at: iso,
    updated_at: iso,
};
// The team role models check (fixture.teamModels): a provider with two models, the default first, and a planner Role that
// declares its own model and reasoning (the executor declares nothing and follows the default model)
export const teamModelProviders = [
    {
        id: 1,
        name: "House provider",
        kind: "anthropic",
        base_url: "",
        has_key: true,
        models: [
            { id: "house-model", name: "House model" },
            { id: "deep-model", name: "Deep model" },
        ],
        created_at: iso,
        updated_at: iso,
    },
];
export const teamModelRoles = [
    {
        name: "motive:planner",
        display_name: "",
        icon: "",
        description: "",
        prompt: "",
        tools: [],
        skills: [],
        max_turns: -1,
        round_timeout_ms: 1_800_000,
        model: "deep-model",
        thinking: "enabled",
        effort: "high",
    },
];
export const catalogTeams = [
    {
        key: "ops:runner",
        automator_id: "ops:runner",
        template: "",
        name: "Ops Runner",
        description: "Plugin task runner",
        plugin: "ops",
        roles: ["ops:worker"],
        has_templates: false,
    },
    {
        key: "motive:automator/generic",
        automator_id: "motive:automator",
        template: "generic",
        name: "Research Team",
        description: "Multi-expert research team",
        plugin: "motive",
        roles: ["motive:planner", "motive:executor"],
        has_templates: true,
    },
];
// A completed historical team session: excluded from the live Team roster unless actively viewed
export const completedTeamSession = {
    ...session,
    id: 1097,
    root_session_id: 1097,
    title: "Finished audit run",
    role: "motive:executor",
    status: "stopped",
    end_reason: "natural",
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "task:402:1",
    pinned: false,
};
// A background team session backing an active task
export const teamSession = {
    ...session,
    id: 1099,
    root_session_id: 1099,
    title: "Background task run",
    automator_id: "ops:runner",
    team_id: 1,
    team_name: "Ops Runner",
    label: "task:401",
};

export const plannerSession = {
    ...session,
    id: 1098,
    root_session_id: 1098,
    title: "Release readiness plan",
    role: "motive:planner",
    status: "stopped",
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "planner",
    pinned: true,
};
export const residentSession = {
    ...session,
    id: 1095,
    root_session_id: 1095,
    title: "Recon specialist",
    role: "motive:executor",
    status: "stopped",
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "resident:recon",
    pinned: true,
};
export const pausedTeamSession = {
    ...session,
    id: 1094,
    root_session_id: 1094,
    title: "Paused audit run",
    role: "motive:executor",
    status: "stopped",
    end_reason: "stop",
    attention: "paused",
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "task:414:1",
    pinned: false,
};
export const workerSessionA = {
    ...session,
    id: 1101,
    root_session_id: 1101,
    title: "Worker A run",
    role: "motive:executor",
    status: "running",
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "task:411:1",
    pinned: false,
};
export const workerSessionB = {
    ...session,
    id: 1102,
    root_session_id: 1102,
    title: "Worker B run",
    role: "motive:executor",
    status: "running",
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "task:412:1",
    pinned: false,
};
export const failedTeamSession = {
    ...session,
    id: 1096,
    root_session_id: 1096,
    title: "Failed audit worker",
    role: "motive:executor",
    status: "stopped",
    end_reason: "api_error",
    attention: "failed",
    error: "Upstream 502",
    error_model: "claude-sonnet",
    errored_at: iso,
    automator_id: "motive:automator",
    team_id: 2,
    team_name: "Research Team",
    label: "task:413:1",
    pinned: false,
};
export const teamSessionMessages = [
    {
        session_id: 1099,
        seq: 0,
        round: 1,
        role: "user",
        created_at: iso,
        parts: [{ type: "text", text: "Audit dependency versions" }],
        kind: "input",
        meta: { input: "external", sender: "team:1" },
    },
    {
        session_id: 1099,
        seq: 1,
        round: 1,
        role: "assistant",
        created_at: iso,
        parts: [{ type: "text", text: "Checked all packages." }],
    },
];
export const mockPluginPanes = [
    { plugin: "motive", key: "workbench", label: "Blackboard" },
    { plugin: "motive", key: "graph", label: "Graph" },
];
export const mockPlugins = [
    {
        id: "motive",
        name: "Motive",
        version: "1.0.0",
        description: "Goal-driven teamwork for the AI",
        dir: "/plugins/motive",
        state: "running",
        removable: false,
        error: "",
    },
];
// A child session of it: delegated by its parent, done
export const child = {
    ...session,
    id: 1012,
    title: "Child checks",
    parent_session_id: 1011,
    parent_tool_use_id: "c1",
    depth: 1,
};
export const childMessages = [
    {
        session_id: 1012,
        seq: 0,
        round: 1,
        role: "user",
        created_at: iso,
        parts: [{ type: "text", text: "Check" }],
        kind: "input",
        meta: { input: "parent", sender: "session:1011" },
    },
    {
        session_id: 1012,
        seq: 1,
        round: 1,
        role: "assistant",
        created_at: iso,
        parts: [{ type: "text", text: "Checked" }],
    },
];
// Pathological content: unbreakable tokens and wide code in every category that can hold them.
const longToken = "x".repeat(400);
const wideCode = "```\n" + "const value = " + "'" + "y".repeat(300) + "';\n```";
const longURL = "https://example.test/" + "segment/".repeat(60);
const t = (text, origin) => ({ type: "text", text, ...(origin ? { origin } : {}) });
const call = (id, name, input) => ({ type: "tool_call", tool_use_id: id, name, input });
const result = (id, output) => ({ type: "tool_result", tool_use_id: id, output });
const notice = `<system-reminder>[SYSTEM NOTIFICATION]<task-notification><task-id>7</task-id><task-type>session</task-type><status>completed</status><summary>done</summary><result>${wideCode}</result></task-notification></system-reminder>`;
const events =
    "```events\n" +
    JSON.stringify({
        event: "task.assigned",
        title: "Check",
        summary: "Verify **scope** on `/api/v1`",
        body_markdown: `## Task\n\n- Inspect **auth**\n\n${longToken}\n\n${wideCode}`,
    }) +
    "\n```";
// A batch: several events in one block, with a list, nested objects and a value no line can hold
const eventBatch =
    "```events\n" +
    [
        {
            seq: 41,
            at: iso,
            actor: "@{session:1012}",
            event: "task.completed",
            from: "@{session:1012}",
            status: "completed",
            title: "Map the login flow",
            spent: "12 min",
            summary: "Signs in through **/api/v1/session**",
            products: ["one", "two", "three", "four", "five", "six", longToken],
            hypotheses: [{ claim: "Not throttled", status: "open", basis: [{ claim: "Reveals accounts" }] }],
        },
        { seq: 42, event: "survey.batch", title: "Survey results reported", surveys: 3, observations: 14 },
    ]
        .map((event) => JSON.stringify(event))
        .join("\n") +
    "\n```";
const m = (seq, round, role, parts, extra = {}) => ({
    session_id: 1011,
    seq,
    round,
    role,
    created_at: iso,
    parts,
    ...extra,
});
// An answered AskUserQuestion: one pick of a single choice, two picks and an own answer of a multiple choice
const asked = [
    {
        question: `Which store? ${longToken}`,
        header: "Store",
        multiSelect: false,
        options: [
            { label: "SQLite", description: `One file ${longToken}` },
            { label: "Postgres", description: "A server" },
        ],
    },
    {
        question: "Which checks?",
        header: "Checks",
        multiSelect: true,
        options: [
            { label: "Unit", description: "Fast" },
            { label: "Browser", description: "Slow" },
            { label: "Docs", description: "Links" },
        ],
    },
];
// One session with all seven categories of the timeline (user, developer, reply, tool chain, standalone tool, status, reminder)
export const messages = [
    m(
        0,
        1,
        "user",
        [
            { type: "ledger", origin: { source: "tools", op: "baseline", state: ["Read", "Bash"] } },
            t(`<system-reminder>\nworkdir ${longToken}\n</system-reminder>`, { source: "environment", op: "baseline" }),
            t(`<system-reminder>\n${wideCode}\n${longURL}\n</system-reminder>`, { source: "memory", op: "delta" }),
            t("ok"),
        ],
        { kind: "input", meta: { input: "user" } },
    ),
    m(1, 1, "assistant", [
        { type: "thinking", text: `plan ${longToken}` },
        t(`${longURL}\n\n${wideCode}`),
        call("b1", "Bash", { command: `echo ${longToken}` }),
        call("w1", "Write", { file_path: "/workspace/a.txt", content: wideCode }),
    ]),
    m(2, 1, "user", [result("b1", `exit=0\n${longToken}`), result("w1", "ok")]),
    m(3, 1, "user", [t(notice, { source: "children", state: { task_id: "7", end_reason: "natural" } })], {
        kind: "synthetic",
    }),
    m(4, 1, "assistant", [
        call("r1", "Read", { file_path: "/workspace/a.txt" }),
        call("s1", "SessionSpawn", { description: "Check", prompt: longToken }),
        call("q1", "AskUserQuestion", { questions: asked }),
        t("done"),
    ]),
    m(5, 1, "user", [
        result("r1", `1\t${wideCode}`),
        result("s1", "started"),
        result(
            "q1",
            JSON.stringify({
                questions: asked,
                answers: { [asked[0].question]: "SQLite", [asked[1].question]: `Browser, Unit, ${longToken}` },
            }),
        ),
    ]),
    m(6, 1, "assistant", [t(`boom\n${longToken}`)], { kind: "error" }),
    m(7, 0, "user", [{ type: "compaction", summary: `${longToken}\n\n${wideCode}` }]),
    m(
        8,
        0,
        "user",
        [t(`<system-reminder>\n${longToken}\n${wideCode}\n</system-reminder>`, { source: "project", op: "overwrite" })],
        {
            kind: "synthetic",
        },
    ),
    m(9, 2, "user", [t(`Automator push\n\n${events}\n\n${eventBatch}`)], {
        kind: "input",
        meta: { input: "external", sender: "automator" },
    }),
    // The last human input, near the bottom: the one that can be rewritten
    m(10, 3, "user", [t("edit me")], { kind: "input", meta: { input: "user" } }),
    m(11, 3, "assistant", [t("done")]),
];
// Tables exercise the shared Markdown renderer, not a hand-built DOM approximation.
const prose =
    "Several independent settings need enough room to explain their behavior without forcing other columns onto one line.";
const tableMarkdown = [
    "| Field | Explanation | Operational notes |",
    "| --- | --- | --- |",
    `| mode | ${prose} | ${prose} Keep both descriptions readable. |`,
    "| status | Ready | Short notes |",
    "",
    "| Left | Center | Right | Default |",
    "| :--- | :---: | ---: | --- |",
    "| alpha | pending | 1234.50 | plain |",
    "| beta | ready | 7.00 | plain |",
    "",
    "| Kind | Value | Notes |",
    "| --- | --- | --- |",
    `| URL | [${longURL}](${longURL}) | Link |`,
    `| Code | \`${longToken}\` | Identifier |`,
    // Escapes keep fixtures multilingual without introducing UI copy outside the dictionaries.
    `| CJK | ${"\u8fd9\u662f\u7528\u4e8e\u9a8c\u8bc1\u81ea\u7136\u6362\u884c\u7684\u8bf4\u660e\u6587\u5b57".repeat(8)} | Mixed text |`,
    "",
    `| ${Array.from({ length: 12 }, (_, i) => `Column ${i + 1}`).join(" | ")} |`,
    `| ${Array(12).fill("---").join(" | ")} |`,
    `| ${Array(12).fill("checkpoint").join(" | ")} |`,
].join("\n");
export const tableDocument = `${tableMarkdown}

<table width="960" aria-label="Authored table">
<thead><tr><th width="25%" align="left" scope="col">Label</th><th colspan="2" align="right" scope="colgroup">Details</th></tr></thead>
<tbody>
<tr><td rowspan="2"><p>Primary</p><p>Secondary</p></td><td align="center">Centered</td><td align="right">42</td></tr>
<tr><td colspan="2"><ul><li>First item</li><li>Second item</li></ul><pre><code>const value = 42;</code></pre></td></tr>
</tbody>
<tbody align="right">
<tr><td>Inherited group</td><td>12</td><td>34</td></tr>
<tr align="center"><td>Inherited row</td><td>56</td><td>78</td></tr>
</tbody>
</table>`;
export const tableSession = { ...session, id: 1014, root_session_id: 1014, title: "Markdown tables" };
export const tableMessages = [{ ...m(0, 1, "assistant", [t(tableMarkdown)]), session_id: 1014 }];
// Terminal colors in every place of the feed that shows command output. A context tag is XML, so ESC reaches it as U+FFFD.
const esc = "\u001b";
const loginBox = (e) =>
    `\u250f\u2501(${e}[1;36mMessage from Kali${e}[00m)\n\u2517\u2501(${e}[2;37mRun: ${e}[1;36mtouch ~/.hushlogin${e}[00m)`;
const swatch = (from, to) =>
    Array.from({ length: to - from + 1 }, (_, i) => `${esc}[${from + i}m c${from + i} ${esc}[0m`);
const palette = [...swatch(31, 37), ...swatch(90, 97), ...swatch(41, 47), ...swatch(100, 107)].join("");
export const colorSession = { ...session, id: 1018, root_session_id: 1018, title: "Terminal colors" };
export const colorMessages = [
    m(0, 1, "user", [t("show colors")], { kind: "input", meta: { input: "user" } }),
    m(1, 1, "assistant", [call("c1", "Bash", { command: "id", description: "Check the login" })]),
    m(2, 1, "user", [result("c1", `exit=0\n${loginBox(esc)}\n${palette}\nGET /x => [2158ms]`)]),
    m(3, 1, "user", [t(`<system-reminder>\n${loginBox("\ufffd")}\n</system-reminder>`, { source: "memory" })], {
        kind: "synthetic",
    }),
    m(4, 1, "assistant", [
        t(`Got ${esc}[32mhttps://a.test/x${esc}[0m in [2158ms]\n\n\`\`\`\n${esc}[1;34m"result"${esc}[0m: ok\n\`\`\``),
    ]),
].map((msg) => ({ ...msg, session_id: 1018 }));
// Model fallback (fixture.modelFaults): Relay A and Relay B list the same model id, Relay A is out of balance. The first reply
// came from Relay B in its place; in the next round Relay B was rate limited and Relay C's model failed in turn.
const provider = (id, name, model, faults) => ({
    id,
    name,
    kind: "anthropic",
    base_url: "",
    has_key: true,
    models: [{ id: model, name: model.toUpperCase() }],
    ...(faults ? { faults } : {}),
    created_at: iso,
    updated_at: iso,
});
export const faultProviders = [
    provider(1, "Relay A", "m", { m: { cause: "billing", until: new Date(Date.now() + 300_000).toISOString() } }),
    provider(2, "Relay B", "m"),
    provider(3, "Relay C", "x"),
];
export const fallbackSession = { ...session, id: 1019, root_session_id: 1019, title: "Model fallback", model: "1:m" };
export const fallbackMessages = [
    m(0, 1, "user", [t("hi")], { kind: "input", meta: { input: "user" } }),
    m(1, 1, "assistant", [t("from relay b")], {
        meta: { model: "m", provider: 2, replaced: { provider: 1, model: "m", cause: "billing" } },
    }),
    m(2, 2, "user", [t("again")], { kind: "input", meta: { input: "user" } }),
    m(3, 2, "assistant", [t("400 the conversation is too long")], {
        kind: "error",
        meta: { model: "x", provider: 3, replaced: { provider: 2, model: "m", cause: "rate_limit" } },
    }),
].map((msg) => ({ ...msg, session_id: 1019 }));
export const rewritten = { ...session, id: 1013 };
// Thirty human turns after an opening that is not one (an Automator's message), and a last answer taller than the view
export const turnSession = {
    ...session,
    id: 1015,
    root_session_id: 1015,
    title: "Turns",
    status: "idle",
    phase: "none",
};
export const turnMessages = [
    m(0, 1, "user", [t("Opening context from the Automator. ".repeat(60))], {
        kind: "input",
        meta: { input: "external", sender: "automator" },
    }),
    ...Array.from({ length: 30 }, (_, i) => [
        m(2 * i + 1, i + 1, "user", [t(`Turn ${i + 1} question`)], { kind: "input", meta: { input: "user" } }),
        m(2 * i + 2, i + 1, "assistant", [t(`Answer ${i + 1}. `.repeat(i === 29 ? 900 : 60))]),
    ]).flat(),
].map((msg) => ({ ...msg, session_id: 1015 }));
export const turnIndex = turnMessages
    .filter((msg) => msg.meta?.input === "user")
    .map((msg) => ({ seq: msg.seq, text: msg.parts[0].text }));
// A running session: a Read, then a Bash still running whose output streams in, and a notification round that goes on calling
// tools after it (the timeline joins it to the first round's chain)
export const liveSession = {
    ...session,
    id: 1016,
    root_session_id: 1016,
    title: "Running",
    status: "running",
    phase: "running",
    round: 2,
};
export const liveMessages = [
    m(0, 1, "user", [t("run the tests")], { kind: "input", meta: { input: "user" } }),
    m(1, 1, "assistant", [call("r9", "Read", { file_path: "/workspace/a.txt" })]),
    m(2, 1, "user", [result("r9", "1\tx")]),
    m(3, 2, "user", [t("<system-reminder>shell done</system-reminder>", { source: "shells" })], { kind: "synthetic" }),
    m(4, 2, "assistant", [call("b9", "Bash", { command: "make test" })]),
].map((msg) => ({ ...msg, session_id: 1016 }));
const liveOutput = `\u001b[32m${Array.from({ length: 9 }, (_, i) => `line ${i + 1}`).join("\n")}\u001b[0m\n`;
export const liveFrames = [
    { kind: "session", session_id: 1016, session: liveSession },
    { kind: "output", session_id: 1016, tool_use_id: "b9", output: liveOutput },
];
// A long session read in pieces: eighty human turns with answers taller than the view. Its pages cut like the server's (three
// rounds of two messages): the latest page, before= pages backwards and after= pages forwards; its stream replays after the
// cursor. The checks count the pages asked and the cursors streamed from, delay pages, and drop the stream.
export const historySession = {
    ...session,
    id: 1017,
    root_session_id: 1017,
    title: "History",
    status: "idle",
    phase: "none",
};
export const historyTurn = (i) =>
    [
        m(2 * i, i + 1, "user", [t(`History turn ${i + 1}`)], { kind: "input", meta: { input: "user" } }),
        m(2 * i + 1, i + 1, "assistant", [t(`History answer ${i + 1}. `.repeat(150))]),
    ].map((msg) => ({ ...msg, session_id: 1017 }));
export const historyMessages = Array.from({ length: 80 }, (_, i) => historyTurn(i)).flat();
export const history = { asked: [], opened: [], streams: new Set(), delay: 0, sessionDelay: 0 };
export const historyPage = (q) => {
    const n = 2 * Number(q.get("rounds") || 3);
    if (q.has("after")) return historyMessages.filter((msg) => msg.seq > Number(q.get("after"))).slice(0, n);
    const before = q.has("before") ? Number(q.get("before")) : Infinity;
    return historyMessages.filter((msg) => msg.seq < before).slice(-n);
};
/** 一页历史（同 GET /sessions/{id}/messages）：消息，会话的工作空间与引用。 */
export const page = (msgs) => ({ messages: msgs, workspace_id: 101, refs: {} });
// The fallback session's failed requests: Relay A's under the reply that replaced it, Relay B's and Relay C's under the error
export const fallbackFailed = [
    [81, 1, 1, "m", "billing", 403],
    [82, 3, 2, "m", "rate_limit", 429],
    [83, 3, 3, "x", "invalid_request", 400],
].map(([id, seq, providerID, model, cause, httpStatus]) => ({
    id,
    session_id: 1019,
    root_session_id: 1019,
    workspace_id: 101,
    role: "agent",
    seq,
    kind: "turn",
    format: "anthropic",
    provider_id: providerID,
    model,
    url: "https://relay.example.test/v1/messages",
    http_status: httpStatus,
    request_id: "",
    cause,
    error: cause,
    attempts: [],
    request_size: 0,
    messages_omitted: 0,
    created_at: iso,
}));
export const failedRequests = [
    [71, "rate_limit", "gpt-5", 429, "Too many requests"],
    [72, "auth", "claude-opus-4-1-20250805", 401, "Invalid API key"],
].map(([id, cause, model, httpStatus, error]) => ({
    id,
    session_id: 1011,
    root_session_id: 1011,
    workspace_id: 101,
    role: "agent",
    seq: 1,
    kind: "turn",
    format: "openai",
    provider_id: 0,
    model,
    url: "https://api.example.test/v1",
    http_status: httpStatus,
    request_id: "",
    cause,
    error,
    attempts: [],
    request_size: 0,
    messages_omitted: 0,
    created_at: iso,
}));
// The runtime's usage over the last 24 hours (GET /usage?days=1&bucket=hour): one busy hour, the current one
const hour = new Date();
export const usageRow = {
    bucket: `${hour.getFullYear()}-${String(hour.getMonth() + 1).padStart(2, "0")}-${String(hour.getDate()).padStart(2, "0")} ${String(hour.getHours()).padStart(2, "0")}:00`,
    input_tokens: 120000,
    cached_input_tokens: 90000,
    cache_creation_input_tokens: 0,
    output_tokens: 4000,
    reasoning_output_tokens: 0,
    requests: 12,
};
export const usageReport = {
    from: new Date(Date.now() - 86400000).toISOString(),
    to: new Date().toISOString(),
    total: usageRow,
    by_bucket: [usageRow],
    by_model: [],
    by_kind: [],
    by_role: [],
    by_workspace: [],
    by_session: [],
};
// The Expkit Author's form session behind that form: in the Rule Lab workspace, which no organization hosts
export const authorSession = {
    ...session,
    id: 1301,
    root_session_id: 1301,
    workspace_id: 2147483647,
    role: "ocellus:expkit-author",
    title: "Author sample-builtin-check",
};
export const authorMessages = [
    m(0, 1, "user", [t("Author the approved intake #801")], { kind: "input", meta: { input: "user" } }),
    m(1, 1, "assistant", [t("Drafted and validated the rule.")]),
].map((msg) => ({ ...msg, session_id: 1301 }));
// The runtime settings: every section, the assistant named apart from the default so the page and the role list show the setting.
export const runtimeSettings = {
    assistant: { name: "Sentinel" },
    model: { max_retries: 3, request_timeout: "10m", idle_timeout: "5m" },
    session: {
        max_concurrent_rounds: 8,
        max_depth: 3,
        round_timeout: "30m",
        round_timeout_max: "4h",
        max_turns: -1,
        max_turns_max: 500,
        stop_exit_wait: "2m",
    },
    tool: { timeout: "2m", timeout_max: "30m", hook_timeout: "30s", hook_timeout_max: "5m" },
    shell: { bash_timeout: "2m", timeout: "30m", max_output_mb: 5120, max_running: 16, keep_outputs: 20 },
    sandbox: { mode: "local", image: "", docker_socket: "", idle_stop: "15m", env: "" },
};

// The session workspace's files: a tree two levels deep with names of every length, one repository with changes
const FILES = {
    "/project": ["src/", "docs/", "reports/", "docker-compose.yml", "package.json", "README.md", "tables.md"],
    "/project/src": ["collectors/", "server.ts", "routes.ts", "authentication-middleware.ts", "config.ts"],
    "/project/src/collectors": ["certificate-transparency.ts", "passive-dns.ts"],
    "/project/docs": ["scope.md", "rules-of-engagement.md"],
    "/project/reports": ["2026-findings-summary.md"],
};
export const listedFiles = (asked, dir = asked || "/project") =>
    (FILES[dir] ?? []).map((name) => {
        const plain = name.replace(/\/$/, "");
        return { name: plain, path: `${dir}/${plain}`, kind: plain === name ? "file" : "dir", size: 1024 };
    });
export const fileContent = (path) =>
    path.endsWith(".ts")
        ? Array.from(
              { length: 60 },
              (_, i) =>
                  `export const handler${i} = async (request: Request, context: Context) => respond(request, { status: ${200 + i} });`,
          ).join("\n")
        : `# ${path.split("/").at(-1)}\n\nNotes kept with the project.\n`;
export const gitRepos = [{ root: "/project", name: "project" }];
export const gitStatus = {
    branch: "main",
    detached: false,
    upstream: "origin/main",
    ahead: 1,
    behind: 0,
    staged: [{ path: "src/config.ts", status: "M" }],
    changes: [
        { path: "src/server.ts", status: "M" },
        { path: "src/authentication-middleware.ts", status: "M" },
    ],
    untracked: [{ path: "docs/scope.md", status: "U" }],
    conflicts: [],
    ignored: [],
};
