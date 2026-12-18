// 时间线的分类与成链 (classify.ts, chain.ts): node --test 直接跑 (Node 去掉类型).
import assert from "node:assert/strict";
import { test } from "node:test";
import { classify, liveItems } from "./classify.ts";
import { roundsOf, withLive } from "./chain.ts";

const at = "2026-11-18T00:00:00Z";
const deps = {
    user: (input) => input === "user" || input === "schedule",
    standalone: (tool) => tool === "Write" || tool === "Edit" || tool === "AskUserQuestion",
    inputField: (source) => ["skills", "attachments", "schedules", "peers"].includes(source),
};
const placement = {
    user: "breaks",
    developer: "breaks",
    reply: "breaks",
    step: "step",
    tool: "breaks",
    status: "group",
    reminder: "group",
};
const chainDeps = { placement: (c) => placement[c], spawns: (tool) => tool === "SessionSpawn" };
const text = (t, origin) => ({ type: "text", text: t, ...(origin ? { origin } : {}) });
const msg = (seq, round, role, parts, extra = {}) => ({
    session_id: 1,
    seq,
    round,
    role,
    parts,
    created_at: at,
    ...extra,
});
const call = (id, name, input = {}) => ({ type: "tool_call", tool_use_id: id, name, input });
const result = (id, output) => ({ type: "tool_result", tool_use_id: id, output });

test("every message lands in exactly one of the seven categories by its standard shape", () => {
    const messages = [
        msg(
            0,
            1,
            "user",
            [text("<system-reminder>env</system-reminder>", { source: "environment", op: "baseline" }), text("hi")],
            {
                kind: "input",
                meta: { input: "user" },
            },
        ),
        msg(1, 1, "assistant", [
            { type: "thinking", text: "hmm" },
            text("ok"),
            call("a", "Read", { file_path: "x" }),
            call("b", "Write"),
        ]),
        msg(2, 1, "user", [result("a", "1\tx"), result("b", "done")]),
        msg(
            3,
            1,
            "user",
            [text("<system-reminder>child done</system-reminder>", { source: "children", state: { task_id: "7" } })],
            {
                kind: "synthetic",
            },
        ),
        msg(4, 2, "user", [text("do it")], { kind: "synthetic", meta: { input: "parent" } }),
        msg(5, 2, "system", [text("be brief")], { kind: "input", meta: { input: "external" } }),
        msg(6, 2, "assistant", [text("boom")], { kind: "error" }),
        msg(7, 0, "user", [{ type: "compaction", summary: "so far" }]),
        msg(8, 3, "user", [text("timeout")], { kind: "retry", meta: { input: "replay" } }),
    ];
    const items = classify(messages, [{ id: 1, afterSeq: 8, textKey: "feed.hookBlocked" }], false, deps);
    const cats = items.map((i) => [i.key, i.category, i.kind ?? i.status?.kind ?? ""].join(" "));
    assert.deepEqual(cats, [
        "0:ctx reminder ",
        "0:0 user ",
        "1:t0 step thinking",
        "1:x0 reply ",
        "a step tool",
        "b tool ",
        "3:ctx reminder ",
        "4:0 developer ",
        "5:0 developer ",
        "6:0 status error",
        "7:0 status compaction",
        "8:0 status retry",
        "b1 status blocked",
    ]);
    assert.equal(items[1].text, "hi");
    assert.deepEqual(
        items[0].blocks.map((b) => b.source),
        ["environment"],
    );
    assert.equal(items[4].result.text, "1\tx");
    assert.equal(items[8].input, "system");
});

test("input metadata sources draw on the input line, never as reminders", () => {
    const m = msg(0, 1, "user", [
        text("<ocellus-attachments/>", { source: "attachments", state: { files: [{ path: "a.png", media: true }] } }),
        text("<system-reminder>mem</system-reminder>", { source: "memory", op: "delta" }),
        text("look"),
    ]);
    m.meta = { input: "schedule" };
    const [reminder, item] = classify([m], [], false, deps);
    assert.equal(item.category, "user");
    assert.deepEqual(item.files, [{ path: "a.png", media: true }]);
    assert.deepEqual(
        reminder.blocks.map((b) => b.source),
        ["memory"],
    );
});

