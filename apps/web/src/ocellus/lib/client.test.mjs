// Ocellus 的接口函数与变更的种类（client.ts、api.ts）：node --test 直接跑（Node 去掉类型）。不渲染组件，读缓存直接用 QueryClient。
// @/ 别名解析到 apps/web/src；词表，组件库与运行时的 @/agent 换成替身（只用到它们的名字）。
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { after, beforeEach, test } from "node:test";

const SRC = new URL("../../", import.meta.url);
const stubs = {
    "@/i18n": "export const tNow = (key) => key;",
    "@ocellus/design": "export const useDesign = () => ({}); export const useKeptState = () => [];",
    "@/agent":
        "export const pluginPath = () => ''; export const useFormSession = () => ({}); export const useFormSessionByID = () => ({});",
};
registerHooks({
    resolve(specifier, context, next) {
        if (specifier in stubs) {
            return { url: `data:text/javascript,${encodeURIComponent(stubs[specifier])}`, shortCircuit: true };
        }
        if (specifier.startsWith("@/")) return next(new URL(`${specifier.slice(2)}.ts`, SRC).href, context);
        if (specifier.startsWith(".") && !/\.\w+$/.test(specifier)) return next(`${specifier}.ts`, context);
        return next(specifier, context);
    },
});

// 变更流在浏览器里：页面可见，窗口有事件
globalThis.window = globalThis;
globalThis.addEventListener ??= () => {};
globalThis.removeEventListener ??= () => {};
globalThis.document = Object.assign(new EventTarget(), { hidden: false, visibilityState: "visible" });

/** 变更流：测试往里推帧。 */
let pushFrame = () => {};
/** 假的宿主：记下每个写请求（方法，地址，请求体），按 reply 回信封（HTTP 状态同信封的 code）；/api/v1/changes 是一条不结束的 SSE。 */
let writes = [];
let reply = () => ({ code: 200, data: null });
globalThis.fetch = async (url, init) => {
    if (String(url) === "/api/v1/changes") {
        const body = new ReadableStream({
            start(controller) {
                pushFrame = (frame) =>
                    controller.enqueue(new TextEncoder().encode(`data: ${JSON.stringify(frame)}\n\n`));
            },
        });
        return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
    }
    const method = init?.method ?? "GET";
    writes.push({ method, url: String(url), body: init?.body ? JSON.parse(init.body) : undefined });
    const env = reply(String(url), init);
    return new Response(JSON.stringify(env), { status: env.code, headers: { "Content-Type": "application/json" } });
};

const { queryClient, under } = await import("../../lib/use-fetch.ts");
const { startChanges } = await import("../../lib/changes.ts");
const { KIND_READS, OCELLUS_READS, readsOf } = await import("./api.ts");
const client = await import("./client.ts");

const settle = () => new Promise((resolve) => setTimeout(resolve, 20));
const stale = (url) => queryClient.getQueryState(["fetch", url])?.isInvalidated ?? false;

/** 页面上正在显示的几份 Ocellus 读数。 */
const READS = {
    resources: "/api/v1/resources?organization_id=3&limit=50&offset=0",
    resource: "/api/v1/resources/9",
    probes: "/api/v1/probes?resource_id=9&limit=20",
    exclusions: "/api/v1/exclusions?organization_id=3",
    overview: "/api/v1/overview",
    orgProbeSettings: "/api/v1/organizations/3/probe-settings",
    organizations: "/api/v1/organizations",
    fpIntakes: "/api/v1/fingerprints/intakes",
    fingerprints: "/api/v1/fingerprints?limit=50&offset=0",
    deletePreview: "/api/v1/organizations/3/delete-preview",
};
const seed = () => {
    for (const url of Object.values(READS)) queryClient.setQueryData(["fetch", url], { data: null, total: 0 });
};
const staleOnes = () =>
    Object.entries(READS)
        .filter(([, url]) => stale(url))
        .map(([name]) => name)
        .sort();

let stopChanges = () => {};
beforeEach(() => {
    queryClient.clear();
    writes = [];
    reply = () => ({ code: 200, data: null });
});
after(() => {
    stopChanges();
    queryClient.clear();
});

test("every entity kind maps to read prefixes; no kinds or an unknown kind means every Ocellus read", () => {
    assert.deepEqual(readsOf(undefined), OCELLUS_READS);
    assert.deepEqual(readsOf([]), OCELLUS_READS);
    assert.deepEqual(readsOf(["resource", "something_new"]), OCELLUS_READS);
    assert.deepEqual(readsOf(["organization"]), OCELLUS_READS);
    assert.deepEqual(readsOf(["probe_rule"]), ["/api/v1/probe-rules"]);
    const both = readsOf(["resource", "probe"]);
    assert.equal(new Set(both).size, both.length, "the union has no duplicates");
    for (const url of ["/api/v1/resources", "/api/v1/probes", "/api/v1/overview"]) assert.ok(both.includes(url));
    for (const kind of [
        "organization",
        "exclusion",
        "network",
        "host",
        "asset",
        "path",
        "fingerprint",
        "fingerprint_intake",
        "survey",
        "node",
        "probe",
        "probe_rule",
        "probe_settings",
        "bridge",
        "resource",
        "finding",
        "expkit_rule",
        "expkit_intake",
        "browser_session",
    ]) {
        assert.ok(KIND_READS[kind]?.length > 0, `${kind} has reads`);
        for (const prefix of KIND_READS[kind]) assert.ok(prefix.startsWith("/api/v1/"), `${kind}: ${prefix}`);
    }
    assert.ok(under(READS.orgProbeSettings, KIND_READS.probe_settings[1]));
    assert.ok(under(READS.deletePreview, "/api/v1/organizations/*/delete-preview"));
});

