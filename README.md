<p align="center">
  <img src="apps/web/public/brand/ocellus-icon-light.svg" width="112" alt="Ocellus">
</p>

<h1 align="center">Ocellus</h1>

<p align="center">A self-hosted platform for security audits and continuous adversarial testing, where a team of AI experts tests each target organization</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL_3.0-blue.svg" alt="License: AGPL-3.0"></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black" alt="React 19">
  <img src="https://img.shields.io/badge/Vite-8-646CFF?logo=vite&logoColor=white" alt="Vite 8">
  <img src="https://img.shields.io/badge/PostgreSQL-18-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL 18">
</p>

<p align="center"><a href="README.md">English</a>　<a href="README.zh-CN.md">简体中文</a></p>

---

Ocellus runs goal-driven black-box testing and source code audits through a multi-role team of AI experts, rolling up open risks, assets and token usage across organizations on the overview.

![Overview](.github/assets/screenshots/overview.png)

## Investigation and Evidence Graph

Once an operator sets a goal such as a full audit, server control, admin control or data control, specialized roles for planning, recon, exploitation, code auditing, review and report writing work concurrently on a shared Motive blackboard and a replayable 3D Motive Graph of tasks, hypotheses, knowledge and raw logs. Every hypothesis is verified or ruled out against live evidence, so only closed chains become structured findings with impact and scope boundaries.

<table>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/new-goal.png" alt="New Goal" /><br />
      <sub><b>New Goal</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/blackboard.png" alt="Motive Blackboard" /><br />
      <sub><b>Motive Blackboard</b></sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/motive-graph.png" alt="Motive Graph" /><br />
      <sub><b>Motive Graph</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/finding.png" alt="Finding" /><br />
      <sub><b>Finding</b></sub>
    </td>
  </tr>
</table>

## Topology and Rule Verification

Hosts, assets and findings are modeled as a reachability topology across public, VPC, private and host-local network planes. The Asset Graph connects nodes, bridges, network planes, DNS resolution relations, open services, credentials and findings: SSH, database and cloud keys obtained during testing are probed read-only as resources and can serve as bridge hops into deeper private planes. Known vulnerabilities in common components are verified reproducibly with containerized Expkit rules.

<table>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/hosts.png" alt="Hosts" /><br />
      <sub><b>Hosts</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/asset-graph.png" alt="Asset Graph" /><br />
      <sub><b>Asset Graph</b></sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/expkit.png" alt="Expkit Rules" /><br />
      <sub><b>Expkit Rules</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/expkit-detail.png" alt="Expkit Rule Detail" /><br />
      <sub><b>Expkit Rule Detail</b></sub>
    </td>
  </tr>
</table>

## Sandbox and Role Tuning

The AI team runs real commands and scripts in isolated Docker sandboxes alongside a dedicated browser container per organization, with customizable sandbox images, environment variables and scope instructions per target. Each expert role can be configured independently with its own model, thinking mode and reasoning effort. Operators share the same file tree, code editor and sandbox terminal to step in at any point, or query the built-in assistant, Agent, to inspect evidence and steer ongoing work.

<table>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/terminal.png" alt="Workspace Terminal" /><br />
      <sub><b>Workspace Terminal</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/session.png" alt="Agent Session" /><br />
      <sub><b>Agent Session</b></sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/workspace-models.png" alt="Team Models" /><br />
      <sub><b>Team Models</b></sub>
    </td>
    <td width="50%" align="center">
      <img src=".github/assets/screenshots/workspace-sandbox.png" alt="Workspace Environment" /><br />
      <sub><b>Workspace Environment</b></sub>
    </td>
  </tr>
</table>

## Usage

The `ocellus` process runs on the host, stores all data in one PostgreSQL database and serves the console on `http://127.0.0.1:10600`. Docker runs PostgreSQL, the workspace sandboxes, Expkit rule containers and one browser container per organization. Surveys and resource probes run on nodes (`ocellus-node` processes on scanning machines).

| Option          | Runs on                                 |
| :-------------- | :-------------------------------------- |
| Run from source | Your machine                            |
| Release package | A Linux or macOS server, amd64 or arm64 |

### 1. Run from Source

Requires Go 1.26, Node.js 22.18+, pnpm and Docker.

```bash
git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make dev
```

The first run writes `deploy/.env` with random secrets and prints `ADMIN_PASSWORD`. Open `http://127.0.0.1:10600` and sign in as `admin`. `make dev hot` rebuilds the backend and Motive when their sources change.

