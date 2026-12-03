// Outbound SSRF guard and forward egress proxy for Chromium.
import dns from "node:dns/promises";
import http from "node:http";
import net from "node:net";

import { httpErr } from "./http-error.mjs";

const BLOCKED_HOSTS = new Set([
    "localhost",
    "localhost.localdomain",
    "host.docker.internal",
    "gateway.docker.internal",
    "metadata.google.internal",
    "metadata.goog",
    "metadata",
]);

// Reads default gateways from /proc/net/route.
export function parseGatewayIPs(routeTable) {
    const ips = new Set();
    for (const line of routeTable.split("\n").slice(1)) {
        const cols = line.trim().split(/\s+/);
        if (cols.length < 3 || cols[1] !== "00000000" || cols[2].length !== 8) continue;
        const hex = cols[2];
        const b = [6, 4, 2, 0].map((i) => parseInt(hex.slice(i, i + 2), 16));
        if (b.every((n) => Number.isInteger(n) && n >= 0 && n <= 255)) ips.add(b.join("."));
    }
    return ips;
}

function mappedIPv4(ip) {
    if (!ip.startsWith("::ffff:")) return "";
    const rest = ip.slice(7);
    if (net.isIPv4(rest)) return rest;
    const m = rest.match(/^([0-9a-f]{1,4}):([0-9a-f]{1,4})$/);
    if (!m) return "";
    const hi = parseInt(m[1], 16);
    const lo = parseInt(m[2], 16);
    return [hi >> 8, hi & 255, lo >> 8, lo & 255].join(".");
}

// Blocks loopback (unless allowLoopback), default gateways (Docker host), link-local, metadata, and Docker hostnames.
export function createEgressGuard({ allowLoopback = false, gatewayIPs = new Set(), lookup = dns.lookup } = {}) {
    function isBlockedIP(ip) {
        const clean = ip.replace(/^\[|\]$/g, "").toLowerCase();
        const v4 = mappedIPv4(clean);
        if (v4) return isBlockedIP(v4);
        if (net.isIPv4(clean)) {
            const [a, b] = clean.split(".").map(Number);
            if (a === 0) return true;
            if (!allowLoopback && a === 127) return true;
            if (a === 169 && b === 254) return true; // Link-local and the common cloud metadata address.
            if (clean === "100.100.100.200") return true; // Alibaba Cloud metadata.
            return gatewayIPs.has(clean);
        }
        if (net.isIPv6(clean)) {
            if (clean === "::" || clean === "0:0:0:0:0:0:0:0") return true;
            if (!allowLoopback && (clean === "::1" || clean === "0:0:0:0:0:0:0:1")) return true;
            if (/^fe[89ab]/.test(clean)) return true; // fe80::/10 link-local.
            return clean === "fd00:ec2::254"; // AWS metadata over IPv6.
        }
        return false;
    }

    // Resolves hostname once to prevent DNS rebinding and rejects any blocked address.
    async function resolveSafeAddress(hostname) {
        const host = hostname.replace(/^\[|\]$/g, "").toLowerCase();
        if (!host) {
            throw httpErr(400, "URL hostname is required");
        }
        if (!allowLoopback && (BLOCKED_HOSTS.has(host) || host.endsWith(".localhost"))) {
            throw httpErr(403, `blocked target host ${host}`, "target_blocked");
        }
        if (net.isIP(host)) {
            if (isBlockedIP(host)) {
                throw httpErr(403, `blocked target IP ${host}`, "target_blocked");
            }
            return host;
        }
        const records = await lookup(host, { all: true });
        for (const rec of records) {
            if (isBlockedIP(rec.address)) {
                throw httpErr(403, `target host ${host} resolves to blocked address`, "target_blocked");
            }
        }
        return records[0].address;
    }

    // Unresolvable names pass through so Chromium reports DNS errors.
    async function assertSafeURL(rawURL) {
        let parsed;
        try {
            parsed = new URL(rawURL);
        } catch {
            throw httpErr(400, "invalid URL");
        }
        if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
            throw httpErr(400, `unsupported URL scheme ${parsed.protocol}`);
        }
        try {
            await resolveSafeAddress(parsed.hostname);
        } catch (err) {
            if (err && err.status) throw err;
        }
        return parsed;
    }

    return { isBlockedIP, resolveSafeAddress, assertSafeURL };
}

const HOP_BY_HOP = new Set([
    "connection",
    "keep-alive",
    "proxy-connection",
    "proxy-authorization",
    "proxy-authenticate",
    "te",
    "trailer",
    "transfer-encoding",
    "upgrade",
]);

function endToEndHeaders(headers) {
    const listed = String(headers.connection || "")
        .split(",")
        .map((h) => h.trim().toLowerCase());
    const out = {};
    for (const [k, v] of Object.entries(headers)) {
        const lk = k.toLowerCase();
        if (!HOP_BY_HOP.has(lk) && !listed.includes(lk)) out[k] = v;
    }
    return out;
}

function extractProxyUser(headers) {
    const raw = String(headers["proxy-authorization"] || "").trim();
    if (!raw.toLowerCase().startsWith("basic ")) return "";
    try {
        const decoded = Buffer.from(raw.slice(6).trim(), "base64").toString("utf8");
        const idx = decoded.indexOf(":");
        return idx >= 0 ? decoded.slice(0, idx) : decoded;
    } catch {
        return "";
    }
}

function isContainerControlTarget(hostname, port, blockedPorts) {
    const host = String(hostname || "")
        .replace(/^\[|\]$/g, "")
        .toLowerCase();
    const isLoop = host === "127.0.0.1" || host === "localhost" || host === "::1" || host.endsWith(".localhost");
    return isLoop && blockedPorts.has(Number(port));
}

