// 去过的地方 (places.ts): node --test 直接跑 (Node 去掉类型); 地址读 window.location, 这里给一个假的.
import assert from "node:assert/strict";
import { test } from "node:test";

const at = (href) => {
    const url = new URL(href, "http://x");
    globalThis.window = { location: { pathname: url.pathname, search: url.search } };
};
at("/overview");
const { forgetTabs, goBack, notePlace, takeWantedTab } = await import("./places.ts");

/** 照用户的走法: 到一个地址 (路由先记, 有标签的页再补上标签). */
const visit = (href, workspaceID = 0, tab = null) => {
    at(href);
    notePlace({ href, workspaceID: 0, tab: null });
    if (tab !== null) notePlace({ href, workspaceID, tab });
};

test("back walks addresses and tabs, merging the route's note with the tab's, skipping closed tabs", () => {
    visit("/overview");
    visit("/organizations/9/sessions/1", 9, "view");
    notePlace({ href: "/organizations/9/sessions/1", workspaceID: 9, tab: "plugin:3" });
    notePlace({ href: "/organizations/9/sessions/1", workspaceID: 9, tab: "file:a" });
    visit("/organizations/9/sessions/2", 9, "view");

    const went = [];
    const go = (href) => {
        went.push(href);
        at(href);
    };
    // 换了地址: 跳过去, 那个工作空间的标签切到当时在看的
    assert.ok(goBack(go));
    assert.deepEqual(went, ["/organizations/9/sessions/1"]);
    assert.equal(takeWantedTab(9), "file:a");
    notePlace({ href: "/organizations/9/sessions/1", workspaceID: 9, tab: "file:a" });

    // 关掉的标签不再回去; 地址相同时不跳, 由标签原地切
    forgetTabs(9, new Set(["plugin:3"]));
    assert.ok(goBack(go));
    assert.equal(went.length, 1);
    assert.equal(takeWantedTab(9), "view");
    notePlace({ href: "/organizations/9/sessions/1", workspaceID: 9, tab: "view" });

    assert.ok(goBack(go));
    assert.deepEqual(went.at(-1), "/overview");
    assert.equal(takeWantedTab(9), null);
    notePlace({ href: "/overview", workspaceID: 0, tab: null });
    assert.equal(goBack(go), false);
});

test("a redirect's first address is not kept", () => {
    at("/settings/appearance");
    notePlace({ href: "/settings", workspaceID: 0, tab: null });
    notePlace({ href: "/settings/appearance", workspaceID: 0, tab: null });
    at("/organizations");
    notePlace({ href: "/organizations", workspaceID: 0, tab: null });
    const went = [];
    assert.ok(goBack((href) => went.push(href)));
    assert.deepEqual(went, ["/settings/appearance"]);
});

test("browser back to the immediately preceding address pops the top place instead of stacking duplicates", () => {
    visit("/organizations/9/sessions/10", 9, "view");
    visit("/organizations/9/findings", 9, "view");
    // Browser back returns to session=10: route records tab=null first, then workspace-tabs records tab="view"
    visit("/organizations/9/sessions/10", 9, "view");
    const went = [];
    assert.ok(goBack((href) => went.push(href)));
    assert.notEqual(went[0], "/organizations/9/findings");
});
