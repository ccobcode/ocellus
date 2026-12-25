<p align="center">
  <img src="apps/web/public/brand/ocellus-icon-light.svg" width="112" alt="Ocellus">
</p>

<h1 align="center">Ocellus</h1>

<p align="center">
  <strong>Self-hosted AI security audit platform</strong><br />
  Give a team of AI security experts a target organization and an audit goal to run black-box verification, source code auditing and deep internal assessment.
</p>

<p align="center">
  <a href="#deployment">Deployment</a> · <a href="#first-steps">First Steps</a> · <a href="#add-a-node">Add a Node</a> · <a href="#runtime-reference">Runtime Reference</a> · <a href="README.zh-CN.md">简体中文</a> · <a href="LICENSE">LICENSE</a>
</p>

![Ocellus demo](.github/assets/demo.gif)

Ocellus equips every target organization with a complete autonomous audit stack: seven specialized AI roles divide recon, live verification, source auditing and independent review on a shared blackboard, backed by multi-plane network topology, read-only resource probes and up to 8-hop internal bridges. Each organization gets an isolated Docker sandbox, a bridge-routed managed browser with live human takeover, and containerized Expkit verification rules—all persisted across restarts, with shared terminal and editor access whenever you step in.

## Investigation and Evidence Graph

Once a scoped audit goal is assigned, seven expert roles work concurrently on the shared Motive blackboard: confirmed weaknesses drive follow-up checks into downstream privilege boundaries, and authorized source code goes to the auditor for static tracing before live verification. Every hypothesis is verified or ruled out against raw logs and reviewed in a fresh context before becoming a report, with the full trace replayable in the 3D Motive Graph.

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

Hosts, services, resources and findings are modeled across public, cloud VPC, isolated private and host-local planes as a live reachability topology: outbound nodes run asset surveys, read-only resource probes expand internal routing automatically, and nodes, valid SSH resources and proxies chain into up to 8-hop bridges serving sandboxes, browsers and external tools. Expkit pairs with the asset fingerprint DSL to run containerized verification rules and promote custom rules through two-gate human approval.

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

Each organization runs in its own network-isolated Docker sandbox alongside a dedicated Playwright managed browser (with programmatic control, bridge routing into private consoles and one-click live human takeover for CAPTCHAs or MFA), with customizable images, environment variables and scope rules per target. Each of the seven roles tunes its own model, thinking mode and reasoning effort, while operators share the same file tree, code editor, terminal and built-in assistant Agent.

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

## Deployment

Ocellus runs across three components:

- **Server**: The `ocellus` server runs on the host, serves the console on `http://127.0.0.1:10600` and stores all data in PostgreSQL.
- **Containers**: Docker runs PostgreSQL, workspace sandboxes, Expkit rule containers and one browser container per organization.
- **Nodes**: Optional `ocellus-node` processes on scanning machines execute asset surveys and resource probes.

### Install from Release

