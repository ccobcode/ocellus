<p align="center">
  <img src="apps/web/public/brand/ocellus-icon-light.svg" width="112" alt="Ocellus">
</p>

<h1 align="center">Ocellus</h1>

<p align="center">私有化部署的安全审计与持续对抗平台, 由一队 AI 专家测试每个目标组织</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL_3.0-blue.svg" alt="License: AGPL-3.0"></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black" alt="React 19">
  <img src="https://img.shields.io/badge/Vite-8-646CFF?logo=vite&logoColor=white" alt="Vite 8">
  <img src="https://img.shields.io/badge/PostgreSQL-18-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL 18">
</p>

<p align="center"><a href="README.md">English</a>　<a href="README.zh-CN.md">简体中文</a></p>

---

Ocellus 以安全目标驱动多角色 AI 专家持续执行黑盒测试与白盒代码审计, 并在概览页汇总各组织的待处理风险, 资产规模与 Token 用量.

![概览](.github/assets/screenshots/overview.zh-CN.png)

## 自主调查与证据图谱

设定全量审计, 服务器控制, 管理员控制或数据控制等目标后, 规划, 侦察, 验证利用, 源码审计, 审查与成稿角色并发推进, 将任务, 假设, 知识库与原始日志沉淀在共享的 Motive 黑板与可回放的 3D Motive Graph 中. 每条假设都经实测确认或排除, 证据链闭合的缺陷才会形成带影响范围与边界的漏洞报告.

<table>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/new-goal.zh-CN.png" alt="新建目标" /><br />
      <sub><b>新建目标</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/blackboard.zh-CN.png" alt="Motive 黑板" /><br />
      <sub><b>Motive 黑板</b></sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/motive-graph.zh-CN.png" alt="Motive Graph" /><br />
      <sub><b>Motive Graph</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/finding.zh-CN.png" alt="漏洞详情" /><br />
      <sub><b>漏洞详情</b></sub>
    </td>
  </tr>
</table>

## 网络拓扑与规则验证

资产与发现按公网, VPC, 内网与本机等网络平面组织成可达拓扑. 资产 Graph 从节点与网桥出发, 串联网络平面, 主机解析关系, 开放服务, 凭据资源与漏洞: 测试取得的 SSH, 数据库或云密钥作为资源持续探活, 也可作为跳板接入更深层的私网平面. 常见组件的已知漏洞通过 Expkit 在隔离容器中按规则复现验证.

<table>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/hosts.zh-CN.png" alt="主机" /><br />
      <sub><b>主机</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/asset-graph.zh-CN.png" alt="资产 Graph" /><br />
      <sub><b>资产 Graph</b></sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/expkit.zh-CN.png" alt="Expkit 规则" /><br />
      <sub><b>Expkit 规则</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/expkit-detail.zh-CN.png" alt="Expkit 规则详情" /><br />
      <sub><b>Expkit 规则详情</b></sub>
    </td>
  </tr>
</table>

## 沙箱环境与角色调优

AI 团队在隔离的 Docker 沙箱与组织独立浏览器中运行真实命令与脚本, 沙箱镜像, 环境变量与范围约束均可按目标自定义. 每位专家角色可单独指定模型, 思考模式与推理强度, 适配不同难度的规划, 审计与侦察任务. 操作员与 AI 共用同一套文件树, 代码编辑器与沙箱终端, 随时介入验证或通过内置助手 Agent 追问证据与进展.

<table>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/terminal.zh-CN.png" alt="工作空间终端" /><br />
      <sub><b>工作空间终端</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/session.zh-CN.png" alt="Agent 会话" /><br />
      <sub><b>Agent 会话</b></sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/workspace-models.zh-CN.png" alt="团队模型" /><br />
      <sub><b>团队模型</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/workspace-sandbox.zh-CN.png" alt="工作空间执行环境" /><br />
      <sub><b>工作空间执行环境</b></sub>
    </td>
  </tr>
</table>

## 使用

`ocellus` 进程运行在宿主机上, 全部数据存在一个 PostgreSQL 库里, 控制台在 `http://127.0.0.1:10600`. Docker 运行 PostgreSQL, 工作空间沙箱, Expkit 规则容器和每个组织一个的浏览器容器. 测绘与资源探针由节点执行, 节点是扫描机器上的 `ocellus-node` 进程.

| 方式       | 运行位置                              |
| :--------- | :------------------------------------ |
| 从源码运行 | 本机                                  |
| 发布包     | Linux 或 macOS 服务器, amd64 或 arm64 |

### 1. 从源码运行

需要 Go 1.26, Node.js 22.18+, pnpm 与 Docker.

```bash
git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make dev
```

