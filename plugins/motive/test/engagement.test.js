const DETAIL_TOOLS = ["goal_list", "node_get", "digest_get", "event_list"].map((n) => `motive__${n}`);
const withDetails = (names) =>
    [
        ...new Set([
            ...names.map((n) => `motive__${n}`),
            ...["goal", "knowledge", "log", "hypothesis", "task"].flatMap((type) => [
                `motive__${type}_search`,
                `motive__${type}_get`,
            ]),
            ...DETAIL_TOOLS,
        ]),
    ].sort();
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { open } from "../src/db.js";
import { fakeHost, startPlugin } from "./host.js";
import { query } from "./pg.js";
import { adoptGoal, eventIn, eventsIn, rowsOf } from "./fixtures.js";
import { eventsBlock } from "../src/messages.js";
import { findSerial } from "../src/serial.js";

const UUID = "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}";
/** 给模型看的编号是短编号 (D8, 如 h12); 图与宿主那一侧是 UUID 或 Ocellus 桩 id. */
const CODE = "[a-z][1-9]\\d*";
const ID = `(?:${UUID}|ocellus:[a-z_]+:[A-Za-z0-9_.-]+|${CODE})`;
const idOf = (text, kind) => text.match(new RegExp(`@\\{${kind}:(${ID})\\}`))?.[1];
const firstID = (text) => text.match(new RegExp(`(?<![\\w-])${ID}(?![\\w-])`))?.[0];
const graphOf = async (host) => (await host.http("graph")).body.data;
const ofKind = (graph, kind) => graph.nodes.filter((node) => node.kind === kind);
const dispatchesOf = (graph) => ofKind(graph, "task").flatMap((task) => task.meta.dispatches ?? []);
const edges = (graph, rel) => graph.edges.filter((edge) => edge.rel === rel);
const plannerSession = (host) => host.session("planner");
/** 会话看到过的全部输入: 已开始的轮的历史 + 还在排队的输入. */
const seen = (session) => [session.history, ...session.inbox].join("\n");
/** 用户在宿主的工作空间概览里建目标. */
const addGoal = async (host, title, fields = {}) => await host.user.createGoal({ title, ...fields });
const count = (text, pattern) => text.match(new RegExp(pattern, "g"))?.length ?? 0;
/** 文字 (会话的历史或一次输入) 里某一种的事件 (见 fixtures 的 eventsIn); 不给种类时全部. */
const eventsOf = (text, kind) => eventsIn(text).filter((event) => !kind || event.event === kind);
/** 事件里 @{种类:编号} 的编号. */
const codeIn = (annotation) => /^@\{[\w-]+:([^}]+)\}$/.exec(annotation ?? "")?.[1];
/**
 * 文字里的事件: 推来的事件本身 (带序号), 连同事件游标 (planner.events) 指着的那一段事件 (同 planner 用 motive__event_list 读到的),
 * 写成事件块: 用来看还在收件箱里, planner 还没读的通知送的是哪些事件.
 */
const readIn = async (host, text) => {
    const events = [];
    for (const event of eventsOf(text)) {
        if (event.event !== "planner.events") {
            if (event.seq) events.push(event);
            continue;
        }
        const page = await host.events(event.last_read);
        events.push(...page.events.filter((item) => item.seq <= event.head));
    }
    return events.length ? eventsBlock(events) : "";
};
/** planner 读到的第一个新目标 (goal.created 事件): 目标的引用 (goal) 与用户写的原文 (content). */
const firstOpenGoal = (text) => eventsOf(text, "goal.created")[0];
/** 任务完成的事件 (执行者的回执) 里有这个标题的. */
const completed = (text, title) => eventsOf(text, "task.completed").some((event) => event.title === title);
/** 派发失败的事件里原因是 reason 的. */
const failedWith = (text, reason) => eventsOf(text, "dispatch.failed").some((event) => event.reason === reason);
/** 任务放弃的事件里标题与原因是这两个的条数. */
const abandonedTimes = (text, title, reason) =>
    eventsOf(text, "task.abandoned").filter((event) => event.title === title && event.reason === reason).length;
const hostTasks = async (host) => await host.tasks();
const work = (subject, extra = {}) => ({
    subject,
    summary: `${subject}, 保留直接输出并提交.`,
    knowledge_refs: [],
    ...extra,
});

/** 插件库里 planner 的登记 (接续退避: 失败的轮, 重试次数, 用尽的时间). */
async function plannerRetries(host) {
    return (
        await query(
            host.db,
            "SELECT label,failed_round,retries,exhausted_at FROM planners WHERE workspace_id=1 ORDER BY sequence",
        )
    ).map((row) => ({ ...row }));
}
/** planner 的工具: task_create 不带 goal_id 时取会话看到的第一个目标. */
const planning = (agent) => async (ctx) => {
    const tool = (name, args) =>
        name === "task_create" && !args.goal_id
            ? ctx.tool(name, { ...args, goal_id: idOf(ctx.session.history, "goal") })
            : ctx.tool(name, args);
    return agent({ ...ctx, tool });
};
/** 拉起插件与假宿主; planner 经 planning 包一层. */
const hostWith = async (t, agents = {}) =>
    await fakeHost(await startPlugin(t), {
        agents: {
            ...agents,
            ...(agents.planner ? { planner: planning(agents.planner) } : {}),
        },
    });
/** planner 申报做完: 事件里有任务做完 (task.completed) 时, 为会话看到的第一个目标申报做完一次. */
const finishOnDone = async ({ session, input, tool }) => {
    const done = eventsIn(input).some((event) => event.event === "task.completed" && event.task);
    if (!done || session.finished) return;
    session.finished = true;
    await tool("goal_finish", {
        goal_id: idOf(session.history, "goal"),
        summary: "任务的结果答上了完成标准",
    });
};

/** planner: 首轮提出假设并派一个验证任务, 之后任务做完就申报做完. */
const planner = async (ctx) => {
    const { session, tool } = ctx;
    if (session.rounds !== 1) return await finishOnDone(ctx);
    const hypothesis = firstID(
        await tool("hypothesis_create", {
            claim: "X 成立",
            reason: "目标需要事实",
            refute_if: "输出显示 X 不成立",
            knowledge_refs: [],
        }),
    );
    await tool("task_create", {
        ...work("验证 X"),
        hypothesis_id: hypothesis,
    });
};
/** assignee: 跑命令 (宿主记下这次调用) → 记知识库, 照抄输出里的原文 (程序把原文存成日志) → 交回执. */
const assignee = async ({ tool, run }) => {
    await run("Bash", { command: "check x" }, "X=true\n");
    await tool("knowledge_create", { claim: "X 为真", quote: "X=true" });
    const receipt = await tool("task_finish", { status: "succeeded", summary: "X 成立" });
    assert.equal(receipt.persisted, true);
};
const idle = async () => {};
/** planner 只派一个不调查假设的任务. */
const dispatchOnce = async ({ session, tool }) => {
    if (session.rounds === 1) await tool("task_create", work("做点事"));
};

test("manifest: tools, roles, Automator rules (including host domain events), routes, and sections are declared per the host's contract", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    const tools = new Map(manifest.agent.tools.map((tool) => [tool.name, tool]));
    assert.ok(manifest.agent.tools.every((tool) => tool.schema?.type === "object" && tool.description));
    for (const name of ["graph_chain", "knowledge_get", "task_search", "node_get"])
        assert.equal(tools.get(name).readOnly, true, name);
    for (const name of ["task_create", "task_retry", "task_withdraw", "task_finish"])
        assert.equal(tools.get(name).readOnly, false, name);
    assert.ok(!tools.has("update_goal"), "planner 不直接改目标状态");
    // 角色引用的插件工具都已声明 (宿主装配时同样校验), 其余是显式声明的宿主与 Ocellus 工具
    const host = new Set([
        "Read",
        "Glob",
        "Grep",
        "Write",
        "Edit",
        "Bash",
        "AskUserQuestion",
        "SessionList",
        "SendMessage",
        "SessionTrace",
        "Skill",
    ]);
    // 目标审查由 reviewer 职能写, 只读黑板
    assert.deepEqual(
        manifest.agent.roles
            .find((role) => role.name === "cp-reviewer")
            .tools.filter((name) => name.startsWith("motive__"))
            .sort(),
        withDetails(["graph_chain", "knowledge_get", "goal_review_submit", "asset_link"]),
    );
    for (const role of manifest.agent.roles) {
        for (const name of ["SendMessage", "SessionList", "SessionTrace"])
            assert.ok(role.tools.includes(name), role.name);
        assert.ok(role.prompt.length > 200, `${role.name} 有提示词`);
        for (const [, name] of role.prompt.matchAll(/motive__(\w+)/g))
            assert.ok(tools.has(name), `${role.name} 的提示词提到的 motive__${name} 已声明`);
        for (const ref of role.tools)
            assert.ok(
                host.has(ref) || ref.startsWith("ocellus__") || tools.has(ref.replace(/^motive__/, "")),
                `${role.name} -> ${ref}`,
            );
    }
    // role 用原名: 不设显示名, 控制台显示 role 名; 所有内置与用户模板的角色都登记进清单
    const expectedRoles = [
        "cp-planner",
        "cp-recon",
        "cp-assignee",
        "cp-auditor",
        "cp-reviewer",
        "cp-curator",
        "cp-writer",
        "res-planner",
        "res-assignee",
        "res-scout",
        "res-reader",
        "res-reviewer",
    ];
    assert.deepEqual(
        manifest.agent.roles.map((role) => [role.name, role.displayName]),
        expectedRoles.map((name) => [name, undefined]),
        "role 不设显示名",
    );
    // 清单里的 Role 显式声明 tools, 不再带 toolsDrop: res-reader 只读 (含 Read/Glob/Grep, 不含 Write/Edit/AskUserQuestion)
    for (const role of manifest.agent.roles) assert.equal("toolsDrop" in role, false, role.name);
    const readerTools = manifest.agent.roles.find((role) => role.name === "res-reader").tools;
    assert.ok(readerTools.includes("Read") && readerTools.includes("Glob") && readerTools.includes("Grep"));
    assert.ok(
        !readerTools.includes("Write") && !readerTools.includes("Edit") && !readerTools.includes("AskUserQuestion"),
    );
    // 图标按职能给, 同一职能的所有专家共用; 键是插件前端 icons 表里的名字, 宿主只原样转交
    const iconOf = Object.fromEntries(manifest.agent.roles.map((role) => [role.name, role.icon]));
    assert.deepEqual(
        [iconOf["cp-planner"], iconOf["cp-recon"], iconOf["cp-assignee"], iconOf["cp-reviewer"]],
        ["brain-circuit", "telescope", "hammer", "shield-check"],
    );
    for (const [name, icon] of [
        ["res-planner", iconOf["cp-planner"]],
        ["res-scout", iconOf["cp-recon"]],
        ["res-assignee", iconOf["cp-assignee"]],
        ["res-reader", iconOf["cp-assignee"]],
        ["res-reviewer", iconOf["cp-reviewer"]],
    ])
        assert.equal(iconOf[name], icon, `${name} 与同职能共用图标`);
    assert.deepEqual([...new Set(Object.values(iconOf))].sort(), [
        "brain-circuit",
        "combine",
        "file-pen",
        "hammer",
        "shield-check",
        "telescope",
    ]);
    for (const role of manifest.agent.roles) {
        assert.doesNotMatch(`${role.description}\n${role.prompt}`, /规划师|综合员|审查员/, role.name);
        assert.doesNotMatch(role.prompt, /Supervisor|Motive Automator/, role.name);
    }
    for (const file of readdirSync(new URL("../prompts/", import.meta.url)))
        assert.doesNotMatch(readFileSync(new URL(`../prompts/${file}`, import.meta.url), "utf8"), /You are /, file);
    const [automator] = manifest.agent.automators;
    assert.equal(automator.id, "automator");
    assert.deepEqual(automator.name, { en: "Blackboard Team", "zh-CN": "黑板协作团队" });
    assert.deepEqual(automator.description, {
        en: "Coordinates multi-role planning, execution, review, and shared blackboard knowledge for workspace goals and tasks",
        "zh-CN": "围绕工作空间的目标与任务分工规划, 执行, 审查并沉淀共享黑板知识",
    });
    // 设置里可为任意模板的任意角色预设模型, 所以列出全部角色
    assert.deepEqual(
        automator.roles,
        expectedRoles.map((name) => `motive:${name}`),
    );
    assert.deepEqual(Object.fromEntries(automator.rules.map((rule) => [rule.name, { ...rule.on, ...rule.when }])), {
        "session-started": { hook: "SessionStart" },
        "planner-compacted": { hook: "PostCompact" },
        "session-done": { hook: "Stop" },
        "session-failed": { hook: "StopFailure" },
        wake: { wake: true },
        watchdog: { every: 60 },
        "session-interrupted": { domain: "session.interrupted" },
        "session-input": { domain: "session.input" },
        "drop-state": { domain: "workspace.deleted" },
        "session-purged": { domain: "session.purged" },
    });
    assert.ok(manifest.window.routes.every((route) => route.path.startsWith("workspaces/{id}/")));
    assert.deepEqual(manifest.window.panes, [
        { key: "goals", label: { en: "Goals", "zh-CN": "目标" } },
        { key: "workbench", label: { en: "Blackboard", "zh-CN": "黑板" } },
        { key: "graph", label: "Graph" },
    ]);
    assert.deepEqual(manifest.window.views, [
        { key: "node", label: { en: "Node", "zh-CN": "节点详情" }, sharedTab: true },
    ]);
});

