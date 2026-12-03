// Per-organization browser service on container loopback; host dials via docker exec (ocellus-workspace dial) with Bearer BROWSER_TOKEN.
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import { createRequire } from "node:module";
import path from "node:path";
import util from "node:util";

import { createEgressGuard, parseGatewayIPs, startEgressProxy } from "./egress.mjs";
import { httpErr } from "./http-error.mjs";
import { DEFAULT_VIEWPORT, buildContextOptions, clampInt, mergeContextOptions, truncateUTF8 } from "./options.mjs";
import { KeyedQueue, Semaphore } from "./queue.mjs";

const require = createRequire(import.meta.url);
const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;

function loadPlaywright() {
    const candidates = [
        "playwright-core",
        "playwright",
        "/usr/local/lib/node_modules/@playwright/cli/node_modules/playwright-core",
        "/usr/local/lib/node_modules/@playwright/cli/node_modules/playwright",
    ];
    for (const id of candidates) {
        try {
            return require(id);
        } catch {
            // Try next candidate.
        }
    }
    throw new Error("playwright-core not found in module search paths");
}

const { chromium } = loadPlaywright();

const LISTEN_ADDR = process.env.BROWSER_LISTEN_ADDR || "127.0.0.1:8080";
const BRIDGE_ADDR = (process.env.BROWSER_BRIDGE_ADDR || "").trim();
const AUTH_TOKEN = (process.env.BROWSER_TOKEN || "").trim();
// Strip token from env before launching Chromium or eval scripts.
delete process.env.BROWSER_TOKEN;
const MAX_CONCURRENCY = Math.max(1, Number(process.env.BROWSER_MAX_CONCURRENCY || 4));
const MAX_SESSIONS = Math.max(1, Number(process.env.BROWSER_MAX_SESSIONS || 16));
const DEFAULT_TTL_SEC = Math.max(30, Number(process.env.BROWSER_DEFAULT_TTL_SEC || 300));
const ROTATE_AFTER_SEC = Math.max(60, Number(process.env.BROWSER_ROTATE_AFTER_SEC || 3600));
const MAX_RSS_MB = Math.max(256, Number(process.env.BROWSER_MAX_RSS_MB || 2800));
const ALLOW_LOOPBACK = process.env.BROWSER_ALLOW_LOOPBACK === "1";
const MAX_REQ_BYTES = 16 * 1024 * 1024;
const MAX_SAVE_BYTES = 10 * 1024 * 1024;
const MAX_LOG_ITEMS = 200;
// Host owns session expiry; this grace period bounds the container's fallback idle reaper.
const FALLBACK_IDLE_GRACE_SEC = 600;

if (!AUTH_TOKEN) {
    console.error("fatal: BROWSER_TOKEN is required");
    process.exit(1);
}

const STARTED_AT = Date.now();

function readRouteTable() {
    try {
        return fs.readFileSync("/proc/net/route", "utf8");
    } catch {
        return "";
    }
}

function parseHostPort(raw, defaultPort) {
    const idx = raw.lastIndexOf(":");
    if (idx < 0) return { host: raw, port: defaultPort };
    return {
        host: raw.slice(0, idx).replace(/^\[|\]$/g, ""),
        port: Number(raw.slice(idx + 1)) || defaultPort,
    };
}

const controlPort = parseHostPort(LISTEN_ADDR, 8080).port;
const bridgeUpstream = BRIDGE_ADDR
    ? (() => {
          const parsed = parseHostPort(BRIDGE_ADDR, 1080);
          return { host: parsed.host, port: parsed.port, blockedLoopbackPorts: [controlPort, parsed.port] };
      })()
    : null;

const { assertSafeURL: localAssertSafeURL, resolveSafeAddress } = createEgressGuard({
    allowLoopback: ALLOW_LOOPBACK,
    gatewayIPs: parseGatewayIPs(readRouteTable()),
});
async function assertSafeURL(rawURL) {
    if (!bridgeUpstream) {
        return localAssertSafeURL(rawURL);
    }
    let parsed;
    try {
        parsed = new URL(rawURL);
    } catch {
        throw httpErr(400, "invalid URL");
    }
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
        throw httpErr(400, `unsupported URL scheme ${parsed.protocol}`);
    }
    return parsed;
}
const EGRESS_PROXY = `http://127.0.0.1:${(await startEgressProxy(resolveSafeAddress, { upstreamProxy: bridgeUpstream })).port}`;