Download a package from [Releases](https://github.com/ccobcode/ocellus/releases) and run it on a Linux or macOS server (amd64 or arm64). The server needs Docker (with Compose v2), Node.js 22.18+ and OpenSSL.

```bash
VERSION=1.3.0           # release version, without the leading v
TARGET=linux_amd64      # linux_amd64, linux_arm64, darwin_amd64 or darwin_arm64
BASE=https://github.com/ccobcode/ocellus/releases/download/v${VERSION}

curl -fLO $BASE/ocellus_${VERSION}_${TARGET}.tar.gz
curl -fLO $BASE/SHA256SUMS
grep "_${TARGET}.tar.gz" SHA256SUMS | sha256sum -c -  # macOS: shasum -a 256 -c -

mkdir ocellus
tar -xzf ocellus_${VERSION}_${TARGET}.tar.gz -C ocellus --strip-components 1
cd ocellus
./init-env.sh
docker compose build
docker compose up -d --wait
./bin/ocellus
```

- **Install root**: The `ocellus` directory holds the program, its configuration (`.env`) and its data (`data/` for PostgreSQL, `runtime/` for workspaces and plugin data).
- **First run**: `init-env.sh` creates `.env` with random secrets and prints `ADMIN_PASSWORD`. Open `http://127.0.0.1:10600` and sign in as `admin` with that password. From another machine, use [Remote Access](#remote-access).
- **Containers**: `docker compose build` builds the sandbox image `ocellus-sandbox:latest`, and `docker compose up -d --wait` starts PostgreSQL and waits until it is ready on `127.0.0.1:15432`.
- **Service**: `./bin/ocellus` runs in the foreground. [Run as a Service](#run-as-a-service) keeps it running in the background.

### Remote Access

The console listens on `PUBLIC_LISTEN_ADDR` in `.env` (default `127.0.0.1:10600`), so only the server itself can open it. From your own machine, forward the port over SSH and open `http://127.0.0.1:10600`:

```bash
SERVER=root@192.0.2.10  # SSH login of the Ocellus server

ssh -N -L 10600:127.0.0.1:10600 $SERVER
```

To serve the console on the network, set `PUBLIC_LISTEN_ADDR=0.0.0.0:10600`, restart `ocellus` and put an HTTPS reverse proxy in front of it. The proxy must pass WebSocket upgrades (terminals) and stream responses without buffering (live updates).

### Run as a Service

On Linux, systemd keeps `ocellus` running in the background and restarts it after a failure. Run this in the install root as a user with Docker access:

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

PostgreSQL restarts with Docker on its own (`restart: unless-stopped`), so the whole stack comes back after a reboot.

- **Status**: `systemctl status ocellus`
- **Logs**: `journalctl -u ocellus -f`
- **Stop**: `sudo systemctl stop ocellus`. `docker compose down` in the install root also stops PostgreSQL and keeps its data in `data/`.
- **Containers**: `docker ps -a --filter label=ocellus.role` lists the sandboxes, browser containers and Expkit rule containers that Ocellus started.

### Upgrade

Download the new package as above, stop `ocellus`, then replace everything in the install root except `.env`, `data/` and `runtime/`:

```bash
cd ocellus
rm -rf bin web plugins expkit browser docker compose.yaml init-env.sh .env.example
tar -xzf ../ocellus_${VERSION}_${TARGET}.tar.gz --strip-components 1
./init-env.sh
docker compose build
docker compose up -d --wait
./bin/ocellus
```

- `init-env.sh` adds any secrets the new version introduces to `.env`.
- `ocellus` upgrades the database schema at startup, and nodes then replace themselves with the same version.
- Under systemd, stop with `sudo systemctl stop ocellus` and start with `sudo systemctl start ocellus` in place of `./bin/ocellus`.

### Run from Source

Requires Go 1.26, Node.js 22.18+, pnpm and Docker.

```bash
git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make dev
```

- The first run generates `deploy/.env` with random secrets and prints `ADMIN_PASSWORD`.
- Open `http://127.0.0.1:10600` and sign in as `admin` with that password.
- Run `make dev hot` to rebuild the backend and Motive plugin when their sources change.

### Build Release Packages

To package a commit yourself, such as an unreleased one, build every platform on a machine set up for Run from Source:

```bash
git clone https://github.com/ccobcode/ocellus.git
cd ocellus
pnpm install
make release
```

`make release` writes `dist/ocellus_<version>_<os>_<arch>.tar.gz` and `dist/SHA256SUMS`, taking the version from `package.json`. Copy a package to the server and install it as in [Install from Release](#install-from-release), starting from `mkdir ocellus`.

### First Steps

1. **Configure a provider**: Open **Settings → Providers** and add at least one model provider (Anthropic API or OpenAI compatible).
2. **Create an organization**: Open **Organizations → New Organization** to set up a target organization.
3. **Register assets**: Add targets under **Assets → Hosts → Register Host**, or use **Recon** to collect domains and IPs from public sources for review. Each newly registered host triggers a survey job.
4. **Assign a goal**: Click **New goal** on the organization's overview to dispatch work to the Cyber Proactive team, then follow progress under **Motive → Blackboard**.
5. **Chat directly**: Open the organization's **Sessions** tab to start a conversation with Agent.

### Add a Node

Nodes are optional. Each node initiates outbound connections to Ocellus and can sit behind NAT.

1. Set `PUBLIC_LISTEN_ADDR` in `.env` to an address reachable by the node (such as `0.0.0.0:10600`), then restart `ocellus`.
2. Open **Infrastructure → Nodes → New Node** in the console to create a node and copy its one-time token.
3. Run the install command on the scanning machine:

```bash
GATEWAY=http://192.0.2.10:10600  # reachable server address
TOKEN=                           # node token, shown once by New Node

curl -fsSL $GATEWAY/api/v1/nodes/install.sh |
  OCELLUS_NODE_TOKEN=$TOKEN OCELLUS_GATEWAY=$GATEWAY sh
```

The script downloads the `ocellus-node` binary for that platform, verifies its SHA-256 and starts it in the background. When a node's version differs from the server, it replaces itself with the server's build.

## Runtime Reference

### Teams

Every organization includes the Cyber Proactive team from the built-in Motive plugin. The planner (`cp-planner`) decomposes goals, dispatches tasks to other experts and reviews their outputs.

| Role     | ID            | Responsibility                                                     |
| :------- | :------------ | :----------------------------------------------------------------- |
| Planner  | `cp-planner`  | Plans the audit around the goal and dispatches tasks               |
| Recon    | `cp-recon`    | Maps exposure and records verifiable field observations            |
| Assignee | `cp-assignee` | Verifies weaknesses and traces downstream access scope             |
| Auditor  | `cp-auditor`  | Audits source code and hands off leads for live checks             |
| Reviewer | `cp-reviewer` | Rebuilds facts in a fresh context and reviews progress             |
| Curator  | `cp-curator`  | Merges a goal's library entries and clears settled tasks and leads |
| Writer   | `cp-writer`   | Verifies draft findings into reports or false positives            |

In developer mode (`OCELLUS_DEVELOPER=1`, enabled by default in `make dev`), **Settings → Teams** can copy and edit templates. Copies are stored in `runtime/plugin-data/motive/templates/`.

### Networks and Bridges

- **Network planes**: Every host sits on a network plane (the shared public plane, an organization's private plane or a host-local plane).
- **Bridge chains**: A bridge is a chain of up to 8 hops into one or more planes. Each hop can be a node, an SSH resource or a proxy.
- **Traffic routing**: Workspace sandboxes, browser containers, Expkit rule containers, surveys and resource probes reach private planes through bridges.
- **External gateway**: External tools access exposed bridges through the SOCKS5 and HTTP gateway on `BRIDGE_LISTEN_ADDR` (default `127.0.0.1:10680`).

### Sandbox

Each workspace runs commands in its own Docker container:

- **Default image**: `ocellus-sandbox:latest`
- **Resource limits**: 2 CPUs, 2 GiB of memory, 512 processes
- **Network isolation**: Can reach the internet, isolated from the host and sibling sandboxes
- **Customization**: Configure the mode, image and environment variables under **Settings → Sandbox**

### Configuration

- **Environment**: `ocellus` reads `.env` from its install root at startup (`deploy/.env` when running from source), and process environment variables take precedence.
- **Reference template**: [.env.example](deploy/.env.example) lists the production configuration keys and their defaults.
- **Console settings**: Retries, concurrency limits and sandbox options are configured under **Settings** in the console.

## License

[AGPL 3.0](LICENSE) © 2026 ccob
