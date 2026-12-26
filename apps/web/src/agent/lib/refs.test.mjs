// 引用存储（refs.ts）：node --test 直接跑（Node 去掉类型）。直接用缓存的 observer 测，不渲染组件；@/ 别名解析到 apps/web/src。
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { after, beforeEach, test } from "node:test";

const SRC = new URL("../../", import.meta.url);
registerHooks({
    resolve(specifier, context, next) {
        if (specifier === "@/i18n") {
            return { url: "data:text/javascript,export const tNow = (key) => key;", shortCircuit: true };
        }
        if (specifier.startsWith("@/")) return next(new URL(`${specifier.slice(2)}.ts`, SRC).href, context);
        if (specifier.startsWith(".") && !/\.\w+$/.test(specifier)) return next(`${specifier}.ts`, context);
        return next(specifier, context);
    },
});

globalThis.window = globalThis;
globalThis.document = Object.assign(new EventTarget(), { hidden: false, visibilityState: "visible" });

const { QueryObserver } = await import("@tanstack/react-query");
const { queryClient, refetchWhere } = await import("../../lib/use-fetch.ts");
const { refFacts, refLabel, refQuery, seedRefs } = await import("./refs.ts");

/** 假的宿主：记下每个请求的地址，按引用回答 known 里有的（读不到的是 null），不在 known 里的不答。 */
let requests = [];
let known = {};
globalThis.fetch = async (url) => {
    requests.push(decodeURIComponent(String(url)));
    const refs = {};
    for (const ref of new URL(String(url), "http://x").searchParams.getAll("ref"))
        if (ref in known) refs[ref] = known[ref];
    return new Response(JSON.stringify({ code: 200, data: { refs } }), {
        headers: { "Content-Type": "application/json" },
    });
};

const observers = [];
/** 一个标签：订阅这个引用（同 useRefEntry 的那一份），返回它眼下的结果。 */
function chip(workspaceID, kind, key) {
    const o = new QueryObserver(queryClient, refQuery(workspaceID, kind, key));
    observers.push(o.subscribe(() => {}));
    return () => o.getCurrentResult();
}
const frame = () => new Promise((resolve) => setTimeout(resolve, 40));

beforeEach(() => {
    for (const off of observers.splice(0)) off();
    queryClient.clear();
    requests = [];
    known = {
        "kit/note:n1": { label: "笔记一", meta: { state: "open" } },
        "kit/note:n2": { label: "笔记二" },
        "kit/note:n6": null,
        "session:4": { label: "会话四" },
        "workspace:7": { label: "工作空间七", meta: { system: false } },
    };
});
after(() => {
    for (const off of observers.splice(0)) off();
    queryClient.clear();
});

test("the tags drawn in one frame are read in one request per workspace; workspaces and sessions are read without a workspace", async () => {
    const first = chip(3, "kit/note", "n1");
    const second = chip(3, "kit/note", "n2");
    const gone = chip(3, "kit/note", "n6");
    const ws = chip(3, "workspace", "7");
    const sameWS = chip(9, "workspace", "7");
    chip(3, "session", "4");
    chip(0, "kit/note", "n1");
    await frame();
    assert.deepEqual(requests.sort(), [
        "/api/v1/agent/refs?ref=workspace:7&ref=session:4",
        "/api/v1/agent/refs?workspace=3&ref=kit/note:n1&ref=kit/note:n2&ref=kit/note:n6",
    ]);
    assert.deepEqual(first().data.data, { label: "笔记一", meta: { state: "open" } });
    assert.deepEqual(second().data.data, { label: "笔记二" });
    assert.equal(gone().data.data, null, "a ref the host cannot read is null (the tag greys out)");
    assert.equal(ws().data, sameWS().data, "a workspace ref is one entry whichever workspace draws it");
    assert.equal(refLabel("kit/note", "n1"), "笔记一");
});

test("a ref the host does not answer fails, and is read again the next time it is drawn", async () => {
    const missing = chip(3, "kit/note", "n9");
    await frame();
    assert.ok(missing().error, "no answer is not the same as 'cannot be read'");
    known["kit/note:n9"] = { label: "九" };
    for (const off of observers.splice(0)) off();
    requests = [];
    const again = chip(3, "kit/note", "n9");
    await frame();
    assert.equal(requests.length, 1);
    assert.deepEqual(again().data.data, { label: "九" });
});

test("refs that came with a page are not read again", async () => {
    seedRefs(3, { "kit/note:n1": { label: "笔记一" }, "kit/note:n6": null, "workspace:7": { label: "工作空间七" } });
    const note = chip(3, "kit/note", "n1");
    const gone = chip(3, "kit/note", "n6");
    const ws = chip(5, "workspace", "7");
    await frame();
    assert.deepEqual(requests, []);
    assert.deepEqual(note().data.data, { label: "笔记一" });
    assert.equal(gone().data.data, null);
    assert.deepEqual(ws().data.data, { label: "工作空间七" });
});

test("a fact re-reads only the refs it can touch, in one request", async () => {
    const note = chip(3, "kit/note", "n1");
    chip(3, "kit/note", "n2");
    chip(3, "workspace", "7");
    const elsewhere = chip(4, "kit/note", "n1");
    await frame();
    requests = [];
    known["kit/note:n1"] = { label: "笔记一 (改)" };
    refetchWhere(refFacts.plugin({ topic: "plugin", plugin: "kit", workspace: 3 }));
    await frame();
    assert.deepEqual(requests, ["/api/v1/agent/refs?workspace=3&ref=kit/note:n1&ref=kit/note:n2"]);
    assert.deepEqual(note().data.data, { label: "笔记一 (改)" });
    assert.notDeepEqual(elsewhere().data.data, { label: "笔记一 (改)" }, "another workspace's entry is not touched");

    requests = [];
    refetchWhere(refFacts.workspaces({ topic: "workspaces" }));
    await frame();
    assert.deepEqual(requests.sort(), ["/api/v1/agent/refs?ref=workspace:7"]);

    chip(3, "session", "4");
    await frame();
    requests = [];
    assert.equal(refFacts.session({ topic: "session", id: 4, what: ["round"] }), undefined);
    refetchWhere(refFacts.session({ topic: "session", id: 4, what: ["row"] }));
    await frame();
    assert.deepEqual(requests, ["/api/v1/agent/refs?ref=session:4"], "a renamed session is read again");
});
