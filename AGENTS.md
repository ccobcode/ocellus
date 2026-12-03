# AGENTS.md

Ocellus 是单进程, 单前端的安全审计与持续对抗平台: 管理目标组织的资产, 路径, 指纹, 资源, 漏洞, 测绘与探针, 并让一队 AI 专家在每个组织的工作空间里调查. 产品叫 Ocellus, 内置助手角色叫 Agent. 这份是在本仓库干活的常设规矩; 文档在独立的文档项目, 以 `@docs/<路径>` 引用, 入口是 `@docs/README.md`, 领域边界与数据归属见 `@docs/architecture.md`, 改结构前先读它.

## 代码结构

- `apps/server`: Go 后端 (独立 `go.mod`, go 命令一律 `go -C apps/server ...`).
    - `cmd/ocellus`: 单进程组装根; `cmd/ocellus-node`: 节点程序; `cmd/ocellus-workspace`: 沙箱容器辅助程序.
    - `internal/`: Ocellus 领域包, 按职责单向分层: 基础设施叶子层 (`config`, `auth`, `pgdb`, `journal`, `docker`, `rule`, `nodeapi`, `dialer`, `prober`, `scanner`), 核心治理层 (`organization`, `node`), 业务领域层 (`asset`, `survey`, `resource`, `finding`, `probe`, `bridge`, `expkit`, `browser`), 入口与适配层 (`hook`, `plugin`, `router`, `wiring`), 节点执行端 `nodeexec`, 架构守卫 `arch`.
    - `runtime/`: 运行时, 含门面 `runtime.go`, 共用叶子包 `httpx`, `procenv`, `dockersock`, 容器入口 `workspace` 与内部包 `internal/` (`agent`, `editor`, `plugin` 等).
- `apps/web`: 单页控制台: 运行时界面 (`src/agent`, `src/editor`, `src/window`, `src/app` 等) 与 Ocellus 界面 (`src/ocellus/`).
- `packages/design`: 设计系统 `@ocellus/design` 与 `/plugin-runtime` 浏览器转发层, 控制台与插件前端共用.
- `apps/browser`: 浏览器服务, 跑在每个组织自己的浏览器容器里, 见 `@docs/internals/browser.md`.
- `plugins/motive`: 内置边车插件, 经插件协议 (`plugin.json`) 挂载.
- `deploy`: 开发时的安装根, 与发布包同一布局; 构建产物与状态不进仓库, 见 `@docs/operations/deployment.md`.
- `scripts`: 构建与检查脚本.

## 命令

- `make dev` (末尾加 `hot` 热重载): 构建并启动全栈, 见 `@docs/operations/development.md`.
- `make release`: 打包四个平台的发布包, 见 `@docs/operations/deployment.md`.
- 日常改动跑直接关联的检查; 合并与发版前跑 `make test` 与 `make format-check`, 见 `@docs/operations/testing.md`.

## 约束

- 一个 PostgreSQL 库, 每个归属方一个 schema: Ocellus 在 `public`, 运行时在 `runtime`, `plugins/motive` 在 `motive`. 三方各有一份 goose 迁移基线, 互不读写对方的表, 表的归属见 `@docs/internals/database.md`.
- Ocellus 领域仅经门面 `apps/server/runtime` (限边界包) 与叶子包 `runtime/httpx`, `runtime/procenv`, `runtime/dockersock` 接入运行时; 运行时独立于 Ocellus 领域包.
- 会话的 hook, 内置工具, 子会话与上下文标签沿用 Claude Code 的命名与语义.
- 会话访问文件, 抓取网页与运行程序一律经工作空间 (`workspace.Workspace`), 安全边界为沙箱容器 (见 `@docs/runtime/sandbox.md`). 原生 `ocellus__*` 工具与 Expkit 规则容器由 Ocellus 领域经 `internal/docker` 在宿主侧执行并隔离, 容器经统一网桥出网 (见 `@docs/internals/bridge.md`).
- 每个组织对应一个浏览器容器, 仅由宿主经 `docker exec` 驱动且无发布端口; `ocellus__browser_eval` 拥有本组织容器内的全部能力 (见 `@docs/internals/browser.md`).
- 会话持久状态完全由落库记录推导, 重启后完整恢复; 内存仅保留执行期协调状态.
- Ocellus 领域经内置插件 `internal/plugin` (`ocellus__*` 工具集) 向会话暴露当前组织的读写能力. 写操作在事务内记流水 (`internal/journal`), 提交后由 `internal/hook` 投递: 控制台变更流 (`/api/v1/changes`) 在进程内直接发布, `motive` 图节点桩经待投递队列更新, 写工具返回前至多等待 2 秒使节点入图.
- 资源列表, 检索与图节点桩省略明文 `password`; 控制台经 `/api/v1/resources/{id}/value` 按需查看, 会话经 `ocellus__resource_get` 读取.
- 资产检索与指纹规则共用分对象布尔 DSL, 解析与匹配集中于 `internal/rule`, 中心与节点复用.
- HTTP JSON 响应统一经 `runtime/httpx` 输出 `{code, message, key, args, data}`, `code` 恒等于 HTTP 状态码; 第三方进程仅继承 `runtime/procenv` 白名单环境.
- 契约变更一步同步所有使用方, 仅保留当前协议, 禁止留存转发层与别名.
- 界面文字全部进双语词表 (`en` 与 `zh-CN`), 除 `zh-CN.ts` 外前端源码字符串禁止出现汉字; 工程输出 (make, 脚本, 日志, 测试标题) 用英文.
- 中文文字一律使用半角标点, 词表中文与英文之间零空格; 文档遵循 `@docs/AGENTS.md`.
- 多文件 Go 改动在 git worktree 内完成并快进合回; 提交仅包含自身路径 (`git commit -- <路径>`), 避免卷入他人未提交改动; 停进程按确切 PID.
- 计划, 调研笔记与临时文件留在仓库之外.