首次运行生成带随机密钥的 `deploy/.env` 并打印 `ADMIN_PASSWORD`. 打开 `http://127.0.0.1:10600`, 以 `admin` 登录. `make dev hot` 在源码变动时重建后端与 Motive.

### 2. 发布包

`make release` 为每个平台在 `dist/` 下打一个包. 服务器需要 Docker 与 Compose v2, Node.js 22.18+ 以及 `openssl`.

```bash
VERSION=1.0.0              # package.json 里的版本
TARGET=linux_amd64         # linux_amd64, linux_arm64, darwin_amd64 或 darwin_arm64
SERVER=root@192.0.2.10

git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make release
scp dist/ocellus_${VERSION}_${TARGET}.tar.gz $SERVER:
ssh $SERVER "tar -xzf ocellus_${VERSION}_${TARGET}.tar.gz && cd ocellus_${VERSION}_${TARGET} && ./init-env.sh && docker compose build && docker compose up -d"
ssh $SERVER "cd ocellus_${VERSION}_${TARGET} && ./bin/ocellus"
```

`init-env.sh` 打印 `ADMIN_PASSWORD`. `./bin/ocellus` 在前台运行, 交给 systemd 等托管.

### 3. 添加节点

节点主动向 Ocellus 发起连接, 可位于 NAT 之后. 把 `.env` 的 `PUBLIC_LISTEN_ADDR` 设为节点可达的地址 (如 `0.0.0.0:10600`) 并重启 `ocellus`. 在 基础设施 → 节点 → 新建节点 建好节点, 再到扫描机器上执行令牌弹窗给出的命令:

```bash
GATEWAY=http://192.0.2.10:10600
TOKEN=                     # 节点令牌, 新建节点时只显示一次

curl -fsSL $GATEWAY/api/v1/nodes/install.sh | OCELLUS_NODE_TOKEN=$TOKEN OCELLUS_GATEWAY=$GATEWAY sh
```

脚本从 Ocellus 下载这个平台的节点程序, 核对 SHA-256 后在后台启动. 节点版本与服务端不同时, 换成服务端带着的程序.

### 第一步

1. 在 设置 → 模型供应商 添加模型供应商.
2. 在 组织 → 新建组织 新建组织.
3. 在组织的 主机 → 登记主机 登记主机, 或用 侦察 从公开来源收集域名与 IP, 审阅后登记. 每台新登记的主机自动生成测绘作业.
4. 在组织概览点 新建目标, 将安全目标交给 Cyber Proactive 团队, 在 Motive → 黑板 跟进.
5. 打开组织左栏的 会话 开始与 Agent 对话.

### 工作团队

每个组织都有内置插件 Motive 提供的 Cyber Proactive 团队. planner 向其他专家派发任务并读取结果.

| 专家          | 职责                                           |
| :------------ | :--------------------------------------------- |
| `cp-planner`  | 围绕目标规划审计, 派发侦察, 验证与源码审计任务 |
| `cp-recon`    | 测绘攻击面, 保存他人可以复核的观察             |
| `cp-assignee` | 验证弱点, 并沿它取得下游的资源与权限           |
| `cp-auditor`  | 审计源码, 交接静态证据与待动态验证的问题       |
| `cp-reviewer` | 在新的上下文里重建事实链, 审查目标             |
| `cp-curator`  | 合并目标下的知识库条目, 删去已定论的任务与假设 |
| `cp-writer`   | 复核草稿漏洞, 写成报告或归档为误报             |

开发者模式 (`OCELLUS_DEVELOPER=1`, `make dev` 默认开启) 下, 设置 → 工作团队 可以复制与编辑模板. 复制出的模板存在 `runtime/plugin-data/motive/templates/`.

### 网络与网桥

每台主机位于一个网络平面: 共享的公网平面, 组织的私网平面或主机的局部平面. 网桥是通往一个或多个平面的跳板链, 至多 8 跳, 每跳是节点, SSH 资源或代理. 沙箱, 浏览器容器, 规则容器, 测绘与探针经网桥到达私网平面.

外部工具经 `BRIDGE_LISTEN_ADDR` (默认 `127.0.0.1:10680`) 上的 SOCKS5 与 HTTP 网关使用开放的网桥.

### 沙箱

每个工作空间在自己的容器里执行命令, 镜像为 `ocellus-sandbox:latest`, 限额 2 核, 2 GiB 内存与 512 个进程. 容器能访问外网, 访问不到宿主机与其他沙箱. 设置 → 沙箱 设定执行模式, 镜像与环境变量.

### 配置

`ocellus` 启动时读取安装根的 `.env` (从源码运行时是 `deploy/.env`), 进程环境变量优先. [.env.example](deploy/.env.example) 列出各项及默认值. 重试, 限额与沙箱在控制台的设置里.

## 许可证

[AGPL 3.0](LICENSE) © 2026 ccob