test("an ocellus fact refetches only the reads of the kinds it names; one without kinds refetches every Ocellus read", async () => {
    stopChanges = startChanges();
    await settle();
    pushFrame({ reset: true });
    await settle();

    seed();
    pushFrame({ facts: [{ topic: "ocellus", workspace: 3, what: ["resource"] }] });
    await settle();
    assert.deepEqual(staleOnes(), ["deletePreview", "overview", "probes", "resource", "resources"]);

    seed();
    pushFrame({ facts: [{ topic: "ocellus", workspace: 0, what: ["fingerprint_intake", "probe_settings"] }] });
    await settle();
    assert.deepEqual(staleOnes(), ["fpIntakes", "orgProbeSettings", "overview"]);

    seed();
    pushFrame({ facts: [{ topic: "ocellus", workspace: 3 }] });
    await settle();
    assert.deepEqual(staleOnes(), Object.keys(READS).sort());
});

test("assigning an ownerless network posts the organization and admit_hosts and refetches networks and hosts", async () => {
    queryClient.setQueryData(["fetch", "/api/v1/networks"], { data: [], total: 0 });
    queryClient.setQueryData(["fetch", "/api/v1/hosts?organization_id=3"], { data: [], total: 0 });
    reply = () => ({ code: 200, data: { network: { id: 7 }, assigned: true, admitted: 2, already: 0, refused: 1 } });
    const res = await client.assignNetwork(7, 3, true);
    assert.deepEqual(writes, [
        { method: "POST", url: "/api/v1/networks/7/assign", body: { organization_id: 3, admit_hosts: true } },
    ]);
    assert.equal(res.ok && res.data.refused, 1);
    assert.ok(stale("/api/v1/networks") && stale("/api/v1/hosts?organization_id=3"));
    assert.equal(client.networkOwnerless({ kind: "private" }), true);
    assert.equal(client.networkOwnerless({ kind: "private", organization_id: 3 }), false);
    assert.equal(client.networkOwnerless({ kind: "local" }), false);
    assert.equal(client.networkOwnerless({ kind: "public" }), false);
});

test("cancelling a survey or a probe posts to its cancel route without a body", async () => {
    queryClient.setQueryData(["fetch", "/api/v1/surveys/5"], { data: null, total: 0 });
    reply = () => ({ code: 200, data: { id: 5, status: "failed" } });
    assert.equal((await client.cancelSurvey(5)).ok, true);
    reply = () => ({ code: 409, key: "probe.finished", message: "probe 6 has already finished" });
    const probe = await client.cancelProbe(6);
    assert.equal(probe.ok, false);
    assert.equal(probe.key, "probe.finished");
    assert.deepEqual(writes, [
        { method: "POST", url: "/api/v1/surveys/5/cancel", body: undefined },
        { method: "POST", url: "/api/v1/probes/6/cancel", body: undefined },
    ]);
    assert.ok(stale("/api/v1/surveys/5"));
});

test("installing an intake pins the reviewed snapshot by sha256 and reads intake.snapshotChanged as a key", async () => {
    reply = () => ({ code: 201, data: { fingerprint: { id: 4, name: "Tomcat" }, overrode: false } });
    assert.equal((await client.installFingerprintIntake(901, "abc", false)).ok, true);
    reply = () => ({ code: 409, key: "intake.snapshotChanged", message: "review the current snapshot" });
    const changed = await client.installExpkitIntake(801, "def", true);
    assert.equal(changed.ok, false);
    assert.equal(changed.key, "intake.snapshotChanged");
    assert.deepEqual(writes, [
        {
            method: "POST",
            url: "/api/v1/fingerprints/intakes/901/install",
            body: { sha256: "abc", allow_override: false },
        },
        { method: "POST", url: "/api/v1/expkit/intakes/801/install", body: { sha256: "def", allow_override: true } },
    ]);
});

test("a duplicate resource answers 200 and the write says it is not new; skipped references read in words", async () => {
    reply = () => ({ code: 200, data: { id: 9, kind: "ssh", skipped: [{ ref: "10.0.0.5", reason: "excluded" }] } });
    const res = await client.createResource({ organization_id: 3, kind: "ssh", address: "10.0.0.5:22" });
    assert.equal(res.ok, true);
    assert.equal(res.created, false);
    assert.equal(writes[0].body.source_host_id, undefined);
    reply = () => ({ code: 201, data: { id: 10, kind: "ssh" } });
    assert.equal((await client.createResource({ organization_id: 3, kind: "ssh" })).created, true);
    // 词表替身没有这些 key：原样给（真词表里 excluded 与 network.ownerless 都有说法）
    assert.equal(client.skipReason({ ref: "x", reason: "made.up" }), "made.up");
});

test("writes follow the changed contracts: an asset POST has no mode, an exclusion PUT has no organization_id", async () => {
    await client.upsertAsset({ organization_id: 3, ip: "192.0.2.1", port: 80 });
    await client.saveExclusion(12, { organization_id: 3, pattern: "10.0.0.0/8", enabled: true });
    await client.saveExclusion(null, { organization_id: 3, pattern: "10.0.0.0/8" });
    await client.updateFinding(8, { asset_refs: ["app.example.com:443", "ocellus:host:4"] });
    assert.deepEqual(
        writes.map((w) => `${w.method} ${w.url}`),
        ["POST /api/v1/assets", "PUT /api/v1/exclusions/12", "POST /api/v1/exclusions", "PUT /api/v1/findings/8"],
    );
    assert.equal("organization_id" in writes[1].body, false);
    assert.equal(writes[2].body.organization_id, 3);
    assert.deepEqual(writes[3].body.asset_refs, ["app.example.com:443", "ocellus:host:4"]);
});
