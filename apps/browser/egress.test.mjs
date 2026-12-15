import assert from "node:assert/strict";
import http from "node:http";
import net from "node:net";
import { after, before, describe, test } from "node:test";

import { createEgressGuard, parseGatewayIPs, startEgressProxy } from "./egress.mjs";

const fakeLookup = (table) => async (host) => {
    if (!(host in table)) throw Object.assign(new Error(`getaddrinfo ENOTFOUND ${host}`), { code: "ENOTFOUND" });
    return table[host].map((address) => ({ address, family: net.isIPv6(address) ? 6 : 4 }));
};

describe("egress guard", () => {
    const guard = createEgressGuard({
        gatewayIPs: new Set(["172.18.0.1"]),
        lookup: fakeLookup({
            "app.example.com": ["203.0.113.10"],
            "rebind.example.com": ["203.0.113.11", "169.254.169.254"],
            "v6.example.com": ["2001:db8::1"],
        }),
    });

    test("blocks loopback, the gateway, link-local and metadata addresses in every spelling", () => {
        for (const ip of [
            "127.0.0.1",
            "0.0.0.0",
            "169.254.169.254",
            "100.100.100.200",
            "172.18.0.1",
            "::1",
            "::",
            "[::1]",
            "fe80::1",
            "febf::1",
            "fd00:ec2::254",
            "::ffff:169.254.169.254",
            "::ffff:a9fe:a9fe",
            "::ffff:7f00:1",
        ]) {
            assert.equal(guard.isBlockedIP(ip), true, ip);
        }
    });

    test("allows public and private network targets", () => {
        for (const ip of ["203.0.113.10", "10.0.0.5", "192.168.1.1", "172.18.0.2", "2001:db8::1", "fec0::1"]) {
            assert.equal(guard.isBlockedIP(ip), false, ip);
        }
    });

    test("loopback is allowed only when configured, and never opens metadata or Docker host names", async () => {
        const dev = createEgressGuard({
            allowLoopback: true,
            lookup: fakeLookup({ localhost: ["127.0.0.1"], "host.docker.internal": ["192.168.65.254"] }),
        });
        assert.equal(dev.isBlockedIP("127.0.0.1"), false);
        assert.equal(dev.isBlockedIP("::1"), false);
        assert.equal(dev.isBlockedIP("169.254.169.254"), true);
        assert.equal(await dev.resolveSafeAddress("localhost"), "127.0.0.1");
        for (const host of ["host.docker.internal", "host.docker.internal.", "metadata.google.internal", "metadata"]) {
            await assert.rejects(dev.resolveSafeAddress(host), { status: 403, code: "target_blocked" }, host);
        }
    });

    test("resolveSafeAddress returns the checked address and refuses blocked names and resolutions", async () => {
        assert.equal(await guard.resolveSafeAddress("app.example.com"), "203.0.113.10");
        assert.equal(await guard.resolveSafeAddress("[2001:db8::1]"), "2001:db8::1");
        for (const host of [
            "rebind.example.com",
            "localhost",
            "localhost.",
            "LOCALHOST",
            "host.docker.internal",
            "host.docker.internal..",
            "metadata.google.internal.",
            "x.localhost",
            "x.localhost.",
            "169.254.169.254",
        ]) {
            await assert.rejects(guard.resolveSafeAddress(host), { status: 403, code: "target_blocked" }, host);
        }
        await assert.rejects(guard.resolveSafeAddress("missing.example.com"), { code: "ENOTFOUND" });
    });

    test("assertSafeURL checks scheme and host, and leaves unresolvable names to Chromium", async () => {
        assert.equal((await guard.assertSafeURL("https://app.example.com/x")).hostname, "app.example.com");
        assert.equal((await guard.assertSafeURL("http://missing.example.com/")).hostname, "missing.example.com");
        await assert.rejects(guard.assertSafeURL("file:///etc/passwd"), { status: 400 });
        await assert.rejects(guard.assertSafeURL("not a url"), { status: 400 });
        await assert.rejects(guard.assertSafeURL("http://rebind.example.com/"), { code: "target_blocked" });
    });

    test("parseGatewayIPs reads default routes from /proc/net/route", () => {
        const table = [
            "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask",
            "eth0\t00000000\t010012AC\t0003\t0\t0\t0\t00000000",
            "eth0\t000012AC\t00000000\t0001\t0\t0\t0\t0000FFFF",
        ].join("\n");
        assert.deepEqual([...parseGatewayIPs(table)], ["172.18.0.1"]);
        assert.deepEqual([...parseGatewayIPs("")], []);
    });
});

