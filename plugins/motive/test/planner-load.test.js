import test from "node:test";
import assert from "node:assert/strict";
import { fakeHost, startPlugin } from "./host.js";
import { eventsIn } from "./fixtures.js";

/**
 * planner 的输入规模, 搭一个中等规模的场景: 三个目标 (第 1–13 条, 第 14–26 条说法, 以及 4 处文档修改), 先各清点一遍,
 * 再一条说法一个假设一个任务, 每 4 条复核一次; 都做完后 planner 不再动作, 目标照旧进行中. planner 每轮像真的
 * planner 那样先读进行中的目标与任务账本, 再顺着事件里的节点读一层关联链. 输入按模型调用累计: 每次调用读系统提示与工具说明, 再加会话
 * 至今的上下文.
 */
/** 给模型看的编号: 短编号 (D8, 如 h12). */
const CODE = "[a-z][1-9]\\d*";
const GOALS = [
    { title: "核对说法清单第 1 到 13 条是否属实", items: Array.from({ length: 13 }, (_, i) => `第 ${i + 1} 条说法`) },
    { title: "核对说法清单第 14 到 26 条是否属实", items: Array.from({ length: 13 }, (_, i) => `第 ${i + 14} 条说法`) },
    { title: "列出文档里与代码不符, 需要修改的地方", items: Array.from({ length: 4 }, (_, i) => `文档第 ${i + 1} 处`) },
];
const work = (subject, extra = {}) => ({
    subject,
    summary: `${subject}: 读源码, 逐条给出结论与代码位置, 保留直接输出.`,
    knowledge_refs: [],
    ...extra,
});
/**
 * planner: 按黑板上的事实与这一轮的事件决定: 进行中的目标与任务账本; 清点的回执里写的还剩什么 (一条一件) 随事件
 * 送到, 当轮就派出去.
 */
async function planner({ input, tool }) {
    const open = (await tool("graph_chain", { overview: true, relation_types: ["reviews"], limit: 200 })).nodes.filter(
        (node) => node.node_type === "goal",
    );
    const ledger = (await tool("task_search", { limit: 200 })).items.map((item) => ({
        id: item.node_id,
        status: item.status,
        subject: item.title,
    }));
    const find = (subject) => ledger.find((item) => item.subject === subject);
    const done = (subject) => find(subject)?.status === "completed";
    const events = eventsIn(input);
    const remaining = new Set(events.flatMap((event) => event.remaining ?? []));
    for (const goal of open) {
        const spec = GOALS.find((item) => item.title === goal.summary);
        const inventory = `清点: ${goal.summary}`;
        if (!find(inventory)) {
            await tool("task_create", { ...work(inventory), goal_id: goal.id });
            continue;
        }
        if (!done(inventory)) continue;
        for (const name of spec.items) {
            const check = find(`核对${name}`);
            if (!check && remaining.has(`核对${name}`)) {
                const hypothesis = (
                    await tool("hypothesis_create", {
                        claim: `${name}属实`,
                        reason: "清点里点名的说法",
                        refute_if: "源码与说法不一致",
                    })
                ).match(new RegExp(`Hypothesis (${CODE})`))[1];
                await tool("task_create", {
                    ...work(`核对${name}`),
                    goal_id: goal.id,
                    hypothesis_id: hypothesis,
                });
            } else if (
                check &&
                done(`核对${name}`) &&
                Number(/^第 (\d+) 条说法$/.exec(name)?.[1]) % 4 === 0 &&
                !find(`复核${name}`)
            )
                await tool("task_create", { ...work(`复核${name}`), goal_id: goal.id });
        }
    }
    const focus = [
        ...new Set(
            [...input.matchAll(new RegExp(`@\\{(?:knowledge|task|hypothesis):(${CODE})\\}`, "g"))].map((m) => m[1]),
        ),
    ];
    if (focus.length) await tool("graph_chain", { node_ids: focus.slice(0, 8), in_depth: 1, out_depth: 1 });
}

/** assignee: 清点在回执里一条条写还剩什么; 核对一条说法 (单数属实, 双数不属实), 知识库上写明支持还是反驳它的假设; 复核只补一条知识库. */
async function assignee({ session, input, tool, run }) {
    const goal = GOALS.find((item) => input.includes(item.title)) ?? GOALS[0];
    const item = input.match(/核对(第 \d+ 条说法|文档第 \d+ 处)/)?.[1];
    if (session.title.startsWith("清点: ")) {
        await tool("task_finish", {
            summary: `清点出 ${goal.items.length} 条`,
            remaining: goal.items.map((name) => `核对${name}`),
        });
        return;
    }
    const n = Number(/(\d+)/.exec(session.title)[1]);
    const output = `$ grep -n 设置 src/module${n}.go\n${n * 7}:\tconst Limit${n} = ${n * 3}\n`;
    await run("Bash", { command: `grep -n 设置 src/module${n}.go` }, output);
    const recheck = session.title.startsWith("复核");
    const holds = n % 2 === 1;
    await tool("knowledge_create", {
        claim: `${item ?? session.title}: src/module${n}.go 第 ${n * 7} 行 Limit${n} = ${n * 3}`,
        quote: `const Limit${n} = ${n * 3}`,
        ...(recheck ? {} : { stance: holds ? "supports" : "refutes" }),
    });
    await tool("task_finish", { summary: `${session.title} 做完` });
}

/** 跑完整个场景, 返回 planner 全部会话的输入规模. 每个会话一轮算 60 秒 (模拟真实的时间流逝: 退避, 定时巡检). */
async function measure(t) {
    const host = await fakeHost(await startPlugin(t), {
        agents: { planner, assignee },
        secondsPerRound: 60,
    });
    for (const goal of GOALS) await host.user.createGoal({ title: goal.title, remark: "每条都有结论与代码位置" });
    await host.run(200);
    const tasks = await host.tasks();
    assert.equal(tasks.filter((task) => task.role === "cp-assignee").length, 39, "3 次清点, 30 次核对, 6 次复核");
    assert.ok(tasks.every((task) => task.status === "succeeded"));
    assert.deepEqual(
        (await host.goals()).map((goal) => goal.status),
        ["open", "open", "open"],
        "都做完后 planner 没有动作: 目标照旧进行中, 没有提醒也不搁置",
    );
    assert.deepEqual(host.errors, []);
    return host.load("motive:cp-planner");
}

test("full planner progression: three goals and 39 execution tasks all complete within the same planning session", async (t) => {
    const load = await measure(t);
    assert.equal(load.sessions, 1);
    assert.ok(load.rounds > 1, "同一会话连续处理多轮事件");
});
