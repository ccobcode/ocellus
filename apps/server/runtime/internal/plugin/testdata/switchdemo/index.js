// Minimal plugin for plugin protocol tests:
// - demo.start -> start_session planner (pinned: true)
// - Stop on sd:planner -> inspect session & tool calls, send "next" idempotently by key
// - session.interrupted -> set_session planner attention: "paused"
// - wake / workspace.deleted -> logged with full invoke snapshot
// - HTTP routes: poke, log, calls, session-ops
import readline from "node:readline";

const log = [];
const pending = new Map();
let seq = 0;

const write = (msg) => process.stdout.write(JSON.stringify(msg) + "\n");

const capability = (name, args) =>
    new Promise((resolve, reject) => {
        const id = `cap-${++seq}`;
        pending.set(id, { resolve, reject });
        write({ id, method: "capability.call", params: { capability: name, args } });
    });

const manifest = {
    agent: {
        tools: [{ name: "whoami", description: "报告工具调用的上下文", readOnly: true, schema: { type: "object" } }],
        roles: [
            { name: "planner", description: "计划", prompt: "你是计划者", tools: ["sd__whoami"] },
            { name: "worker", description: "执行", prompt: "你是执行者", tools: ["sd__whoami"] },
        ],
        automators: [
            {
                id: "auto",
                name: "开关演示",
                description: "打开后建一个计划会话",
                roles: ["sd:planner", "sd:worker"],
                rules: [
                    { name: "on", on: { domain: "demo.start" } },
                    { name: "planner-done", on: { hook: "Stop" }, when: { role: "sd:planner" } },
                    { name: "interrupted", on: { domain: "session.interrupted" } },
                    { name: "wake", on: { wake: true } },
                    { name: "drop", on: { domain: "workspace.deleted" } },
                ],
            },
        ],
    },
    window: {
        routes: [
            { name: "poke", method: "POST", path: "workspaces/{id}/poke" },
            { name: "log", method: "GET", path: "workspaces/{id}/log" },
            { name: "calls", method: "GET", path: "workspaces/{id}/calls" },
            { name: "session-ops", method: "GET", path: "workspaces/{id}/session-ops" },
            { name: "publish", method: "POST", path: "workspaces/{id}/publish" },
        ],
    },
};

async function invoke(p) {
    const entry = {
        rule: p.rule,
        automator: p.automator,
        event: p.event,
        team: p.team,
        sessions: p.sessions,
        keys: Object.keys(p).sort(),
    };
    log.push(entry);
    switch (p.rule) {
        case "on":
            return {
                actions: [
                    {
                        type: "start_session",
                        label: "planner",
                        role: "sd:planner",
                        title: "计划",
                        input: "plan",
                        pinned: true,
                    },
                ],
            };
        case "planner-done": {
            const s = await capability("session.get", { session_id: p.event.session_id });
            entry.session_role = s.role;
            try {
                await capability("createSession", { label: "x" });
            } catch (err) {
                entry.refused = err.message;
            }
            entry.calls = await capability("tool_call.list", { session_id: p.event.session_id });
            if (entry.calls.length) {
                entry.call = await capability("tool_call.get", {
                    session_id: p.event.session_id,
                    tool_use_id: entry.calls[0].tool_use_id,
                });
            }
            try {
                await capability("tool_call.list", { session_id: 999999 });
            } catch (err) {
                entry.missing = err.message;
            }
            return {
                actions: [
                    { type: "send", label: "planner", text: "next", key: "k1" },
                    { type: "send", label: "planner", text: "next", key: "k1" },
                ],
            };
        }
        case "interrupted":
            return {
                actions: [{ type: "set_session", label: p.event.payload.label, attention: "paused" }],
            };
        default:
            return null;
    }
}

async function handle(method, p) {
    switch (method) {
        case "plugin.manifest":
            return manifest;
        case "tool.call": {
            let seen;
            try {
                seen = (await capability("tool_call.list", { session_id: p.env.session_id })).length;
            } catch (err) {
                seen = String(err.message);
            }
            log.push({ tool: p.name, env: p.env, seen });
            return { output: "ok" };
        }
        case "automator.invoke":
            return invoke(p);
        case "http.handle":
            if (p.route === "poke") {
                await capability("automator.wake", { automator: "auto" });
                return { status: 200, body: { ok: true } };
            }
            if (p.route === "calls") {
                const q = (k) => (p.query[k] || [])[0];
                try {
                    const body = q("tool_use_id")
                        ? await capability("tool_call.get", {
                              session_id: Number(q("session_id")),
                              tool_use_id: q("tool_use_id"),
                          })
                        : await capability("tool_call.list", {
                              session_id: Number(q("session_id")),
                              include_descendants: q("descendants") === "1",
                              after: q("after") || "",
                              limit: Number(q("limit") || 0),
                          });
                    return { status: 200, body };
                } catch (err) {
                    return { status: 404, body: { error: err.message } };
                }
            }
            if (p.route === "session-ops") {
                const q = (k) => (p.query[k] || [])[0];
                const op = q("op");
                const sid = Number(q("session_id") || 0);
                try {
                    if (op === "usage") {
                        const body = await capability("session.usage", { session_id: sid });
                        return { status: 200, body };
                    }
                    if (op === "stop") {
                        await capability("session.stop", { session_id: sid });
                        return { status: 200, body: { ok: true } };
                    }
                    if (op === "notify") {
                        await capability("session.notify", { session_id: sid, text: q("text") || "ping" });
                        return { status: 200, body: { ok: true } };
                    }
                    return { status: 400, body: { error: "unknown op" } };
                } catch (err) {
                    return { status: 403, body: { error: err.message } };
                }
            }
            return { status: 200, body: log };
        case "plugin.shutdown":
            return null;
    }
    throw new Error(`未知方法 ${method}`);
}

readline.createInterface({ input: process.stdin }).on("line", async (line) => {
    const msg = JSON.parse(line);
    if (!msg.method) {
        const waiter = pending.get(msg.id);
        if (waiter) {
            pending.delete(msg.id);
            if (msg.error) waiter.reject(new Error(msg.error.message));
            else waiter.resolve(msg.result);
        }
        return;
    }
    try {
        write({ id: msg.id, result: (await handle(msg.method, msg.params || {})) ?? null });
    } catch (err) {
        write({ id: msg.id, error: { message: String(err?.message || err) } });
    }
    if (msg.method === "plugin.shutdown") process.exit(0);
});
