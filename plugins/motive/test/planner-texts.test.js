import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import {
    PLANNER_TEXT_DEFAULTS,
    PLANNER_TEXT_KINDS,
    checkPlannerText,
    renderPlannerText,
} from "../src/planner-texts.js";
import { loadTemplates, reloadTemplates } from "../src/templates.js";
import { copyTemplate, getTemplate, saveTemplate } from "../src/template-edit.js";
import { batchText, continueText, plannerCompactedInput, plannerInput, retryPlannerText } from "../src/messages.js";
import { createGoal, eventIn, eventsIn } from "./fixtures.js";
import { freshStore } from "./pg.js";

function dataDir(t) {
    const dir = mkdtempSync(path.join(tmpdir(), "motive-planner-texts-"));
    const before = process.env.OCELLUS_PLUGIN_DATA_DIR;
    process.env.OCELLUS_PLUGIN_DATA_DIR = dir;
    reloadTemplates();
    t.after(() => {
        if (before === undefined) delete process.env.OCELLUS_PLUGIN_DATA_DIR;
        else process.env.OCELLUS_PLUGIN_DATA_DIR = before;
        reloadTemplates();
        rmSync(dir, { recursive: true, force: true });
    });
    return dir;
}

const NOTHING_TO_DECIDE = "If there is nothing you need to decide, end this round directly.";
const reference = {
    baseline: ({ cursor }) => [cursor, NOTHING_TO_DECIDE].join("\n\n"),
    continuation: () => "Continue and finish the current reasoning batch.",
    retry: ({ error }) =>
        `The last round did not end normally${error}. Continue from where it stopped and finish this round.`,
};

test("default body: baseline is the event cursor plus a closing line, the rest match the default wording verbatim; blank lines and braces in values are kept as is", () => {
    const cursor = '```events\n{"event":"planner.events","last_read":3,"head":5}\n```';
    const cases = {
        baseline: [{ cursor }],
        continuation: [{}],
        retry: [{ error: " (上游 529)" }, { error: "" }, { error: " (两行\n\n原因)" }],
    };
    assert.deepEqual(Object.keys(cases), Object.keys(PLANNER_TEXT_KINDS), "每一种都对照了");
    for (const [kind, list] of Object.entries(cases))
        for (const values of list)
            assert.equal(renderPlannerText(PLANNER_TEXT_DEFAULTS[kind], values), reference[kind](values), kind);
    for (const kind of Object.keys(PLANNER_TEXT_KINDS)) checkPlannerText(kind, PLANNER_TEXT_DEFAULTS[kind]);
});

test("placeholders: whitespace allowed on both sides; ones this kind does not recognize, required ones left out, and unknown kinds all error with an explanation", () => {
    assert.equal(renderPlannerText("新事件: {{ cursor }}\n\n收尾", { cursor: "E" }), "新事件: E\n\n收尾");
    assert.equal(
        renderPlannerText("重发:\n{{what}}\n\n{{body}}\n\n  \n\n收尾", { what: "W", body: "" }),
        "重发:\nW\n\n收尾",
    );
    checkPlannerText("baseline", "开场: {{ cursor }}");
    assert.throws(
        () => checkPlannerText("baseline", "{{cursor}} {{events}} {{events}}"),
        /^Error: planner\.baseline has unknown placeholders \{\{events\}\} \(this kind only takes \{\{cursor\}\}\)$/,
    );
    assert.throws(
        () => checkPlannerText("baseline", "{{cursor}}\n\n{{goals}}\n\n{{situation}}"),
        /^Error: planner\.baseline has unknown placeholders \{\{goals\}\}, \{\{situation\}\} \(this kind only takes \{\{cursor\}\}\)$/,
    );
    assert.throws(
        () => checkPlannerText("baseline", "开场"),
        /^Error: planner\.baseline lacks the placeholders \{\{cursor\}\}: without them the planner does not receive these facts$/,
    );
    assert.throws(() => checkPlannerText("continuation", "接着做 {{cursor}}"), /\(this kind takes no placeholders\)/);
    assert.throws(
        () => checkPlannerText("summary", "x"),
        /^Error: planner\.summary is not a planner text kind \(only baseline, continuation, retry\)$/,
    );
});

async function customTemplate(dir, id, lines) {
    await copyTemplate({ from: "cyber-proactive", id });
    const file = path.join(dir, "templates", id, "template.yaml");
    const copied = readFileSync(file, "utf8").replace(/\nplanner:\n(?:[ \t].*\n|\n)*$/, "\n");
    writeFileSync(file, `${copied}${lines.join("\n")}\n`);
    reloadTemplates();
}

