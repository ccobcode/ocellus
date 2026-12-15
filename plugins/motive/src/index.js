import { openStores } from "./db.js";
import { committedWrites } from "./store.js";
import { startRuntime } from "./runtime.js";
import { roles, readPrompt } from "./roles.js";
import { readTools } from "./tools/read.js";
import { nodeGetTool } from "./tools/nodes.js";
import { planningTools } from "./tools/planning.js";
import { executionTools } from "./tools/execution.js";
import { consolidationTools } from "./tools/consolidation.js";
import { assetTools } from "./tools/assets.js";
import { AUTOMATOR, automatorHandlers } from "./automator.js";
import { ROUTES, refNode, refNodes, routeHandlers } from "./api.js";
import {
    ASSET,
    HOST,
    KNOWLEDGE,
    RECORD_MENTIONS,
    REF,
    hostAssetMention,
    knowledgeMention,
    recordMention,
    refMention,
} from "./mentions.js";
import { recordBrief, searchRecords } from "./record-query.js";
import { REF_PATTERN, forModel } from "./codes.js";
import { roleLayers, teamHandlers } from "./team.js";
import { setToolSchemas } from "./templates.js";
import { both } from "./i18n.js";

// 黑板库由宿主给 (OCELLUS_PLUGIN_DATABASE_URL: search_path 指向插件的 schema, 表已按 migrations/ 建好): 全部工作空间共用这一个库.
async function main() {
    const databaseURL = process.env.OCELLUS_PLUGIN_DATABASE_URL;
    if (!databaseURL) throw new Error("The host did not provide OCELLUS_PLUGIN_DATABASE_URL");
    const stores = await openStores(databaseURL);
    // 工具与字段说明只写调用意图; 协作契约留在角色提示词 (prompts/), 公共数据说明经 agent.prompt 注入所有会话.
    const tools = [
        nodeGetTool(stores),
        ...forModel(stores, [
            ...readTools(stores),
            ...planningTools(stores),
            ...executionTools(stores),
            ...consolidationTools(stores),
            ...assetTools(stores),
        ]),
    ];
    // 模板按角色重写工具契约时照它取基础 schema 合并 (见 templates.js, roles.js).
    setToolSchemas(tools);
    const definition = ({ call, ...rest }) => rest;

    await startRuntime({
        // 清单按领域分两组: agent (工具, Role, Automator, 引用种类) 与 window (路由, 分区, 视图).
        manifest: () => ({
            agent: {
                prompt: readPrompt("common.md"),
                tools: tools.map(definition),
                roles: roles(),
                automators: [AUTOMATOR],
                // @ 引用种类 (均打开节点详情): 各类节点以节点 id 为键, ref 以短编号为键并按 pattern 匹配渲染.
                mentions: [
                    { kind: "goal", label: both("Goal", "目标"), view: "node" },
                    { kind: KNOWLEDGE, label: both("Knowledge", "知识库"), view: "node" },
                    { kind: "finding", label: both("Finding", "漏洞"), view: "node" },
                    { kind: "hypothesis", label: both("Hypothesis", "假设"), view: "node" },
                    { kind: "task", label: both("Task", "任务"), view: "node" },
                    { kind: "log", label: both("Log", "日志"), view: "node" },
                    { kind: "resource", label: both("Resource", "资源"), view: "node" },
                    { kind: HOST, label: both("Host", "主机"), view: "node" },
                    { kind: ASSET, label: both("Asset", "资产"), view: "node" },
                    { kind: REF, label: both("Code", "编号"), view: "node", pattern: REF_PATTERN },
                ],
            },
            window: {
                routes: ROUTES,
                // 工作空间的推理与图分区: 目标, 黑板, Graph (主机, 资产, 资源与发现归属顶层控制台).
                panes: [
                    { key: "goals", label: both("Goals", "目标") },
                    { key: "workbench", label: both("Blackboard", "黑板") },
                    { key: "graph", label: "Graph" },
                ],
                views: [
                    // sharedTab: 各节点共用一个标签, 点别的节点在这个标签里换 (宿主经 /plugin-views 交给控制台)
                    { key: "node", label: both("Node", "节点详情"), sharedTab: true },
                ],
            },
        }),
        tools: Object.fromEntries(tools.map((tool) => [tool.name, tool])),
        automators: { [AUTOMATOR.id]: automatorHandlers(stores) },
        routes: routeHandlers(stores),
        mentions: {
            [KNOWLEDGE]: knowledgeMention(stores),
            ...Object.fromEntries(
                RECORD_MENTIONS.map((type) => [type, recordMention(stores, type, { searchRecords, recordBrief })]),
            ),
            [HOST]: hostAssetMention(stores, HOST),
            [ASSET]: hostAssetMention(stores, ASSET),
            [REF]: refMention(stores, { refNode, refNodes }),
        },
        teams: { [AUTOMATOR.id]: teamHandlers() },
        layers: roleLayers,
        committed: committedWrites,
    });
}

// stdin 关闭 (宿主 shutdown 或退出) 时直接退出进程, 未提交事务随连接断开回滚.
main().then(
    () => process.stdout.write("", () => process.exit(0)),
    (error) => {
        console.error(error?.stack ?? String(error));
        process.exit(1);
    },
);