test("planner can discover sessions and communicate with them", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    const planner = manifest.agent.roles.find((role) => role.name === "cp-planner");
    for (const name of ["SendMessage", "SessionList", "SessionTrace"]) assert.ok(planner.tools.includes(name), name);
    for (const name of ["task_hands", "task_withdraw", "task_create"])
        assert.ok(planner.tools.includes(`motive__${name}`), name);
    // planner 只带按需展开的读取与它自己的决定; 读文件, 读日志是执行角色的活, 审查结论随事件送达
    assert.deepEqual(
        planner.tools.filter((name) => name.startsWith("motive__")).sort(),
        withDetails([
            "asset_link",
            "goal_create",
            "goal_finish",
            "graph_chain",
            "knowledge_get",
            "hypothesis_create",
            "task_create",
            "task_get",
            "task_hands",
            "task_retry",
            "task_withdraw",
        ]),
    );
    for (const name of ["ocellus__organization_get", "ocellus__host_list"])
        assert.ok(planner.tools.includes(name), name);
    assert.doesNotMatch(planner.prompt, /用 `motive__task_search` 核对现有计划/, "不要求每轮先读一遍任务账本");
});

test("tool descriptions state caller intent; role prompts explain usable inputs and results without backend narration", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    /** 各层字段的说明: [位置, 说明]. */
    const described = (schema, at) =>
        Object.entries(schema?.properties ?? {}).flatMap(([key, prop]) => [
            [`${at}.${key}`, prop.description],
            ...described(prop.type === "array" ? prop.items : prop, `${at}.${key}`),
        ]);
    // 契约的用语: 谁来办 (Automator, 宿主), 怎么办 (幂等), 别的工具怎么配合 (motive__)
    const CONTRACT = /Automator|宿主|幂等|motive__/;
    for (const tool of manifest.agent.tools)
        for (const [at, text] of [[tool.name, tool.description], ...described(tool.schema, tool.name)]) {
            assert.ok(String(text ?? "").trim(), `${at} 有说明`);
            assert.doesNotMatch(text, CONTRACT, at);
        }
    for (const role of manifest.agent.roles)
        assert.doesNotMatch(
            role.prompt,
            /Automator|system (?:publishes|starts|produces)|one transaction|writes one event/,
            role.name,
        );
    const basePrompt = (file) => readFileSync(new URL(`../prompts/${file}`, import.meta.url), "utf8");
    const plannerBase = basePrompt("planner.md");
    for (const tool of [
        "goal_list",
        "goal_create",
        "goal_finish",
        "task_create",
        "task_withdraw",
        "task_retry",
        "hypothesis_create",
    ])
        assert(plannerBase.includes(`motive__${tool}`), tool);
    const execContract = basePrompt("execution-contract.md");
    for (const tool of ["knowledge_create", "knowledge_supersede", "knowledge_invalidate", "log_create", "task_finish"])
        assert(execContract.includes(`motive__${tool}`), tool);
    assert(execContract.includes("ocellus__finding_create"), "ocellus__finding_create");
    assert.match(execContract, /`ids`, `returned` and `notes`/);
    assert.match(execContract, /`ocellus__resource_get` returns a resource with its secret value/);
    assert.match(execContract, /write results give the record's `graph_node_id`/);
    assert.match(
        basePrompt("reviewer.md"),
        /Submit the review with `motive__goal_review_submit` and check the returned result/,
    );
});

test("reviewers check knowledge entries and original basis as needed, keeping independent judgment", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    for (const name of ["cp-reviewer"]) {
        const role = manifest.agent.roles.find((item) => item.name === name);
        assert.match(role.prompt, /证据|evidence/i, name);
        assert.ok(role.tools.includes("motive__log_get"), name);
        assert.ok(!role.tools.includes("Bash"), name);
        assert.ok(!role.tools.includes("motive__knowledge_create"), name);
        assert.ok(!role.tools.includes("ocellus__host_register"), name);
        assert.ok(!role.tools.includes("ocellus__path_upsert"), name);
        assert.deepEqual(
            role.tools.filter((tool) => /^motive__/.test(tool) && !/_submit$|_finish$/.test(tool)).sort(),
            withDetails(["asset_link", "graph_chain", "knowledge_get"]),
            name,
        );
    }
});

test("planner assigns execution work while review remains a separate role", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    const choices = manifest.agent.tools.find((tool) => tool.name === "task_create").schema.properties.role.enum;
    for (const name of ["cp-reviewer", "res-reviewer"]) assert(!choices.includes(name), name);
});

test("scenario m: retrying a task under an already met goal — the refusal names that goal's and task's titles, not just codes (D18)", async (t) => {
    // assignee 一直不交回执: 催满几次后这次派发失败, 任务仍在进行中, 等 planner 重试或撤回
    const host = await hostWith(t, { planner: idle, assignee: idle });
    await addGoal(host, "目标二: 核对 README 点名的组件");
    const third = await addGoal(host, "目标三: 核对 CHANGELOG 的验收项");
    // 图给的是内部 id, 给模型看的写短编号 (D8)
    const goal = await host.codeOf(
        ofKind(await graphOf(host), "goal").find((node) => node.title === "目标三: 核对 CHANGELOG 的验收项").id,
    );
    const planner = host.toolOf(plannerSession(host));
    const { task_id: task } = await planner("task_create", work("补查 CHANGELOG 的验收项", { goal_id: goal }));
    await host.run();
    assert.equal((await host.tasksOf(task))[0].status, "failed");
    await host.user.patchGoal(third.id, { status: "met", reason: "用户确认已达成" });
    await host.run();
    // 用最新的 planner 会话
    const current = host.toolOf([...host.sessions.values()].filter((s) => s.role === "motive:cp-planner").at(-1));
    const refusal = await current("task_retry", { task_id: task, reason: "资源补上了" }).then(
        () => assert.fail("挂在已达成目标名下的任务不能重试"),
        (error) => error.message,
    );
    assert.equal(
        refusal,
        `task "补查 CHANGELOG 的验收项" (${task}) cannot be retried because goal "目标三: 核对 CHANGELOG 的验收项" (${goal}) has been met`,
    );
    await assert.rejects(
        current("task_create", work("再查一遍 CHANGELOG", { goal_id: goal })),
        new RegExp(
            `^Error: goal "目标三: 核对 CHANGELOG 的验收项" \\(${goal}\\) has been met\\. No further tasks may be created for this goal\\.$`,
        ),
    );
    await assert.rejects(
        current("task_withdraw", { task_id: task }),
        new RegExp(`^Error: The dispatch for task "补查 CHANGELOG 的验收项" \\(${task}\\) has ended`),
    );
    await assert.rejects(
        current("goal_finish", { goal_id: goal, summary: "看看" }),
        new RegExp(
            `^Error: goal "目标三: 核对 CHANGELOG 的验收项" \\(${goal}\\) has already been met\\. Requested operation: close\\.$`,
        ),
    );
});

test("cyber-proactive roles distinguish reusable knowledge, draft findings, writer finalization and task handoffs", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    const roles = Object.fromEntries(manifest.agent.roles.map((role) => [role.name, role]));
    assert.match(roles["cp-planner"].prompt, /ocellus__host_list/);
    for (const name of ["cp-recon", "cp-assignee", "cp-auditor"]) {
        const contract = roles[name].toolContracts.find((tool) => tool.name === "motive__knowledge_create");
        assert.match(contract.description, /取得新的可复用观察或修正就写回/);
        assert(roles[name].tools.includes("ocellus__finding_create"));
        assert(!roles[name].tools.includes("ocellus__finding_update"));
        assert(roles[name].tools.includes("motive__knowledge_supersede"));
        assert.match(roles[name].prompt, /remaining/);
    }
    assert.match(roles["cp-reviewer"].prompt, /recommendation/);
    assert.match(roles["cp-curator"].prompt, /否定结果/);
    assert(roles["cp-writer"].tools.includes("ocellus__finding_update"));
    assert(!roles["cp-writer"].tools.includes("ocellus__finding_create"));
});

test("a task serves exactly one goal (D19): goal_id is required and single at dispatch; planner.md says work for another goal is a separate task", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    for (const name of ["task_create"]) {
        const { schema } = manifest.agent.tools.find((tool) => tool.name === name);
        assert.ok(schema.required.includes("goal_id"), name);
        assert.equal(schema.properties.goal_id.type, "string", `${name} 的 goal_id 只收一个目标`);
    }
});

test("assignee works from the task input first and expands the link chain only when it is insufficient (in exam 3 an item-by-item check task spent its first 3 calls reading the graph and searching history); graph reading keeps only the on-demand expansion tool", async (t) => {
    const { manifest } = await fakeHost(await startPlugin(t));
    const role = readFileSync(new URL("../prompts/assignee.md", import.meta.url), "utf8");
    assert.match(
        role,
        /The task body states the task, and the original text of the knowledge it references is included\./,
    );
    assert.doesNotMatch(role, /graph_chain|task_search/, "角色说明不要求先读关联链或先搜历史任务");
    const { tools } = manifest.agent.roles.find((role) => role.name === "cp-assignee");
    assert.deepEqual(
        tools.filter((tool) => /^motive__/.test(tool)).sort(),
        withDetails([
            "graph_chain",
            "knowledge_get",
            "log_get",
            "hypothesis_get",
            "task_finish",
            "knowledge_create",
            "knowledge_supersede",
            "knowledge_invalidate",
            "log_create",
            "asset_link",
        ]),
        "cp-assignee 的 Motive 工具: 按需展开的读取, 知识库, 日志, 主机与资产关联与交卷",
    );
    for (const name of ["ocellus__resource_get", "ocellus__resource_upsert", "ocellus__finding_create"])
        assert.ok(tools.includes(name), name);
    for (const name of ["SendMessage", "SessionList"]) assert.ok(tools.includes(name), name);
});