test("a team writes bodies per kind under planner in template.yaml: this workspace's pushes follow the team's text, placeholders filled with the same program facts; unwritten kinds use the default", async (t) => {
    const dir = dataDir(t);
    await customTemplate(dir, "custom", [
        "planner:",
        "    baseline: |",
        "        团队的开场白.",
        "",
        "        {{cursor}}",
        "    continuation: 接着做完这一批.",
        "    retry: 上一轮出错了{{error}}, 接着做.",
    ]);
    const store = await freshStore();
    t.after(async () => await store.close());
    await createGoal(store, { title: "核对文档", remark: "- 第一条\n- 第二条" });
    const raw = "保留原话; 包括代码 foo();\n\n```events\n{}\n```";
    const [goal] = await store.goals(true);
    await store.emit("goal.decided", goal.nodeID, "goal.decided:custom", { content: raw });
    await store.addPlanner([]);
    await store.emit("task.completed", null, "task.completed:a");
    await store.emit("task.completed", null, "task.completed:b");
    const as = async (id, render) => {
        await store.setTemplateID(id);
        return render();
    };
    const both = async (render) => [await as("cyber-proactive", render), await as("custom", render)];

    const [plainFirst, first] = await both(async () => await plannerInput(store));
    const cursor = eventIn(first, "planner.events");
    assert.deepEqual(cursor, {
        event: "planner.events",
        title: "Event cursor",
        last_read: 0,
        head: await store.eventHead(),
        new_events: await store.eventHead(),
        summary: `Current cursor: 0. Latest event sequence: ${await store.eventHead()}.`,
    });
    assert.equal(eventIn(first, "planner.baseline"), undefined);
    assert.ok(!first.includes(raw), "用户的补充原话随事件读, 不在首轮输入里");
    assert.deepEqual(eventsIn(first), eventsIn(plainFirst), "团队措辞不同, 程序事实保持一致");
    assert.match(first, /^团队的开场白\./);
    assert.ok(!first.includes(NOTHING_TO_DECIDE));
    const [plainBatch, batch] = await both(
        async () => await batchText(store, { fromSeq: 0, toSeq: await store.eventHead() }),
    );
    assert.equal(batch, plainBatch, "事件通知使用统一事实正文");
    assert.deepEqual(eventsIn(batch), eventsIn(plainBatch));
    const continued = await as("custom", async () => await continueText(store));
    assert.equal(eventIn(continued, "planner.continued").body_markdown, "接着做完这一批.");
    const retry = async (lastError) => await as("custom", async () => await retryPlannerText(store, { lastError }));
    assert.equal(eventIn(await retry("529"), "planner.retried").body_markdown, "上一轮出错了 (529), 接着做.");
    assert.equal(eventIn(await retry(""), "planner.retried").body_markdown, "上一轮出错了, 接着做.");
    await customTemplate(dir, "minimal", ["planner:", "    baseline: |", "        {{cursor}}"]);
    const restored = await as("minimal", async () => await plannerCompactedInput(store));
    assert.ok(eventIn(restored, "planner.events"), "压缩之后再给一次游标");
    assert.ok(eventIn(restored, "planner.compacted"));
    await store.readEvents(0, await store.eventHead());
    assert.equal(eventIn(await plannerInput(store), "planner.events").summary, "No new events.");
});

function writeTemplate(root, id, extra) {
    mkdirSync(path.join(root, id), { recursive: true });
    const roles = [
        [`${id}-planner`, "planner"],
        [`${id}-doer`, "executor"],
        [`${id}-writer`, "curator"],
        [`${id}-judge`, "reviewer"],
    ];
    const list = roles.map(([name, fn]) => `    - name: ${name}\n      function: ${fn}`).join("\n");
    writeFileSync(path.join(root, id, "template.yaml"), `label: ${id} 团\nroles:\n${list}\n${extra.join("\n")}\n`);
}

test("invalid planner bodies and unknown keys in template.yaml: templates in the runtime directory are skipped with a WARN, bundled ones error outright", (t) => {
    const user = mkdtempSync(path.join(tmpdir(), "motive-templates-"));
    const builtin = mkdtempSync(path.join(tmpdir(), "motive-builtin-"));
    t.after(() => {
        rmSync(user, { recursive: true, force: true });
        rmSync(builtin, { recursive: true, force: true });
    });
    writeTemplate(user, "fine", ["planner:", '    baseline: "开场: {{cursor}}"']);
    writeTemplate(user, "stray", ["planner:", '    baseline: "开场: {{cursor}} {{events}}"']);
    writeTemplate(user, "lacking", ["planner:", "    baseline: 开场"]);
    writeTemplate(user, "unknown", ["planner:", "    summary: 总结"]);
    writeTemplate(user, "batch", ["planner:", '    batch: "新事件: {{cursor}}"']);
    writeTemplate(user, "typo", ["planer:", '    baseline: "{{cursor}}"']);
    const warnings = [];
    t.mock.method(console, "error", (message) => warnings.push(String(message)));
    const registry = loadTemplates({ user });
    assert.deepEqual(
        registry.list().map((template) => template.id),
        ["cyber-proactive", "fine"],
    );
    assert.deepEqual(registry.templates.get("fine").plannerTexts, { baseline: "开场: {{cursor}}" });
    for (const tplID of ["cyber-proactive"]) {
        const texts = registry.templates.get(tplID).plannerTexts;
        assert.deepEqual(Object.keys(texts), Object.keys(PLANNER_TEXT_KINDS), `${tplID} 写全了每一种推送`);
        for (const [kind, text] of Object.entries(texts)) checkPlannerText(kind, text);
    }
    for (const [id, reason] of [
        ["stray", /template stray: planner\.baseline has unknown placeholders \{\{events\}\}/],
        ["lacking", /template lacking: planner\.baseline lacks the placeholders \{\{cursor\}\}/],
        ["unknown", /template unknown\/template\.yaml: planner has unknown keys: summary/],
        ["batch", /template batch\/template\.yaml: planner has unknown keys: batch/],
        ["typo", /template typo\/template\.yaml has unknown keys: planer/],
    ])
        assert.ok(
            warnings.some(
                (line) =>
                    line.startsWith(`[WARN] skipped team template ${id} in the runtime directory`) && reason.test(line),
            ),
            `${id}: ${warnings.join("\n")}`,
        );
    assert.equal(warnings.length, 5, warnings.join("\n"));

    writeTemplate(builtin, "broken", ["planner:", "    retry: 出错了{{reason}}"]);
    assert.throws(
        () => loadTemplates({ builtin, user: null }),
        /planner\.retry has unknown placeholders \{\{reason\}\}/,
    );
});