const sem = new Semaphore(MAX_CONCURRENCY);
const sessionQueue = new KeyedQueue();

async function limited(fn) {
    await sem.acquire();
    try {
        return await fn();
    } finally {
        sem.release();
    }
}

// Serializes per-session operations and acquires a concurrency slot only when dequeued.
function serial(sessionID, fn) {
    return sessionQueue.run(sessionID, () => limited(fn));
}

let browser = null;
let browserLaunching = null;
let browserStartedAt = 0;
const sessions = new Map();
let openingContexts = 0; // contexts being created, counted against MAX_SESSIONS

async function ensureBrowser() {
    if (browser && browser.isConnected()) {
        return browser;
    }
    if (browserLaunching) {
        return browserLaunching;
    }
    browserLaunching = (async () => {
        const inst = await chromium.launch({
            headless: true,
            // WebRTC may not send UDP around the egress proxy.
            args: ["--no-sandbox", "--disable-gpu", "--force-webrtc-ip-handling-policy=disable_non_proxied_udp"],
            proxy: { server: EGRESS_PROXY },
        });
        inst.on("disconnected", () => {
            if (browser === inst) {
                browser = null;
                browserStartedAt = 0;
                for (const s of sessions.values()) {
                    clearTimeout(s.timer);
                }
                sessions.clear();
            }
        });
        browser = inst;
        browserStartedAt = Date.now();
        return inst;
    })();
    try {
        return await browserLaunching;
    } finally {
        browserLaunching = null;
    }
}

function getRSSMB() {
    let totalKB = Math.round(process.memoryUsage().rss / 1024);
    try {
        if (browser && browser.process && typeof browser.process === "function") {
            const proc = browser.process();
            if (proc && proc.pid) {
                const status = fs.readFileSync(`/proc/${proc.pid}/status`, "utf8");
                const m = status.match(/^VmRSS:\s+(\d+)\s+kB/m);
                if (m) totalKB += Number(m[1]);
            }
        }
    } catch {
        // Ignore if /proc unavailable.
    }
    return Math.round(totalKB / 1024);
}

setInterval(async () => {
    if (!browser || !browser.isConnected()) return;
    if (sessions.size > 0 || sem.active > 0) return;
    const ageSec = (Date.now() - browserStartedAt) / 1000;
    const rssMB = getRSSMB();
    if (ageSec >= ROTATE_AFTER_SEC || rssMB >= MAX_RSS_MB) {
        const old = browser;
        browser = null;
        browserStartedAt = 0;
        try {
            await old.close();
        } catch {
            // Ignore close errors.
        }
    }
}, 30_000).unref();

function resetTTL(entry) {
    if (entry.timer) clearTimeout(entry.timer);
    entry.lastActiveAt = Date.now();
    entry.timer = setTimeout(
        () => {
            serial(entry.id, () => closeSession(entry.id, false)).catch(() => {});
        },
        (entry.ttlSec + FALLBACK_IDLE_GRACE_SEC) * 1000,
    );
    entry.timer.unref();
}

function digestState(state) {
    return crypto.createHash("sha256").update(JSON.stringify(state)).digest("hex");
}

function markSaved(entry, state) {
    entry.savedDigest = digestState(state);
    entry.stateDirty = false;
    entry.maybeDirty = false;
}

// Re-hashes storageState only when maybeDirty is set (after an operation or Set-Cookie).
async function settleDirty(entry) {
    if (entry.maybeDirty) {
        entry.maybeDirty = false;
        try {
            entry.stateDirty = digestState(await entry.context.storageState()) !== entry.savedDigest;
        } catch {
            entry.stateDirty = true;
        }
    }
    return entry.stateDirty;
}

function pushBounded(arr, item) {
    arr.push(item);
    if (arr.length > MAX_LOG_ITEMS) {
        arr.splice(0, arr.length - MAX_LOG_ITEMS);
    }
}