test("research template: after switching, res-planner fills the planner slot; only res-assignee/res-scout/res-reader can be dispatched (not assignee), defaulting to res-assignee, and the goal closes end to end", async (t) => {
    /** res-planner: 受理目标后提假设, 不写 role 派一个任务验证, 做完后收尾. */
    const resPlanner = async (ctx) => {
        const { session, input, tool } = ctx;
        const goal = idOf(session.history, "goal");
        if (session.rounds === 1) {
            // assignee 不在 research 的 executor 里
            await assert.rejects(
                tool("task_create", { ...work("用 assignee 做", { goal_id: goal, role: "assignee" }) }),
                /role must be one of res-assignee\/res-scout\/res-reader/,
            );
            const hypothesis = firstID(
                await tool("hypothesis_create", {
                    claim: "X 成立",
                    reason: "目标需要事实",
                    refute_if: "输出显示 X 不成立",
                    knowledge_refs: [],
                }),
            );
            // 不写 role: 默认取工作空间模板的第一个 executor (res-assignee)
            await tool("task_create", {
                ...work("核对 X", { goal_id: goal }),
                hypothesis_id: hypothesis,
            });
            return;
        }
        if (completed(input, "核对 X") && !session.finished) {
            session.finished = true;
            await tool("goal_finish", { goal_id: goal, summary: "证据充分" });
        }
    };
    const host = await hostWith(t, { "res-planner": resPlanner, "res-assignee": assignee });
    await host.setTeam("research");
    const hostGoal = await addGoal(host, "确认 X 是否成立");
    await host.run();

    assert.equal(plannerSession(host).role, "motive:res-planner", "planner 槽由 res-planner 填");
    assert.equal((await host.goal(hostGoal.id)).status, "met", "调研模板走通收尾");
    // 派发的角色来自调研模板的花名册
    const graph = await graphOf(host);
    assert.deepEqual(
        dispatchesOf(graph).map((dispatch) => [dispatch.role, dispatch.state]),
        [["res-assignee", "succeeded"]],
    );
    assert.deepEqual(host.errors, []);
});

test("the first-round brief is resent after compaction: the research template's res-planner also receives it (the rule does not filter by role; it identifies the planner by label)", async (t) => {
    const host = await hostWith(t, { "res-planner": idle });
    await host.setTeam("research");
    await addGoal(host, "调研目标");
    await host.run();
    const ps = plannerSession(host);
    assert.equal(ps.role, "motive:res-planner", "planner 槽由 res-planner 填");
    assert.ok(eventIn(ps.history, "planner.events"), "首轮输入是事件的游标");
    await host.hook("PostCompact", ps, {});
    const after = ps.inbox.join("\n");
    assert.ok(
        eventIn(after, "planner.events") && eventIn(after, "planner.compacted"),
        "常驻的 res-planner 压缩后再收到游标, 自己重新读",
    );
});

test("codes shown to the model (D8): relation summaries and events use short codes; raw get/search, graph, and host keep internal ids", async (t) => {
    const host = await fakeHost(await startPlugin(t), { agents: { assignee, planner: planning(planner) } });
    const hostGoal = await addGoal(host, "确认 X 是否成立");
    await host.run();
    assert.equal((await host.goal(hostGoal.id)).status, "met");
    const uuid = new RegExp(UUID);
    const read = host.toolOf(plannerSession(host));
    const outputs = { graph_chain: await read("graph_chain", { overview: true }) };
    const graph = await graphOf(host);
    const GETS = {
        knowledge: ["knowledge_get", "node_id"],
        log: ["log_get", "node_id"],
        hypothesis: ["hypothesis_get", "node_id"],
        task: ["task_get", "node_id"],
    };
    for (const node of graph.nodes.filter((item) => GETS[item.kind])) {
        assert.match(node.id, uuid, "图 (控制台) 是内部 id");
        const [tool, field] = GETS[node.kind];
        const code = await host.codeOf(node.id);
        assert.match(code, new RegExp(`^${CODE}$`), node.kind);
        outputs[`${tool} ${code}`] = await read(tool, { [field]: code });
    }
    // 目标达成后它名下的任务是冷的, 检索要带 include_cold
    assert.equal((await read("task_search", {})).total, 0);
    outputs.task_search = await read("task_search", { include_cold: true });
    for (const role of ["cp-planner", "cp-assignee"])
        for (const session of [...host.sessions.values()].filter((item) => item.role === `motive:${role}`))
            outputs[`${role} 的输入`] = session.history;
    assert.ok(Object.keys(outputs).length >= 8, Object.keys(outputs).join(", "));
    for (const [name, output] of Object.entries(outputs)) {
        const text = typeof output === "string" ? output : JSON.stringify(output);
        let checked = text;
        if (name === "graph_chain") checked = JSON.stringify(JSON.parse(text).nodes);
        else if (/^(knowledge|log|hypothesis|task)_get /.test(name) || name === "task_search") {
            assert.match(text, uuid, `${name}: 原始 JSON 保留内部编号`);
            continue;
        }
        assert.doesNotMatch(checked, uuid, name);
    }
    // 任务输入与事件批里的标注是 @{种类:编号}, 编号是短编号
    assert.match(outputs["cp-assignee 的输入"], /@\{task:t1\}[\s\S]*@\{hypothesis:h1\}[\s\S]*@\{goal:g1\}/);
    assert.ok(
        eventsOf(outputs["cp-planner 的输入"], "task.completed").some((event) =>
            event.products?.includes("@{knowledge:n1} X 为真"),
        ),
        "事件里的产物是短编号",
    );
    assert.doesNotMatch(
        outputs["cp-planner 的输入"],
        /\uff08verified\uff09|\uff08declared\uff09|日志:/,
        "事件里的知识库只带陈述",
    );
    // 库侧保留内部 id: 派发标签与任务 id
    const task = (await hostTasks(host)).find((item) => item.role === "cp-assignee");
    assert.deepEqual([task.key, task.task_id], [`task:${await host.refOf("t1")}:1`, await host.refOf("t1")]);
    assert.deepEqual(host.errors, []);
});

test("goal status follows the host: the planner's only status tool is goal_finish (no update_goal, goal_reopen or goal_defer); creating a task for a met goal is refused plainly; graph_chain skips codes that are not nodes and states why", async (t) => {
    const errors = [];
    let chain = null;
    const attempt = (tool, name, args) => tool(name, args).catch((error) => errors.push(`${name}: ${error.message}`));
    const agents = {
        assignee,
        planner: async (ctx) => {
            const goal = /再确认一下/.test(ctx.input) ? idOf(ctx.session.history, "goal") : null;
            if (goal && !errors.length) {
                await attempt(ctx.tool, "update_goal", { goal_id: goal, state: "open", note: "想重新审查" });
                await attempt(ctx.tool, "goal_reopen", { goal_id: goal, reason: "确认一下" });
                await attempt(ctx.tool, "goal_defer", { goal_id: goal, reason: "确认一下" });
                chain = await ctx.tool("graph_chain", { node_ids: ["v1", "n99"] });
                await attempt(ctx.tool, "task_create", work("验收通过后再派一个", { goal_id: goal }));
            }
            return await planner(ctx);
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "确认 X 是否成立");
    await host.run();
    assert.equal(ofKind(await graphOf(host), "goal")[0].state, "met");
    // 目标达成之后用户在 planner 会话里说话, 它才再跑一轮
    assert.equal(errors.length, 0);
    await host.userSay(plannerSession(host), "再确认一下");
    await host.run();
    assert.equal(errors.length, 4);
    for (const [index, name] of ["update_goal", "goal_reopen", "goal_defer"].entries())
        assert.match(errors[index], new RegExp(`^${name}: Unknown tool ${name}`));
    assert.match(
        errors[3],
        /^task_create: goal "确认 X 是否成立" \(\S+\) has been met\. No further tasks may be created for this goal\.$/,
    );
    // 认不出的编号 (没有 v 这一种, 也没有 n99 这个知识库) 不存在: 跳过并写明原因, 不让整次读图失败
    assert.deepEqual(chain.skipped, [
        { id: "v1", reason: "does not exist" },
        { id: "n99", reason: "does not exist" },
    ]);
    assert.equal(chain.nodes.length, 0, "无有效起点时不补入无关目标");
});

test("task: blocked_by starts serially; when a dependency fails (no receipt) the downstream task is recorded failed (host task cancelled) and the planner is notified", async (t) => {
    const tasks = {};
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            tasks.a = (await tool("task_create", work("准备环境"))).task_id;
            tasks.b = (await tool("task_create", { ...work("在环境上验证"), blocked_by: [tasks.a] })).task_id;
            tasks.c = (await tool("task_create", { ...work("依赖受阻的后续"), blocked_by: [tasks.b] })).task_id;
        },
        // 准备环境交回执; 在环境上验证一直不交, 催满几次后失败
        assignee: async ({ session, tool, run }) => {
            if (session.title !== "准备环境") return;
            await run("Bash", { command: "show l" }, "env ready");
            await tool("knowledge_create", { claim: "环境已就绪", quote: "env ready" });
            await tool("task_finish", { summary: "环境就绪" });
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "分步完成的目标");
    await host.step(); // planner 派三个任务; 宿主都建成 ready, 只有无依赖的开工
    assert.deepEqual(
        [...host.sessions.values()].map((s) => s.title),
        ["Planner", "准备环境"],
        "只有无依赖的任务先开工",
    );
    assert.equal((await hostTasks(host)).length, 3, "三个任务都已交给宿主");
    await host.run();
    assert.deepEqual(
        [...host.sessions.values()].map((s) => s.title),
        ["Planner", "准备环境", "在环境上验证"],
        "依赖完成后才开工下游; 依赖失败的任务不建会话",
    );
    const graph = await graphOf(host);
    const stateOf = (subject) => ofKind(graph, "task").find((node) => node.title === subject).state;
    assert.equal(stateOf("准备环境"), "completed");
    assert.equal(stateOf("在环境上验证"), "in_progress", "没交回执的任务仍在进行中, 由 planner 重试或撤回");
    const failed = await findSerial(
        dispatchesOf(graph),
        async (dispatch) => dispatch.taskID === (await host.refOf(tasks.c)),
    );
    assert.equal(failed.status, "failed");
    assert.equal(failed.state, "failed", "宿主任务失败");
    assert.match(failed.error, /Prerequisite task .* \(在环境上验证\) is incomplete/);
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.title, task.status]),
        [
            ["准备环境", "succeeded"],
            ["在环境上验证", "failed"],
            ["依赖受阻的后续", "failed"],
        ],
    );
    const history = plannerSession(host).history;
    const failures = eventsOf(history, "dispatch.failed");
    assert.ok(
        failures.some(
            (event) =>
                event.title === "在环境上验证" &&
                event.reason === "The execution session has not submitted the task after 3 reminders",
        ),
    );
    assert.ok(failures.some((event) => event.reason.startsWith("Prerequisite task")));
});

test("parallel and prerequisite: branches dispatched in the same reply start together in the same decision, a technical failure in one does not affect another; a blocked_by successor is started by the program in the decision where its predecessor ends, without waiting for the planner", async (t) => {
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            const a = await tool("task_create", work("查 A"));
            await tool("task_create", work("查 B"));
            await tool("task_create", { ...work("在 A 上验证"), blocked_by: [a.task_id] });
        },
        assignee: async ({ session, tool, run }) => {
            if (session.title === "查 B") return; // 一直不交回执: 催满几次后失败
            await run("Bash", { command: "show l" }, `${session.title}: ok`);
            await tool("knowledge_create", { claim: `${session.title} 已查清`, quote: `${session.title}: ok` });
            await tool("task_finish", { summary: session.title });
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "分头查的目标");
    const started = (from) =>
        host.invocations
            .slice(from)
            .flatMap((call) => call.actions)
            .filter((action) => action.type === "start_session" && action.label.startsWith("task:"))
            .map((action) => action.title);
    await host.step(); // planner 一次回复里派三路
    assert.deepEqual(started(0), ["查 A", "查 B"], "互不依赖的两路同一次判定里开工, 有前置的等着");
    const planner = plannerSession(host);
    const rounds = planner.rounds;
    const mark = host.invocations.length;
    await host.step(); // 查 A 做完; planner 还没跑下一轮
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.title, task.status]),
        [
            ["查 A", "succeeded"],
            ["查 B", "running"],
            ["在 A 上验证", "running"],
        ],
    );
    assert.equal(planner.rounds, rounds);
    assert.deepEqual(started(mark), ["在 A 上验证"], "前一路结束的那次判定里开工, 不等 planner");
    await host.run();
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.title, task.status]),
        [
            ["查 A", "succeeded"],
            ["查 B", "failed"],
            ["在 A 上验证", "succeeded"],
        ],
        "查 B 失败不影响另外两路",
    );
    const history = plannerSession(host).history;
    assert.ok(completed(history, "查 A"));
    assert.ok(
        eventsOf(history, "dispatch.failed").some((event) => event.title === "查 B" && event.task === "@{task:t2}"),
    );
    assert.ok(completed(history, "在 A 上验证"));
    assert.deepEqual(host.errors, []);
});

