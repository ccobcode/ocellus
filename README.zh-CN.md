<p align="center">
  <img src="apps/web/public/brand/ocellus-icon-light.svg" width="112" alt="Ocellus">
</p>

<h1 align="center">Ocellus</h1>

<p align="center">
  <strong>私有化部署的 AI 安全审计平台</strong><br />
  给一队 AI 安全专家一个目标组织与审计目标，自主完成黑盒验证、白盒源码审计与内网纵深核查。
</p>

<p align="center">
  <a href="#部署与启动">部署与启动</a> · <a href="#初次使用">初次使用</a> · <a href="#添加节点">添加节点</a> · <a href="#运行说明">运行说明</a> · <a href="README.md">English</a> · <a href="LICENSE">LICENSE</a>
</p>

![Ocellus 演示](.github/assets/demo.zh-CN.gif)

Ocellus 为每个目标组织配齐完整的自主审计底座：7 个专业 AI 角色在共享黑板上分工推进侦察、验证、源码审计与独立复核；底层打通跨平面网络拓扑、资源只读探针与最多 8 跳内网网桥，并内置隔离 Docker 沙箱、可穿网桥且支持人工实时接管的受管浏览器与 Expkit 容器化规则引擎。全过程持久落库，操作员可随时共用终端与编辑器介入。

## 自主调查与证据图谱

下发带范围约束的审计目标后，7 个专家角色在共享 Motive 黑板上并发推进：确认弱点后沿业务关联核查下游权限边界，拿到授权源码时由审计角色双向追踪源码再交回动态复核；每条假设均经实测证伪并挂接原始日志依据，经独立上下文审查后沉淀为证据闭合的审计报告，完整过程可在 3D Motive Graph 中回放。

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

主机、服务、资源与漏洞按公网、云 VPC、隔离私网与本机 4 类平面组织成实时可达拓扑：扫描节点主动回连执行测绘，资源经只读探针自动补全内网路由，有效 SSH、节点与代理可串联最多 8 跳统一网桥供沙箱、浏览器与外部工具直达内网。Expkit 与资产指纹 DSL 联动，在一次性隔离容器中运行验证规则，并支持人工双闸门审批沉淀自定义规则。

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

每个组织独占网络层隔离的 Docker 沙箱与独立的 Playwright 受管浏览器（支持编程操控、穿网桥访问内网后台，遇到验证码或 MFA 时操作员一键实时接管画面），镜像、环境变量与范围约束均可按组织定制。7 个角色可分别调优模型、思考模式与推理强度；操作员与 AI 共用同一套文件树、代码编辑器与终端，随时介入或向内置助手 Agent 追问进展。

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

## 部署与启动

Ocellus 由三部分协作运行：

- **服务端**：宿主机运行 `ocellus` 服务，在 `http://127.0.0.1:10600` 提供控制台，数据存于 PostgreSQL。
- **容器环境**：Docker 运行 PostgreSQL、工作空间沙箱、Expkit 规则容器与各组织独立的浏览器容器。
- **扫描节点**：扫描机器上的 `ocellus-node` 进程（按需部署），负责执行资产测绘与资源探针。

### 下载发布包安装