describe("egress proxy", () => {
    let upstream;
    let upstreamPort;
    let proxy;
    let proxyPort;
    let controlPort;
    const refusedAuthorities = [];

    before(async () => {
        upstream = http.createServer((req, res) => {
            res.writeHead(200, { "Content-Type": "text/plain", Connection: "close" });
            res.end(`${req.method} ${req.url} host=${req.headers.host}`);
        });
        await new Promise((resolve) => upstream.listen(0, "127.0.0.1", resolve));
        upstreamPort = upstream.address().port;
        // Any free port number stands in for the service's own control port on loopback.
        controlPort = upstreamPort + 1;
        // Names map to the local upstream; blocked.test is refused as the guard would refuse it.
        const resolve = async (host) => {
            if (host === "blocked.test") {
                throw Object.assign(new Error("blocked target host blocked.test"), { status: 403 });
            }
            if (host === "allowed.test") return "127.0.0.1";
            throw new Error(`unknown host ${host}`);
        };
        ({ server: proxy, port: proxyPort } = await startEgressProxy(resolve, {
            controlPorts: [controlPort],
            onRefused: (authority) => refusedAuthorities.push(authority),
        }));
    });

    after(() => {
        upstream.close();
        proxy.close();
    });

    function proxiedGet(url) {
        return new Promise((resolve, reject) => {
            const req = http.request({ host: "127.0.0.1", port: proxyPort, method: "GET", path: url }, (res) => {
                let body = "";
                res.on("data", (c) => {
                    body += c;
                });
                res.on("end", () => resolve({ status: res.statusCode, body }));
            });
            req.on("error", reject);
            req.end();
        });
    }

    function connect(authority) {
        return new Promise((resolve, reject) => {
            const req = http.request({ host: "127.0.0.1", port: proxyPort, method: "CONNECT", path: authority });
            req.on("connect", (res, socket) => resolve({ status: res.statusCode, socket }));
            req.on("response", (res) => resolve({ status: res.statusCode }));
            req.on("error", reject);
            req.end();
        });
    }

    test("forwards plain HTTP to the checked address with the original Host", async () => {
        const res = await proxiedGet(`http://allowed.test:${upstreamPort}/path?q=1`);
        assert.equal(res.status, 200);
        assert.equal(res.body, `GET /path?q=1 host=allowed.test:${upstreamPort}`);
    });

    test("refuses plain HTTP to a blocked target without dialing it", async () => {
        const res = await proxiedGet("http://blocked.test/latest/meta-data/");
        assert.equal(res.status, 403);
        assert.match(res.body, /blocked target host/);
    });

    test("tunnels CONNECT to the checked address and refuses blocked targets", async () => {
        const ok = await connect(`allowed.test:${upstreamPort}`);
        assert.equal(ok.status, 200);
        const reply = await new Promise((resolve) => {
            let data = "";
            ok.socket.on("data", (c) => {
                data += c;
            });
            ok.socket.on("end", () => resolve(data));
            ok.socket.write(`GET /tunneled HTTP/1.1\r\nHost: allowed.test\r\nConnection: close\r\n\r\n`);
        });
        assert.match(reply, /GET \/tunneled host=allowed.test/);
        const refused = await connect("Blocked.test:443");
        assert.equal(refused.status, 403);
        assert.deepEqual(refusedAuthorities, ["blocked.test:443"]);
    });

    test("keeps the service's own control port closed on loopback, even when loopback targets are allowed", async () => {
        const res = await proxiedGet(`http://allowed.test:${controlPort}/v1/sessions`);
        assert.equal(res.status, 403);
        const tunnel = await connect(`allowed.test:${controlPort}`);
        assert.equal(tunnel.status, 403);
    });
});