test("dispatch starts work: a task the planner dispatches mid-round starts without waiting for the round to end (the tool result asks the host to wake); later wakes and sweeps do not start it again; withdrawal stops it immediately", async (t) => {
    let midRound = null;
    let host;
    const startsOf = () =>
        host.invocations
            .flatMap((call) => call.actions)
            .filter((action) => action.type === "start_session" && action.label?.startsWith("task:"))
            .map((action) => action.title);
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            const receipt = await tool("task_create", work("查 A"));
            assert.ok(receipt.task_id);
            // 这一轮还没结束: 派出的任务已经开工
            midRound = { starts: startsOf(), tasks: (await hostTasks(host)).map((task) => [task.title, task.status]) };
            await tool("task_create", work("查 B"));
        },
        assignee: async () => {},
    };
    host = await hostWith(t, agents);
    await addGoal(host, "一派就开工");
    await host.step(); // planner 的第一轮
    assert.deepEqual(midRound.starts, ["查 A"], "派发之后, 这一轮没结束就开工");
    assert.deepEqual(midRound.tasks, [["查 A", "running"]]);
    await host.wake();
    await host.timer();
    assert.deepEqual(startsOf(), ["查 A", "查 B"], "再唤醒与巡检不重复开工");
    assert.deepEqual(host.errors, []);
});

test("task: independent tasks start together; sessions (including subsessions) identify their own task by the host-given label; sessions outside Automator cannot write", async (t) => {
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            await tool("task_create", work("查 A"));
            await tool("task_create", work("查 B"));
        },
        assignee: async ({ session, tool, run }) => {
            const writer = session.title === "查 B" ? host.toolOf(session, { childID: 7000 }) : tool;
            await run("Bash", { command: "show l" }, `${session.title}: ok`);
            await writer("knowledge_create", { claim: `${session.title} 已查清`, quote: `${session.title}: ok` });
            await writer("task_finish", { status: "succeeded", summary: session.title });
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "并行的目标");
    await host.step(); // planner 派两个任务: 每次派发请宿主唤醒, 这一轮里两路都开工, 各开一次
    const starts = host.invocations
        .flatMap((call) => call.actions)
        .filter((action) => action.type === "start_session" && action.label?.startsWith("task:"));
    assert.equal(starts.length, 2, "两路都开工, 互不等待, 各开一次");
    await host.run();
    const graph = await graphOf(host);
    const dispatches = dispatchesOf(graph);
    assert.deepEqual(
        dispatches.map((dispatch) => dispatch.state),
        ["succeeded", "succeeded"],
    );
    for (const dispatch of dispatches) {
        const session = host.session(dispatch.taskKey);
        assert.equal(dispatch.sessionID, session.id);
        const task = ofKind(graph, "task").find((node) => node.id === dispatch.taskID);
        assert.ok(ofKind(graph, "knowledge").find((node) => node.title === `${task.title} 已查清`));
    }
    const chat = host.chatTool();
    assert.equal((await chat("task_search", {})).total, 2);
    await assert.rejects(chat("task_create", work("偷偷派一个")), /Only the current planner can modify the plan/);
    await assert.rejects(chat("task_finish", { status: "failed", summary: "x" }), /This session has no active task/);
});

test("hypothesis: one per statement (creating again returns the existing one); a task carries several hypotheses (hypothesis_ids), assignee states on the knowledge entry which one it supports or refutes, and entries that do not say which are returned", async (t) => {
    const seen = {};
    const create = (tool, claim) =>
        tool("hypothesis_create", { claim, reason: "清单点名", refute_if: "源码不符", knowledge_refs: [] });
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            const ids = [];
            for (const claim of ["第 1 条说法属实", "第 2 条说法属实"]) ids.push(firstID(await create(tool, claim)));
            seen.again = await create(tool, "第 1 条说法属实");
            await tool("task_create", { ...work("核对第 1–2 条"), hypothesis_ids: ids });
        },
        assignee: async ({ input, tool, run }) => {
            const [h1, h2] = eventIn(input, "task.assigned").hypotheses.map((item) => codeIn(item.hypothesis));
            await run("Read", { file_path: "src/a.go" }, "7\tconst Limit = 3\n9\tconst Debug = false\n");
            await tool("knowledge_create", {
                claim: "第 1 条: Limit 为 3",
                quote: "const Limit = 3",
                hypothesis_id: h1,
                stance: "supports",
            });
            await tool("knowledge_create", {
                claim: "源码里只有 Limit 与 Debug 两个常量, 没有第 2 条说的开关",
                quote: "const Debug = false",
                hypothesis_id: h2,
                stance: "refutes",
            });
            seen.record = await tool("knowledge_create", {
                claim: "两条说法都和源码对得上",
                stance: "supports",
            });
            seen.finish = await tool("task_finish", { summary: "两条都核对了" });
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "核对说法清单");
    await host.run();
    assert.match(
        seen.again,
        /already records the same claim, "第 1 条说法属实" \(status: undetermined\)\. No new record was created/,
    );
    const hypotheses = ofKind(await graphOf(host), "hypothesis");
    assert.deepEqual(hypotheses.map((node) => [node.title, node.state]).sort(), [
        ["第 1 条说法属实", "valid"],
        ["第 2 条说法属实", "invalid"],
    ]);
    assert.equal(seen.finish.persisted, true);
    assert.deepEqual(
        seen.record.returned.map((item) => [item.claim, item.reason]),
        [["两条说法都和源码对得上", "hypothesis_id is required because this task tests multiple hypotheses"]],
        "任务验证几个假设时, 表态而没写是哪一个的退回, 其余照收",
    );
    const [log] = ofKind(await graphOf(host), "log");
    assert.equal(log.meta.evidence, undefined);
    assert.ok(log.meta.body, "直接保留提交的源码摘录");
});

test("planner first round fails (e.g. model API 404): resumes automatically and immediately without user action; when the resumed round fails again it resumes after the backoff expires, then starts dispatching", async (t) => {
    let failures = 2;
    const host = await hostWith(t, {
        // 首轮与立即接续的一轮, 模型请求都失败 (这一轮按上游错误结束); 之后正常
        planner: async ({ tool }) => {
            if (failures-- > 0) return "fail";
            if (!(await hostTasks(host)).length) await tool("task_create", work("做点事"));
        },
        assignee: async ({ tool }) => tool("task_finish", { status: "succeeded", summary: "做完了" }),
    });
    await addGoal(host, "目标");
    await host.settle();
    const planner = plannerSession(host);
    assert.deepEqual(
        [planner.status, planner.endReason, planner.rounds, (await hostTasks(host)).length],
        ["stopped", "error", 2, 0],
        "首轮失败后立即接续, 接续的一轮又失败",
    );
    assert.equal(count(planner.history, "接续当前批次"), 1);
    await host.watchdog();
    assert.equal(planner.inbox.length, 0, "连续第二次失败: 退避未到期, 不催");
    await host.expireRetries();
    await host.run();
    assert.equal(count(planner.history, "接续当前批次"), 2);
    assert.deepEqual(
        (await hostTasks(host)).map((task) => task.status),
        ["succeeded"],
        "接续之后照常派工",
    );
});

test("task: executing session stops without submitting → nudged once per stop; after 3 nudges this dispatch fails (host finish_task failed) and goes to the planner", async (t) => {
    const host = await hostWith(t, { planner: dispatchOnce, assignee: idle });
    await addGoal(host, "目标");
    await host.settle();
    const session = host.session("task:");
    assert.equal(session.rounds, 4);
    assert.equal(count(session.history, "task receipt is pending"), 3);
    await host.watchdog(); // 同一次停下不会再催
    assert.equal(count(seen(session), "task receipt is pending"), 3);
    const graph = await graphOf(host);
    const [dispatch] = dispatchesOf(graph);
    assert.deepEqual([dispatch.state, dispatch.status], ["failed", "failed"]);
    assert.equal(ofKind(graph, "task")[0].state, "in_progress", "没交回执: 任务仍在进行中, 由 planner 重试或撤回");
    assert.deepEqual(
        [(await hostTasks(host))[0].status, (await hostTasks(host))[0].end_reason],
        ["failed", "The execution session has not submitted the task after 3 reminders"],
    );
    assert.ok(
        failedWith(plannerSession(host).history, "The execution session has not submitted the task after 3 reminders"),
    );
});

test("task: first StopFailure retries immediately; from the second in a row with backoff — no nudge before expiry, one retry per attempt after expiry, then it goes on to complete", async (t) => {
    let failures = 2;
    const flaky = async (ctx) => (failures-- > 0 ? "fail" : await assignee(ctx));
    const host = await hostWith(t, { planner, assignee: flaky });
    await addGoal(host, "确认 X 是否成立");
    await host.settle();
    const session = host.session("task:");
    assert.deepEqual([session.status, session.rounds], ["stopped", 2], "第一次失败后立即重试, 重试的一轮又失败");
    const retries = () => eventsOf(seen(session), "task.retried").map((item) => item.error);
    assert.deepEqual(retries(), ["上游 API 超时"]);
    await host.watchdog(); // 连续第二次失败: 退避未到期, 不催, 也不按"停了没提交"催办
    assert.equal(count(seen(session), "An upstream error interrupted|task receipt is pending"), 1);
    assert.equal((await hostTasks(host))[0].status, "running");
    await host.expireRetries();
    await host.watchdog();
    await host.watchdog(); // 同一次失败只发一次
    assert.deepEqual(retries(), ["上游 API 超时", "上游 API 超时"]);
    await host.run();
    assert.equal(ofKind(await graphOf(host), "goal")[0].state, "met");
});

test("task: on the 5th StopFailure this dispatch is recorded failed and handed to the planner", async (t) => {
    const host = await hostWith(t, { planner: dispatchOnce, assignee: async () => "fail" });
    await addGoal(host, "目标");
    await host.settle(); // 首轮失败, 立即重试的一轮又失败
    const session = host.session("task:");
    for (let attempt = 1; attempt <= 3; attempt++) {
        await host.expireRetries();
        await host.watchdog();
        await host.settle();
    }
    assert.equal(session.rounds, 5);
    assert.equal(count(session.history, "An upstream error interrupted"), 4);
    const [dispatch] = dispatchesOf(await graphOf(host));
    assert.equal(dispatch.state, "failed");
    assert.equal(
        dispatch.error,
        "The execution session failed for 5 consecutive rounds due to an upstream error: 上游 API 超时",
    );
    assert.ok(
        failedWith(
            plannerSession(host).history,
            "The execution session failed for 5 consecutive rounds due to an upstream error: 上游 API 超时",
        ),
    );
});

/** 插件库里派发的催办次数. */
async function dispatchNudges(host) {
    return (await query(host.db, "SELECT nudges FROM dispatch_retries WHERE workspace_id=1")).map((row) => row.nudges);
}

