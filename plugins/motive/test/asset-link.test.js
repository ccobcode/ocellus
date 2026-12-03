// motive__asset_link: 把组织名下的主机或其上的资产连到任务; 资产节点不在时照主机桩列出的那一项建出来.
import test from "node:test";
import assert from "node:assert/strict";
import { freshStore } from "./pg.js";
import { assetTools } from "../src/tools/assets.js";
import { forModel } from "../src/codes.js";
import { AUTOMATOR_ACTOR } from "../src/model.js";
import { parseAssetTarget } from "../src/store-records.js";
import { createGoal, fixtureHost } from "./fixtures.js";

test("parseAssetTarget reads asset IDs, URLs, host:port and bare hosts", () => {
    assert.deepEqual(parseAssetTarget("12"), { assetID: 12 });
    assert.deepEqual(parseAssetTarget("#12"), { assetID: 12 });
    assert.deepEqual(parseAssetTarget("ocellus:asset:12"), { assetID: 12 });
    assert.equal(parseAssetTarget("ocellus:host:3"), null);
    assert.deepEqual(parseAssetTarget("https://App.Example.com/login"), { host: "app.example.com", port: 443 });
    assert.deepEqual(parseAssetTarget("http://10.0.0.1:8080/"), { host: "10.0.0.1", port: 8080 });
    assert.deepEqual(parseAssetTarget("[2001:db8::1]:443"), { host: "2001:db8::1", port: 443 });
    assert.deepEqual(parseAssetTarget("example.com:8443"), { host: "example.com", port: 8443 });
    assert.deepEqual(parseAssetTarget("Example.com."), { host: "example.com" });
    assert.deepEqual(parseAssetTarget("2001:db8::1"), { host: "2001:db8::1" });
    assert.equal(parseAssetTarget("not a host"), null);
});

test("motive__asset_link links a host by name or code and an asset by URL, host:port or asset ID, creating the asset node under its host; unknown targets point at ocellus__host_register", async (t) => {
    const store = await freshStore();
    t.after(async () => await store.close());
    const stores = { for: () => store };
    const [tool] = forModel(stores, assetTools(stores));
    const goalID = await createGoal(store, { title: "Map example.com" });
    const { taskID, dispatchID } = await store.createTaskWithDispatch({
        subject: "Map",
        action: "Map",
        reason: "Need hosts",
        role: "assignee",
        goalID,
        summary: "Map",
        createdBy: { kind: "session", id: "10", role: "planner" },
    });
    const env = {
        workspace_id: 1,
        session_id: 71,
        automator: AUTOMATOR_ACTOR.id,
        label: (await store.dispatchByID(dispatchID)).label,
    };
    const domain = await fixtureHost(store, goalID, "example.com", {
        assets: [
            { id: 12, kind: "site", label: "example.com:443", port: 443, protocol: "https" },
            { id: 13, kind: "site", label: "example.com:8443", port: 8443, protocol: "https" },
        ],
    });
    const ip = await fixtureHost(store, goalID, "93.184.216.34", {
        assets: [{ id: 20, kind: "endpoint", label: "93.184.216.34:22", port: 22, protocol: "ssh" }],
    });
    const linked = async () =>
        (await store.relations({ target: taskID, kind: "asset_ref" })).map((r) => [r.sourceNodeID, r.reason]);

    assert.match(
        await tool.call({}, { target: "Example.com." }, env),
        /^Linked host "example\.com" \(s1\) to task "Map" \(t1\)\.$/,
    );
    await tool.call({}, { target: await store.codeOf(ip) }, env);
    assert.match(
        await tool.call({}, { target: "https://example.com/login" }, env),
        /^Linked asset "example\.com:443" \(u1\) to /,
    );
    await tool.call({}, { target: "ocellus:asset:20" }, env);
    await tool.call({}, { target: "example.com:8443", description: "admin panel" }, env);
    assert.deepEqual(await linked(), [
        [domain, ""],
        [ip, ""],
        ["ocellus:asset:12", ""],
        ["ocellus:asset:20", ""],
        ["ocellus:asset:13", "admin panel"],
    ]);
    assert.deepEqual(
        (await store.relations({ kind: "has_asset" })).map((r) => [r.sourceNodeID, r.targetNodeID]),
        [
            [domain, "ocellus:asset:12"],
            [ip, "ocellus:asset:20"],
            [domain, "ocellus:asset:13"],
        ],
    );
    const asset = await store.assetByID("ocellus:asset:12");
    assert.deepEqual(
        [asset.summary, asset.host, asset.port, asset.protocol, asset.detailRef.tool],
        ["example.com:443", "example.com", 443, "https", "ocellus__asset_get"],
    );
    // 再连一次同一个资产: 不重复建节点与关系
    await tool.call({}, { target: "12" }, env);
    assert.equal((await store.assets()).length, 3);
    assert.equal((await linked()).length, 5);

    await assert.rejects(tool.call({}, { target: "unknown.test" }, env), /ocellus__host_register/);
    await assert.rejects(tool.call({}, { target: "example.com:9999" }, env), /no known asset on port 9999/);
    await assert.rejects(tool.call({}, { target: goalID }, env), /has type goal\. Expected host or asset/);

    // planner 没有在办的任务: 必须给 task_id
    await store.addPlanner();
    const planner = { workspace_id: 1, session_id: 10, automator: AUTOMATOR_ACTOR.id, label: "planner" };
    await assert.rejects(tool.call({}, { target: "example.com" }, planner), /task_id is required/);
    await tool.call({}, { target: "example.com:8443", task_id: await store.codeOf(taskID) }, planner);

    // 预登记进组织且尚未连到目标的主机: 经 motive__asset_link 或 knownAssetRefs 触达后幂等补连 goal -has_host-> host
    const prescoped = await fixtureHost(store, null, "prescoped.example.com", {
        assets: [{ id: 30, kind: "site", label: "prescoped.example.com:443", port: 443, protocol: "https" }],
    });
    assert.equal((await store.relations({ source: goalID, kind: "has_host", target: prescoped })).length, 0);
    await tool.call({}, { target: "https://prescoped.example.com/admin" }, env);
    assert.equal((await store.relations({ source: goalID, kind: "has_host", target: prescoped })).length, 1);
    await tool.call({}, { target: "prescoped.example.com" }, env);
    assert.equal((await store.relations({ source: goalID, kind: "has_host", target: prescoped })).length, 1);

    // knownAssetRefs 统一支持短编号, host:port, URL 与裸主机, 未知引用记入 notes
    const known = await store.knownAssetRefs([
        "prescoped.example.com:443",
        "https://prescoped.example.com/",
        "prescoped.example.com",
        "missing.example.test",
    ]);
    assert.deepEqual(known.ids, ["ocellus:asset:30", prescoped]);
    assert.equal(known.notes.length, 1);
    assert.match(known.notes[0], /^asset_refs: omitted missing\.example\.test/);
});
