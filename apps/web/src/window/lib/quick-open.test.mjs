// 命令面板的快速打开 (quick-open.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { openHref, pick, searchOrder } from "./quick-open.ts";

test("opened addresses: workspaces and sessions go to their own views", () => {
    assert.equal(openHref("workspace", 9, 9), "/organizations/9");
    assert.equal(openHref("session", 9, 40), "/organizations/9/sessions/40");
});

test("one kind of result: the title contains the query ignoring case, the current workspace first, the rest keep their order", () => {
    const rows = [
        { title: "Login 页", workspaceID: 2 },
        { title: "登录接口", workspaceID: 9 },
        { title: "无关", workspaceID: 9 },
        { title: "SSO login", workspaceID: 9 },
        { title: "login 重试", workspaceID: 3 },
    ];
    const got = (q, current, limit = 10) => pick(rows, q, current, limit).map((r) => r.title);
    assert.deepEqual(got("LOGIN", 9), ["SSO login", "Login 页", "login 重试"]);
    assert.deepEqual(got("login", 0), ["Login 页", "SSO login", "login 重试"]);
    assert.deepEqual(got("login", 9, 2), ["SSO login", "Login 页"]);
    // 查询为空时不筛, 只排先后 (服务端已经筛过的会话与插件条目)
    assert.deepEqual(got("  ", 3, 2), ["login 重试", "Login 页"]);
    assert.equal(rows[0].title, "Login 页", "不改传进来的数组");
});

test("the order workspaces are searched in: the current one, then the rest of the list; deduplicated, only those in the list", () => {
    assert.deepEqual(searchOrder(9, [1, 2, 3, 4, 9], 4), [9, 1, 2, 3]);
    assert.deepEqual(searchOrder(0, [5, 6, 7], 2), [5, 6]);
    assert.deepEqual(searchOrder(9, [], 3), []);
});