test("stops from a host restart do not count as nudges: only a session stopping by itself without submitting counts — a task interrupted many times still goes on to finish", async (t) => {
    let working = false;
    const host = await hostWith(t, {
        planner: dispatchOnce,
        assignee: async (ctx) => (working ? await succeed(ctx) : undefined),
    });
    await addGoal(host, "目标");
    await host.step(); // planner 派工, 执行会话带着任务输入建出
    const session = host.session("task:");
    // 宿主重启 4 次: 被打断的轮接着做, 不计入
    for (let n = 1; n <= 4; n++) {
        host.restart();
        await host.watchdog();
        assert.deepEqual([session.status, session.endReason], ["running", "restart"], `第 ${n} 次重启后接着做`);
    }
    assert.equal((await hostTasks(host))[0].status, "running", "任务没有因为被打断而失败");
    assert.deepEqual(await dispatchNudges(host), [0], "被打断的都不计入催办");
    // 会话自己停下却没提交: 计入催办
    await host.step();
    assert.deepEqual([session.status, session.endReason], ["running", "natural"], "自己停下没提交: 催办");
    assert.deepEqual(await dispatchNudges(host), [1]);
    working = true;
    await host.run();
    assert.deepEqual(
        (await hostTasks(host)).map((task) => task.status),
        ["succeeded"],
    );
    assert.deepEqual(host.errors, []);
});

test("host restart: interrupted rounds deliver no Stop, Automator acts on end_reason in the snapshot — tasks are nudged to continue, the planner resumes immediately", async (t) => {
    let first = true;
    const interrupted = async (args) => (first ? void (first = false) : await assignee(args));
    const host = await hostWith(t, { planner, assignee: interrupted });
    await addGoal(host, "确认 X 是否成立");
    await host.step(); // planner 派工, 执行会话在跑
    host.restart();
    const execution = host.session("task:");
    assert.deepEqual([execution.status, execution.endReason], ["stopped", "restart"]);
    const calls = host.invocations.length;
    await host.watchdog();
    assert.equal(host.invocations.length, calls + 1, "重启补发的 Stop 不投递, 只有定时");
    assert.match(execution.inbox.join(""), /task receipt is pending/, "watchdog 按快照催办被打断的任务");
    await host.step(); // 任务这一轮没做完 (agent 返回空), 停下

    await host.settle();
    const planning = plannerSession(host);
    await host.userSay(planning, "(宿主重启前收到的输入)");
    host.restart();
    await host.watchdog();
    assert.equal(
        eventIn(planning.inbox.join("\n"), "planner.retried").body_markdown,
        "上一轮没有正常结束\n\n核对哪些动作已生效, 定位错误对应的环境状态和执行环节, 接续现有利用链或调整绕过, 验证方法; 记录具体故障和未覆盖范围.",
        "第一次没正常结束: 立即接续",
    );
    await host.run();
    assert.equal(ofKind(await graphOf(host), "goal")[0].state, "met");
});

test("a failed dispatch is retried at once by planner: before Motive sees the host task fail, the retry waits behind the failure, the same execution session carries on, and the goal stays open", async (t) => {
    const host = await hostWith(t, { planner: dispatchOnce, assignee: idle });
    await addGoal(host, "目标");
    for (let i = 0; i < 30 && (await hostTasks(host))[0]?.status !== "failed"; i++) await host.step();
    const execution = host.session("task:");
    assert.equal((await hostTasks(host))[0].status, "failed", "宿主任务已转失败");
    // planner 在被叫醒的这一轮里马上重试: Motive 这边记的宿主任务还是 running
    const taskID = ofKind(await graphOf(host), "task")[0].id;
    const retried = await host.toolOf(plannerSession(host))("task_retry", { task_id: taskID, reason: "接着查" });
    assert.equal(retried.action, "retry");
    await host.watchdog();
    await host.watchdog();
    assert.equal((await hostTasks(host)).length, 1, "没有另派");
    assert.equal((await hostTasks(host))[0].status, "running", "宿主任务重试后回到进行中");
    assert.match(execution.inbox.join("\n") + execution.history, /接着查/, "同一执行会话收到接续与 planner 的说明");
    assert.equal((await host.goals())[0].status, "open", "目标仍在进行中");
    assert.deepEqual(host.errors, []);
});

test("user stops an execution session: session.interrupted pauses the dispatch and sets attention=paused, Automator stays silent without failing or waking planner; user can continue (clearing attention) or cancel, and deleting planner recreates it under a new pinned label", async (t) => {
    const host = await hostWith(t, { planner: dispatchOnce, assignee: succeed });
    await addGoal(host, "目标");
    await host.step(); // planner 派工, 任务开工
    const execution = host.session("task:");
    const [task] = await hostTasks(host);
    assert.equal(plannerSession(host).pinned, true);
    assert.equal(execution.pinned, false);
    await host.userStop(execution);
    await host.watchdog();
    const [paused] = dispatchesOf(await graphOf(host));
    assert.equal(paused.status, "paused", "停会话将派发转 paused");
    assert.equal((await hostTasks(host))[0].status, "paused", "派发转一等 paused 态");
    assert.equal(execution.attention, "paused", "左栏展示态标出 paused");
    assert.deepEqual(execution.inbox, [], "Automator 保持静默不催办");
    assert.equal(
        eventsOf(await readIn(host, seen(plannerSession(host))), "dispatch.failed").length,
        0,
        "不打扰 planner",
    );

    // 用户选择接续: Motive 把 paused 恢复为 ready -> running, 清掉 attention, 同一执行会话恢复并顺利交回执
    await host.user.continueTask(task.task_id);
    assert.equal((await hostTasks(host))[0].status, "running", "接续后派发恢复 running");
    assert.equal(execution.attention, "", "恢复后清掉 attention");
    await host.settle();
    assert.equal((await hostTasks(host))[0].status, "succeeded", "接续后任务完成");

    host.deleteSession(plannerSession(host));
    await host.watchdog();
    const replacement = host.session("planner:2");
    assert.ok(replacement, "planner 会话被删后换标签 planner:2 重建");
    assert.equal(replacement.pinned, true, "换新标签的 planner 也置顶");
    assert.ok(eventIn(seen(replacement), "planner.events"), "新的 planner 收到事件的游标");
    assert.deepEqual(host.errors, []);
});

test("user stops an idle execution session (its round already ended on its own, a background shell still running): session.interrupted pauses the dispatch with attention=paused, end_reason stays natural, and the task stays paused until user cancels", async (t) => {
    const host = await hostWith(t, { planner: dispatchOnce, assignee: async () => "background" });
    await addGoal(host, "目标");
    await host.step(); // planner 派工, 任务开工
    await host.step(); // 执行会话这一轮自己结束, 后台 shell 还在跑
    const execution = host.session("task:");
    assert.deepEqual(
        [execution.status, execution.phase, execution.round, execution.endReason, execution.stopReason],
        ["idle", "none", 1, "natural", ""],
    );
    await host.watchdog();
    assert.deepEqual(execution.inbox, [], "后台命令还在跑: 不催办");

    await host.userStop(execution);
    assert.deepEqual(
        [execution.status, execution.round, execution.endReason, execution.stopReason],
        ["stopped", 1, "natural", "stop"],
        "没有进行中的轮: 宿主不改 round 与 end_reason, 只记下 stop_reason",
    );
    await host.watchdog();
    const [paused] = dispatchesOf(await graphOf(host));
    assert.equal(paused.status, "paused", "保持暂停而非失败");
    assert.equal(execution.attention, "paused");
    assert.deepEqual([execution.status, execution.inbox], ["stopped", []], "没有催办");
    assert.equal((await hostTasks(host))[0].status, "paused", "派发转一等 paused 态");

    // 用户明确取消该暂停中的任务: 任务转 abandoned 并清 attention, 通知 planner
    const [task] = await hostTasks(host);
    await host.user.cancelTask(task.task_id, "不再需要此检查");
    await host.watchdog();
    assert.equal((await hostTasks(host))[0].status, "abandoned");
    assert.equal(dispatchesOf(await graphOf(host))[0].status, "abandoned");
    assert.equal(execution.attention, "");
    assert.deepEqual(host.errors, []);
});

test("console chat: what the user says in the planner session stays in that session and Motive does not record it; workspace.deleted removes that workspace's rows from the shared database, other workspaces keep theirs, and later requests write nothing back", async (t) => {
    const host = await hostWith(t, { planner: idle });
    await addGoal(host, "目标", { criteria: "" });
    await host.settle();
    const planner = plannerSession(host);
    await host.userSay(planner, "只看 A 部分");
    await host.run();
    assert.equal(count(seen(planner), "只看 A 部分"), 1, "planner 只在会话输入里收到这一次");
    assert.ok(
        !eventsOf(seen(planner)).some((event) => String(event.content ?? "").startsWith("只看")),
        "会话里说的话不变成事件",
    );
    const other = await open(host.db, 2);
    await adoptGoal(other, "别的工作空间的目标");
    await other.close();
    assert.ok((await rowsOf(host.db, 1)) > 0);
    const kept = await rowsOf(host.db, 2);
    await host.domain("workspace.deleted", { workspace_id: 1 });
    const drop = host.invocations.at(-1);
    assert.equal(drop.rule, "drop-state");
    assert.deepEqual(drop.event.payload, { workspace_id: 1 });
    assert.equal(await rowsOf(host.db, 1), 0, "这个工作空间的行都删了");
    assert.equal(await rowsOf(host.db, 2), kept, "别的工作空间的行不动");
    // 删除之后还开着的面板读图: 回 404, 不写回行; 再删一次, 删没用过 Motive 的工作空间都不报错
    const graph = await host.http("graph");
    assert.deepEqual([graph.status, graph.body.message], [404, "Workspace 1 has been deleted"]);
    await host.domain("workspace.deleted", { workspace_id: 1 });
    await host.domain("workspace.deleted", { workspace_id: 3 });
    assert.equal(await rowsOf(host.db, 1), 0);
    assert.equal(await rowsOf(host.db, 2), kept);
    assert.deepEqual(host.errors, []);
});

test("new goals come only from goals created in the host (goal.created); what the user says in executing and planner sessions stays in that session and does not become an event", async (t) => {
    const host = await hostWith(t, {
        planner: dispatchOnce,
        // 执行中用户在控制台插了一句; 下一轮看到这句话后做完
        assignee: async ({ session, input, tool }) => {
            if (session.rounds === 1) return void (await host.userSay(session, "顺便看一下 B 模块"));
            if (input.includes("顺便看一下 B 模块"))
                await tool("task_finish", { status: "succeeded", summary: "看过" });
        },
    });
    await addGoal(host, "主目标");
    await host.run();
    await addGoal(host, "第二个目标", { remark: "另起一个" });
    await host.run();
    await host.userSay(plannerSession(host), "顺便看一下 B 模块"); // 同一句话又对 planner 说一遍
    await host.run();
    const planner = seen(plannerSession(host));
    assert.ok(
        !eventsOf(planner).some((event) => String(event.content ?? "").includes("顺便看一下 B 模块")),
        "执行会话里说的话不经事件交给 planner",
    );
    assert.equal(count(planner, "顺便看一下 B 模块"), 1, "对 planner 说的那一次在它的会话里收到");
    assert.ok(
        eventsOf(planner, "goal.created").some(
            (event) => event.title === "New goal" && event.content.startsWith("第二个目标\n\n另起一个"),
        ),
    );
});