function attachPage(entry, page) {
    for (const [id, p] of entry.tabs.entries()) {
        if (p === page) return id;
    }
    const tabID = `t${entry.nextTabSeq++}`;
    entry.tabs.set(tabID, page);
    entry.activeTabID = tabID;

    page.on("close", () => {
        entry.tabs.delete(tabID);
        if (entry.activeTabID === tabID) {
            const rest = [...entry.tabs.keys()];
            entry.activeTabID = rest[rest.length - 1] || "";
        }
    });

    page.on("console", (msg) => {
        pushBounded(entry.consoleLogs, {
            tab_id: tabID,
            type: msg.type(),
            text: truncateUTF8(msg.text(), 2048).text,
            timestamp: new Date().toISOString(),
        });
    });

    page.on("pageerror", (err) => {
        pushBounded(entry.consoleLogs, {
            tab_id: tabID,
            type: "pageerror",
            text: truncateUTF8(String(err && err.message ? err.message : err), 2048).text,
            timestamp: new Date().toISOString(),
        });
    });

    page.on("response", (res) => {
        const req = res.request();
        const headers = res.headers();
        if (headers["set-cookie"]) {
            entry.maybeDirty = true;
        }
        pushBounded(entry.networkLogs, {
            tab_id: tabID,
            method: req.method(),
            url: req.url(),
            status: res.status(),
            resource_type: req.resourceType(),
            content_type: headers["content-type"] || "",
            timestamp: new Date().toISOString(),
        });
    });

    return tabID;
}

async function getActivePage(entry, tabID) {
    if (tabID) {
        const p = entry.tabs.get(tabID);
        if (!p || p.isClosed()) {
            throw httpErr(404, `tab ${tabID} not found`);
        }
        entry.activeTabID = tabID;
        return { tabID, page: p };
    }
    if (entry.activeTabID) {
        const p = entry.tabs.get(entry.activeTabID);
        if (p && !p.isClosed()) {
            return { tabID: entry.activeTabID, page: p };
        }
    }
    const page = await entry.context.newPage();
    const id = attachPage(entry, page);
    return { tabID: id, page };
}

async function listCookiesMeta(context) {
    const cookies = await context.cookies();
    const names = [];
    const seen = new Set();
    for (const c of cookies) {
        if (!seen.has(c.name)) {
            seen.add(c.name);
            names.push(c.name);
        }
    }
    return names;
}

function listTabsMeta(entry) {
    const out = [];
    for (const [id, page] of entry.tabs.entries()) {
        if (page.isClosed()) continue;
        out.push({
            tab_id: id,
            url: page.url(),
            active: id === entry.activeTabID,
        });
    }
    return out;
}

async function openContextWithGuard(br, rawOpts, storageState, bridgeName = "") {
    const ctxOpts = buildContextOptions(rawOpts);
    if (storageState && typeof storageState === "object") {
        ctxOpts.storageState = storageState;
    }
    if (bridgeUpstream) {
        ctxOpts.proxy = bridgeName
            ? { server: EGRESS_PROXY, username: bridgeName, password: "x" }
            : { server: EGRESS_PROXY };
    }
    const context = await br.newContext(ctxOpts);
    // Fails initial page requests cleanly with ERR_BLOCKED_BY_CLIENT; redirects and other traffic go through the egress proxy.
    await context.route("**/*", async (route) => {
        const reqURL = route.request().url();
        if (reqURL.startsWith("http://") || reqURL.startsWith("https://")) {
            try {
                await assertSafeURL(reqURL);
            } catch {
                await route.abort("blockedbyclient");
                return;
            }
        }
        await route.continue();
    });
    return { context, normalizedOpts: ctxOpts };
}

async function createOrEnsureSession(body) {
    const id = String(body.session_id || "").trim();
    if (!id) throw httpErr(400, "session_id is required");
    const origin = String(body.origin || "").trim();
    if (!origin) throw httpErr(400, "origin is required");
    await assertSafeURL(origin);

    const ttlSec = clampInt(body.ttl_sec, 30, 1800, DEFAULT_TTL_SEC);

    let entry = sessions.get(id);
    if (!entry) {
        if (sessions.size + openingContexts >= MAX_SESSIONS) {
            throw httpErr(
                503,
                `browser service is at capacity (${MAX_SESSIONS} live sessions); hibernate or close one first`,
                "busy",
            );
        }
        openingContexts++;
        try {
            entry = await openSession(id, origin, body);
        } finally {
            openingContexts--;
        }
    }
    entry.ttlSec = ttlSec;
    resetTTL(entry);
    const { page, tabID } = await getActivePage(entry);
    const names = await listCookiesMeta(entry.context);
    return {
        session_id: id,
        active_tab_id: tabID,
        current_url: page.url(),
        cookie_names: names,
        state_dirty: false,
    };
}