describe("egress proxy bridge relay mode", () => {
    let relay;
    let relayPort;
    let proxy;
    let proxyPort;
    let seenAuth = "";
    const refusedAuthorities = [];

    before(async () => {
        relay = http.createServer((req, res) => {
            seenAuth = req.headers["proxy-authorization"] || "";
            res.writeHead(200, { "Content-Type": "text/plain", Connection: "close" });
            res.end(`relayed ${req.url} auth=${seenAuth}`);
        });
        relay.on("connect", (req, socket) => {
            seenAuth = req.headers["proxy-authorization"] || "";
            if (req.url.startsWith("excluded.example.com:")) {
                socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
                return;
            }
            socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
            socket.end(`tunneled:${req.url}:${seenAuth}`);
        });
        await new Promise((resolve) => relay.listen(0, "127.0.0.1", resolve));
        relayPort = relay.address().port;
        ({ server: proxy, port: proxyPort } = await startEgressProxy(null, {
            upstreamProxy: { host: "127.0.0.1", port: relayPort },
            controlPorts: [8080],
            onRefused: (authority) => refusedAuthorities.push(authority),
        }));
    });

    after(() => {
        relay.close();
        proxy.close();
    });

    test("forwards HTTP and CONNECT with hostname preserved and per-session bridge username", async () => {
        const auth = `Basic ${Buffer.from("vpc-prod:x").toString("base64")}`;
        const res = await new Promise((resolve, reject) => {
            const req = http.request(
                {
                    host: "127.0.0.1",
                    port: proxyPort,
                    method: "GET",
                    path: "http://internal.corp.local:8443/app",
                    headers: { "Proxy-Authorization": auth },
                },
                (r) => {
                    let body = "";
                    r.on("data", (c) => {
                        body += c;
                    });
                    r.on("end", () => resolve({ status: r.statusCode, body }));
                },
            );
            req.on("error", reject);
            req.end();
        });
        assert.equal(res.status, 200);
        assert.match(res.body, /http:\/\/internal\.corp\.local:8443\/app/);
        assert.equal(seenAuth, `Basic ${Buffer.from("vpc-prod:").toString("base64")}`);

        // Loopback targets belong to the far end of the bridge, so they are relayed like any other.
        const remoteLoopback = await new Promise((resolve, reject) => {
            const req = http.request(
                { host: "127.0.0.1", port: proxyPort, method: "GET", path: "http://127.0.0.1:8080/admin" },
                (r) => {
                    let body = "";
                    r.on("data", (c) => {
                        body += c;
                    });
                    r.on("end", () => resolve({ status: r.statusCode, body }));
                },
            );
            req.on("error", reject);
            req.end();
        });
        assert.equal(remoteLoopback.status, 200);
        assert.match(remoteLoopback.body, /relayed http:\/\/127\.0\.0\.1:8080\/admin/);
    });

    test("relays CONNECT to remote loopback and reports the relay's refusals", async () => {
        const tunneled = await new Promise((resolve, reject) => {
            const req = http.request({ host: "127.0.0.1", port: proxyPort, method: "CONNECT", path: "localhost:1080" });
            req.on("connect", (res, socket, head) => {
                let data = head.toString();
                socket.on("data", (c) => {
                    data += c;
                });
                socket.on("end", () => resolve({ status: res.statusCode, data }));
            });
            req.on("error", reject);
            req.end();
        });
        assert.equal(tunneled.status, 200);
        assert.match(tunneled.data, /^tunneled:localhost:1080:/);

        const refused = await new Promise((resolve, reject) => {
            const req = http.request({
                host: "127.0.0.1",
                port: proxyPort,
                method: "CONNECT",
                path: "excluded.example.com:443",
            });
            req.on("connect", (res, socket) => {
                socket.destroy();
                resolve(res.statusCode);
            });
            req.on("response", (res) => resolve(res.statusCode));
            req.on("error", reject);
            req.end();
        });
        assert.equal(refused, 403);
        assert.deepEqual(refusedAuthorities, ["excluded.example.com:443"]);
    });
});