test("ledger parts record what the model already knows and never draw", () => {
    const ledger = { type: "ledger", origin: { source: "tools", op: "baseline", state: ["Read", "Bash"] } };
    const input = msg(0, 1, "user", [ledger, text("<r/>", { source: "memory", op: "delta" }), text("go")], {
        meta: { input: "user" },
    });
    const alone = msg(1, 0, "user", [ledger], { kind: "synthetic" });
    const items = classify([input, alone], [], false, deps);
    assert.deepEqual(
        items.map((i) => i.category),
        ["reminder", "user"],
    );
    assert.deepEqual(
        items[0].blocks.map((b) => b.source),
        ["memory"],
    );
});

test("statuses and reminders form one group; between two steps they join the tool chain, which only text, cards and inputs cut", () => {
    const messages = [
        msg(0, 1, "user", [text("<r/>", { source: "environment", op: "baseline" })], { kind: "synthetic" }),
        msg(1, 1, "user", [text("<r/>", { source: "memory", op: "delta" }), text("go")], { meta: { input: "user" } }),
        msg(2, 1, "assistant", [call("a", "Bash"), call("b", "Grep")]),
        msg(3, 1, "user", [result("a", "x"), result("b", "y")]),
        msg(4, 1, "user", [text("<r/>", { source: "monitor" })], { kind: "synthetic" }),
        msg(5, 1, "assistant", [call("c", "Read"), text("done"), call("d", "Edit"), call("e", "Read")]),
    ];
    const [round] = roundsOf(classify(messages, [], false, deps), messages, chainDeps);
    const shape = round.rows.map((r) =>
        r.category === "chain"
            ? `chain(${r.items.map((s) => s.key).join(",")})`
            : r.category === "group"
              ? `group(${r.items.flatMap((i) => (i.category === "status" ? [i.status.kind] : i.blocks.map((b) => b.source))).join(",")})`
              : r.category,
    );
    assert.deepEqual(shape, ["group(environment,memory)", "user", "chain(a,b,4:ctx,c)", "reply", "tool", "chain(e)"]);
    assert.equal(round.steps, 5);
});

test("a compaction mid-run and its new baseline sit inside the tool chain that goes on after them", () => {
    const messages = [
        msg(0, 2, "assistant", [call("a", "Bash")]),
        msg(1, 2, "user", [result("a", "x")]),
        msg(2, 2, "user", [{ type: "compaction", summary: "s" }]),
        msg(
            3,
            2,
            "user",
            [
                text("<r/>", { source: "environment", op: "baseline" }),
                text("<r/>", { source: "memory", op: "baseline" }),
            ],
            {
                kind: "synthetic",
            },
        ),
        msg(4, 2, "assistant", [call("b", "Read")]),
    ];
    const [round] = roundsOf(classify(messages, [], true, deps), messages, chainDeps);
    assert.deepEqual(
        round.rows.map((r) => r.category),
        ["chain"],
    );
    assert.deepEqual(
        round.rows[0].items.map((i) => i.category),
        ["step", "status", "reminder", "step"],
    );
});

test("streaming output continues the round's last chain and keeps its key", () => {
    const messages = [
        msg(0, 1, "user", [text("go")], { meta: { input: "user" } }),
        msg(1, 1, "assistant", [call("a", "Bash", { command: "ls" })]),
    ];
    const rounds = roundsOf(classify(messages, [], true, deps), messages, chainDeps);
    const live = liveItems(messages, { text: "", thinking: "next" });
    const [round] = withLive(rounds, live, 1, chainDeps);
    assert.equal(round.rows.length, 2);
    assert.equal(round.rows[1].category, "chain");
    assert.equal(round.rows[1].key, "chain:a");
    assert.deepEqual(
        round.rows[1].items.map((s) => s.key),
        ["a", "2:t0"],
    );
});

