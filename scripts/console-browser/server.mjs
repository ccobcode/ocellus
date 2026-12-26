// The mock back end: serves the console build (deploy/web) and answers the API from the fixtures; it records the
// writes, the rejected requests and the option searches the checks look at.
import { existsSync } from "node:fs";
import { readFile } from "node:fs/promises";
import http from "node:http";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { api } from "./fixtures/api.mjs";
import {
    browserFrame,
    browserReads,
    browserSession,
    browserSessions,
    fixture,
    notificationChannels,
    optionSearches,
    organization,
    overviewRead,
    recon,
    reconForm,
    reconRead,
} from "./fixtures/ocellus.mjs";
import {
    EXPKIT_SNAPSHOT_SHA,
    expkitCatalog,
    expkitIntakes,
    expkitSnapshot,
    expkitSources,
    fingerprintIntakes,
    fingerprintRows,
    fingerprintSnapshot,
} from "./fixtures/rules.mjs";
import {
    failedTeamSession,
    history,
    historyMessages,
    historyPage,
    historySession,
    iso,
    liveFrames,
    motiveTeam,
    opsTeam,
    page,
    runtimeSettings,
    faultProviders,
    session,
    motiveConfig,
    workspaceEnv,
    workspaceEnvironment,
} from "./fixtures/runtime.mjs";

