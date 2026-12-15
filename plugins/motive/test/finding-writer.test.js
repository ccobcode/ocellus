import test from "node:test";
import assert from "node:assert/strict";
import { open } from "../src/db.js";
import { decide } from "../src/automator.js";
import { fakeHost, startPlugin } from "./host.js";

test("every role that creates resources can update them (bind the host, record a changed secret)", async (t) => {
    const plugin = await startPlugin(t);
    const { manifest } = await fakeHost(plugin);
    const creators = manifest.agent.roles.filter((role) => role.tools.includes("ocellus__resource_create"));
    for (const name of ["cp-assignee", "cp-auditor", "cp-recon"])
        assert.ok(
            creators.some((role) => role.name === name),
            `${name} creates resources`,
        );
    for (const role of creators)
        assert.ok(role.tools.includes("ocellus__resource_update"), `${role.name} has resource_update`);
});

test("writer slot: cp-writer (overwrite) exposes finding_update without finding_create or resource_create", async (t) => {
    const plugin = await startPlugin(t);
    const { manifest } = await fakeHost(plugin);
    const byName = Object.fromEntries(manifest.agent.roles.map((role) => [role.name, role]));

    for (const name of ["cp-writer"]) {
        const role = byName[name];
        assert.ok(role, `${name} declared`);
        assert.equal(role.icon, "file-pen", `${name} icon`);
        assert.ok(role.tools.includes("ocellus__finding_get"), `${name} has finding_get`);
        assert.ok(role.tools.includes("ocellus__finding_update"), `${name} has finding_update`);
        assert.ok(role.tools.includes("motive__knowledge_get"), `${name} has knowledge_get`);
        assert.ok(!role.tools.includes("ocellus__resource_create"), `${name} excludes resource_create`);
        assert.ok(!role.tools.includes("ocellus__finding_create"), `${name} excludes finding_create`);
        assert.ok(!role.tools.includes("motive__knowledge_create"), `${name} excludes motive write tools`);
    }

    const { templates } = await plugin.request("team.templates", { automator: "automator" });
    const cpWriter = templates
        .find((item) => item.id === "cyber-proactive")
        .roles.find((r) => r.name === "motive:cp-writer");
    assert.equal(cpWriter.overwrite, true);
});

