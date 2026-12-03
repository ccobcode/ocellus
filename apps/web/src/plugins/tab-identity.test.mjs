// 插件标签的身份 (tab-identity.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";

const { pluginTabKey, withShared } = await import("./tab-identity.ts");

const views = [
    { plugin: "motive", key: "node", label: "节点详情", shared_tab: true },
    { plugin: "motive", key: "graph-goal", label: "Graph" },
];

test("opening a plugin tab takes sharing from the server's view list, and the key follows only the stored tab", () => {
    const node = withShared({ plugin: "motive", view: "node", id: "n7", title: "节点 7" }, views);
    const graph = withShared({ plugin: "motive", view: "graph-goal", id: "3", title: "Graph" }, views);
    assert.equal(node.shared, true);
    assert.equal(graph.shared, false);
    assert.equal(pluginTabKey(node), "p:motive/node");
    assert.equal(pluginTabKey(graph), "p:motive/graph-goal/3");
    // 名单还没取到: 不共用
    assert.equal(withShared({ plugin: "motive", view: "node", id: "n7", title: "" }, undefined).shared, false);
});

test("a tab restored from memory keeps its key whether or not the plugin's frontend has loaded", () => {
    const stored = JSON.parse(
        JSON.stringify(withShared({ plugin: "motive", view: "node", id: "n7", title: "节点 7" }, views)),
    );
    assert.equal(pluginTabKey(stored), "p:motive/node");
    // 存下的旧标签没有 shared: 不共用
    assert.equal(pluginTabKey({ plugin: "motive", view: "node", id: "n7", title: "" }), "p:motive/node/n7");
});