// Forward proxy SSRF choke point for all Chromium traffic (redirects, WebSockets, APIRequestContext; context.route only sees the first URL).
// In upstreamProxy (bridge-relay) mode, forwards original hostnames with per-session Proxy-Authorization while blocking container loopback control ports.
export function startEgressProxy(resolveSafeAddress, { host = "127.0.0.1", port = 0, upstreamProxy = null } = {}) {
    const blockedPorts = new Set(
        upstreamProxy && upstreamProxy.blockedLoopbackPorts ? upstreamProxy.blockedLoopbackPorts : [],
    );

    async function forward(req, res) {
        let target;
        try {
            target = new URL(req.url);
        } catch {
            res.writeHead(400).end();
            return;
        }
        if (target.protocol !== "http:") {
            res.writeHead(400).end();
            return;
        }
        const targetPort = Number(target.port) || 80;
        if (upstreamProxy) {
            if (isContainerControlTarget(target.hostname, targetPort, blockedPorts)) {
                res.writeHead(403, { "Content-Type": "text/plain; charset=utf-8" });
                res.end("blocked container control target");
                return;
            }
            const bridgeName = extractProxyUser(req.headers);
            const headers = { ...endToEndHeaders(req.headers), host: target.host };
            if (bridgeName) {
                headers["proxy-authorization"] = `Basic ${Buffer.from(`${bridgeName}:`).toString("base64")}`;
            }
            const upstream = http.request(
                {
                    host: upstreamProxy.host,
                    port: upstreamProxy.port,
                    method: req.method,
                    path: req.url,
                    headers,
                },
                (up) => {
                    res.writeHead(up.statusCode || 502, up.statusMessage, endToEndHeaders(up.headers));
                    up.pipe(res);
                },
            );
            upstream.on("error", () => {
                if (!res.headersSent) res.writeHead(502);
                res.end();
            });
            req.pipe(upstream);
            return;
        }
        let address;
        try {
            address = await resolveSafeAddress(target.hostname);
        } catch (err) {
            res.writeHead(err && err.status === 403 ? 403 : 502, { "Content-Type": "text/plain; charset=utf-8" });
            res.end(err && err.message ? err.message : "egress refused");
            return;
        }
        // Origin comes from request target per RFC 9112 section 3.2.2.
        const headers = { ...endToEndHeaders(req.headers), host: target.host };
        const upstream = http.request(
            {
                host: address,
                port: targetPort,
                method: req.method,
                path: target.pathname + target.search,
                headers,
            },
            (up) => {
                res.writeHead(up.statusCode || 502, up.statusMessage, endToEndHeaders(up.headers));
                up.pipe(res);
            },
        );
        upstream.on("error", () => {
            if (!res.headersSent) res.writeHead(502);
            res.end();
        });
        req.pipe(upstream);
    }

    async function tunnel(req, socket, head) {
        let target;
        try {
            target = new URL(`http://${req.url}`);
        } catch {
            socket.end("HTTP/1.1 400 Bad Request\r\n\r\n");
            return;
        }
        const targetPort = Number(target.port) || 443;
        if (upstreamProxy) {
            if (isContainerControlTarget(target.hostname, targetPort, blockedPorts)) {
                socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
                return;
            }
            const bridgeName = extractProxyUser(req.headers);
            const headers = { host: req.url };
            if (bridgeName) {
                headers["proxy-authorization"] = `Basic ${Buffer.from(`${bridgeName}:`).toString("base64")}`;
            }
            const upReq = http.request({
                host: upstreamProxy.host,
                port: upstreamProxy.port,
                method: "CONNECT",
                path: req.url,
                headers,
            });
            upReq.on("connect", (upRes, upSock, upHead) => {
                if (upRes.statusCode !== 200) {
                    socket.end(`HTTP/1.1 ${upRes.statusCode || 502} ${upRes.statusMessage || "Bad Gateway"}\r\n\r\n`);
                    upSock.destroy();
                    return;
                }
                socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
                if (upHead && upHead.length) socket.write(upHead);
                if (head && head.length) upSock.write(head);
                upSock.pipe(socket);
                socket.pipe(upSock);
                upSock.on("error", () => socket.destroy());
                socket.on("error", () => upSock.destroy());
            });
            upReq.on("response", (upRes) => {
                socket.end(`HTTP/1.1 ${upRes.statusCode || 502} ${upRes.statusMessage || "Bad Gateway"}\r\n\r\n`);
                upRes.resume();
            });
            upReq.on("error", () => socket.end("HTTP/1.1 502 Bad Gateway\r\n\r\n"));
            upReq.end();
            return;
        }
        let address;
        try {
            address = await resolveSafeAddress(target.hostname);
        } catch (err) {
            socket.end(`HTTP/1.1 ${err && err.status === 403 ? "403 Forbidden" : "502 Bad Gateway"}\r\n\r\n`);
            return;
        }
        const upstream = net.connect(targetPort, address, () => {
            socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
            if (head && head.length) upstream.write(head);
            upstream.pipe(socket);
            socket.pipe(upstream);
        });
        upstream.on("error", () => socket.destroy());
        socket.on("error", () => upstream.destroy());
    }

    const proxy = http.createServer((req, res) => {
        forward(req, res).catch(() => res.destroy());
    });
    proxy.on("connect", (req, socket, head) => {
        tunnel(req, socket, head).catch(() => socket.destroy());
    });
    proxy.on("clientError", (_err, socket) => socket.destroy());
    return new Promise((resolve, reject) => {
        proxy.once("error", reject);
        proxy.listen(port, host, () => resolve({ server: proxy, port: proxy.address().port }));
    });
}