test("HTTP: graph and workbench read models; submitting a knowledge entry requests a wake", async (t) => {
    const host = await hostWith(t, { planner: idle });
    const early = await host.http("knowledge-create", { method: "POST", body: { claim: "建目标之前已知 B" } });
    assert.equal(early.status, 200);
    assert.equal(early.body.data.status, "valid");
    assert.equal(host.sessions.size, 0, "没有进行中的目标时什么都不做");
    assert.equal((await host.http("knowledge-create", { method: "POST", body: { claim: " " } })).status, 400);
    assert.equal(host.wakes.length, 1, "写入失败不唤醒");

    await addGoal(host, "主目标");
    const opening = seen(plannerSession(host));
    assert.ok(eventIn(opening, "planner.events"), "首轮是事件的游标");
    assert.deepEqual(
        eventsOf(await readIn(host, opening)).map(({ event, claim }) => [event, claim]),
        [
            ["knowledge.created", "建目标之前已知 B"],
            ["goal.created", undefined],
        ],
        "游标覆盖建 planner 之前记下的事件, 连同新目标",
    );
    await addGoal(host, "追加的目标", { remark: "说明一下" });
    const declared = await host.http("knowledge-create", {
        method: "POST",
        body: { claim: "用户确认 A 成立", text: "会议纪要: A 已确认" },
    });
    assert.ok(declared.body.data.log_id);

    const graph = await graphOf(host);
    assert.equal(graph.workspace_id, 1);
    const goals = ofKind(graph, "goal");
    assert.deepEqual(
        goals.map((goal) => [goal.title, goal.state]),
        [
            ["主目标", "open"],
            ["追加的目标", "open"],
        ],
    );
    const knowledge = ofKind(graph, "knowledge").find((node) => node.title === "用户确认 A 成立");
    assert.equal(knowledge.created_by.kind, "user");
    assert.deepEqual(
        edges(graph, "basis")
            .filter((edge) => edge.source_node_id === knowledge.id)
            .map((edge) => edge.target_node_id),
        [declared.body.data.log_id],
    );
    const workbench = (await host.http("workbench")).body.data;
    assert.deepEqual(Object.keys(workbench).sort(), ["graph", "tasks", "version", "workspace_id"]);
    assert.equal(workbench.workspace_id, 1);
    assert.deepEqual(workbench.tasks, []);
    assert.deepEqual(
        workbench.graph.nodes.map((node) => node.id),
        graph.nodes.map((node) => node.id),
        "黑板与 graph 路由读到同一批节点",
    );
    assert.deepEqual(
        workbench.graph.edges.map((edge) => Object.keys(edge).sort()),
        workbench.graph.edges.map(() => ["outcome", "rel", "source_node_id", "target_node_id"]),
        "黑板的连线只带两端, 类型与验证结论",
    );
    assert.deepEqual(
        workbench.graph.edges.map(({ source_node_id, target_node_id, rel }) => [source_node_id, target_node_id, rel]),
        graph.edges.map(({ source_node_id, target_node_id, rel }) => [source_node_id, target_node_id, rel]),
    );
    assert.deepEqual(
        Object.fromEntries((await host.http("goals-list")).body.data.items.map((goal) => [goal.title, goal.remark])),
        { 主目标: "", 追加的目标: "说明一下" },
        "目标的说明读目标列表",
    );
    assert.equal((await host.http("graph", { id: 2 })).body.data.nodes.length, 0, "按路由里的工作空间分库");
    await host.settle();
    const later = seen(plannerSession(host));
    assert.ok(
        eventsOf(later, "goal.created").some(
            (event) => event.title === "New goal" && event.content.startsWith("追加的目标\n\n说明一下"),
        ),
    );
    assert.ok(
        eventsOf(later, "knowledge.created").some(
            (event) => event.title === "New knowledge" && event.claim === "用户确认 A 成立",
        ),
    );
});

test("HTTP: the goal page submits a knowledge entry for a goal (goal_id): 400 with no wake when the goal is not in this workspace; the planner event states it was submitted for goal '<title>'; the goal page reads findings", async (t) => {
    const host = await hostWith(t, { planner: idle });
    const goal = await addGoal(host, "主目标");
    await host.settle();
    const wakes = host.wakes.length;
    const stranger = await host.http("knowledge-create", {
        method: "POST",
        body: { claim: "A 成立", goal_id: "missing-goal" },
    });
    assert.equal(stranger.status, 400);
    assert.equal(host.wakes.length, wakes);
    const created = await host.http("knowledge-create", {
        method: "POST",
        body: { claim: "用户确认 A 成立", text: "会议纪要: A 已确认", goal_id: goal.id },
    });
    assert.equal(created.status, 200);
    await host.settle();
    assert.ok(
        eventsOf(seen(plannerSession(host)), "knowledge.created").some(
            (event) =>
                event.title === "New knowledge" &&
                event.note === 'Submitted by the user for the goal "主目标".' &&
                event.claim === "用户确认 A 成立",
        ),
    );
});

test("HTTP: Motive owns goals, tasks, and ocellus-batch", async (t) => {
    const host = await hostWith(t, { planner: idle, assignee: succeed });
    const batchRoute = host.manifest.window.routes.find((r) => r.name === "ocellus-batch");
    assert.equal(batchRoute.method, "POST");
    assert.equal(batchRoute.path, "workspaces/{id}/ocellus-batch");

    const goal = await addGoal(host, "HTTP 同步目标", { remark: "初始说明" });
    const createdTask = await host.user.createTask({ title: "直接派出的任务", goal_id: goal.id });
    assert.equal(createdTask.goal_id, goal.id);
    const listedTasks = await host.http("tasks-list");
    assert.equal(listedTasks.status, 200);
    assert.equal(listedTasks.body.data.items.length, 1);
    await host.run();
    assert.equal((await host.task(createdTask.task_id)).status, "succeeded");
});

const succeed = async ({ session, tool, run }) => {
    await run("Bash", { command: "show l" }, `${session.title}: done`);
    await tool("knowledge_create", { claim: `${session.title} 已完成`, quote: `${session.title}: done` });
    await tool("task_finish", { status: "succeeded", summary: `${session.title} 完成` });
};

test("user abandons a goal: Motive cascades cancellation to its tasks, stops running executing sessions, and the planner is told once with the reason", async (t) => {
    const agents = { planner: dispatchOnce, assignee: idle };
    const host = await hostWith(t, agents);
    const goal = await addGoal(host, "可能不需要的目标");
    await host.step(); // planner 派工, 任务开工
    const session = host.session("task:");
    assert.equal(session.status, "running");
    await host.user.patchGoal(goal.id, { status: "abandoned", reason: "不需要了" });
    assert.deepEqual([session.status, session.endReason], ["stopped", "stop"], "放弃目标后停掉会话");
    const [task] = await hostTasks(host);
    assert.deepEqual([task.status, task.end_reason], ["abandoned", "不需要了"]);
    await host.run();
    const graph = await graphOf(host);
    assert.equal(ofKind(graph, "goal")[0].state, "abandoned");
    assert.equal(dispatchesOf(graph)[0].error, "不需要了");
    const history = seen(plannerSession(host));
    assert.deepEqual(
        eventsOf(history, "goal.decided").map((event) => event.content),
        ["The user abandoned the goal: 不需要了"],
        "用户放弃目标经 goal.decided 告诉 planner, 带上原因",
    );
    assert.equal(eventsOf(history, "dispatch.failed").length, 0, "目标结束的级联取消不另行通知");
    assert.deepEqual(host.errors, []);
});

test("user reopens a closed goal: the idle planner is told with the goal and the reason, and the goal is workable again", async (t) => {
    const agents = { planner: dispatchOnce, assignee: idle };
    const host = await hostWith(t, agents);
    const goal = await addGoal(host, "要再看一眼的目标");
    await host.step();
    await host.user.patchGoal(goal.id, { status: "abandoned", reason: "先不做" });
    await host.run();
    assert.notEqual(plannerSession(host).status, "running", "planner 闲着");
    await host.user.patchGoal(goal.id, { status: "open", reason: "又有新线索" });
    await host.run();
    assert.deepEqual(
        eventsOf(seen(plannerSession(host)), "goal.decided").map((event) => event.content),
        ["The user abandoned the goal: 先不做", "The user reopened the goal:\n要再看一眼的目标\n\nReason: 又有新线索"],
        "重开叫醒闲着的 planner, 带上目标与原因",
    );
    assert.equal(ofKind(await graphOf(host), "goal")[0].state, "open");
    assert.deepEqual(host.errors, []);
});

test("retry: planner retries a failed task (never submitted a receipt) → the same session receives the planner's note and continues", async (t) => {
    const facts = {};
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds === 1) facts.task = (await tool("task_create", work("要资源的任务"))).task_id;
        },
        assignee: async (ctx) => (ctx.input.includes("资源已经补上了") ? await succeed(ctx) : undefined),
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "要资源的目标");
    for (let i = 0; i < 30 && (await hostTasks(host))[0]?.status !== "failed"; i++) await host.step();
    await host.watchdog();
    const [task] = await host.tasksOf(facts.task);
    assert.equal(task.status, "failed");
    const planner = host.toolOf(plannerSession(host));
    const retried = await planner("task_retry", { task_id: facts.task, reason: "资源已经补上了" });
    assert.deepEqual([retried.action, retried.task_key], ["retry", `task:${facts.task}:1`]);
    assert.equal(task.key, `task:${await host.refOf(facts.task)}:1`);
    await host.run();
    assert.equal((await host.task(task.key)).status, "succeeded");
    const sessions = [...host.sessions.values()].filter((s) => s.label.startsWith("task:"));
    assert.equal(sessions.length, 1, "同一会话");
    assert.equal(eventIn(sessions[0].history, "task.resumed").reason, "资源已经补上了");
    assert.deepEqual(host.errors, []);
});

test("a failed task sets attention=failed: user retries → same session continues and clears attention; user cancellation abandons with reason reaching the planner once", async (t) => {
    const facts = {};
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            facts.a = (await tool("task_create", work("升级依赖"))).task_id;
            facts.b = (await tool("task_create", work("改用私有配置"))).task_id;
        },
        // 用户重试之后接续时才做完; 之前一直不交回执, 催满几次后失败
        assignee: async (ctx) => (ctx.input.includes("The task can resume") ? await succeed(ctx) : undefined),
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "依赖及时更新");
    const failed = async () =>
        (await hostTasks(host)).length === 2 && (await hostTasks(host)).every((task) => task.status === "failed");
    for (let i = 0; i < 60 && !(await failed()); i++) await host.step();
    await host.watchdog();
    const [a] = await host.tasksOf(facts.a);
    const [b] = await host.tasksOf(facts.b);
    assert.deepEqual(
        [a.status, a.end_reason],
        ["failed", "The execution session has not submitted the task after 3 reminders"],
        "失败的原因写进派发",
    );
    assert.equal(host.session(a.key).attention, "failed", "失败派发在左栏标出 failed");

    await host.user.retryTask(a.task_id);
    assert.equal((await host.task(a.key)).status, "running", "重试回到 ready, Automator 立即在原会话接续");
    assert.equal(host.session(a.key).attention, "", "重试后清掉 failed 标注");
    await host.run();
    assert.equal((await host.task(a.key)).status, "succeeded");
    const sessions = [...host.sessions.values()].filter((s) => s.label === a.key);
    assert.equal(sessions.length, 1, "同一会话接续");
    assert.match(sessions[0].history, /The task can resume from the interruption/);
    assert.ok(!plannersSeen(host).includes("用户重试了"), "重试不叫醒 planner, 也不登记");

    const cancelled = await host.user.cancelTask(b.task_id, "改用公开的配置");
    assert.equal(cancelled.dispatch_status, "abandoned");
    assert.equal(host.session(b.key).attention, "");
    await host.run();
    const planners = plannersSeen(host);
    assert.equal(
        abandonedTimes(planners, "改用私有配置", "Cancelled by the user: 改用公开的配置"),
        1,
        "取消送达 planner 一次",
    );
    assert.equal((await host.user.retryTask(a.task_id)).status, 409, "已完成的不能重试");
    assert.deepEqual(host.errors, []);
});

/** 全部 planner 会话 (会话被删后换新标签) 看到过的输入; times 数一段原文出现了几次. */
const plannersSeen = (host) =>
    [...host.sessions.values()]
        .filter((session) => session.label.startsWith("planner"))
        .map(seen)
        .join("\n");
const times = (text, literal) => text.split(literal).length - 1;

