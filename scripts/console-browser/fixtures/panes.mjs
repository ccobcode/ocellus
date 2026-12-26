// What the settings sections with a list beside its detail (skills, memories, teams, roles) read while fixture.panes is
// on, by path.
const SKILL =
    "---\nname: contract\ndescription: How a role hands in its work\n---\n\nHand in what the evidence supports.\n";
const lines = (n) => Array.from({ length: n }, (_, i) => `Step ${i + 1} of the work, written down as it is done.`);

const skill = (name, over) => ({
    name,
    description: "How a role hands in its work",
    scope: "plugin",
    body: "",
    ...over,
});
const role = (name, description) => ({
    name,
    display_name: name,
    icon: "",
    description,
    prompt: lines(3).join("\n\n"),
    tools: ["Bash", "Read"],
    skills: ["motive:contract"],
    max_turns: -1,
    round_timeout_ms: 1_800_000,
    model: "",
    thinking: "enabled",
    effort: "high",
});
const memory = (path, name, type) => ({
    path,
    name,
    type,
    description: name && `What to know about ${name.toLowerCase()}`,
    content: `# ${name || "Memory"}\n\n${lines(60).join("\n\n")}\n`,
    revision: "1",
});
const team = (id, label, source) => ({
    id,
    label,
    source,
    description: "Plans, investigates and reviews",
    roles: [
        { name: "motive:planner", function: "planner", lifecycle: "resident", description: "Plans the work" },
        { name: "motive:explorer", function: "explorer", lifecycle: "oneshot", description: "Does the work" },
    ],
    skills: ["motive:contract"],
});

export const paneReads = {
    "/api/v1/agent/skills": [
        skill("motive:contract", { plugin: "motive", roles: ["motive:explorer"] }),
        skill("api-audit", { scope: "global", plugin: "", roles: [], description: "What to check on an API" }),
    ],
    "/api/v1/agent/skills/motive%3Acontract/files": ["SKILL.md", "references/format.md"],
    "/api/v1/agent/skills/api-audit/files": ["SKILL.md"],
    "/api/v1/agent/skills/motive%3Acontract/file": { path: "SKILL.md", content: SKILL },
    "/api/v1/agent/skills/api-audit/file": { path: "SKILL.md", content: SKILL },
    "/api/v1/agent/roles": [role("agent", "Any session"), role("motive:planner", "Plans the work")],
    "/api/v1/agent/memories": {
        directory: "/data/memories/global",
        files: [memory("MEMORY.md", "", ""), memory("release.md", "Releases", "project")],
    },
    "/api/v1/agent/automators": [{ id: "motive", label: "Research Team", team: true }],
    "/api/v1/agent/automators/motive/templates": {
        functions: [
            { id: "planner", label: "Planner", hint: "" },
            { id: "explorer", label: "Explorer", hint: "" },
        ],
        templates: [team("default", "Standard", "builtin"), team("mine", "Small", "user")],
    },
    "/api/v1/agent/automators/motive/templates/default": { template: team("default", "Standard", "builtin") },
    "/api/v1/agent/automators/motive/templates/mine": { template: team("mine", "Small", "user") },
};