### 2. Release Package

`make release` builds one package per platform into `dist/`. The server needs Docker with Compose v2, Node.js 22.18+ and `openssl`.

```bash
VERSION=1.0.0              # version in package.json
TARGET=linux_amd64         # linux_amd64, linux_arm64, darwin_amd64 or darwin_arm64
SERVER=root@192.0.2.10

git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make release
scp dist/ocellus_${VERSION}_${TARGET}.tar.gz $SERVER:
ssh $SERVER "tar -xzf ocellus_${VERSION}_${TARGET}.tar.gz && cd ocellus_${VERSION}_${TARGET} && ./init-env.sh && docker compose build && docker compose up -d"
ssh $SERVER "cd ocellus_${VERSION}_${TARGET} && ./bin/ocellus"
```

`init-env.sh` prints `ADMIN_PASSWORD`. `./bin/ocellus` runs in the foreground, so run it under systemd or similar.

### 3. Add a Node

A node initiates outbound connections to Ocellus and can sit behind NAT. Set `PUBLIC_LISTEN_ADDR` in `.env` to an address the node reaches, such as `0.0.0.0:10600`, and restart `ocellus`. Create the node under Infrastructure → Nodes → New Node, then run the command from its token dialog on the scanning machine:

```bash
GATEWAY=http://192.0.2.10:10600
TOKEN=                     # node token, shown once by New Node

curl -fsSL $GATEWAY/api/v1/nodes/install.sh | OCELLUS_NODE_TOKEN=$TOKEN OCELLUS_GATEWAY=$GATEWAY sh
```

The script downloads the node program for that platform from Ocellus, checks its SHA-256 and starts it in the background. A node whose version differs from the server replaces itself with the server's build.

### First Steps

1. Add a model provider under Settings → Providers.
2. Create an organization under Organizations → New Organization.
3. Register its hosts under Hosts → Register Host, or use Recon to collect domains and IPs from public sources for review. Each newly registered host triggers a survey job.
4. Choose New goal on the organization's overview to assign a security goal to the Cyber Proactive team, and follow it under Motive → Blackboard.
5. Open Sessions in the organization's sidebar to start a conversation with Agent.

### Teams

Every organization has the Cyber Proactive team from the built-in Motive plugin. The planner dispatches tasks to the other experts and reads their results.

| Expert        | Responsibility                                                                            |
| :------------ | :---------------------------------------------------------------------------------------- |
| `cp-planner`  | Plans the audit around the goal and dispatches recon, verification and source audit tasks |
| `cp-recon`    | Maps the attack surface and saves observations that others can check                      |
| `cp-assignee` | Verifies a weakness and follows it to the resources and access it unlocks                 |
| `cp-auditor`  | Audits source code and hands over static evidence and questions for live checks           |
| `cp-reviewer` | Rebuilds the chain of facts in a fresh context and reviews a goal                         |
| `cp-curator`  | Merges a goal's knowledge entries and removes settled tasks and hypotheses                |
| `cp-writer`   | Checks draft findings and writes them up, or files them as false positives                |

In developer mode (`OCELLUS_DEVELOPER=1`, on in `make dev`), Settings → Teams copies and edits templates. Copies are stored in `runtime/plugin-data/motive/templates/`.

### Networks and Bridges

Every host sits on a network plane: the shared public plane, a private plane of an organization, or the local plane of a host. A bridge is a chain of up to eight hops into one or more planes, each hop a node, an SSH resource or a proxy. Sandboxes, browser containers, rule containers, surveys and probes reach private planes through bridges.

External tools use exposed bridges through the SOCKS5 and HTTP gateway on `BRIDGE_LISTEN_ADDR` (default `127.0.0.1:10680`).

### Sandbox

Each workspace runs commands in its own container from the image `ocellus-sandbox:latest`, limited to 2 CPUs, 2 GiB of memory and 512 processes. The container reaches the internet but not the host or other sandboxes. Settings → Sandbox sets the mode, image and environment variables.

### Configuration

`ocellus` reads `.env` in its install root at start (`deploy/.env` when running from source), and process environment variables take precedence. [.env.example](deploy/.env.example) lists the keys with their defaults. Retries, limits and the sandbox are under Settings in the console.

## License

[AGPL 3.0](LICENSE) © 2026 ccob