const dist = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "deploy", "web");
/** Motive 的前端产物（make test-browser 先构建它）：只在查它的 Graph 时交给控制台，别的检查拿到的是空 bundle。 */
const motiveDist = path.join(
    path.dirname(fileURLToPath(import.meta.url)),
    "..",
    "..",
    "plugins",
    "motive",
    "web",
    "dist",
);
if (!existsSync(path.join(dist, "index.html"))) throw Error(`no console build at ${dist}: run pnpm -C apps/web build`);
// The first install answers that the draft changed since review (the console reads the snapshot again), the next one installs
let expkitInstalls = 0;
const types = { ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json" };
// Writes the console sent (method, path, JSON body), for checks that count calls
export const writes = [];
// GET requests the fixture turned away for a parameter the server rejects (the usage report's bucket)
export const rejected = [];
export const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, "http://localhost");
    if (req.method !== "GET" && url.pathname.startsWith("/api/")) {
        let body = "";
        for await (const chunk of req) body += chunk;
        writes.push({
            method: req.method,
            path: url.pathname,
            ...(url.search && { search: url.search }),
            body: body ? JSON.parse(body) : null,
        });
        // What an organization's settings page saves is kept, as the server does: later reads carry it
        const kept = {
            "/api/v1/organizations/101": organization,
            "/api/v1/editor/workspaces/101/env": workspaceEnv,
            "/api/v1/editor/workspaces/101/environment": workspaceEnvironment.environment,
            "/api/v1/plugins/motive/workspaces/101/config": motiveConfig,
        }[url.pathname];
        if (req.method === "PUT" && kept) {
            // Texts of an organization are stored without the blanks around them
            const trimmed = kept === organization ? (_, v) => (typeof v === "string" ? v.trim() : v) : undefined;
            Object.assign(kept, JSON.parse(body, trimmed));
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: kept }));
            return;
        }
        // An organization's description draft takes a moment, as a model call does; each draft is numbered, the organization stays as it was
        if (req.method === "POST" && url.pathname === "/api/v1/organizations/101/describe") {
            await sleep(300);
            const n = writes.filter((w) => w.path === url.pathname).length;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: { description: `Workspace A runs a storefront (draft ${n})` } }));
            return;
        }
        // A team's role presets replace the stored ones, as the server does: later reads of the teams carry them
        const teamPatch =
            req.method === "PATCH" && url.pathname.match(/^\/api\/v1\/agent\/workspaces\/101\/teams\/(\d+)$/);
        if (teamPatch) {
            const team = [opsTeam, motiveTeam].find((tm) => tm.id === Number(teamPatch[1]));
            team.role_overrides = JSON.parse(body).role_overrides;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: team }));
            return;
        }
        // Recovering a failing model clears its fault, as the server does: later reads of the providers no longer mark it
        const recover = req.method === "POST" && url.pathname.match(/^\/api\/v1\/agent\/providers\/(\d+)\/recover$/);
        if (recover) {
            const p = faultProviders.find((fp) => fp.id === Number(recover[1]));
            if (p?.faults) delete p.faults[JSON.parse(body).model];
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: null }));
            return;
        }
        // The model priority replaces the stored one, as the server does: later reads of the runtime settings carry it
        if (req.method === "PATCH" && url.pathname === "/api/v1/agent/settings" && JSON.parse(body).model?.priority) {
            runtimeSettings.model = { ...runtimeSettings.model, priority: JSON.parse(body).model.priority };
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: { settings: runtimeSettings, defaults: runtimeSettings } }));
            return;
        }
        // The recon: starting it (POST /agent/forms), registering the reviewed hosts (POST /hosts), archiving its session
        if (req.method === "POST" && url.pathname === "/api/v1/agent/forms") {
            recon.form = reconForm("running");
            recon.shown = 0;
            res.statusCode = 201;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 201, data: reconRead() }));
            return;
        }
        // Notification channels are kept without their credential, as the server keeps them; a test goes nowhere, and a
        // chat the bot is not in is refused by the service
        const channelWrite = url.pathname.match(/^\/api\/v1\/notification-channels(?:\/(\d+|test))?$/);
        if (channelWrite) {
            const { secret: _, ...input } = body ? JSON.parse(body) : {};
            const at = notificationChannels.findIndex((c) => c.id === Number(channelWrite[1]));
            const refused = channelWrite[1] === "test" && input.settings.chat_id === "-100404";
            let data = { status: "sent" };
            if (req.method === "DELETE") notificationChannels.splice(at, 1);
            else if (channelWrite[1] !== "test") {
                data =
                    at < 0
                        ? { id: 90 + notificationChannels.length, last_sent_at: null, created_at: iso }
                        : notificationChannels[at];
                Object.assign(data, input, { last_error: "" });
                if (at < 0) notificationChannels.push(data);
            }
            res.statusCode = refused ? 422 : 200;
            res.setHeader("Content-Type", "application/json");
            res.end(
                JSON.stringify(
                    refused
                        ? {
                              code: 422,
                              key: "notification.sendFailed",
                              args: { reason: "Bad Request: chat not found" },
                              message: "send failed: Bad Request: chat not found",
                          }
                        : { code: 200, data },
                ),
            );
            return;
        }
        if (req.method === "POST" && url.pathname === "/api/v1/bridges/1/test") {
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: { ok: true, exit_kind: "proxy", latency_ms: 42 } }));
            return;
        }
        if (req.method === "POST" && url.pathname === "/api/v1/hosts") {
            const { items } = JSON.parse(body);
            res.setHeader("Content-Type", "application/json");
            res.end(
                JSON.stringify({
                    code: 200,
                    data: { items: items.map((it) => ({ target: it.target, already_registered: false })) },
                }),
            );
            return;
        }
        // Marking a session internal changes it, as the server does: later reads carry the mark
        if (
            req.method === "PATCH" &&
            url.pathname === "/api/v1/agent/sessions/1011" &&
            "internal" in JSON.parse(body)
        ) {
            session.internal = JSON.parse(body).internal;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: session }));
            return;
        }
        if (req.method === "PATCH" && url.pathname === "/api/v1/agent/sessions/1201") {
            if (JSON.parse(body).archived) recon.form = null;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: { ...session, id: 1201, role: "ocellus:recon" } }));
            return;
        }
        if (req.method === "POST" && url.pathname === "/api/v1/agent/sessions/1096/retry") {
            delete failedTeamSession.error;
            delete failedTeamSession.error_model;
            delete failedTeamSession.errored_at;
            failedTeamSession.attention = "";
            failedTeamSession.status = "running";
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: failedTeamSession }));
            return;
        }
        // Expkit intake approval, validation, and installation
        // Every takeover step answers with the session's frame
        if (req.method === "POST" && url.pathname === "/api/v1/browser-sessions/41/input") {
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: browserFrame }));
            return;
        }
        // The takeover lease, hibernation and closing answer with the session in its new state
        const browserWrite = url.pathname.match(/^\/api\/v1\/browser-sessions\/(\d+)\/(lease|hibernate|close)$/);
        if (browserWrite) {
            const sess = browserSessions.find((b) => b.id === Number(browserWrite[1])) ?? browserSession;
            if (browserWrite[2] === "lease" && req.method === "POST")
                Object.assign(sess, { controller: "operator", lease_holder: "tester", lease_expires_at: iso });
            if (browserWrite[2] === "lease" && req.method === "DELETE") {
                Object.assign(sess, { controller: "session" });
                delete sess.lease_holder;
                delete sess.lease_expires_at;
            }
            const next =
                browserWrite[2] === "lease"
                    ? sess
                    : { ...sess, status: browserWrite[2] === "hibernate" ? "hibernated" : "closed" };
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: next }));
            return;
        }
        if (req.method === "POST" && url.pathname === "/api/v1/expkit/intakes/801/approve") {
            expkitIntakes[0].status = "authoring";
            expkitIntakes[0].form_session_id = 1301;
            expkitIntakes[0].updated_at = new Date(Date.now() + 1000).toISOString();
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: { ...expkitIntakes[0] } }));
            return;
        }
        if (req.method === "POST" && url.pathname === "/api/v1/expkit/intakes/801/install") {
            const input = JSON.parse(body);
            if (expkitInstalls++ === 0 || input.sha256 !== EXPKIT_SNAPSHOT_SHA) {
                res.statusCode = 409;
                res.setHeader("Content-Type", "application/json");
                res.end(
                    JSON.stringify({
                        code: 409,
                        key: "intake.snapshotChanged",
                        message:
                            "expkit intake 801 has no submitted draft with this sha256: review the current snapshot",
                    }),
                );
                return;
            }
            const draft = expkitSnapshot().draft;
            const installed = {
                ...expkitCatalog.items[0],
                id: draft.id,
                name: "Learned Rule",
                builtin: false,
            };
            expkitCatalog.items = [...expkitCatalog.items.filter((it) => it.id !== installed.id), installed];
            expkitCatalog.total = expkitCatalog.items.length;
            expkitSources.set(installed.id, {
                id: installed.id,
                builtin: false,
                image: "ocellus-sandbox:latest",
                profile_yaml: draft.profile_yaml,
                files: draft.files ?? [],
            });
            expkitIntakes[0].status = "installed";
            expkitIntakes[0].expkit_rule_id = installed.id;
            expkitIntakes[0].installed_sha256 = "abcdef0123456789abcdef0123456789";
            expkitIntakes[0].updated_at = new Date(Date.now() + 2000).toISOString();
            res.statusCode = 201;
            res.setHeader("Content-Type", "application/json");
            res.end(
                JSON.stringify({
                    code: 201,
                    data: {
                        detail: {
                            ...installed,
                            entrypoint: ["python3", "/rule/main.py"],
                            target: {
                                type: "url",
                                description: "Target web application URL",
                                schemes: ["http", "https"],
                            },
                            ports: [],
                        },
                        content_sha256: "abcdef0123456789abcdef0123456789",
                        overrode: Boolean(input.allow_override),
                        intake: { ...expkitIntakes[0] },
                    },
                }),
            );
            return;
        }
        // Fingerprint intake approval, validation, and installation
        if (req.method === "POST" && url.pathname === "/api/v1/fingerprints/intakes/901/approve") {
            fingerprintIntakes[0].status = "authoring";
            fingerprintIntakes[0].form_session_id = 1302;
            fingerprintIntakes[0].updated_at = new Date(Date.now() + 1000).toISOString();
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 200, data: { ...fingerprintIntakes[0] } }));
            return;
        }
        if (req.method === "POST" && url.pathname === "/api/v1/fingerprints/intakes/901/install") {
            const input = JSON.parse(body);
            // The reviewed snapshot is installed over the same-name rule (the operator allowed it)
            const { validation } = fingerprintSnapshot();
            const installed = {
                ...validation.normalized,
                id: validation.existing?.id ?? 302,
                created_at: iso,
                updated_at: iso,
            };
            if (validation.existing) Object.assign(validation.existing, installed);
            else fingerprintRows.push(installed);
            fingerprintIntakes[0].status = "installed";
            fingerprintIntakes[0].name = installed.name;
            fingerprintIntakes[0].fingerprint_key = installed.key;
            fingerprintIntakes[0].installed_fingerprint_id = installed.id;
            fingerprintIntakes[0].updated_at = new Date(Date.now() + 2000).toISOString();
            res.statusCode = 201;
            res.setHeader("Content-Type", "application/json");
            res.end(
                JSON.stringify({
                    code: 201,
                    data: {
                        fingerprint: installed,
                        overrode: Boolean(input.allow_override),
                        intake: { ...fingerprintIntakes[0] },
                    },
                }),
            );
            return;
        }
    }
    if (url.pathname.endsWith("/stream")) {
        res.writeHead(200, { "Content-Type": "text/event-stream" });
        res.write(": connected\n\n");
        // A takeover's live view: the session's frame, then the stream stays open
        if (url.pathname === "/api/v1/browser-sessions/41/screen/stream") {
            browserReads.streams++;
            res.write(`data: ${JSON.stringify({ kind: "frame", frame: browserFrame })}\n\n`);
        }
        if (url.pathname.endsWith("/sessions/1201/stream")) {
            recon.streams.add(res);
            res.on("close", () => recon.streams.delete(res));
        }
        if (url.pathname.endsWith("/sessions/1016/stream"))
            for (const frame of liveFrames) res.write(`data: ${JSON.stringify(frame)}\n\n`);
        if (url.pathname.endsWith("/sessions/1017/stream")) {
            const after = Number(url.searchParams.get("after"));
            history.opened.push(after);
            history.streams.add(res);
            res.on("close", () => history.streams.delete(res));
            for (const message of historyMessages.filter((msg) => msg.seq > after))
                res.write(`data: ${JSON.stringify({ kind: "message", session_id: 1017, message })}\n\n`);
            res.write(`data: ${JSON.stringify({ kind: "session", session_id: 1017, session: historySession })}\n\n`);
        }
        return;
    }
    if (url.pathname.endsWith("/sessions/1017/messages")) {
        history.asked.push(url.search);
        await sleep(history.delay);
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({ code: 200, data: page(historyPage(url.searchParams)), message: "" }));
        return;
    }
    // A session row on its way: the checks hold GET /sessions/1015 and /sessions/1017 back
    if (/\/sessions\/101[57]$/.test(url.pathname)) await sleep(history.sessionDelay);
    while (fixture.hold && overviewRead(url.pathname, url.searchParams)) await sleep(50);
    if (url.pathname.startsWith("/api/v1/plugins/motive/assets/")) {
        const css = url.pathname.endsWith(".css");
        res.setHeader("Content-Type", css ? "text/css" : "text/javascript");
        if (fixture.realMotive) res.end(await readFile(path.join(motiveDist, css ? "index.css" : "index.js")));
        else res.end(css ? "" : "export default {};");
        return;
    }
    if (url.pathname.startsWith("/api/")) {
        const bucket = url.searchParams.get("bucket");
        if (url.pathname === "/api/v1/agent/usage" && bucket !== null && bucket !== "hour") {
            rejected.push(url.pathname + url.search);
            res.statusCode = 400;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 400, message: `invalid bucket: "${bucket}"` }));
            return;
        }
        if (url.searchParams.has("q") && url.searchParams.has("limit"))
            optionSearches.push({
                path: url.pathname,
                q: url.searchParams.get("q"),
                limit: Number(url.searchParams.get("limit")),
            });
        if (fixture.failing.includes(url.pathname)) {
            res.statusCode = 500;
            res.setHeader("Content-Type", "application/json");
            res.end(JSON.stringify({ code: 500, message: "the database is down" }));
            return;
        }
        const data = api(url.pathname, url.searchParams);
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({ code: 200, data, message: "", total: Array.isArray(data) ? data.length : 0 }));
        return;
    }
    // Static assets, and index.html for every route (the console is a single-page app)
    const file = path.join(dist, path.normalize(url.pathname));
    const asset =
        file.startsWith(dist) && path.extname(file) && existsSync(file) ? file : path.join(dist, "index.html");
    res.setHeader("Content-Type", types[path.extname(asset)] ?? "text/html");
    res.end(await readFile(asset));
});
server.on("upgrade", (_req, socket) => socket.destroy()); // terminals open and fail to connect; their tabs stay
await new Promise((r) => server.listen(0, "127.0.0.1", r));
export const origin = `http://127.0.0.1:${server.address().port}`;
