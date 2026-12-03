import { open as openStore, types } from "../src/db.js";
import { freshDatabase } from "./pg.js";
import { eventsIn } from "./fixtures.js";
import { eventsBlock } from "../src/messages.js";
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import readline from "node:readline";
import pg from "pg";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const entry = process.env.MOTIVE_ENTRY || path.join(root, "src/index.js");
const noCaps = async (name) => {
    throw new Error(`本次调用不提供宿主能力 ${name}`);
};

/**
 * 拉起真实的插件边车, 按 Ocellus 宿主协议说话.
 */
export async function startPlugin(t, { setup } = {}) {
    const dataDir = mkdtempSync(path.join(tmpdir(), "motive-test-"));
    const db = await freshDatabase();
    cpSync(path.join(root, "test/templates/research"), path.join(dataDir, "templates/research"), {
        recursive: true,
    });
    await setup?.(dataDir, db);
    const child = spawn(process.execPath, [entry], {
        env: {
            ...process.env,
            OCELLUS_PLUGIN_ROOT: process.env.MOTIVE_ENTRY ? path.dirname(entry) : root,
            OCELLUS_PLUGIN_DATA_DIR: dataDir,
            OCELLUS_PLUGIN_DATABASE_URL: db,
        },
        stdio: ["pipe", "pipe", "inherit"],
    });
    const write = (msg) => child.stdin.write(`${JSON.stringify(msg)}\n`);
    const pending = new Map();
    const callbacks = [];
    let caps = noCaps;
    let current = null;
    let seq = 0;
    readline.createInterface({ input: child.stdout }).on("line", async (line) => {
        const msg = JSON.parse(line);
        if (msg.method === "capability.call") {
            callbacks.push({ capability: msg.params.capability, parent: msg.params.parent, current });
            try {
                write({ id: msg.id, result: (await caps(msg.params.capability, msg.params.args)) ?? null });
            } catch (err) {
                write({ id: msg.id, error: { message: err.message } });
            }
            return;
        }
        const waiter = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) waiter.reject(new Error(msg.error.message));
        else waiter.resolve(msg.result);
    });
    let exited = null;
    child.stdin.on("error", () => {});
    child.on("exit", (code, signal) => {
        exited = new Error(`插件进程已退出 (code ${code}, signal ${signal})`);
        for (const waiter of pending.values()) waiter.reject(exited);
        pending.clear();
    });
    let queue = Promise.resolve();
    function request(method, params = null, withCaps = noCaps) {
        const send = () =>
            new Promise((resolve, reject) => {
                if (exited) return reject(exited);
                caps = withCaps;
                const id = `host-${++seq}`;
                current = id;
                pending.set(id, { resolve, reject });
                write({ id, method, params });
            });
        const done = queue.then(send, send);
        queue = done.catch(() => {});
        return done;
    }
    t.after(() => {
        child.kill();
        rmSync(dataDir, { recursive: true, force: true });
    });
    return { request, dataDir, db, callbacks, child };
}

const LIFECYCLE_EVENTS = new Set([
    "SessionStart",
    "SubagentStart",
    "SubagentStop",
    "Stop",
    "StopFailure",
    "PreCompact",
    "PostCompact",
    "tool.completed",
]);

export function assembleManifest(manifest, plugin = "motive") {
    const stray = Object.keys(manifest).filter((key) => key !== "agent" && key !== "window");
    if (stray.length) throw new Error(`清单顶层只有 agent 与 window 两组, 不认 ${stray.join(", ")}`);
    const declared = new Set(manifest.agent.roles.map((role) => `${plugin}:${role.name}`));
    for (const automator of manifest.agent.automators ?? []) {
        for (const role of automator.roles ?? [])
            if (!declared.has(role)) throw new Error(`Automator ${automator.id} 的角色 ${role} 未声明`);
        for (const rule of automator.rules) {
            const kinds = Object.keys(rule.on ?? {}).filter((key) => key !== "tools");
            if (kinds.length !== 1) throw new Error(`规则 ${rule.name} 必须恰好一种订阅`);
            if ("switch" in rule.on) throw new Error(`规则 ${rule.name} 不支持 switch 订阅`);
            if ("hook" in rule.on && !LIFECYCLE_EVENTS.has(rule.on.hook))
                throw new Error(`规则 ${rule.name} 的 hook ${rule.on.hook} 不是生命周期事件`);
            if ("tools" in rule.on) {
                if (rule.on.hook !== "tool.completed")
                    throw new Error(`规则 ${rule.name} 的 tools 只能跟 tool.completed 的 hook 一起写`);
                const { tools } = rule.on;
                if (!Array.isArray(tools) || !tools.length || !tools.every((tool) => typeof tool === "string" && tool))
                    throw new Error(`规则 ${rule.name} 的 tools 必须是非空的工具名列表`);
            }
            if (!rule.when) continue;
            if (!rule.on.hook) throw new Error(`规则 ${rule.name} 的 when 只能用在 hook 订阅上`);
            if (Object.keys(rule.when).some((key) => key !== "role"))
                throw new Error(`规则 ${rule.name} 的 when 只认 role`);
            if (!declared.has(rule.when.role))
                throw new Error(`规则 ${rule.name} 的 when.role ${rule.when.role} 未声明`);
        }
    }
    return manifest;
}

class PermanentError extends Error {}

const VALID_ATTENTIONS = new Set(["", "paused", "failed"]);

/**
 * Ocellus 宿主仿真 (运行时与 Ocellus 领域领域): 承载工作空间, 团队, 会话, Automator 动作与宿主侧领域实体 (goal / host / asset / path / resource / finding),
 * 领域写入之后经 POST /workspaces/{id}/ocellus-batch 投影到 Motive 图并入队信号.
 */