async function openSession(id, origin, body) {
    const br = await ensureBrowser();
    const bridgeName = String(body.bridge || "").trim();
    const { context } = await openContextWithGuard(br, body.context_options, body.storage_state, bridgeName);

    const entry = {
        id,
        origin,
        bridgeName,
        ttlSec: DEFAULT_TTL_SEC,
        context,
        contextOptions: body.context_options && typeof body.context_options === "object" ? body.context_options : {},
        tabs: new Map(),
        nextTabSeq: 1,
        activeTabID: "",
        networkLogs: [],
        consoleLogs: [],
        savedDigest: "",
        stateDirty: false,
        maybeDirty: false,
        lastActiveAt: Date.now(),
        timer: null,
    };

    context.on("page", (p) => attachPage(entry, p));

    const page = await context.newPage();
    attachPage(entry, page);
    markSaved(entry, await context.storageState());
    sessions.set(id, entry);
    return entry;
}

async function closeSession(id, returnState) {
    const entry = sessions.get(id);
    if (!entry) return { closed: false, storage_state: null };
    sessions.delete(id);
    if (entry.timer) clearTimeout(entry.timer);
    let storageState = null;
    if (returnState) {
        try {
            storageState = await entry.context.storageState();
        } catch {
            // Context may already be closed.
        }
    }
    try {
        await entry.context.close();
    } catch {
        // Ignore close errors.
    }
    return { closed: true, storage_state: storageState };
}

// touch=false skips idle-TTL refresh for read-only endpoints (screen, screencast, state).
function requireSession(id, touch = true) {
    const entry = sessions.get(id);
    if (!entry) {
        throw httpErr(404, `session ${id} is not loaded`, "session_not_loaded");
    }
    if (touch) resetTTL(entry);
    return entry;
}

function serializeEvalValue(val, maxBytes = 65536) {
    if (val === undefined) return { value: null, truncated: false };
    if (Buffer.isBuffer(val) || val instanceof Uint8Array) {
        return { value: { type: "Buffer", bytes: val.byteLength }, truncated: false };
    }
    if (typeof val === "string") {
        const tr = truncateUTF8(val, maxBytes);
        return { value: tr.text, truncated: tr.truncated };
    }
    try {
        const raw = JSON.stringify(val);
        if (raw === undefined) return { value: null, truncated: false };
        if (Buffer.byteLength(raw, "utf8") <= maxBytes) {
            return { value: JSON.parse(raw), truncated: false };
        }
        const tr = truncateUTF8(raw, maxBytes);
        return { value: tr.text, truncated: true };
    } catch {
        const text = util.inspect(val, { depth: 4, maxArrayLength: 100 });
        const tr = truncateUTF8(text, maxBytes);
        return { value: tr.text, truncated: tr.truncated };
    }
}