test("draft finding synced to Motive dispatches only the owning team's writer role, nudges if still draft, settles once confirmed and stops the writer once it leaves draft; an unowned draft goes to the first team that claims it", async (t) => {
    const plugin = await startPlugin(t);
    const store = await open(plugin.db, 11);
    const k1 = await store.createKnowledge({
        claim: "GET /api/orders?sort=1/0 返回 SQL 语法错误",
        createdBy: { kind: "session", id: "21" },
    });

    const session21 = { kind: "session", id: "21", session_id: 21, team_id: 2 };
    await store.syncOcellus({
        items: [
            {
                op: "upsert",
                node_id: "ocellus:finding:99",
                node_type: "finding",
                key: "ocellus:finding:99",
                summary: "Raw SQLi draft",
                status: "draft",
                detail_ref: { source: "ocellus", type: "finding", id: 99, tool: "ocellus__finding_get" },
                payload: {
                    ocellus_id: 99,
                    team_id: 2,
                    title: "Raw SQLi draft",
                    severity: "high",
                    category: "sqli",
                    summary: "sort 参数拼接导致 SQL 注入",
                },
                origin: { actor: session21, refs: { basis: [k1], concludes: [] } },
            },
        ],
        signals: [
            { key: "ocellus:journal:1", kind: "finding.created", node_id: "ocellus:finding:99", actor: session21 },
        ],
    });

    // 其他团队 (team 3, cyber-proactive) 不会抢领属于 team 2 的草稿
    const otherActions = await decide(store.forTeam(3, "cyber-proactive"), {
        team: { id: 3, workspace_id: 11, template: "cyber-proactive" },
        sessions: [],
    });
    assert.equal(
        otherActions.some((a) => String(a.label ?? "").startsWith("write:")),
        false,
        "非归属团队不派生 writer 会话",
    );

    // 归属团队 (team 2, cyber-proactive) 派生 motive:cp-writer
    const cpStore = store.forTeam(2, "cyber-proactive");
    const firstActions = await decide(cpStore, {
        team: { id: 2, workspace_id: 11, template: "cyber-proactive" },
        sessions: [],
    });
    const start = firstActions.find((a) => a.type === "start_session" && a.label === "write:ocellus:finding:99");
    assert.ok(start, "派生 write:ocellus:finding:99 会话");
    assert.equal(start.role, "motive:cp-writer");
    assert.match(start.input, /"ocellus_finding_id":99/);
    assert.match(start.input, /SQL 语法错误/);

    // writer 停下但仍是 draft 时收到催办
    const nudgeActions = await decide(cpStore, {
        team: { id: 2, workspace_id: 11, template: "cyber-proactive" },
        sessions: [
            {
                label: "write:ocellus:finding:99",
                session_id: 501,
                role: "motive:cp-writer",
                status: "stopped",
                round: 1,
                end_reason: "natural",
            },
        ],
    });
    const nudge = nudgeActions.find((a) => a.type === "send" && a.label === "write:ocellus:finding:99");
    assert.ok(nudge, "仍是 draft 时催办");
    assert.match(nudge.text, /id "99"/);

    // 成稿回填为 confirmed 后不再催办
    await store.syncOcellus({
        items: [
            {
                op: "upsert",
                node_id: "ocellus:finding:99",
                node_type: "finding",
                key: "ocellus:finding:99",
                summary: "orders 接口 sort 参数 SQL 注入",
                status: "confirmed",
                detail_ref: { source: "ocellus", type: "finding", id: 99, tool: "ocellus__finding_get" },
                payload: {
                    ocellus_id: 99,
                    title: "orders 接口 sort 参数 SQL 注入",
                    severity: "high",
                    category: "sqli",
                    summary: "订单查询接口未白名单校验 sort 参数导致 SQL 注入.",
                },
            },
        ],
    });
    const settledActions = await decide(cpStore, {
        team: { id: 2, workspace_id: 11, template: "cyber-proactive" },
        sessions: [
            {
                label: "write:ocellus:finding:99",
                session_id: 501,
                role: "motive:cp-writer",
                status: "stopped",
                round: 2,
                end_reason: "natural",
            },
        ],
    });
    assert.equal(
        settledActions.some((a) => a.label === "write:ocellus:finding:99"),
        false,
        "confirmed 后不再派发或催办",
    );
    // 人工在控制台定论后, 仍在跑的成稿会话被停下, 不会再改写人工结论
    const decidedActions = await decide(cpStore, {
        team: { id: 2, workspace_id: 11, template: "cyber-proactive" },
        sessions: [
            {
                label: "write:ocellus:finding:99",
                session_id: 501,
                role: "motive:cp-writer",
                status: "running",
                round: 2,
            },
        ],
    });
    assert.ok(
        decidedActions.some((a) => a.type === "stop_session" && a.label === "write:ocellus:finding:99"),
        "离开草稿态后停止成稿会话",
    );

    // 独立会话 (无 team_id) 提交的 draft 由首个来对账且有成稿职能的团队认领
    const session88 = { kind: "session", id: "88", session_id: 88 };
    await store.syncOcellus({
        items: [
            {
                op: "upsert",
                node_id: "ocellus:finding:100",
                node_type: "finding",
                key: "ocellus:finding:100",
                summary: "Standalone draft",
                status: "draft",
                detail_ref: { source: "ocellus", type: "finding", id: 100, tool: "ocellus__finding_get" },
                payload: { ocellus_id: 100, title: "Standalone draft", severity: "medium", summary: "Unscoped draft" },
                origin: { actor: session88 },
            },
        ],
        signals: [
            { key: "ocellus:journal:2", kind: "finding.created", node_id: "ocellus:finding:100", actor: session88 },
        ],
    });
    const defaultActions = await decide(store.forTeam(1, "cyber-proactive"), {
        team: { id: 1, workspace_id: 11, template: "cyber-proactive" },
        sessions: [],
    });
    const defaultStart = defaultActions.find(
        (a) => a.type === "start_session" && a.label === "write:ocellus:finding:100",
    );
    assert.ok(defaultStart);
    assert.equal(defaultStart.role, "motive:cp-writer");
    const laterActions = await decide(store.forTeam(4, "cyber-proactive"), {
        team: { id: 4, workspace_id: 11, template: "cyber-proactive" },
        sessions: [],
    });
    assert.equal(
        laterActions.some((a) => a.label === "write:ocellus:finding:100"),
        false,
        "已被团队 1 认领的草稿不再由其他团队成稿",
    );

    await store.close();
});
