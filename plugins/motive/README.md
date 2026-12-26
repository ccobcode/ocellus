# Motive

Motive 是 Ocellus 的安全目标, 推理黑板与协作编排插件. 宿主 Ocellus 领域维护主机, 资产, 路径, 资源与漏洞的业务真值, 其中主机, 被引用资产, 资源与漏洞投影为图桩节点 (`graph_nodes`); Motive 原生维护安全目标 (`goals`) 与推理黑板, 专家角色围绕共享黑板协作规划, 调查, 写回知识库, 复核成稿与知识整合. 语义见 `@docs/motive/blackboard-semantic-model.md`, 架构分工见 `@docs/motive/architecture.md`.

Motive 以常驻 Node.js 边车运行在 Ocellus 中 (协议版本 8): 会话, 模型, 沙箱, 工作团队 (`agent_teams`), 事件投递与控制台归宿主; Motive 维护关系图 (`graph_nodes`, `relations`), 目标, 任务与派发, 知识库, 假设, 日志, 目标审查, 冷链摘要与推理事件队列.

## 安装

Motive 为 Ocellus 内置插件: `make motive-ready` 生成目录形态 `deploy/plugins/motive/` (含内置模板 `templates/` 与插件 Skill `skills/`), 后端启动时自动加载; 上传安装用单文件包经 `pnpm -C plugins/motive pack:plugin` 构建 (`dist/motive.js`).

## 使用

工作空间提供 "目标" (`goals`), "黑板" (`workbench`), "Graph" (`graph`) 三个分区及右侧共享 "节点详情" (`node`) 视图:

- "目标" 分区管理安全目标, 支持新建, 新建任务, 编辑, 达成, 放弃, 重开及按状态与团队筛选.
- "黑板" 分区按全部, 任务, 假设, 知识库与日志切换浏览; "任务" 分类支持新建任务, 状态筛选, 暂停, 继续, 重试, 取消与跳转会话.
- "Graph" 分区以 3D 图与列表展示目标, Ocellus 图桩与推理节点的完整关系链, 支持冷链折叠与来源回溯.
- "节点详情" 视图展示任意节点元数据, 依据树, 派发历史与关系, 并在目标节点内提供目标操作与知识库整合触发.
- Ocellus 领域经 `POST workspaces/{id}/ocellus-batch` 批量同步图桩, 投影关系与推理队列信号.

Automator 按黑板事实与宿主会话快照机械对账: 有开放目标或外部任务时拉起 planner, 按并发上限 (`max_task_concurrency`, 默认 12) 经动作驱动执行会话, 为草稿态漏洞驱动 `writer` 成稿会话, 并将新事件批量送交 planner. 目标终结后过程记录自动收进冷链摘要; 请求整合时启动 curator 合并知识库, 清理多余假设与任务并清空 planner 已读事件 (同工作空间同时仅执行一次整合).

### 团队模板

内置模板 `cyber-proactive` (主动安全测试团队) 搭配插件 Skill `motive:contract` 及 Ocellus 领域 Skill (`ocellus:browser`, `ocellus:fingerprint`, `ocellus:expkit`, `ocellus:service-status`). 模板目录名即模板 id, 包含 `template.yaml`, 各专家同名提示文件 `<name>.md` 及可选 `skills/<skill>/SKILL.md`:

```yaml
label: 调研团队
description: 调研一个主题, 包含规划, 搜集, 执行与审查角色.
roles:
    - name: res-planner
      function: planner
      description: 规划调研, 沿关联链推理并派发任务.
    - name: res-assignee
      function: executor
      description: 执行一般调查任务并交附原文的知识库与回执.
    - name: res-scout
      function: recon
      description: 搜集主题来源并记录带出处的观察.
    - name: res-reader
      function: executor
      description: 逐字精读文档与代码并输出附原文结论, 只读.
      tools: [Read, Glob, Grep, Bash, SendMessage, SessionList, SessionTrace, motive.*]
    - name: res-reviewer
      function: reviewer
      description: 在独立上下文中依据目标与知识库给出审查建议.
```

- `label` 与 `description` 支持字符串或 `{"en": ..., "zh-CN": ...}` 双语对象; `<name>.md` 追加在职能基础提示之后 (`overwrite: true` 时替换角色提示, 公共说明 `prompts/common.md` 独立注入).
- `function` 限定为 `planner`, `recon`, `executor`, `reviewer`, `curator`, `writer` (`recon`, `curator`, `writer` 可省). `planner` 固定常驻, `reviewer`/`curator`/`writer` 固定一次性, `recon`/`executor` 默认一次性并支持 `lifecycle: resident`. Schema 见 [`schema/template.schema.json`](schema/template.schema.json).
- 自定义模板存于运行时目录 `plugin-data/motive/templates/<id>/`, 开发者模式下在 设置 -> 工作团队 复制与编辑.

## 存储

全部工作空间共用宿主 PostgreSQL 中 Motive 的独立 schema (宿主启动前执行 `migrations/` 迁移并经 `OCELLUS_PLUGIN_DATABASE_URL` 注入连接串), 每张表以 `workspace_id` 隔离行:

- 时间存 `TIMESTAMPTZ` (代码侧统一为 Unix 秒), JSON 存 `JSONB`; 入库文本与 JSON 中的 NUL 与孤立代理对替换为 U+FFFD.
- SQL 须在每张引用表上限定 `workspace_id=$ws`, 未限定语句被 `Store` 拒绝.
- 同工作空间写事务经事务级 advisory lock 排队; 删除工作空间时在单事务内清除其全部行.

## 开发

要求 Node `>= 22.18`, 依赖经仓库根目录 `pnpm install` 安装. 测试连接 `TEST_DATABASE_URL` 为每个用例创建随机 schema 并自动清理:

```sh
make test-motive                      # 运行黑板库, Automator, 图模型与推进测试
make motive-ready                     # 生成 deploy/plugins/motive/
pnpm -C plugins/motive build:web      # 构建 web/dist/
pnpm -C plugins/motive pack:plugin    # 打包 dist/motive.js
```

`make dev hot` 同时运行 `node dev.mjs --out deploy/plugins/motive`, 监听 `src/`, `prompts/`, `templates/`, `skills/`, `migrations/`, `schema/`, `plugin.json`, `web/motive/` 与 `web/motive.css` 存盘重建. 表结构变更在 `migrations/` 基线后追加编号迁移, 新表以 `workspace_id` 列打头.