async function handleEval(id, body) {
    const entry = requireSession(id);
    const code = String(body.code || "");
    if (!code.trim()) throw httpErr(400, "code is required");
    const timeoutMS = clampInt(body.timeout_ms, 1000, 120000, 30000);
    const expectSave = Boolean(body.expect_save);

    const resolved = await getActivePage(entry, body.tab_id);
    const start = Date.now();

    const files = {};
    if (body.files && typeof body.files === "object") {
        for (const [k, f] of Object.entries(body.files)) {
            if (!f || typeof f !== "object") continue;
            files[k] = {
                name: path.basename(String(f.name || k)),
                mimeType: String(f.mime_type || "application/octet-stream"),
                buffer: Buffer.from(String(f.data_base64 || ""), "base64"),
            };
        }
    }

    const logs = [];
    let logsBytes = 0;
    const captureLog =
        (level) =>
        (...args) => {
            if (logsBytes >= 65536) return;
            const msg = args
                .map((a) => (typeof a === "string" ? a : util.inspect(a, { depth: 3, maxArrayLength: 50 })))
                .join(" ");
            const tr = truncateUTF8(msg, Math.max(256, 65536 - logsBytes));
            logsBytes += Buffer.byteLength(tr.text, "utf8");
            logs.push(level === "log" ? tr.text : `[${level}] ${tr.text}`);
        };
    const scriptConsole = {
        log: captureLog("log"),
        info: captureLog("info"),
        warn: captureLog("warn"),
        error: captureLog("error"),
    };

    let savedBuf = null;
    let updatedContextOptions = null;

    const sessionHelper = {
        id: entry.id,
        origin: entry.origin,
        tabs: () => listTabsMeta(entry),
        usePage: (p) => {
            if (!p || typeof p.url !== "function") {
                throw new Error("session.usePage expects a Playwright Page");
            }
            const tid = attachPage(entry, p);
            entry.activeTabID = tid;
            return tid;
        },
        network: (filter = "") => {
            const f = String(filter || "");
            const items = f
                ? entry.networkLogs.filter((r) => r.url.includes(f) || r.method.toLowerCase() === f.toLowerCase())
                : entry.networkLogs;
            return items.slice(-50);
        },
        consoleLogs: (filter = "") => {
            const f = String(filter || "").toLowerCase();
            const items = f
                ? entry.consoleLogs.filter((c) => c.type.toLowerCase() === f || c.text.toLowerCase().includes(f))
                : entry.consoleLogs;
            return items.slice(-50);
        },
        save: (data) => {
            if (Buffer.isBuffer(data)) {
                savedBuf = data;
            } else if (data instanceof Uint8Array) {
                savedBuf = Buffer.from(data);
            } else {
                savedBuf = Buffer.from(String(data ?? ""), "utf8");
            }
        },
        recreate: async (nextOpts = {}) => {
            const state = await entry.context.storageState();
            const merged = mergeContextOptions(entry.contextOptions, nextOpts);
            const br = await ensureBrowser();
            const { context: nextCtx } = await openContextWithGuard(br, merged, state, entry.bridgeName);
            const oldCtx = entry.context;
            entry.context = nextCtx;
            entry.contextOptions = merged;
            entry.tabs.clear();
            entry.nextTabSeq = 1;
            entry.activeTabID = "";
            nextCtx.on("page", (p) => attachPage(entry, p));
            const nextPage = await nextCtx.newPage();
            attachPage(entry, nextPage);
            updatedContextOptions = merged;
            try {
                await oldCtx.close();
            } catch {
                // Ignore old context close errors.
            }
            return { page: nextPage, context: nextCtx };
        },
    };

    const fn = new AsyncFunction("page", "context", "session", "files", "console", code);

    let timer = null;
    let rawResult;
    try {
        rawResult = await Promise.race([
            fn(resolved.page, entry.context, sessionHelper, files, scriptConsole),
            new Promise((_, reject) => {
                timer = setTimeout(() => reject(httpErr(408, `eval timed out after ${timeoutMS}ms`)), timeoutMS);
            }),
        ]);
    } catch (err) {
        if (err && err.status) throw err;
        const message = err && err.message ? err.message : String(err);
        // Route-guard SSRF aborts surface from Playwright as ERR_BLOCKED_BY_CLIENT.
        if (message.includes("ERR_BLOCKED_BY_CLIENT"))
            throw httpErr(403, `blocked target: ${message}`, "target_blocked");
        throw httpErr(400, message);
    } finally {
        if (timer) clearTimeout(timer);
    }

    if (!savedBuf && expectSave && (Buffer.isBuffer(rawResult) || rawResult instanceof Uint8Array)) {
        savedBuf = Buffer.from(rawResult);
    }

    entry.maybeDirty = true;
    const active = await getActivePage(entry);
    const title = await active.page.title().catch(() => "");
    const cookieNames = await listCookiesMeta(entry.context);
    const serialized = serializeEvalValue(rawResult, 65536);

    const out = {
        tab_id: active.tabID,
        final_url: active.page.url(),
        title,
        value: serialized.value,
        truncated: serialized.truncated,
        logs,
        tabs: listTabsMeta(entry),
        cookie_names: cookieNames,
        elapsed_ms: Date.now() - start,
        state_dirty: await settleDirty(entry),
    };
    if (updatedContextOptions) {
        out.updated_context_options = updatedContextOptions;
    }
    if (savedBuf && expectSave) {
        if (savedBuf.length > MAX_SAVE_BYTES) {
            throw httpErr(400, `saved output exceeds ${MAX_SAVE_BYTES} bytes`);
        }
        out.saved_base64 = savedBuf.toString("base64");
        out.saved_bytes = savedBuf.length;
    }
    return out;
}