test("a round that goes on with tool calls after the previous round's chain joins it; an input or text keeps them apart", () => {
    const head = [
        msg(0, 1, "user", [text("go")], { meta: { input: "user" } }),
        msg(1, 1, "assistant", [call("a", "Bash")]),
        msg(2, 1, "user", [result("a", "x")]),
        // a background command ended: the notification opens round 2 and the model calls tools again
        msg(3, 2, "user", [text("<r/>", { source: "shells" })], { kind: "synthetic" }),
        msg(4, 2, "assistant", [call("b", "Read")]),
        msg(5, 2, "user", [result("b", "y")]),
    ];
    const keys = (r) =>
        r.rows.map((row) => (row.category === "chain" ? row.items.map((i) => i.key).join(",") : row.category));
    const [one, ...rest] = roundsOf(classify(head, [], false, deps), head, chainDeps);
    assert.equal(rest.length, 0);
    assert.deepEqual([one.key, one.since, one.round, one.steps], ["round:1", 1, 2, 2]);
    assert.deepEqual(keys(one), ["user", "a,3:ctx,b"]);

    const apart = [
        ...head.slice(0, 3),
        msg(3, 2, "user", [text("next")], { kind: "input", meta: { input: "external" } }),
        msg(4, 2, "assistant", [call("b", "Read")]),
        msg(6, 3, "user", [text("<r/>", { source: "shells" })], { kind: "synthetic" }),
        msg(7, 3, "assistant", [text("all done")]),
    ];
    assert.deepEqual(
        roundsOf(classify(apart, [], false, deps), apart, chainDeps).map((r) => [r.key, ...keys(r)]),
        [
            ["round:1", "user", "a"],
            ["round:2", "developer", "b"],
            ["round:3", "group", "reply"],
        ],
    );
});

test("streaming thinking after a notification joins the notification's round to the previous chain", () => {
    const messages = [
        msg(0, 1, "user", [text("go")], { meta: { input: "user" } }),
        msg(1, 1, "assistant", [call("a", "Bash")]),
        msg(2, 1, "user", [result("a", "x")]),
        msg(3, 2, "user", [text("<r/>", { source: "shells" })], { kind: "synthetic" }),
    ];
    const rounds = roundsOf(classify(messages, [], true, deps), messages, chainDeps);
    assert.deepEqual(
        rounds.map((r) => r.key),
        ["round:1", "round:2"],
    );
    const live = withLive(rounds, liveItems(messages, { text: "", thinking: "next" }), 2, chainDeps);
    assert.equal(live.length, 1);
    assert.deepEqual([live[0].key, live[0].round, live[0].since], ["round:1", 2, 1]);
    assert.deepEqual(
        live[0].rows[1].items.map((i) => i.key),
        ["a", "3:ctx", "4:t0"],
    );
});

test("a model switch shows when the model or its provider changes, and a takeover names the model it replaced", () => {
    const reply = (seq, meta, extra = {}) => msg(seq, 1, "assistant", [text(`r${seq}`)], { meta, ...extra });
    const messages = [
        reply(1, { model: "m", provider: 1 }),
        reply(2, { model: "m", provider: 2, replaced: { provider: 1, model: "m", cause: "billing" } }),
        reply(3, { model: "m", provider: 2 }),
        reply(4, { model: "m" }), // 早期消息没记供应商, 不算换了
        reply(5, { model: "x", provider: 3 }),
        msg(6, 1, "assistant", [text("too long")], {
            kind: "error",
            meta: { model: "y", provider: 4, replaced: { provider: 3, model: "x", cause: "auth" } },
        }),
        reply(7, { model: "x", provider: 3 }),
    ];
    const rows = classify(messages, [], false, deps)
        .filter((i) => i.category === "status" && i.status.kind === "model")
        .map((i) => [i.seq, i.status.model, i.status.provider, i.status.replaced?.cause]);
    assert.deepEqual(rows, [
        [2, "m", 2, "billing"],
        [5, "x", 3, undefined],
        [6, "y", 4, "auth"],
    ]);
});