从 [Releases](https://github.com/ccobcode/ocellus/releases) 下载发布包，部署到 Linux 或 macOS 服务器（支持 amd64 与 arm64）。服务器需安装 Docker（含 Compose v2）、Node.js 22.18+ 与 OpenSSL。

```bash
VERSION=1.2.0           # 发布版本号，不含前缀 v
TARGET=linux_amd64      # 可选 linux_amd64、linux_arm64、darwin_amd64、darwin_arm64
BASE=https://github.com/ccobcode/ocellus/releases/download/v${VERSION}

curl -fLO $BASE/ocellus_${VERSION}_${TARGET}.tar.gz
curl -fLO $BASE/SHA256SUMS
grep "_${TARGET}.tar.gz" SHA256SUMS | sha256sum -c -  # macOS 用 shasum -a 256 -c -

mkdir ocellus
tar -xzf ocellus_${VERSION}_${TARGET}.tar.gz -C ocellus --strip-components 1
cd ocellus
./init-env.sh
docker compose build
docker compose up -d --wait
./bin/ocellus
```

- **安装根**：`ocellus` 目录存放程序、配置（`.env`）与数据（`data/` 为 PostgreSQL 数据，`runtime/` 为工作空间与插件数据）。
- **首次启动**：`init-env.sh` 生成带随机密钥的 `.env` 并输出 `ADMIN_PASSWORD`。打开 `http://127.0.0.1:10600`，使用账号 `admin` 与该密码登录。从其他机器访问见 [远程访问](#远程访问)。
- **容器**：`docker compose build` 构建沙箱镜像 `ocellus-sandbox:latest`，`docker compose up -d --wait` 在 `127.0.0.1:15432` 启动 PostgreSQL 并等待就绪。
- **常驻运行**：`./bin/ocellus` 在前台运行，后台常驻见 [作为服务运行](#作为服务运行)。

### 远程访问

控制台监听 `.env` 中的 `PUBLIC_LISTEN_ADDR`（默认 `127.0.0.1:10600`），只有服务器本机能打开。在自己的电脑上经 SSH 转发端口，再打开 `http://127.0.0.1:10600`：

```bash
SERVER=root@192.0.2.10  # Ocellus 服务器的 SSH 登录

ssh -N -L 10600:127.0.0.1:10600 $SERVER
```

需要在网络上直接提供控制台时，将 `PUBLIC_LISTEN_ADDR` 设为 `0.0.0.0:10600`，重启 `ocellus`，并在前面加一层 HTTPS 反向代理。反向代理需放行 WebSocket 升级（终端）并关闭响应缓冲（实时更新）。

### 作为服务运行

在 Linux 上由 systemd 让 `ocellus` 后台常驻，异常退出后自动重启。在安装根内，以有 Docker 权限的用户执行：

```bash
sudo tee /etc/systemd/system/ocellus.service >/dev/null <<EOF
[Unit]
Description=Ocellus
Requires=docker.service
After=docker.service network-online.target

[Service]
User=$(id -un)
ExecStart=$PWD/bin/ocellus
Restart=on-failure

[Install]
WantedBy=multi-user.target
EOF
sudo systemctl daemon-reload
sudo systemctl enable --now ocellus
```

PostgreSQL 随 Docker 自动重启（`restart: unless-stopped`），服务器重启后整套服务自动恢复。

- **状态**：`systemctl status ocellus`
- **日志**：`journalctl -u ocellus -f`
- **停止**：`sudo systemctl stop ocellus`。在安装根执行 `docker compose down` 可一并停止 PostgreSQL，数据保留在 `data/`。
- **容器**：`docker ps -a --filter label=ocellus.role` 列出 Ocellus 拉起的沙箱、浏览器容器与 Expkit 规则容器。

### 升级

按上文下载新版本的发布包，停止 `ocellus` 后在安装根内替换 `.env`、`data/` 与 `runtime/` 以外的全部文件：

```bash
cd ocellus
rm -rf bin web plugins expkit browser docker compose.yaml init-env.sh .env.example
tar -xzf ../ocellus_${VERSION}_${TARGET}.tar.gz --strip-components 1
./init-env.sh
docker compose build
docker compose up -d --wait
./bin/ocellus
```

- `init-env.sh` 为 `.env` 补齐新版本新增的密钥。
- `ocellus` 启动时自动升级数据库结构，节点随后自动更新到同一版本。
- 由 systemd 托管时，用 `sudo systemctl stop ocellus` 停止，用 `sudo systemctl start ocellus` 代替 `./bin/ocellus` 启动。

### 从源码运行

前置环境：Go 1.26、Node.js 22.18+、pnpm 与 Docker。

```bash
git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make dev
```

- 首次运行自动生成带随机密钥的 `deploy/.env`，并在终端输出 `ADMIN_PASSWORD`。
- 打开 `http://127.0.0.1:10600`，使用账号 `admin` 与上述密码登录。
- 需要热重载后端与 Motive 插件时，运行 `make dev hot`。

### 自行构建发布包

需要打包未发布的提交时，在具备源码运行环境的机器上构建全平台发布包：

```bash
git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make release
```

`make release` 生成 `dist/ocellus_<版本>_<os>_<arch>.tar.gz` 与 `dist/SHA256SUMS`，版本号取自 `package.json`。将发布包复制到服务器后，按 [下载发布包安装](#下载发布包安装) 从 `mkdir ocellus` 一步起完成安装。

### 初次使用

1. **配置模型**：打开 **设置 → 模型供应商**，添加至少一个模型供应商（Anthropic API 或 OpenAI 兼容协议）。
2. **创建组织**：在 **组织 → 新建组织** 创建目标组织。
3. **登记资产**：进入组织的 **资产 → 主机 → 登记主机** 添加目标，或在 **侦察** 页从公开来源采集域名与 IP 并审阅入库。新登记主机自动触发测绘作业。
4. **下发目标**：在组织概览点击 **新建目标**，交给内置的 Cyber Proactive 团队执行，在 **Motive → 黑板** 跟进进展。
5. **人工交互**：打开组织的 **会话** 标签，直接与 Agent 对话。

### 添加节点

节点为可选组件，主动向 Ocellus 发起连接，可部署在 NAT 后方的扫描机器上。

1. 在 `.env` 中将 `PUBLIC_LISTEN_ADDR` 设为节点可达的地址（例如 `0.0.0.0:10600`），然后重启 `ocellus`。
2. 在控制台进入 **基础设施 → 节点 → 新建节点**，创建节点并复制弹窗中的令牌。
3. 在扫描机器上执行安装命令：

```bash
GATEWAY=http://192.0.2.10:10600  # 服务端可达地址
TOKEN=                           # 节点令牌，创建节点时仅显示一次

curl -fsSL $GATEWAY/api/v1/nodes/install.sh |
  OCELLUS_NODE_TOKEN=$TOKEN OCELLUS_GATEWAY=$GATEWAY sh
```

脚本按当前平台下载 `ocellus-node`，校验 SHA-256 后在后台启动。节点版本与服务端不一致时，自动替换为服务端携带的版本。

## 运行说明

### 工作团队

每个组织默认配备由内置 Motive 插件提供的 Cyber Proactive 团队。规划专家（`cp-planner`）负责拆解目标、派发任务并汇总结果。

| 角色 | 标识          | 职责                                         |
| :--- | :------------ | :------------------------------------------- |
| 规划 | `cp-planner`  | 围绕目标规划审计路线，向其他专家派发任务     |
| 侦察 | `cp-recon`    | 测绘攻击面，记录可供他人复核的现场观察       |
| 验证 | `cp-assignee` | 验证安全弱点，沿利用链获取下游资源与权限     |
| 审计 | `cp-auditor`  | 审计源码实现，交接静态证据与待验证问题       |
| 审查 | `cp-reviewer` | 在独立上下文中重建事实链，复查目标推进情况   |
| 整理 | `cp-curator`  | 合并目标下的知识库条目，清理已定论任务与假设 |
| 成稿 | `cp-writer`   | 复核草稿漏洞并成稿，或将无效线索归档为误报   |

开启开发者模式（`OCELLUS_DEVELOPER=1`，`make dev` 默认启用）后，可在 **设置 → 工作团队** 复制并编辑模板。副本保存在 `runtime/plugin-data/motive/templates/`。

### 网络与网桥

- **网络平面**：每台主机归属一个网络平面（共享公网平面、组织私网平面或主机局部平面）。
- **网桥链路**：通往一个或多个平面的跳板链，最多 8 跳。每跳可为节点、SSH 资源或代理。
- **流量路由**：工作空间沙箱、浏览器容器、Expkit 规则容器、测绘作业与资源探针均经网桥进入私网平面。
- **外部代理**：外部工具经 `BRIDGE_LISTEN_ADDR`（默认 `127.0.0.1:10680`）上的 SOCKS5 与 HTTP 网关访问已开放的网桥。

### 沙箱

每个工作空间在独立的 Docker 容器中执行命令：

- **默认镜像**：`ocellus-sandbox:latest`
- **资源限额**：2 核 CPU、2 GiB 内存、512 个进程
- **网络边界**：允许访问外网，与宿主机及其他沙箱隔离
- **自定义设置**：在 **设置 → 沙箱** 调整运行模式、镜像与环境变量

### 配置

- **环境变量**：`ocellus` 启动时读取安装根下的 `.env`（从源码运行时为 `deploy/.env`），进程环境变量优先。
- **配置模板**：生产环境的配置键与默认值见 [.env.example](deploy/.env.example)。
- **控制台设置**：重试、并发限额与沙箱参数在控制台的 **设置** 页调整。

## 许可证

[AGPL 3.0](LICENSE) © 2026 ccob
