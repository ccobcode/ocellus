// 读缓存，写后失效与定时重取（use-fetch.ts、use-list.ts）：node --test 直接跑（Node 去掉类型）。
// 直接用缓存（QueryClient）与 observer 测，不渲染组件。@/ 别名解析到 apps/web/src，词表换成替身（只认 errors.auth.badCaptcha，别的原样给 key），组件库也是（这里不渲染，只用到名字）。
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { after, afterEach, beforeEach, mock, test } from "node:test";

const SRC = new URL("../", import.meta.url);
const stubs = {
    "@/i18n": 'export const tNow = (key) => (key === "errors.auth.badCaptcha" ? "localized" : key);',
    "@ocellus/design": "export const useDesign = () => ({}); export const useKeptState = () => [];",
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

// 浏览器里的读缓存：有 window 才定时；页面可见与否看 document
globalThis.window = globalThis;
const page = Object.assign(new EventTarget(), { hidden: false, visibilityState: "visible" });
globalThis.document = page;
const setHidden = (hidden) => {
    page.hidden = hidden;
    page.visibilityState = hidden ? "hidden" : "visible";
    page.dispatchEvent(new Event("visibilitychange"));
};

const { QueryObserver, QueriesObserver } = await import("@tanstack/react-query");
const { fetchQuery, queryClient, refetchWhere, under } = await import("./use-fetch.ts");
const { command, deleteRow, saveRow } = await import("./use-list.ts");
const { onUnauthorized } = await import("./console.ts");

/** 假的宿主：记下每个请求（方法 与 URL），按 reply 回信封（HTTP 状态同信封的 code）。 */
let requests = [];
let reply = () => ({ code: 200, data: null });
globalThis.fetch = async (url, init) => {
    requests.push(`${init?.method ?? "GET"} ${url}`);
    const env = reply(url, init);
    return new Response(JSON.stringify(env), { status: env.code, headers: { "Content-Type": "application/json" } });
};

const settle = () => new Promise((resolve) => setImmediate(resolve));
const stale = (key) => queryClient.getQueryState(key)?.isInvalidated ?? false;

beforeEach(() => {
    queryClient.clear();
    requests = [];
    reply = () => ({ code: 200, data: null });
    setHidden(false);
});
afterEach(() => mock.timers.reset());
// 缓存里没人用的条目留着回收的定时：清掉，进程才退得出来
after(() => queryClient.clear());

test("a prefix covers the URL itself, its sub-paths and its query, and a * segment covers any one segment", () => {
    const sessions = "/api/v1/agent/sessions/12";
    assert.ok(under(sessions, sessions));
    assert.ok(under(`${sessions}/usage`, sessions));
    assert.ok(under(`${sessions}?archived=true`, sessions));
    assert.ok(!under("/api/v1/agent/sessions/123", sessions));
    assert.ok(under("/api/v1/agent/sessions?limit=5", "/api/v1/agent/sessions?"));
    assert.ok(!under("/api/v1/agent/sessions/12", "/api/v1/agent/sessions?"));
    assert.ok(under("/api/v1/agent/workspaces/7/goals", "/api/v1/agent/workspaces/*/goals"));
    assert.ok(under("/api/v1/agent/workspaces/7/tasks?status=ready", "/api/v1/agent/workspaces/*/tasks"));
    assert.ok(!under("/api/v1/agent/workspaces/7/automators", "/api/v1/agent/workspaces/*/goals"));
    assert.ok(!under("/api/v1/agent/workspaces/7/8/goals", "/api/v1/agent/workspaces/*/goals"));
    assert.ok(under("/api/v1/editor/workspaces/3/files?path=src", "/api/v1/editor/workspaces/3/files?"));
    assert.ok(!under("/api/v1/editor/workspaces/3/files/raw", "/api/v1/editor/workspaces/3/files?"));
});

test("refetchWhere hits the useFetch, useList and useFetchMany entries under the prefixes and nothing else", () => {
    const single = ["fetch", "/api/v1/agent/workspaces/7/goals"];
    const page = ["list", "/api/v1/agent/workspaces/7/tasks?status=ready&limit=20&offset=0"];
    const many = fetchQuery("/api/v1/agent/overview").queryKey;
    const other = ["fetch", "/api/v1/agent/workspaces/7/automators"];
    for (const key of [single, page, many, other]) queryClient.setQueryData(key, { data: [], total: 0 });
    refetchWhere(["/api/v1/agent/workspaces/*/goals", "/api/v1/agent/workspaces/*/tasks", "/api/v1/agent/overview"]);
    assert.deepEqual([single, page, many, other].map(stale), [true, true, true, false]);
});

test("useFetchMany and useFetch reading the same URL share one entry and one request", async () => {
    const url = "/api/v1/editor/workspaces/3/git/status?repo=a";
    reply = () => ({ code: 200, data: { branch: "main" } });
    // useFetch 的那一份与 useFetchMany 的各份都是 fetchQuery(url)：键 ["fetch"，url]
    const single = new QueryObserver(queryClient, fetchQuery(url));
    const many = new QueriesObserver(queryClient, [
        fetchQuery(url),
        fetchQuery("/api/v1/editor/workspaces/3/git/status?repo=b"),
    ]);
    const stops = [single.subscribe(() => {}), many.subscribe(() => {})];
    await settle();
    assert.deepEqual(
        requests.filter((r) => r.endsWith("repo=a")),
        [`GET ${url}`],
    );
    assert.equal(requests.length, 2);
    assert.deepEqual(single.getCurrentResult().data, many.getCurrentResult()[0].data);
    for (const stop of stops) stop();
});

test("a refetch interval skips while the page is hidden", async () => {
    mock.timers.enable({ apis: ["setInterval"] });
    const observer = new QueryObserver(queryClient, { ...fetchQuery("/api/v1/surveys"), refetchInterval: 1000 });
    const stop = observer.subscribe(() => {});
    await settle();
    assert.deepEqual(requests, ["GET /api/v1/surveys"]);
    setHidden(true);
    mock.timers.tick(3000);
    await settle();
    assert.equal(requests.length, 1);
    setHidden(false);
    mock.timers.tick(1000);
    await settle();
    assert.equal(requests.length, 2);
    stop();
});

test("write functions invalidate their refetch prefixes on success only", async () => {
    const goals = ["fetch", "/api/v1/agent/workspaces/7/goals"];
    const GOALS = ["/api/v1/agent/workspaces/*/goals"];
    const seed = () => queryClient.setQueryData(goals, { data: [], total: 0 });

    reply = () => ({ code: 409, message: "not failed" });
    seed();
    const failed = await command("/api/v1/agent/tasks/1/retry", "POST", {}, { refetch: GOALS });
    assert.deepEqual(failed, { ok: false, code: 409, message: "not failed" });
    seed();
    const unsaved = await saveRow("/api/v1/agent/goals/1", "PATCH", {}, { refetch: GOALS });
    assert.equal(unsaved.message, "list.saveFailed");
    assert.equal(stale(goals), false);

    reply = () => ({ code: 200, data: { id: 1 } });
    for (const write of [
        () => command("/api/v1/agent/tasks/1/retry", "POST", {}, { refetch: GOALS }),
        () => saveRow("/api/v1/agent/goals/1", "PATCH", {}, { refetch: GOALS }),
        () => deleteRow("/api/v1/agent/goals/1", { refetch: GOALS, keepalive: true }),
    ]) {
        seed();
        assert.equal((await write()).ok, true);
        assert.equal(stale(goals), true);
    }
});

test("a write tells a new row (201) from an existing one (200) and keeps the error key of a failure", async () => {
    reply = () => ({ code: 201, data: { id: 1 } });
    assert.deepEqual(await saveRow("/api/v1/resources", "POST", {}), { ok: true, data: { id: 1 }, created: true });
    reply = () => ({ code: 200, data: { id: 1 } });
    assert.deepEqual(await saveRow("/api/v1/resources", "POST", {}), { ok: true, data: { id: 1 }, created: false });
    reply = () => ({ code: 409, key: "intake.snapshotChanged", message: "review again" });
    const res = await command("/api/v1/fingerprints/intakes/1/install", "POST", {});
    assert.equal(res.ok, false);
    assert.equal(res.key, "intake.snapshotChanged");
});

test("an error with a dictionary key reads in the console's language, one without keeps the host's text", async () => {
    reply = () => ({ code: 400, key: "auth.badCaptcha", message: "captcha is wrong or expired" });
    assert.equal((await command("/api/v1/auth/login", "POST", {})).message, "localized");
    reply = () => ({ code: 400, key: "auth.unknown", message: "server text" });
    assert.equal((await command("/api/v1/auth/login", "POST", {})).message, "server text");
});

test("a 401 signs the console out, except from the sign-in endpoints where it answers the attempt", async () => {
    let signedOut = 0;
    onUnauthorized(() => signedOut++);
    reply = () => ({ code: 401, key: "auth.badCredentials", message: "incorrect username or password" });
    const wrong = await command("/api/v1/auth/login", "POST", {});
    assert.deepEqual(wrong, {
        ok: false,
        code: 401,
        message: "incorrect username or password",
        key: "auth.badCredentials",
    });
    assert.equal(signedOut, 0);
    await command("/api/v1/findings/1", "POST", {});
    assert.equal(signedOut, 1);
});