test("user chat input in a paused or failed task session emits session.input, resumes dispatch to running, clears attention, and completes cleanly", async (t) => {
    const facts = {};
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            facts.a = (await tool("task_create", work("升级依赖"))).task_id;
            facts.b = (await tool("task_create", work("核对配置"))).task_id;
        },
        assignee: async (ctx) => {
            if (ctx.input.includes("直接继续")) return await succeed(ctx);
            return undefined;
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "聊天恢复测试");
    await host.step(); // planner 派两项任务
    const [a] = await host.tasksOf(facts.a);
    const [b] = await host.tasksOf(facts.b);
    const sessionA = host.session(a.key);
    const sessionB = host.session(b.key);
    // 暂停 A, 让 B 催满失败
    await host.userStop(sessionA);
    for (let i = 0; i < 60 && (await host.task(b.key)).status !== "failed"; i++) await host.step();
    await host.watchdog();
    assert.deepEqual([(await host.task(a.key)).status, sessionA.attention], ["paused", "paused"]);
    assert.deepEqual([(await host.task(b.key)).status, sessionB.attention], ["failed", "failed"]);

    // 用户直接在控制台向两个会话发话 -> session.input 直接恢复 running 并清 attention
    await host.userSay(sessionA, "直接继续 A");
    await host.userSay(sessionB, "直接继续 B");
    assert.deepEqual([(await host.task(a.key)).status, sessionA.attention], ["running", ""]);
    assert.deepEqual([(await host.task(b.key)).status, sessionB.attention], ["running", ""]);
    await host.run();
    assert.equal((await host.task(a.key)).status, "succeeded");
    assert.equal((await host.task(b.key)).status, "succeeded");
    assert.deepEqual(host.errors, []);
});

test("manual continue (W4g): executing session sits in an upstream-error backoff, user requests continue → clears backoff and resumes immediately without waiting; refuses while running without backoff or after task ends", async (t) => {
    // 第一次失败立即重试, 重试的一轮又失败, 执行会话停在退避里
    let failures = 2;
    const flaky = async (ctx) => (failures-- > 0 ? "fail" : await succeed(ctx));
    const host = await hostWith(t, { planner: dispatchOnce, assignee: flaky });
    await addGoal(host, "目标");
    await host.settle();
    const session = host.session("task:");
    const [task] = await hostTasks(host);
    assert.deepEqual([task.status, session.status], ["running", "stopped"], "派发运行中, 执行会话停着等待退避");
    const nudged = () => count(seen(session), "task receipt is pending|An upstream error interrupted");
    assert.equal(nudged(), 1, "只有第一次失败后立即的那次重试");
    await host.watchdog();
    assert.equal(nudged(), 1, "退避没到期, Automator 不催");

    await host.user.continueTask(task.task_id);
    assert.equal(nudged(), 2, "手动继续清掉退避并立即发重试");
    assert.equal((await host.user.continueTask(task.task_id)).status, 409, "会话已在跑, 不在退避时拒绝重复继续");
    await host.settle();
    assert.equal((await host.task(task.key)).status, "succeeded");
    assert.equal((await host.user.continueTask(task.task_id)).status, 409, "已结束的任务不能接续");
    assert.doesNotMatch(seen(plannerSession(host)), /用户的决定/, "接续不打扰 planner");
    assert.deepEqual(host.errors, []);
});

test("artifact-only submission (no summary) is recorded as usual, the host task stays running, Automator asks the same session to continue, and a later receipt completes it", async (t) => {
    let runs = 0;
    const agents = {
        planner: dispatchOnce,
        assignee: async ({ tool, run }) => {
            runs++;
            if (runs === 1) {
                await run("Bash", { command: "check 1" }, "第一节核对完");
                const receipt = await tool("knowledge_create", {
                    claim: "第一节描述的接口存在",
                    quote: "第一节核对完",
                });
                assert.deepEqual(
                    [receipt.persisted, receipt.task],
                    [true, "In progress: outputs recorded. Completion receipt pending."],
                );
                return;
            }
            await run("Bash", { command: "show l2" }, "第二节核对完");
            await tool("knowledge_create", { claim: "第二节描述的接口存在", quote: "第二节核对完" });
            await tool("task_finish", { summary: "两节都核对完" });
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "核对文档");
    await host.step();
    await host.step();
    assert.equal((await hostTasks(host))[0].status, "running");
    const notice = await readIn(host, plannerSession(host).inbox.join("\n"));
    assert.match(notice, /第一节描述的接口存在/);
    assert.doesNotMatch(notice, /task.completed|Handle these events/);
    await host.run();
    const [task] = await hostTasks(host);
    assert.equal(task.status, "succeeded");
    const sessions = [...host.sessions.values()].filter((s) => s.label.startsWith("task:"));
    assert.equal(sessions.length, 1, "同一会话接着做, 不新建任务或派发");
    assert.equal(ofKind(await graphOf(host), "task").length, 1);
    assert.match(
        sessions[0].history,
        /submitted outputs are recorded\. The task is still in progress in this session and its receipt is pending/,
    );
    assert.doesNotMatch(sessions[0].history, /task receipt is pending/, "交过产物之后的停下不算没提交");
    assert.equal(
        eventsOf(plannerSession(host).history, "knowledge.created").filter(
            (event) => event.claim === "第一节描述的接口存在",
        ).length,
        1,
        "产物可独立通知 planner",
    );
    assert.deepEqual(
        ofKind(await graphOf(host), "knowledge")
            .map((node) => node.title)
            .sort(),
        ["第一节描述的接口存在", "第二节描述的接口存在"],
        "回执之前交的产物照常归并",
    );
});

test("scenario j: planner has nothing to decide in a round and ends with zero calls — Automator counts the round as ended as usual, with no nudge, no resend, and no failure retry count", async (t) => {
    const rounds = [];
    const agents = {
        planner: async ({ session, input, tool }) => {
            rounds.push({ input, calls: session.calls });
            if (session.rounds === 1) {
                await tool("task_create", work("快任务"));
                await tool("task_create", work("慢任务"));
            }
            // 之后的每一轮都没有要决定的事: 一个工具也不调
        },
        assignee: succeed,
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "两件事");
    const planner = plannerSession(host);
    await host.step(); // planner 派出两个任务
    await host.step(); // 快任务做完; 慢任务还在跑, 完成事件攒着
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.title, task.status]),
        [
            ["快任务", "succeeded"],
            ["慢任务", "running"],
        ],
    );
    await host.age(180); // 攒满一批的时间
    await host.watchdog();
    assert.ok(completed(await readIn(host, planner.inbox.join("\n")), "快任务"));
    assert.doesNotMatch(planner.inbox.join(""), /If there is nothing you need to decide, end this round directly\./);
    assert.doesNotMatch(planner.inbox.join(""), /形成实际的图与任务决策|不要只复述结果/);
    const before = planner.calls;
    await host.step(); // planner 读完这批, 一个工具也不调就结束
    assert.equal(planner.calls - before, 1, "这一轮只有收尾的那次模型调用, 没有工具调用");
    assert.deepEqual([planner.status, planner.endReason], ["stopped", "natural"]);

    const mark = host.invocations.length;
    await host.watchdog();
    await host.watchdog();
    const toPlanner = host.invocations
        .slice(mark)
        .flatMap((call) => call.actions)
        .filter((action) => action.label === "planner");
    assert.deepEqual(toPlanner, [], "零调用的一轮不当成没进展: 不催, 不重发这一批");
    assert.equal(planner.inbox.length, 0);
    assert.deepEqual(
        (await plannerRetries(host)).map((row) => [row.failed_round, row.retries, row.exhausted_at]),
        [[null, 0, null]],
        "不计入失败重试",
    );

    await host.run(); // 慢任务做完: 新的一批照常送达, planner 照样零调用结束
    assert.equal((await hostTasks(host))[1].status, "succeeded");
    assert.ok(completed(`${rounds.at(-1).input}\n${rounds.at(-2).input}`, "慢任务"));
    assert.doesNotMatch(
        planner.history,
        /Continue and finish the current reasoning batch|The last round did not end normally/,
    );
    assert.deepEqual(
        (await plannerRetries(host)).map((row) => row.retries),
        [0],
    );
    assert.deepEqual(host.errors, []);
});

test("scenario k: planner still retries slowly after consecutive failures hit the limit — every 30 minutes, with new events queued meanwhile; batches resume after recovery (D14)", async (t) => {
    let failures = 6; // 首轮, 立即接续的一轮, 按退避接续的三轮, 第一次慢速重试
    const inputs = [];
    const host = await hostWith(t, {
        planner: async ({ input, tool }) => {
            inputs.push(input);
            if (failures-- > 0) return "fail";
            if (!(await hostTasks(host)).length) await tool("task_create", work("做点事"));
        },
        assignee: succeed,
    });
    const pending = async () =>
        (
            await query(
                host.db,
                "SELECT trigger_kind FROM reasoning_queue WHERE workspace_id=1 AND seq>COALESCE((SELECT seq FROM event_cursors WHERE workspace_id=1 AND reader LIKE 'planner%'),0)",
            )
        ).map((row) => row.trigger_kind);
    await addGoal(host, "第一个目标");
    await host.settle(); // 首轮失败, 立即接续的一轮又失败
    for (const seconds of [60, 300, 900]) {
        await host.age(seconds);
        await host.watchdog();
        await host.settle();
    }
    const [exhausted] = await plannerRetries(host);
    assert.deepEqual([exhausted.retries, exhausted.exhausted_at > 0], [5, true], "连续第 5 次: 用尽");
    const planner = plannerSession(host);
    const { next_at: nextAt, ...plan } = planner.retryPlan;
    assert.deepEqual(plan, { attempt: 5, max: 4 }, "重试计划报给了宿主 (W1): attempt 超过 max 是退避用尽");
    assert.ok(Date.parse(nextAt) - Date.now() > 1790 * 1000, "下一次是 30 分钟后的慢速重试");

    await addGoal(host, "第二个目标");
    await host.age(1790);
    await host.watchdog();
    assert.equal(planner.inbox.length, 0, "不到 30 分钟: 不催, 新事件也不送");
    assert.ok((await pending()).includes("goal.created"), "新事件照常入队");
    await host.age(10);
    await host.watchdog();
    assert.ok(eventIn(planner.inbox.join("\n"), "planner.continued"), "30 分钟到了: 慢速重试");
    await host.settle(); // 慢速重试的这一轮又失败: 再等 30 分钟
    const [slow] = await plannerRetries(host);
    assert.deepEqual([slow.retries, slow.exhausted_at], [6, exhausted.exhausted_at]);
    await host.age(1790);
    await host.watchdog();
    assert.equal(planner.inbox.length, 0);

    await host.age(10);
    await host.run(); // 这一轮正常结束: 归零, 攒着的事件接着送, 照常派工
    assert.deepEqual(
        inputs.slice(1, 7).map((input) => eventsIn(input).map((item) => item.event)),
        Array.from({ length: 6 }, () => ["planner.continued"]),
    );
    assert.match(inputs[7], /^# New events\n\n```events\n/);
    assert.ok(
        eventsOf(inputs[7], "goal.created").some(
            (event) => event.title === "New goal" && event.content.startsWith("第二个目标"),
        ),
        "恢复之后攒着的新事件接着送达",
    );
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.title, task.status]),
        [["做点事", "succeeded"]],
    );
    assert.ok((await plannerRetries(host)).every((row) => row.retries === 0 && row.exhausted_at === null));
    assert.equal(planner.retryPlan, null, "正常结束一轮后宿主上的重试计划清掉");
    assert.deepEqual(host.errors, []);
});

test("scenario l: user messages the session of a finished task — that session answers by itself, nothing is registered, no reasoning queue, no new planner round (D16)", async (t) => {
    const agents = {
        // 首轮派一个任务, 之后不动作: 目标保持进行中, planner 还在
        planner: async (ctx) => (ctx.session.rounds === 1 ? await planner(ctx) : undefined),
        // 第一轮做完任务; 任务结束后用户问的话由它自己答, 不调工具
        assignee: async (ctx) => (ctx.session.rounds === 1 ? await assignee(ctx) : undefined),
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "确认 X 是否成立");
    await host.run();
    const worker = [...host.sessions.values()].find((s) => s.role === "motive:cp-assignee");
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.role, task.status]),
        [["cp-assignee", "succeeded"]],
        "执行任务已结束",
    );
    const coordinator = plannerSession(host);
    const rounds = coordinator.rounds;
    const text = "刚才那条命令是在哪台机器上跑的?";
    await host.userSay(worker, text);
    await host.run();
    assert.match(worker.history, new RegExp(`${text.replace(/[?\uff1f]/g, ".")}$`), "话送到了那个会话, 由它自己答");
    assert.equal(coordinator.rounds, rounds, "没有新的 planner 轮次");
    assert.equal(coordinator.inbox.length, 0);
    assert.doesNotMatch(seen(coordinator), /在哪台机器上跑/);
    assert.deepEqual(host.errors, []);
});