test("team editing reads and writes planner push bodies", async (t) => {
    const dir = dataDir(t);
    const cp = (await getTemplate({ template: "cyber-proactive" })).template;
    const cpTexts = loadTemplates({ user: null }).templates.get("cyber-proactive").plannerTexts;
    assert.deepEqual(
        cp.planner_texts.map((item) => [item.kind, item.text, item.default]),
        Object.keys(PLANNER_TEXT_KINDS).map((kind) => [kind, cpTexts[kind], PLANNER_TEXT_DEFAULTS[kind]]),
    );
    assert.deepEqual(
        cp.planner_texts.map((item) => [item.kind, item.hint, item.placeholders, item.required]),
        Object.entries(PLANNER_TEXT_KINDS).map(([kind, spec]) => [kind, spec.hint, spec.placeholders, spec.required]),
    );

    const { template } = await copyTemplate({ from: "cyber-proactive", id: "custom" });
    const baseline = "# 开场\n\n先读目标:\n\n  - 缩进的一项\n\n{{cursor}}";
    const saved = (
        await saveTemplate({
            template: {
                ...template,
                planner_texts: [
                    { kind: "baseline", text: baseline },
                    { kind: "continuation", text: "接着做: 做完这一批" },
                    { kind: "retry", text: "" },
                ],
            },
        })
    ).template;
    const written = (texts) => texts.filter((item) => item.text).map((item) => [item.kind, item.text]);
    assert.deepEqual(written(saved.planner_texts), [
        ["baseline", baseline],
        ["continuation", "接着做: 做完这一批"],
    ]);
    const file = path.join(dir, "templates", "custom", "template.yaml");
    assert.match(
        readFileSync(file, "utf8"),
        /\nplanner:\n {4}baseline: \|\n {8}# 开场\n\n {8}先读目标:\n\n {10}- 缩进的一项\n\n {8}\{\{cursor\}\}\n {4}continuation: \|\n {8}接着做: 做完这一批\n$/,
    );
    assert.deepEqual(written((await copyTemplate({ from: "custom", id: "custom-copy" })).template.planner_texts), [
        ["baseline", baseline],
        ["continuation", "接着做: 做完这一批"],
    ]);
    const { planner_texts: _texts, ...rest } = (await getTemplate({ template: "custom" })).template;
    assert.equal(
        written((await saveTemplate({ template: { ...rest, label: "改名" } })).template.planner_texts).length,
        2,
    );
    const cleared = await saveTemplate({ template: { ...rest, planner_texts: [{ kind: "baseline", text: "  " }] } });
    assert.deepEqual(written(cleared.template.planner_texts), []);
    assert.doesNotMatch(readFileSync(file, "utf8"), /\nplanner:/);
    for (const [planner_texts, reason] of [
        [
            [{ kind: "baseline", text: "{{cursor}} {{goals}}" }],
            /^template custom: planner\.baseline has unknown placeholders \{\{goals\}\}/,
        ],
        [
            [{ kind: "baseline", text: "开场" }],
            /^template custom: planner\.baseline lacks the placeholders \{\{cursor\}\}/,
        ],
        [[{ kind: "summary", text: "总结" }], /^template custom: planner\.summary is not a planner text kind/],
        [{ baseline: "{{cursor}}" }, /^planner_texts 要是列表$/],
    ])
        await assert.rejects(
            async () => await saveTemplate({ template: { ...rest, planner_texts } }),
            (error) => error.code === 400 && reason.test(error.message),
        );
    assert.doesNotMatch(readFileSync(file, "utf8"), /\nplanner:/);
    const fresh = (
        await saveTemplate({
            create: true,
            template: {
                id: "plain",
                label: "默认正文团",
                roles: [
                    { name: "plain-planner", function: "planner" },
                    { name: "plain-exec", function: "executor" },
                    { name: "plain-reviewer", function: "reviewer" },
                ],
            },
        })
    ).template;
    assert.deepEqual(
        fresh.planner_texts.map((item) => [item.kind, item.text]),
        Object.keys(PLANNER_TEXT_KINDS).map((kind) => [kind, ""]),
    );
});