export async function fakeHost(plugin, { agents = {}, workspaceId = 1, enabled = true, secondsPerRound = 0 } = {}) {
    const manifest = assembleManifest(await plugin.request("plugin.manifest"));
    const [automator] = manifest.agent.automators;
    const automatorID = `motive:${automator.id}`;
    const pluginRoles = new Set(manifest.agent.roles.map((role) => `motive:${role.name}`));
    const roleTools = new Map(manifest.agent.roles.map((role) => [`motive:${role.name}`, new Set(role.tools)]));
    const routes = new Map(manifest.window.routes.map((route) => [route.name, route]));
    const teams = new Map();
    const sessions = new Map();
    const sentKeys = new Set();
    const artifacts = new Map();
    const calls = [];
    const parents = new Map();
    const wakes = [];
    const notifications = [];
    const errors = [];
    const invocations = [];
    const resourceSecrets = new Map();
    const ocellusPaths = new Map();
    let nextSession = 100;
    let nextTeam = 1;
    let nextEvent = 1;
    let nextOcellusID = 1;
    let transientFailures = 0;
    let lastDelivery = null;
    let offset = 0;
    const workspaceTeams = (workspaceID) => [...teams.values()].filter((tm) => tm.workspace_id === workspaceID);

    const createTeamRecord = ({
        workspace_id = workspaceId,
        name = "",
        template = "cyber-proactive",
        description = "",
    } = {}) => {
        const tm = {
            id: nextTeam++,
            workspace_id,
            name: name || template,
            template,
            description,
        };
        teams.set(tm.id, tm);
        return tm;
    };
    const switchOf = (workspaceID) => {
        const list = workspaceTeams(workspaceID);
        return list[0] ?? createTeamRecord({ workspace_id: workspaceID });
    };
    const switchByID = (id) => teams.get(Number(id));
    const owned = (sw) => [...sessions.values()].filter((s) => s.teamID === sw.id);
    const byLabel = (sw, label) => owned(sw).find((s) => s.label === label);
    const snapshot = (sw) =>
        owned(sw).map((s) => ({
            label: s.label,
            session_id: s.id,
            role: s.role,
            status: s.deleted ? "deleted" : s.status,
            phase: s.phase,
            round: s.round,
            end_reason: s.endReason,
            stop_reason: s.stopReason,
            pinned: Boolean(s.pinned),
            attention: s.attention || "",
            retry_plan: s.retryPlan ? { ...s.retryPlan } : null,
            context_tokens: Math.round(s.lastInput / 2),
        }));
    const newEvent = (fields) => ({ id: nextEvent++, at: new Date().toISOString(), ...fields });

    const deliver = (session, text) => {
        session.inbox.push(text);
        if (session.phase === "none") startRound(session);
        session.status = "running";
    };
    const startRound = (session) => {
        session.phase = "running";
        session.round += 1;
        session.stopBefore = session.stopReason;
        session.stopReason = "";
    };
    const halt = (session, reason) => {
        if (session.status === "stopped") return false;
        const pending = session.inbox.splice(0);
        if (session.phase === "running") session.history = [session.history, ...pending].filter(Boolean).join("\n\n");
        if (session.phase === "queued") session.round += 1;
        if (session.phase !== "none") session.endReason = reason;
        if (reason !== "restart") session.stopReason = reason;
        session.phase = "none";
        session.shells = [];
        session.status = "stopped";
        return true;
    };

    const recordCall = (sessionID, tool, input, output, outcome = "ok") => {
        const n = calls.length + 1;
        const chars = [...String(output ?? "")];
        const record = {
            tool_use_id: `tu-${n}`,
            provider_id: `toolu_${String(n).padStart(4, "0")}`,
            session_id: sessionID,
            seq: n,
            tool,
            input: input ?? null,
            output: chars.slice(0, 32000).join(""),
            truncated: chars.length > 32000,
            outcome,
            at: new Date(Date.now() + offset + n).toISOString(),
            cursor: String(n),
        };
        calls.push(record);
        return record;
    };
    const descendants = (id) =>
        [...parents].filter(([, parent]) => parent === id).flatMap(([child]) => [child, ...descendants(child)]);
    const knownSession = (id) => sessions.has(id) || parents.has(id);

    const callCaps = (name, args = {}) => {
        const id = Number(args.session_id);
        if (!knownSession(id)) throw new Error(`会话 #${id} 不存在`);
        if (name === "tool_call.get") {
            const found = calls.findLast((call) => call.session_id === id && call.tool_use_id === args.tool_use_id);
            if (!found)
                throw new Error(`会话 #${id} 里没有 tool_use_id 为 "${args.tool_use_id}" 的工具调用 (或它还没有结果)`);
            return structuredClone(found);
        }
        const ids = new Set([id, ...(args.include_descendants ? descendants(id) : [])]);
        const after = Number(args.after || 0);
        const limit = Math.min(Number(args.limit) > 0 ? Number(args.limit) : 50, 200);
        return calls
            .filter((call) => ids.has(call.session_id) && Number(call.cursor) > after)
            .slice(0, limit)
            .map((call) => structuredClone(call));
    };

    const sessionUsageCap = (workspaceID, args = {}) => {
        const list =
            Array.isArray(args.windows) && args.windows.length
                ? args.windows
                : args.session_id
                  ? [{ session_id: args.session_id, since: args.since, until: args.until }]
                  : [];
        let input = 0;
        let output = 0;
        for (const w of list) {
            const s = sessions.get(Number(w.session_id));
            if (!s) continue;
            if (s.workspace_id !== workspaceID) throw new Error(`会话 #${w.session_id} 不存在`);
            input += Math.round((s.load || 0) / 2);
            output += Math.round((s.context || 0) / 4);
        }
        return {
            input_tokens: input,
            cached_input_tokens: 0,
            cache_creation_input_tokens: 0,
            output_tokens: output,
        };
    };

    const sessionStopCap = (workspaceID, args = {}) => {
        let target = null;
        if (Number(args.session_id) > 0) {
            target = sessions.get(Number(args.session_id));
            if (!target || target.workspace_id !== workspaceID) return null;
            if (!target.teamID) throw new Error(`会话 #${target.id} 不属于插件团队`);
        } else if (Number(args.team_id) > 0 && args.label) {
            const sw = switchByID(args.team_id);
            if (!sw || sw.workspace_id !== workspaceID) return null;
            target = byLabel(sw, args.label);
        } else {
            throw new Error("session.stop needs session_id or (team_id, label)");
        }
        if (target && !target.deleted) halt(target, "stop");
        return null;
    };

    const sessionNotifyCap = (workspaceID, args = {}) => {
        const sid = Number(args.session_id) || 0;
        const text = String(args.text ?? "").trim();
        if (sid <= 0 || !text) throw new Error("session.notify requires session_id and non-empty text");
        const target = sessions.get(sid);
        if (!target || target.deleted || target.workspace_id !== workspaceID) throw new Error(`会话 #${sid} 不存在`);
        notifications.push({ session_id: sid, text });
        deliver(target, text);
        return null;
    };

    const queuedWakes = [];
    const queueWake = (workspaceID, args = {}) => {
        wakes.push(args);
        if (args?.automator !== automator.id) throw new Error(`未知 Automator ${args?.automator}`);
        queuedWakes.push({ workspaceID: Number(workspaceID), teamID: Number(args?.team_id) || null });
        return null;
    };

    const toolCaps =
        (session, tm) =>
        async (name, args = {}) => {
            if (name === "tool_call.list" || name === "tool_call.get") return callCaps(name, args);
            if (name === "session.usage") return sessionUsageCap(session.workspace_id, args);
            if (name === "session.stop") return sessionStopCap(session.workspace_id, args);
            if (name === "session.notify") return sessionNotifyCap(session.workspace_id, args);
            if (name === "automator.wake") return queueWake(session.workspace_id, args);
            if (name === "team.list") {
                const selfTemplates = Array.isArray(args.self_templates) ? args.self_templates : [];
                const byTpl = new Map(selfTemplates.map((item) => [item.template, item]));
                const existing = workspaceTeams(session.workspace_id);
                const knownTpls = new Set(existing.map((item) => item.template));
                for (const st of selfTemplates) {
                    if (st.template && !knownTpls.has(st.template)) {
                        existing.push(
                            createTeamRecord({
                                workspace_id: session.workspace_id,
                                name: st.name || st.template,
                                template: st.template,
                                description: st.description || "",
                            }),
                        );
                        knownTpls.add(st.template);
                    }
                }
                return {
                    current_team_id: tm?.id ?? 0,
                    teams: existing.map((item) => ({
                        id: item.id,
                        workspace_id: item.workspace_id,
                        key: item.template ? `${automatorID}/${item.template}` : automatorID,
                        name: item.name || byTpl.get(item.template)?.name || item.template,
                        automator_id: automatorID,
                        template: item.template,
                        description: item.description || byTpl.get(item.template)?.description || "",
                        roles: byTpl.get(item.template)?.roles ?? [],
                        available: true,
                    })),
                };
            }
            if (name === "artifact.create") {
                const content = Buffer.from(args.content, "base64");
                const artifact = {
                    id: artifacts.size + 1,
                    ref: `artifact:${artifacts.size + 1}`,
                    workspace_id: session.workspace_id,
                    media_type: args.media_type,
                    sha256: createHash("sha256").update(content).digest("hex"),
                    size: content.length,
                    source: args.source,
                };
                artifacts.set(artifact.ref, { ...artifact, body: content.toString() });
                return artifact;
            }
            if (name === "data.changed") return null;
            throw new Error(`本次调用不提供宿主能力 ${name}`);
        };

    const invokeCapabilities = [];
    const invokeCaps =
        (sw) =>
        async (name, args = {}) => {
            invokeCapabilities.push(name);
            if (name === "tool_call.list" || name === "tool_call.get") return callCaps(name, args);
            if (name === "session.usage") return sessionUsageCap(sw.workspace_id, args);
            if (name === "data.changed") return null;
            throw new Error(`本次调用不提供宿主能力 ${name}`);
        };

    function apply(sw, action) {
        if (transientFailures > 0) {
            transientFailures -= 1;
            throw new Error("瞬时错误 (测试注入)");
        }
        switch (action.type) {
            case "start_session": {
                if (!pluginRoles.has(action.role))
                    throw new PermanentError(`角色 ${action.role} 不是插件 motive 的角色`);
                const existing = byLabel(sw, action.label);
                if (existing?.deleted) throw new PermanentError(`标签 ${action.label} 的会话已被删除`);
                if (existing) return;
                const s = {
                    id: nextSession++,
                    teamID: sw.id,
                    switchID: sw.id,
                    workspace_id: sw.workspace_id,
                    label: action.label,
                    role: action.role,
                    title: action.title ?? "",
                    pinned: Boolean(action.pinned),
                    attention: "",
                    status: "stopped",
                    phase: "none",
                    round: 0,
                    endReason: "",
                    stopReason: "",
                    shells: [],
                    rounds: 0,
                    inbox: [],
                    history: "",
                    deleted: false,
                    context: 0,
                    lastInput: 0,
                    load: 0,
                    calls: 0,
                    retryPlan: null,
                };
                sessions.set(s.id, s);
                if (action.input) deliver(s, action.input);
                return;
            }
            case "send": {
                const s = byLabel(sw, action.label);
                if (!s) throw new PermanentError(`标签 ${action.label} 不存在`);
                if (s.deleted) throw new PermanentError(`标签 ${action.label} 的会话已被删除`);
                if (action.key) {
                    const key = `${sw.id}:${action.key}`;
                    if (sentKeys.has(key)) return;
                    sentKeys.add(key);
                }
                deliver(s, action.text);
                return;
            }
            case "notify_session": {
                const sid = Number(action.session_id) || 0;
                if (sid <= 0 || !String(action.text ?? "").trim())
                    throw new PermanentError("notify_session 缺少 session_id 或 text");
                const s = sessions.get(sid);
                if (!s || s.deleted) throw new PermanentError(`会话 #${sid} 不存在`);
                if (s.workspace_id !== sw.workspace_id) throw new PermanentError(`会话 #${sid} 不在团队的工作空间里`);
                if (action.key) {
                    const key = `${sw.id}:${action.key}`;
                    if (sentKeys.has(key)) return;
                    sentKeys.add(key);
                }
                notifications.push({ session_id: sid, key: action.key || "", text: action.text });
                deliver(s, action.text);
                return;
            }
            case "stop_session": {
                const s = byLabel(sw, action.label);
                if (s && !s.deleted) halt(s, "stop");
                return;
            }
            case "set_session": {
                const s = byLabel(sw, action.label);
                if (!s) throw new PermanentError(`标签 ${action.label} 不存在`);
                if (action.attention !== undefined && !VALID_ATTENTIONS.has(action.attention))
                    throw new PermanentError(`set_session 的 attention 不合法: ${action.attention}`);
                if (action.pinned !== undefined) s.pinned = Boolean(action.pinned);
                if (action.attention !== undefined) s.attention = action.attention;
                return;
            }
            case "set_retry": {
                const s = byLabel(sw, action.label);
                if (!s) throw new PermanentError(`标签 ${action.label} 不存在`);
                if (!action.attempt) return void (s.retryPlan = null);
                const at = Date.parse(action.next_at);
                if (!(action.attempt > 0 && action.max > 0 && Number.isFinite(at)))
                    throw new PermanentError("set_retry 的 attempt, max, next_at 不合法");
                s.retryPlan = {
                    attempt: action.attempt,
                    max: action.max,
                    next_at: new Date(at).toISOString().replace(/\.\d+Z$/, "Z"),
                };
                return;
            }
            default:
                throw new PermanentError(`未知动作 ${action.type}`);
        }
    }

    async function invoke(sw, rule, event, { sessionsOf = snapshot, execute = true } = {}) {
        for (let attempt = 1; attempt <= 3; attempt++) {
            const result = await plugin.request(
                "automator.invoke",
                {
                    automator: automator.id,
                    rule: rule.name,
                    event,
                    team: {
                        id: sw.id,
                        workspace_id: sw.workspace_id,
                        name: sw.name,
                        template: sw.template,
                        description: sw.description,
                    },
                    sessions: sessionsOf(sw),
                },
                invokeCaps(sw),
            );
            const actions = result?.actions ?? [];
            invocations.push({ teamID: sw.id, rule: rule.name, event, actions, attempt });
            if (!execute) return;
            let transient = null;
            for (const action of actions) {
                try {
                    apply(sw, action);
                } catch (error) {
                    if (!(error instanceof PermanentError)) {
                        transient = error;
                        break;
                    }
                    errors.push(`${action.type} ${action.label ?? action.session_id ?? ""}: ${error.message}`);
                }
            }
            if (!transient) return;
        }
        errors.push(`规则 ${rule.name} 连续 3 次瞬时错误, 放弃这次事件`);
    }

    const rules = (match) => automator.rules.filter(match);
    async function route(sw, match, event, options) {
        lastDelivery = { sw, match, event, options };
        for (const rule of rules(match)) await invoke(sw, rule, event, options);
    }

    async function hook(kind, session, payload = {}) {
        const sw = switchByID(session.teamID);
        if (!sw) return;
        const event = newEvent({
            source: "harness",
            kind,
            session_id: session.id,
            payload: {
                session_id: session.id,
                hook_event_name: kind,
                agent_type: session.role,
                ...payload,
            },
        });
        await route(sw, (r) => r.on.hook === kind && (!r.when?.role || r.when.role === session.role), event);
    }
    async function timer() {
        for (const sw of teams.values())
            await route(sw, (r) => r.on.every, newEvent({ source: "timer", kind: "every", payload: {} }));
    }
    async function wake(workspaceID = workspaceId, teamID = null) {
        const targets = teamID ? [teams.get(Number(teamID))].filter(Boolean) : workspaceTeams(workspaceID);
        for (const sw of targets) {
            const payload = { team_id: sw.id, automator_id: automatorID, workspace_id: workspaceID };
            await route(sw, (r) => r.on.wake, newEvent({ source: "wake", kind: "wake", payload }));
        }
    }
    async function flushWakes() {
        while (queuedWakes.length) {
            const item = queuedWakes.shift();
            await wake(item.workspaceID, item.teamID);
        }
    }
    async function addTeam({
        workspace_id = workspaceId,
        name = "",
        template = "cyber-proactive",
        description = "",
    } = {}) {
        return createTeamRecord({ workspace_id, name, template, description });
    }

    async function domain(kind, payload) {
        const event = newEvent({ source: "domain", kind, payload });
        if (kind === "workspace.deleted") {
            const workspaceID = Number(payload.workspace_id);
            const list = workspaceTeams(workspaceID);
            const sw = list[0] ?? {
                id: 0,
                workspace_id: workspaceID,
                name: "",
                template: "",
                description: "",
            };
            await route(sw, (r) => r.on.domain === kind, event, {
                sessionsOf: () => [],
                execute: false,
            });
            for (const tm of list) {
                for (const s of owned(tm)) sessions.delete(s.id);
                teams.delete(tm.id);
            }
            return;
        }
        const session = payload.session_id ? sessions.get(Number(payload.session_id)) : null;
        if (session && session.teamID) {
            const sw = switchByID(session.teamID);
            if (sw) await route(sw, (r) => r.on.domain === kind, event);
            return;
        }
        const targetIDs = [];
        for (const id of [payload.team_id]) {
            const n = Number(id) || 0;
            if (n > 0 && !targetIDs.includes(n)) targetIDs.push(n);
        }
        if (targetIDs.length) {
            for (const id of targetIDs) {
                const sw = switchByID(id);
                if (sw) await route(sw, (r) => r.on.domain === kind, event);
            }
            return;
        }
        for (const sw of workspaceTeams(Number(payload.workspace_id))) {
            await route(sw, (r) => r.on.domain === kind, event);
        }
    }

    async function http(name, { query = {}, body = null, method = "GET", id = workspaceId, path: values = {} } = {}) {
        const caps = async (capability, args = {}) => {
            if (capability === "session.stop") return sessionStopCap(Number(id), args);
            if (capability === "session.notify") return sessionNotifyCap(Number(id), args);
            if (capability === "session.usage") return sessionUsageCap(Number(id), args);
            if (capability === "data.changed") return null;
            if (capability === "automator.wake") {
                if (!routes.get(name)?.path.includes("workspaces/{id}"))
                    throw new Error(`路由 ${name} 的路径不带工作空间 id`);
                return queueWake(Number(id), args);
            }
            throw new Error(`本次调用不提供宿主能力 ${capability}`);
        };
        const response = await plugin.request(
            "http.handle",
            { route: name, method, path_values: { id: String(id), ...values }, query, body },
            caps,
        );
        await flushWakes();
        return response;
    }

    /** 辅助读取 Motive 库里的当前状态 (供测试断言). */
    const withStore = async (fn, workspaceID = workspaceId) => {
        const st = await openStore(plugin.db, workspaceID);
        try {
            return await fn(st);
        } finally {
            await st.close();
        }
    };
    /** 直接在插件的库上执行一条 SQL (测试断言与改时间用), 返回行. */
    const sql = async (text, values = []) => {
        const client = new pg.Client({ connectionString: plugin.db, types });
        await client.connect();
        try {
            return (await client.query(text, values)).rows;
        } finally {
            await client.end();
        }
    };
    const shortIDs = async (workspaceID = workspaceId) =>
        await sql("SELECT kind||seq code,ref FROM short_ids WHERE workspace_id=$1", [workspaceID]);
    const refOf = async (code, workspaceID = workspaceId) => {
        const clean = String(code ?? "")
            .trim()
            .replace(/^[a-z_]+:(?=[a-z]\d+$)/, "");
        return (await shortIDs(workspaceID)).find((row) => row.code === clean)?.ref ?? clean;
    };
    const codeOf = async (ref, workspaceID = workspaceId) =>
        (await shortIDs(workspaceID)).find((row) => row.ref === ref)?.code ?? ref;

    /** 宿主侧 Ocellus 写入之后的投影: 一个桩连同它的信号经 ocellus-batch 交给 Motive (同 internal/hook 的 Motive 投递). */
    const batch = async (wsID, item, signal = null) => {
        const res = await http("ocellus-batch", {
            method: "POST",
            id: wsID,
            body: { items: [item], signals: signal ? [signal] : [] },
        });
        if (res.status !== 200 || res.body.data.rejected.length)
            throw new Error(`ocellus-batch rejected: ${JSON.stringify(res.body)}`);
    };
    /** 记录的 asset_refs 里认得出的主机与资产桩, 作为它拥有的 asset_ref 声明. */
    const stubLinks = async (refs, nodeID, wsID) => {
        const links = [];
        for (const raw of refs ?? []) {
            const source = await refOf(raw, wsID);
            if (/^ocellus:(host|asset):\d+$/.test(source)) links.push({ kind: "asset_ref", source, target: nodeID });
        }
        return links;
    };

    async function callOcellusTool(session, caller, tm, fullName, args = {}) {
        const wsID = session.workspace_id;
        const short = fullName.slice("ocellus__".length);
        if (tm && roleTools.has(session.role) && !roleTools.get(session.role).has(fullName)) {
            throw new Error(`Role ${session.role} does not declare tool ${fullName}`);
        }
        const actor = {
            kind: tm ? "session" : "user",
            id: String(caller),
            session_id: caller,
            team_id: tm?.id ?? 0,
            task_label: tm ? session.label || "" : "",
        };
        if (short === "finding_create" || short === "finding_update") {
            const seq = nextOcellusID++;
            const update = short === "finding_update" && args.finding_id;
            const nodeID = update ? await refOf(args.finding_id, wsID) : `ocellus:finding:${seq}`;
            const title = String(args.title ?? "").trim();
            if (!title) throw new Error("title is required");
            const status = args.status ?? "valid";
            await batch(
                wsID,
                {
                    op: "upsert",
                    node_id: nodeID,
                    node_type: "finding",
                    key: nodeID,
                    summary: title,
                    status,
                    detail_ref: { source: "ocellus", type: "finding", id: seq, tool: "ocellus__finding_get" },
                    payload: {
                        ocellus_id: seq,
                        title,
                        summary: String(args.summary ?? "").trim(),
                        detail: String(args.detail ?? ""),
                        category: String(args.category ?? ""),
                        severity: String(args.severity ?? ""),
                        ...(args.importance != null ? { importance: args.importance } : {}),
                    },
                    links: await stubLinks(args.asset_refs, nodeID, wsID),
                    ...(update ? {} : { origin: { actor, refs: { basis: args.knowledge_refs ?? [], concludes: [] } } }),
                },
                update
                    ? status === "false_positive"
                        ? {
                              key: `ocellus:journal:${seq}`,
                              kind: "finding.refuted",
                              node_id: nodeID,
                              actor,
                              content: "",
                          }
                        : null
                    : { key: `ocellus:journal:${seq}`, kind: "finding.created", node_id: nodeID, actor, content: "" },
            );
            const code = await codeOf(nodeID, wsID);
            return { persisted: true, finding_id: code, node_id: nodeID, ids: { findings: [code] } };
        }
        if (short === "finding_get") {
            const fid = await refOf(args.finding_id ?? args.node_id, wsID);
            const item = await withStore(async (st) => await st.nodeRecord(fid), wsID);
            if (!item || item.node_type !== "finding")
                throw new Error(`finding ${args.finding_id ?? args.node_id} not found`);
            return item;
        }
        if (short === "finding_search") {
            const items = await withStore(async (st) => await st.findings(), wsID);
            return { items, total: items.length, offset: 0, limit: 50, next_offset: null };
        }
        if (short === "resource_create") {
            const seq = nextOcellusID++;
            const nodeID = `ocellus:resource:${seq}`;
            const kind = String(args.kind ?? "other").trim() || "other";
            const title = String(args.title ?? "").trim();
            const summary = String(args.summary ?? "").trim();
            const address = String(args.address ?? "").trim();
            const username = String(args.username ?? "").trim();
            resourceSecrets.set(`${wsID}:${nodeID}`, String(args.password ?? ""));
            await batch(
                wsID,
                {
                    op: "upsert",
                    node_id: nodeID,
                    node_type: "resource",
                    key: nodeID,
                    summary: summary || title || address || username || kind,
                    status: "valid",
                    detail_ref: { source: "ocellus", type: "resource", id: seq, tool: "ocellus__resource_get" },
                    payload: {
                        ocellus_id: seq,
                        kind,
                        title,
                        summary,
                        address,
                        username,
                        source: String(args.source ?? ""),
                        ...(args.extra ? { extra: args.extra } : {}),
                    },
                    links: await stubLinks(args.asset_refs, nodeID, wsID),
                    origin: { actor, refs: { basis: args.log_refs ?? [] } },
                },
                { key: `ocellus:journal:${seq}`, kind: "resource.created", node_id: nodeID, actor, content: "" },
            );
            const code = await codeOf(nodeID, wsID);
            return { persisted: true, resource_id: code, node_id: nodeID, ids: { resources: [code] } };
        }
        if (short === "resource_get") {
            const cid = await refOf(args.resource_id ?? args.node_id ?? args.id, wsID);
            const item = await withStore(async (st) => await st.nodeRecord(cid), wsID);
            if (!item || item.node_type !== "resource")
                throw new Error(`resource ${args.resource_id ?? args.node_id ?? args.id} not found`);
            return { ...item, password: resourceSecrets.get(`${wsID}:${cid}`) ?? "" };
        }
        if (short === "resource_search") {
            const items = await withStore(async (st) => await st.resources(), wsID);
            return { items, total: items.length, offset: 0, limit: 50, next_offset: null };
        }
        if (short === "host_register") {
            const host = String(args.target ?? "")
                .trim()
                .toLowerCase();
            if (!host) throw new Error("target is required");
            const existing = await withStore(async (st) => (await st.hosts()).find((h) => h.host === host), wsID);
            if (existing) return { already_registered: true, node_id: existing.nodeID };
            const seq = nextOcellusID++;
            const nodeID = `ocellus:host:${seq}`;
            await batch(wsID, {
                op: "upsert",
                node_id: nodeID,
                node_type: "host",
                key: nodeID,
                summary: host,
                status: "active",
                detail_ref: { source: "ocellus", type: "host", id: seq, tool: "ocellus__host_get" },
                payload: {
                    host,
                    kind: /^[\d.]+$|:/.test(host) ? "ip" : "domain",
                    source: "registered",
                    asset_count: 0,
                    assets: [],
                },
                origin: { actor },
            });
            return { already_registered: false, node_id: nodeID };
        }
        if (short === "asset_search") {
            const items = await withStore(async (st) => await st.assets(), wsID);
            return { items, total: items.length, offset: 0, limit: 50, next_offset: null };
        }
        if (short === "host_get" || short === "asset_get") {
            const type = short === "host_get" ? "host" : "asset";
            const ref = String(args.host ?? args.asset ?? "");
            const id = await refOf(ref, wsID);
            const item = await withStore(async (st) => await st.nodeRecord(id), wsID);
            if (!item || item.node_type !== type) throw new Error(`${type} ${ref} not found`);
            return item;
        }
        if (short === "path_create") {
            const seq = nextOcellusID++;
            const pid = `path:${seq}`;
            const record = {
                path_id: pid,
                asset_id: await refOf(args.asset_id, wsID),
                path: String(args.path ?? ""),
                description: String(args.description ?? ""),
            };
            ocellusPaths.set(`${wsID}:${pid}`, record);
            return record;
        }
        if (short === "path_get") {
            return ocellusPaths.get(`${wsID}:${args.path_id}`) ?? null;
        }
        if (short === "path_search") {
            const items = [...ocellusPaths.entries()].filter(([k]) => k.startsWith(`${wsID}:`)).map(([, v]) => v);
            return { items, total: items.length, offset: 0, limit: 50, next_offset: null };
        }
        throw new Error(`Unsupported simulated Ocellus tool: ${fullName}`);
    }

    const toolOf =
        (session, { childID = null } = {}) =>
        async (name, args) => {
            const caller = childID ?? session.id;
            if (childID) parents.set(childID, session.id);
            const tm = session.teamID ? switchByID(session.teamID) : null;
            if (String(name).startsWith("ocellus__")) {
                try {
                    const result = await callOcellusTool(session, caller, tm, name, args ?? {});
                    const textOut = typeof result === "string" ? result : JSON.stringify(result);
                    recordCall(caller, name, args, textOut);
                    return result;
                } catch (error) {
                    recordCall(caller, name, args, error.message, "error");
                    throw error;
                }
            }
            const env = {
                session_id: caller,
                workspace_id: session.workspace_id,
                automator: tm ? automatorID : null,
                team_id: tm ? tm.id : null,
                team_template: tm ? tm.template : null,
                label: tm ? session.label : null,
            };
            let output = "";
            let wakesFlag = "";
            try {
                ({ output = "", wake: wakesFlag = "" } = await plugin.request(
                    "tool.call",
                    { name, input: args, env },
                    toolCaps(session, tm),
                ));
            } catch (error) {
                recordCall(caller, `motive__${name}`, args, error.message, "error");
                throw error;
            }
            recordCall(caller, `motive__${name}`, args, output);
            await flushWakes();
            if (wakesFlag) await wake(session.workspace_id, tm?.id ?? null);
            try {
                return JSON.parse(output);
            } catch {
                return output;
            }
        };

    const runOf =
        (session, { childID = null } = {}) =>
        async (tool, input, output, { outcome = "ok" } = {}) => {
            if (childID) parents.set(childID, session.id);
            const record = recordCall(childID ?? session.id, tool, input, output, outcome);
            return { tool_use_id: record.tool_use_id, provider_id: record.provider_id, output: record.output };
        };

    async function age(seconds) {
        const ago = `make_interval(secs => ${Number(seconds)})`;
        await sql(`UPDATE reasoning_batches SET created_at=created_at-${ago},completed_at=completed_at-${ago} WHERE workspace_id=${workspaceId};
            UPDATE planners SET next_retry_at=next_retry_at-${ago} WHERE workspace_id=${workspaceId};
            UPDATE dispatch_retries SET next_retry_at=next_retry_at-${ago} WHERE workspace_id=${workspaceId}`);
    }

    const promptChars = new Map(
        manifest.agent.roles.map((role) => {
            const own = new Set(role.tools.map((name) => name.replace(/^motive__/, "")));
            const tools = manifest.agent.tools.filter((item) => own.has(item.name));
            return [`motive:${role.name}`, role.prompt.length + JSON.stringify(tools).length];
        }),
    );
    const metered =
        (s, fn) =>
        async (name, args, ...rest) => {
            s.lastInput = (promptChars.get(s.role) ?? 0) + s.context;
            s.load += s.lastInput;
            s.calls += 1;
            const output = await fn(name, args, ...rest);
            s.context +=
                JSON.stringify(args ?? {}).length +
                (typeof output === "string" ? output : JSON.stringify(output)).length;
            return output;
        };

    async function readCursors(session, input) {
        const read = [];
        for (const cursor of eventsIn(input).filter((event) => event.event === "planner.events")) {
            let after = cursor.last_read;
            while (after < cursor.head) {
                const page = await toolOf(session)("event_list", { after, limit: 100 });
                read.push(...page.events);
                if (page.next_after === null) break;
                after = page.next_after;
            }
        }
        const fresh = [...new Map(read.map((event) => [event.seq, event])).values()];
        return fresh.length ? `${input}\n\n# Events read\n\n${eventsBlock(fresh)}` : input;
    }

    async function step() {
        const live = [...sessions.values()].filter((x) => x.phase === "running" && !x.deleted && x.teamID);
        const s = live.find((x) => x.label === "planner") ?? live[0];
        if (!s) return false;
        const input = await readCursors(s, s.inbox.splice(0).join("\n\n"));
        s.history = [s.history, input].filter(Boolean).join("\n\n");
        s.rounds += 1;
        s.context += input.length;
        const roleShort = s.role.replace(/^motive:/, "");
        const agent = agents[roleShort] ?? agents[roleShort.replace(/^cp-/, "")];
        if (!agent) throw new Error(`测试没有为 ${s.role} 提供 agent`);
        const outcome = await agent({
            session: s,
            input,
            history: s.history,
            tool: metered(s, toolOf(s)),
            run: metered(s, runOf(s)),
        });
        s.lastInput = (promptChars.get(s.role) ?? 0) + s.context;
        s.load += s.lastInput;
        s.calls += 1;
        if (secondsPerRound) await age(secondsPerRound);
        const failed = outcome === "fail";
        if (outcome === "background")
            s.shells.push({
                id: s.shells.length + 1,
                status: "running",
                description: "后台命令",
                command: "sleep 600",
            });
        s.endReason = failed ? "error" : "natural";
        if (s.inbox.length) startRound(s);
        else {
            s.phase = "none";
            s.status = s.shells.length ? "idle" : "stopped";
        }
        await hook(
            failed ? "StopFailure" : "Stop",
            s,
            failed
                ? { error: "unknown", error_details: "上游 API 超时" }
                : {
                      stop_hook_active: false,
                      background_tasks: s.shells.map((shell) => ({ ...shell, id: `b${shell.id}`, type: "shell" })),
                  },
        );
        return true;
    }

    /** 建一个非团队的普通用户会话 (供测试 notify_session 回传). */
    function addUserSession(wsID = workspaceId) {
        const s = {
            id: nextSession++,
            teamID: 0,
            switchID: 0,
            workspace_id: wsID,
            label: "",
            role: "default",
            title: "User chat",
            pinned: false,
            attention: "",
            status: "stopped",
            phase: "none",
            round: 0,
            endReason: "",
            stopReason: "",
            shells: [],
            rounds: 0,
            inbox: [],
            history: "",
            deleted: false,
            context: 0,
            lastInput: 0,
            load: 0,
            calls: 0,
            retryPlan: null,
        };
        sessions.set(s.id, s);
        return s;
    }

    const unwrap = (res) => (res.status === 200 ? res.body.data : { status: res.status, message: res.body?.message });

    const user = {
        createGoal: async (fields, wsID = workspaceId) =>
            unwrap(
                await http("goal-create", {
                    method: "POST",
                    id: wsID,
                    body: { team_id: switchOf(wsID).id, ...fields },
                }),
            ),
        createTask: async (fields, wsID = workspaceId, by = { kind: "user" }) =>
            unwrap(
                await http("task-create", {
                    method: "POST",
                    id: wsID,
                    body: { team_id: switchOf(wsID).id, source_kind: by.kind ?? "user", ...fields },
                }),
            ),
        patchGoal: async (goalID, patch, wsID = workspaceId) =>
            unwrap(
                await http("goal-update", {
                    method: "PUT",
                    id: wsID,
                    path: { goal_id: String(goalID) },
                    body: patch,
                }),
            ),
        pauseTask: async (taskID, wsID = workspaceId) =>
            unwrap(
                await http("task-pause", {
                    method: "POST",
                    id: wsID,
                    path: { task_id: String(taskID) },
                    body: {},
                }),
            ),
        continueTask: async (taskID, reason = "", wsID = workspaceId) =>
            unwrap(
                await http("task-continue", {
                    method: "POST",
                    id: wsID,
                    path: { task_id: String(taskID) },
                    body: { reason },
                }),
            ),
        retryTask: async (taskID, reason = "", wsID = workspaceId) =>
            unwrap(
                await http("task-retry", {
                    method: "POST",
                    id: wsID,
                    path: { task_id: String(taskID) },
                    body: { reason },
                }),
            ),
        cancelTask: async (taskID, reason = "", wsID = workspaceId) =>
            unwrap(
                await http("task-cancel", {
                    method: "POST",
                    id: wsID,
                    path: { task_id: String(taskID) },
                    body: { reason },
                }),
            ),
    };

    if (enabled) switchOf(workspaceId);

    return {
        manifest,
        automator,
        sessions,
        artifacts,
        wakes,
        notifications,
        errors,
        invocations,
        invokeCapabilities,
        user,
        dataDir: plugin.dataDir,
        db: plugin.db,
        async setTeam(template, workspaceID = workspaceId) {
            const { templates } = await plugin.request("team.templates", { automator: automator.id });
            if (!templates.some((item) => item.id === template)) throw new Error(`No team template named ${template}`);
            const sw = switchOf(workspaceID);
            sw.template = template;
            return sw;
        },
        addTeam,
        addUserSession,
        teams,
        switchOf,
        refOf,
        codeOf,
        /** 读取 Motive 派发记录 (按 label 或 taskID/code). */
        task: async (labelOrID, wsID = workspaceId) =>
            await withStore(async (st) => {
                const byLabelID = await st.dispatchOfLabel(String(labelOrID));
                if (byLabelID) return await st.dispatchView(byLabelID);
                const resolved = (await st.refOf(String(labelOrID))) ?? String(labelOrID);
                return await st.latestTaskDispatch(resolved);
            }, wsID),
        tasksOf: async (taskID, wsID = workspaceId) =>
            await withStore(
                async (st) => await st.taskDispatches((await st.refOf(String(taskID))) ?? String(taskID)),
                wsID,
            ),
        tasks: async (wsID = workspaceId) =>
            await withStore(
                async (st) =>
                    await Array.fromAsync(await st.dispatches(), async (d) => ({
                        title: (await st.taskByID(d.taskID))?.subject ?? "",
                        basis: (await st.taskBasisKnowledgeIDs(d.taskID)).map((id) => `motive/knowledge:${id}`),
                        ...(await st.dispatchView(d.nodeID)),
                    })),
                wsID,
            ),
        goal: async (id, wsID = workspaceId) =>
            await withStore(async (st) => await st.goalRecord((await st.refOf(String(id))) ?? String(id)), wsID),
        goals: async (wsID = workspaceId) =>
            await withStore(
                async (st) => await Array.fromAsync(await st.goals(), async (g) => await st.goalRecord(g.nodeID)),
                wsID,
            ),
        advance(ms) {
            offset += ms;
        },
        async run(limit = 30) {
            for (let i = 0; i < limit; i++) {
                for (let n = 0; n < 60 && (await step()); n++);
                const mark = invocations.length;
                await timer();
                const acted = invocations.slice(mark).some((call) => call.actions.length);
                if (!acted && ![...sessions.values()].some((x) => x.status === "running" && !x.deleted && x.teamID))
                    return;
            }
            throw new Error("推进一直没停下");
        },
        session: (label) => [...sessions.values()].find((s) => s.label === label || s.label.startsWith(label)),
        toolOf,
        runOf,
        calls,
        chatTool: (workspaceID = workspaceId) =>
            toolOf({ id: 9000 + workspaceID, workspace_id: workspaceID, switchID: null, label: null }),
        step,
        age,
        async settle(limit = 60) {
            for (let i = 0; i < limit; i++) if (!(await step())) return;
            throw new Error("会话一直没停下");
        },
        hook,
        domain,
        timer,
        watchdog: timer,
        wake,
        failNextActions(n = 1) {
            transientFailures = n;
        },
        redeliver: async () =>
            lastDelivery &&
            (await route(lastDelivery.sw, lastDelivery.match, lastDelivery.event, lastDelivery.options)),
        restart() {
            for (const s of sessions.values()) if (!s.deleted && s.phase !== "queued") halt(s, "restart");
        },
        /** 用户在控制台给团队会话发话: 送达输入并同事务发出 session.input 领域事件 (同真实宿主). */
        async userSay(session, text) {
            deliver(session, text);
            if (session.teamID) {
                await domain("session.input", {
                    workspace_id: session.workspace_id,
                    team_id: session.teamID,
                    session_id: session.id,
                    label: session.label,
                });
            }
        },
        /** 用户在控制台停止团队会话: 先发出 session.interrupted (早于 Stop), 再停下并投递 Stop (同真实宿主). */
        async userStop(session, reason = "stop") {
            if (session.teamID) {
                await domain("session.interrupted", {
                    workspace_id: session.workspace_id,
                    team_id: session.teamID,
                    session_id: session.id,
                    label: session.label,
                });
            }
            if (halt(session, reason)) await hook("Stop", session, { stop_hook_active: false });
        },
        queue(session) {
            if (session.phase !== "running") return;
            session.phase = "queued";
            session.round -= 1;
            session.stopReason = session.stopBefore;
        },
        deleteSession(session) {
            session.deleted = true;
            session.inbox = [];
        },
        load(role = "motive:cp-planner") {
            const list = [...sessions.values()].filter((s) => s.role === role);
            const sum = (key) => list.reduce((total, s) => total + s[key], 0);
            return { chars: sum("load"), calls: sum("calls"), rounds: sum("round"), sessions: list.length };
        },
        async expireRetries(workspaceID = workspaceId) {
            await sql(
                `UPDATE dispatch_retries SET next_retry_at=NULL WHERE workspace_id=${workspaceID};
                 UPDATE planners SET next_retry_at=NULL WHERE workspace_id=${workspaceID}`,
            );
        },
        async events(after = 0, limit = 100) {
            const { output } = await plugin.request("tool.call", {
                name: "event_list",
                input: { after, limit },
                env: { session_id: 0, workspace_id: workspaceId },
            });
            return JSON.parse(output);
        },
        http,
    };
}