/** 没写完成标准的目标用的 planner: 首轮派一个任务; 收到新知识库后照 after 处理. */
const closingPlanner = (facts, after) => async (ctx) => {
    const { session, input, tool } = ctx;
    facts.inputs = [...(facts.inputs ?? []), input];
    if (session.rounds === 1) {
        facts.goal = idOf(session.history, "goal");
        await tool("task_create", work("查 X"));
        return;
    }
    await after?.(ctx);
};
/** 查 X 的 assignee: 一次观察, 一条知识库; 目标没有验收项, 不用给验收项下结论. */
const lookAtX = async ({ tool, run }) => {
    await run("Bash", { command: "show x" }, "X=true\n");
    await tool("knowledge_create", { claim: "X 为真", quote: "X=true\n" });
    await tool("task_finish", { status: "succeeded", summary: "X 为真" });
};

test("goal without criteria (origin of workspace 65): no acceptance items, no acceptance; after its task finishes the planner closes it with goal_finish, stating results and basis — the host goal is met directly, the end note is the results note, knowledge entries link to the goal", async (t) => {
    const facts = {};
    const agents = {
        planner: closingPlanner(facts, async ({ input, tool }) => {
            const knowledgeEntry = idOf(input, "knowledge");
            if (!knowledgeEntry || facts.receipt) return;
            facts.receipt = await tool("goal_finish", {
                goal_id: facts.goal,
                summary: "X 的取值是 true",
                knowledge_refs: [knowledgeEntry],
            });
        }),
        assignee: lookAtX,
    };
    const host = await hostWith(t, agents);
    const hostGoal = await addGoal(host, "看一眼 X", { criteria: "" });
    await host.run();
    assert.deepEqual(firstOpenGoal(facts.inputs[0]), {
        event: "goal.created",
        seq: 1,
        at: firstOpenGoal(facts.inputs[0]).at,
        actor: "user",
        title: "New goal",
        created_by: "user",
        goal: "@{goal:g1}",
        content: "看一眼 X",
    });
    assert.match(facts.receipt, /^goal "看一眼 X" \(g1\) is closed\..*No further tasks may be created\.$/);
    const goal = await host.goal(hostGoal.id);
    assert.deepEqual([goal.status, goal.closed_reason], ["met", "X 的取值是 true"]);
    assert.deepEqual(
        (await hostTasks(host)).map((task) => [task.role, task.status]),
        [["cp-assignee", "succeeded"]],
        "直接收尾",
    );
    const graph = await graphOf(host);
    const [node] = ofKind(graph, "goal");
    const [knowledge] = ofKind(graph, "knowledge");
    assert.equal(node.state, "met");
    assert.deepEqual(
        edges(graph, "concludes").map((edge) => [
            edge.source_node_id,
            edge.target_node_type,
            edge.target_node_id,
            edge.verdict,
        ]),
        [[knowledge.id, "goal", node.id, "holds"]],
        "链路: 知识库 → 目标",
    );
    assert.deepEqual(host.errors, []);
});

test("lenient submission, receipt, and direct goal close: excerpts are saved directly and linked to knowledge entries; what remains, as written in the receipt, reaches the planner with the event and it decides whether to dispatch; the program records why a task exists; the planner closes the goal and it becomes met", async (t) => {
    const facts = {};
    const agents = {
        planner: async ({ session, input, tool }) => {
            if (session.rounds === 1) {
                facts.goal = idOf(session.history, "goal");
                // 用户建的目标直接派发; knowledge_refs 可省略
                const { knowledge_refs: _refs, ...plain } = work("摸底");
                await tool("task_create", plain);
                return;
            }
            // 回执里写的还剩什么: 查 Y 值得做就派, 查 W 不派
            if (eventsOf(input, "task.completed").some((event) => event.remaining) && !facts.dispatched) {
                facts.x = idOf(input, "knowledge");
                facts.dispatched = await tool("task_create", {
                    subject: "查 Y",
                    goal_id: facts.goal,
                    summary: "查清 Y 的取值",
                    knowledge_refs: [facts.x],
                });
                return;
            }
            if (completed(input, "查 Y") && !facts.finished) {
                facts.finished = await tool("goal_finish", {
                    goal_id: facts.goal,
                    summary: "X 答上了; Y 没查到",
                    knowledge_refs: [facts.x],
                });
            }
        },
        assignee: async ({ session, input, tool, run }) => {
            if (session.title === "摸底") {
                await run("Bash", { command: "show x" }, "X = 1 in settings.yaml\n");
                await tool("knowledge_create", { claim: "X 为 1", quote: "X = 1 in settings.yaml" });
                await tool("knowledge_create", { claim: "Z 大概是 3", quote: "Z = 3 in settings.yaml" });
                facts.first = await tool("task_finish", {
                    summary: "X 为 1; 没看到 Y",
                    remaining: ["查 Y: 摸底时没看到 Y", "查 W"],
                    extra_field: "多写的字段不看",
                });
                // 回执之后再记一条: 作为补充记下, 同一条论断归到已有的那条上
                facts.again = await tool("knowledge_create", { claim: "X 为 1.", quote: "X = 1 in settings.yaml" });
                return;
            }
            facts.input = input;
            await tool("task_finish", { summary: "没查到 Y" });
        },
    };
    const host = await hostWith(t, agents);
    const hostGoal = await addGoal(host, "查清 X 与 Y");
    await host.run();

    assert.equal(facts.first.task, "Complete: receipt received");
    assert.equal(
        facts.again.task,
        "Already complete: receipt received earlier. This submission was recorded as supplementary material.",
    );
    assert.equal(facts.again.merged.length, 1, "同一个任务里同样的论断归到已有的那条上");
    const graph = await graphOf(host);
    assert.deepEqual(
        ofKind(graph, "knowledge").map((node) => [node.title, node.state]),
        [
            ["X 为 1", "valid"],
            ["Z 大概是 3", "valid"],
        ],
    );
    const history = plannerSession(host).history;
    assert.deepEqual(eventsOf(history, "task.completed").find((event) => event.title === "摸底")?.remaining, [
        "查 Y: 摸底时没看到 Y",
        "查 W",
    ]);
    assert.equal(facts.dispatched.title, "查 Y");
    // 派发时写明的依据进任务输入; 程序记的来由 (这一轮收到的事件里的知识库) 不进
    const basisItems = eventIn(facts.input, "task.assigned").basis;
    assert.equal(basisItems.length, 1);
    assert.match(basisItems[0].knowledge, /^@\{knowledge:n\d+\}$/);
    assert.equal(basisItems[0].claim, "X 为 1");
    const check = ofKind(graph, "task").find((node) => node.title === "查 Y");
    const basis = [...edges(graph, "basis"), ...edges(graph, "context")].filter(
        (edge) => edge.source_node_id === check.id,
    );
    assert.equal(edges(graph, "context").filter((edge) => edge.source_node_id === check.id).length, 1);
    const byKind = Object.fromEntries(
        basis.map((edge) => [
            ofKind(graph, "knowledge").find((n) => n.id === edge.target_node_id).title,
            edge.connected_by.kind,
        ]),
    );
    assert.deepEqual(byKind, { "X 为 1": "session", "Z 大概是 3": "automator" });
    assert.equal(
        ofKind(graph, "task").find((node) => node.title === "查 W"),
        undefined,
        "还剩什么不记成任务",
    );
    assert.match(facts.finished, /is closed\. No further tasks may be created\./);
    assert.equal((await host.goal(hostGoal.id)).status, "met");
    assert.equal((await host.goal(hostGoal.id)).closed_reason, "X 答上了; Y 没查到");
    assert.deepEqual(host.errors, []);
});

test("knowledge entries with short or no excerpts are saved directly without derived check marks; unrecognized references drop that item and the rest is accepted", async (t) => {
    const facts = {};
    const agents = {
        planner: dispatchOnce,
        assignee: async ({ tool }) => {
            const first = await tool("knowledge_create", { claim: "A 是 1" });
            facts.receipt = await tool("knowledge_create", {
                claim: "B 是 2",
                quote: "B",
                refutes: ["n99"],
                stance: "maybe",
                hypothesis_updates: [{ status: "maybe" }],
            });
            // 漏洞单独记, 立足于刚记下的两条知识库
            await tool("ocellus__finding_create", {
                title: "A 与 B 不一致",
                knowledge_refs: [...first.ids.knowledge, ...facts.receipt.ids.knowledge],
            });
            await tool("task_finish", { summary: "凭记忆写的" });
        },
    };
    const host = await hostWith(t, agents);
    await addGoal(host, "凭记忆的目标");
    await host.run();
    const { receipt } = facts;
    assert.equal(receipt.persisted, true);
    assert.ok(receipt.notes.some((note) => /knowledge\[0\]\.stance: unrecognized value maybe/.test(note)));
    assert.ok(!receipt.notes.some((note) => /hypothesis_updates/.test(note)), "多写的字段不看");
    assert.ok(receipt.notes.some((note) => /refutes: omitted n99/.test(note)));
    const graph = await graphOf(host);
    assert.deepEqual(
        ofKind(graph, "knowledge").map((node) => node.state),
        ["valid", "valid"],
    );
    const [finding] = ofKind(graph, "finding");
    assert.equal(
        edges(graph, "basis").filter((edge) => edge.source_node_id === finding.id).length,
        2,
        "漏洞的依据是写明的知识库",
    );
});

test("a hypothesis's refutation condition is optional, and goal_finish closes the goal directly", async (t) => {
    const facts = {};
    const agents = {
        planner: async ({ session, input, tool }) => {
            if (session.rounds === 1) {
                facts.goal = idOf(session.history, "goal");
                facts.hypothesis = await tool("hypothesis_create", { claim: "X 成立" });
                await tool("task_create", work("看一眼 X"));
                return;
            }
            if (completed(input, "看一眼 X") && !facts.finished)
                facts.finished = await tool("goal_finish", {
                    goal_id: facts.goal,
                    summary: "X 为真",
                });
        },
        assignee,
    };
    const host = await hostWith(t, agents);
    const hostGoal = await addGoal(host, "看一眼 X");
    await host.run();
    assert.match(facts.hypothesis, /^Hypothesis \S+ created with status undetermined/);
    assert.match(facts.finished, /is closed/);
    assert.equal((await host.goal(hostGoal.id)).status, "met");
    assert.ok(!(await hostTasks(host)).some((task) => task.role === "reviewer"), "不发起审查");
    assert.equal((await host.goal(hostGoal.id)).closed_reason, "X 为真");
});

test("task basis: dispatch carries basis → host task carries basis (each item a full reference motive/knowledge:<knowledge entry id>)", async (t) => {
    const facts = {};
    const agents = {
        planner: async ({ session, tool }) => {
            if (session.rounds !== 1) return;
            await tool("task_create", {
                ...work("全量扫描", { detail: "扫一遍全部日志", rationale: "找出异常来源" }),
                knowledge_refs: [facts.knowledgeEntry],
            });
        },
        assignee: succeed,
    };
    const host = await hostWith(t, agents);
    facts.knowledgeEntry = (
        await host.http("knowledge-create", { method: "POST", body: { claim: "日志里有异常" } })
    ).body.data.knowledge_id;
    await addGoal(host, "找出异常来源");
    await host.run();
    const [task] = await hostTasks(host);
    const basis = [`motive/knowledge:${facts.knowledgeEntry}`];
    assert.deepEqual(task.basis, basis, "宿主任务带依据 (任务依据的知识库), 控制台按引用种类打开");
    assert.deepEqual(host.errors, []);
});
