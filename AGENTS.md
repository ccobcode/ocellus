# AGENTS.md

Ocellus 是私有化安全审计与持续验证平台: 管理目标组织的网络平面, 主机, 资产, 路径, 指纹, 资源, 漏洞, 测绘, 探针, 网桥, Expkit 规则与受管浏览器, 并由多角色 AI 团队在隔离工作空间内持续调查. 产品名为 Ocellus, 内置助手角色名为 Agent.

## 代码结构

- `apps/server`: Go 后端 (独立 `go.mod`, go 命令一律使用 `go -C apps/server ...`).
    - `cmd/ocellus`: 服务端主程序与组装根; `cmd/ocellus-node`: 扫描节点程序; `cmd/ocellus-workspace`: 沙箱与浏览器容器辅助程序.
    - `internal/`: Ocellus 领域包, 按单向分层组织: 基础设施叶子层 (`config`, `auth`, `pgdb`, `journal`, `docker`, `rule`, `nodeapi`, `dialer`, `prober`, `scanner`), 核心治理层 (`organization`, `node`), 业务领域层 (`asset`, `survey`, `resource`, `finding`, `probe`, `bridge`, `expkit`, `browser`, `notification`), 入口与适配层 (`hook`, `plugin`, `router`, `wiring`), 节点执行端 `nodeexec`, 架构守卫 `arch`.
    - `runtime/`: 独立运行时, 含门面 `runtime.go`, 共用叶子包 `httpx`, `procenv`, `dockersock`, 容器入口 `workspace` 与内部实现 `internal/` (`agent`, `editor`, `plugin`, `arch` 等).
- `apps/web`: React 单页控制台, 分为下层运行时界面 (`base ← window ← editor ← agent ← plugins ← app`) 与上层 Ocellus 界面 (`src/ocellus/`).
- `packages/design`: 共享设计系统 `@ocellus/design` 与 `/plugin-runtime` 浏览器转发层, 控制台与插件前端共用.
- `apps/browser`: 组织独立浏览器容器内运行的 Playwright 服务.
- `plugins/motive`: 内置边车插件, 经插件协议 (`plugin.json`) 挂载, 提供工作团队, Motive 黑板与图谱视图.
- `deploy`: 开发安装根, 与发布包保持同一目录布局 (构建产物, `data/`, `runtime/` 与 `.env` 不纳入版本控制).
- `scripts`: 构建, 控制台浏览器测试, 标点/文案与文档链接检查脚本.

## 常用命令

- `make dev` (`make dev hot` 开启后端与 Motive 热重载): 构建并启动 PostgreSQL, 沙箱镜像, 服务端与 Vite 控制台.
- `make release`: 打包 Linux / macOS (`amd64`, `arm64`) 发布包与 `SHA256SUMS` 至 `dist/`.
- `make test`: 运行完整验证 (`go vet`, `go test ./...` 含架构守卫, 前端单测, Motive 测试, 无头浏览器检查, `check-punct`, `check-docs`, `lint`).
- `make db-stats`: 列出开发库累计耗时最多的 20 条 SQL (`pg_stat_statements`).
- `make format` / `make format-check`: 对 `apps/server` 运行 `gofmt -s`, 对仓库运行 Prettier 格式化与校验.
- `make check-punct` / `make fix-punct`: 校验并修复中文标点与中英文间距 (README 与设计文档不在此列; 顿号与逗号的取舍由作者判断).

## 架构与安全约束

以下约束多数由 `apps/server/internal/arch` 与前端单测自动守护:

- **数据库分库分权**: PostgreSQL 按归属方划分三个 schema (`public` 归 Ocellus, `runtime` 归运行时, `motive` 归 `plugins/motive`), 各自维护 goose 迁移基线且互不读写对方表. `public` 内每张业务表归属单一领域包 (`tables_test.go`), 写入仅经该领域 `Service` (`services_test.go`).
- **前后端单向分层**: Ocellus 后端领域仅经门面 `apps/server/runtime` (限边界包) 与叶子包 `runtime/httpx`, `runtime/procenv`, `runtime/dockersock` 接入运行时, 运行时不依赖 Ocellus 领域 (`arch_test.go`). 前端严格单向向下依赖, 运行时界面不导入 `src/ocellus/` (`apps/web/src/domains.test.mjs`).
- **运行时与会话语义**: 会话的 hook, 内置工具, 子会话与上下文标签沿用 Claude Code 命名与语义; 持久状态完全由落库记录推导, 重启后完整恢复, 内存仅保留执行期协调状态.
- **执行与网络隔离**: 会话文件访问, 网页抓取与命令执行均经工作空间 (`workspace.Workspace`) 在组织 Docker 沙箱内隔离运行; 原生 `ocellus__*` 工具与 Expkit 规则容器由宿主经 `internal/docker` 编排隔离, 出网流量经统一网桥 (`internal/bridge`) 路由. 每个组织独占一个无发布端口的浏览器容器, 仅由宿主经 `docker exec` 驱动, `ocellus__browser_eval` 作用域限定于本组织容器.
- **领域工具, 流水与凭据脱敏**: `internal/plugin` 向会话暴露 `ocellus__*` 组织工具集, 插件的只读工具另经 `/api/v1/mcp` 供外部 MCP 客户端按组织令牌检索; 写操作在事务内记流水 (`internal/journal`), 提交后由 `internal/hook` 投递至进程内变更流 (`/api/v1/changes`) 与 `motive` 待投递队列 (写工具返回前至多等待 2 秒入图). 资源列表, 检索与图节点桩省略明文 `password`, 仅经 `/api/v1/resources/{id}/value` 或 `ocellus__resource_get` 按需读取.
- **查询性能**: 领域列表的分页一律经 `internal/pgdb` (`List`; 跨端点与站点两个分支的 `assets` 视图用 `ListBranches`), 不手写 `OFFSET` (`tables_test.go`). 列表的 SQL 条数与行数无关, 资产与主机的核心检索必须有可用的索引: 新增排序键或检索字段时同步加索引并补进 `internal/router/queries_test.go`. 可空排序列在 `pgdb.Order` 的键表里写 `NULLS LAST`, 非空列不写. 会话搜索走 `agent_messages.search_text` 的 trigram 索引, 不在 SQL 里逐条解析消息 JSON.
- **共用 DSL, HTTP 与进程环境**: 资产检索与指纹规则共用 `internal/rule` 分对象布尔 DSL, 服务端与节点复用. HTTP JSON 响应一律经 `runtime/httpx` 输出 `{code, message, key, args, data}` 且 `code` 等于 HTTP 状态码 (`httpx_test.go`); 后端非测试日志一律使用 `log/slog` (`logging_test.go`); 第三方子进程仅继承 `runtime/procenv` 白名单环境变量.
- **国际化与控制台守卫**: 前端界面文案统一维护在 `en` / `zh-CN` 词表中, 除 `zh-CN.ts` 外源码字符串禁止出现汉字 (`apps/web/src/i18n/no-han.test.mjs`); 中文文案与代码注释按大厂规范使用全角句内标点, 汉字与英文/数字之间留一个半角空格 (`scripts/punctuation.mjs`, 见 `make check-punct`); 后端暴露给控制台的每个错误键须同时录入双语词表 (`errorkeys_test.go`); 控制台单选控件, 语义徽标与壳层导航遵守 `selectors_test.go`.
- **配套设计文档**: 若并排检出独立文档仓库, 代码注释中的 `@docs/<路径>` 指向对应文档页 (入口 `@docs/README.md`, 架构 `@docs/architecture.md`).