async function handleGetState(id) {
    const entry = requireSession(id, false);
    const storageState = await entry.context.storageState();
    const names = await listCookiesMeta(entry.context);
    const { tabID, page } = await getActivePage(entry);
    markSaved(entry, storageState);
    return {
        session_id: id,
        active_tab_id: tabID,
        current_url: page.url(),
        cookie_names: names,
        storage_state: storageState,
    };
}

async function captureScreenFrame(entry, tabID, quality) {
    const resolved = await getActivePage(entry, tabID);
    const page = resolved.page;
    const q = clampInt(quality, 30, 95, 75);
    const buf = await page.screenshot({ type: "jpeg", quality: q, fullPage: false });
    const vp = page.viewportSize() || { width: 1280, height: 800 };
    const title = await page.title().catch(() => "");
    const names = await listCookiesMeta(entry.context);
    return {
        tab_id: resolved.tabID,
        url: page.url(),
        title,
        width: vp.width,
        height: vp.height,
        mime_type: "image/jpeg",
        data_base64: buf.toString("base64"),
        tabs: listTabsMeta(entry),
        cookie_names: names,
        state_dirty: await settleDirty(entry),
    };
}

const SCREENCAST_KEEPALIVE_SEC = 15;

// Streams active-tab CDP screencast frames over SSE without queuing, holding a concurrency slot, or refreshing idle TTL.
// Frame ACKs wait for response drain so slow clients throttle Chromium instead of buffering.
async function handleScreencast(id, req, res, quality) {
    const entry = requireSession(id, false);
    const q = clampInt(quality, 30, 95, 70);
    res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-store" });
    let done = false;
    let cdp = null;
    let page = null;
    let title = "";
    let ticks = 0;

    const send = (event, data) => res.write(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`);

    async function stopCast() {
        const old = cdp;
        cdp = null;
        page = null;
        if (!old) return;
        await old.send("Page.stopScreencast").catch(() => {});
        await old.detach().catch(() => {});
    }

    async function follow() {
        if (done) return;
        if (sessions.get(id) !== entry) {
            finish("session_closed");
            return;
        }
        const tabID = entry.activeTabID;
        const cur = entry.tabs.get(tabID);
        if (!cur || cur.isClosed()) return;
        title = await cur.title().catch(() => title);
        if (cur === page) return;
        await stopCast();
        if (done) return;
        page = cur;
        const session = await entry.context.newCDPSession(cur);
        cdp = session;
        session.on("Page.screencastFrame", (f) => {
            if (done || cdp !== session) return;
            const ack = () => session.send("Page.screencastFrameAck", { sessionId: f.sessionId }).catch(() => {});
            const written = send("frame", {
                tab_id: tabID,
                url: cur.url(),
                title,
                width: f.metadata.deviceWidth,
                height: f.metadata.deviceHeight,
                mime_type: "image/jpeg",
                data_base64: f.data,
                tabs: listTabsMeta(entry),
            });
            if (written) ack();
            else res.once("drain", ack);
        });
        const vp = cur.viewportSize() || DEFAULT_VIEWPORT;
        await session.send("Page.startScreencast", {
            format: "jpeg",
            quality: q,
            maxWidth: vp.width,
            maxHeight: vp.height,
        });
    }

    function finish(reason) {
        if (done) return;
        done = true;
        clearInterval(timer);
        stopCast();
        if (reason) send("end", { reason });
        res.end();
    }

    const timer = setInterval(() => {
        follow().catch(() => {});
        if (!done && ++ticks % SCREENCAST_KEEPALIVE_SEC === 0) res.write(": keepalive\n\n");
    }, 1000);
    req.on("close", () => finish(""));
    try {
        await follow();
    } catch {
        finish("session_closed");
    }
}

async function handleScreen(id, quality, tabID) {
    const entry = requireSession(id, false);
    return captureScreenFrame(entry, tabID, quality);
}

async function handleInput(id, body) {
    const entry = requireSession(id);
    const kind = String(body.kind || "")
        .trim()
        .toLowerCase();
    const { tabID, page } = await getActivePage(entry, body.tab_id);
    const quality = clampInt(body.quality, 30, 95, 75);
    // Pointer moves and wheel scrolls leave storage state unchanged.
    if (kind !== "move" && kind !== "wheel") entry.maybeDirty = true;

    switch (kind) {
        case "click": {
            const x = Number(body.x);
            const y = Number(body.y);
            if (!Number.isFinite(x) || !Number.isFinite(y)) throw httpErr(400, "click requires finite x and y");
            await page.mouse.click(x, y, { button: body.button || "left", clickCount: body.double ? 2 : 1 });
            await page.waitForTimeout(100);
            break;
        }
        case "down": {
            const x = Number(body.x);
            const y = Number(body.y);
            if (Number.isFinite(x) && Number.isFinite(y)) await page.mouse.move(x, y);
            await page.mouse.down({ button: body.button || "left" });
            break;
        }
        case "up": {
            const x = Number(body.x);
            const y = Number(body.y);
            if (Number.isFinite(x) && Number.isFinite(y)) await page.mouse.move(x, y);
            await page.mouse.up({ button: body.button || "left" });
            break;
        }
        case "move": {
            const x = Number(body.x);
            const y = Number(body.y);
            if (!Number.isFinite(x) || !Number.isFinite(y)) throw httpErr(400, "move requires finite x and y");
            await page.mouse.move(x, y);
            break;
        }
        case "wheel": {
            const x = Number(body.x);
            const y = Number(body.y);
            if (Number.isFinite(x) && Number.isFinite(y)) await page.mouse.move(x, y);
            await page.mouse.wheel(Number(body.dx || 0), Number(body.dy || 320));
            await page.waitForTimeout(80);
            break;
        }
        case "type": {
            const text = String(body.text ?? "");
            if (!text) throw httpErr(400, "type requires non-empty text");
            await page.keyboard.insertText(text);
            break;
        }
        case "key": {
            const key = String(body.key || "").trim();
            if (!key) throw httpErr(400, "key is required");
            await page.keyboard.press(key);
            await page.waitForTimeout(100);
            break;
        }
        case "navigate": {
            const targetURL = String(body.url || "").trim();
            if (!targetURL) throw httpErr(400, "url is required");
            await assertSafeURL(targetURL);
            await page.goto(targetURL, { waitUntil: "domcontentloaded", timeout: 15000 });
            break;
        }
        case "back":
            await page.goBack({ waitUntil: "domcontentloaded", timeout: 15000 });
            break;
        case "forward":
            await page.goForward({ waitUntil: "domcontentloaded", timeout: 15000 });
            break;
        case "reload":
            await page.reload({ waitUntil: "domcontentloaded", timeout: 15000 });
            break;
        case "tab_switch": {
            const target = String(body.target_tab_id || "").trim();
            if (!target) throw httpErr(400, "target_tab_id is required");
            await getActivePage(entry, target);
            return captureScreenFrame(entry, target, quality);
        }
        case "tab_new": {
            const next = await entry.context.newPage();
            const nextID = attachPage(entry, next);
            return captureScreenFrame(entry, nextID, quality);
        }
        case "tab_close": {
            const closeID = String(body.target_tab_id || tabID).trim();
            const p = entry.tabs.get(closeID);
            if (p && !p.isClosed()) await p.close();
            const resolved = await getActivePage(entry);
            return captureScreenFrame(entry, resolved.tabID, quality);
        }
        default:
            throw httpErr(400, `unsupported input kind ${kind}`);
    }

    return captureScreenFrame(entry, tabID, quality);
}

function readJSON(req) {
    return new Promise((resolve, reject) => {
        const chunks = [];
        let total = 0;
        req.on("data", (chunk) => {
            total += chunk.length;
            if (total > MAX_REQ_BYTES) {
                reject(httpErr(413, "request body too large"));
                req.destroy();
                return;
            }
            chunks.push(chunk);
        });
        req.on("end", () => {
            if (chunks.length === 0) {
                resolve({});
                return;
            }
            try {
                resolve(JSON.parse(Buffer.concat(chunks).toString("utf8")));
            } catch {
                reject(httpErr(400, "invalid JSON request body"));
            }
        });
        req.on("error", reject);
    });
}

function writeJSON(res, status, data) {
    const payload = JSON.stringify(data);
    res.writeHead(status, {
        "Content-Type": "application/json; charset=utf-8",
        "Content-Length": Buffer.byteLength(payload),
    });
    res.end(payload);
}

function checkAuth(req) {
    const hdr = req.headers.authorization || "";
    const prefix = "Bearer ";
    if (!hdr.startsWith(prefix)) return false;
    const got = Buffer.from(hdr.slice(prefix.length));
    const want = Buffer.from(AUTH_TOKEN);
    if (got.length !== want.length) return false;
    return crypto.timingSafeEqual(got, want);
}

const server = http.createServer(async (req, res) => {
    const urlObj = new URL(req.url || "/", "http://127.0.0.1");
    const pathname = urlObj.pathname;

    if (req.method === "GET" && pathname === "/healthz") {
        writeJSON(res, 200, {
            status: "ok",
            browser_connected: Boolean(browser && browser.isConnected()),
            active_sessions: sessions.size,
            max_sessions: MAX_SESSIONS,
            active_requests: sem.active,
            queued_requests: sem.queued,
            rss_mb: getRSSMB(),
            uptime_sec: Math.floor((Date.now() - STARTED_AT) / 1000),
        });
        return;
    }

    if (!checkAuth(req)) {
        writeJSON(res, 401, { error: "unauthorized", code: "unauthorized" });
        return;
    }

    try {
        if (req.method === "GET" && pathname === "/v1/sessions") {
            writeJSON(res, 200, { session_ids: [...sessions.keys()] });
            return;
        }
        if (req.method === "POST" && pathname === "/v1/sessions") {
            const body = await readJSON(req);
            const id = String(body.session_id || "").trim();
            writeJSON(res, 200, await serial(id, () => createOrEnsureSession(body)));
            return;
        }

        const m = pathname.match(/^\/v1\/sessions\/([^/]+)(?:\/([a-z]+))?$/);
        if (!m) {
            writeJSON(res, 404, { error: "not found", code: "not_found" });
            return;
        }
        const sessionID = decodeURIComponent(m[1]);
        const sub = m[2] || "";

        if (req.method === "DELETE" && !sub) {
            const returnState = urlObj.searchParams.get("return_state") === "true";
            writeJSON(res, 200, await serial(sessionID, () => closeSession(sessionID, returnState)));
            return;
        }
        if (req.method === "GET" && sub === "screencast") {
            await handleScreencast(sessionID, req, res, urlObj.searchParams.get("quality"));
            return;
        }
        if (req.method === "GET" && sub === "screen") {
            const quality = urlObj.searchParams.get("quality");
            const tabID = urlObj.searchParams.get("tab_id") || "";
            writeJSON(res, 200, await limited(() => handleScreen(sessionID, quality, tabID)));
            return;
        }
        const handlers = { eval: handleEval, state: handleGetState, input: handleInput };
        if (req.method === "POST" && Object.hasOwn(handlers, sub)) {
            const body = await readJSON(req);
            writeJSON(res, 200, await serial(sessionID, () => handlers[sub](sessionID, body)));
            return;
        }
        writeJSON(res, 404, { error: "not found", code: "not_found" });
    } catch (err) {
        const message = err && err.message ? err.message : "internal browser service error";
        // Route-guard SSRF aborts surface from Playwright as ERR_BLOCKED_BY_CLIENT.
        if (!(err && err.status) && message.includes("ERR_BLOCKED_BY_CLIENT")) {
            writeJSON(res, 403, { error: `blocked target: ${message}`, code: "target_blocked" });
            return;
        }
        const status = err && Number.isInteger(err.status) ? err.status : 500;
        writeJSON(res, status, { error: message, code: (err && err.code) || "" });
    }
});

const [listenHost, listenPortRaw] = LISTEN_ADDR.includes(":")
    ? [LISTEN_ADDR.slice(0, LISTEN_ADDR.lastIndexOf(":")), LISTEN_ADDR.slice(LISTEN_ADDR.lastIndexOf(":") + 1)]
    : ["127.0.0.1", LISTEN_ADDR];
const listenPort = Number(listenPortRaw || 8080);

// The host keeps idle connections for 50 seconds (each one is a docker exec); outlive them so the host closes first.
server.keepAliveTimeout = 65_000;
server.headersTimeout = 70_000;

server.listen(listenPort, listenHost, () => {
    console.log(`ocellus-browser listening on ${listenHost}:${listenPort}`);
});

async function shutdown() {
    server.close();
    for (const id of [...sessions.keys()]) {
        await closeSession(id, false);
    }
    if (browser) {
        try {
            await browser.close();
        } catch {
            // Ignore shutdown errors.
        }
    }
    process.exit(0);
}

process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);
