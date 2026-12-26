# Ocellus 唯一的容器镜像（Kali rolling）：工作空间沙箱，Expkit 规则容器与组织浏览器容器共用。
# 预装 Node.js、Python、安全侦察与验证工具及 Playwright Chromium；其余工具按需 apt-get install。
FROM kalilinux/kali-rolling:latest

ENV DEBIAN_FRONTEND=noninteractive
# 中文文件名与输出按 UTF-8 处理；C.UTF-8 由 glibc 内置。
ENV LANG=C.UTF-8
# 容器移除了 NET_RAW，nmap 以 root 运行时默认打开原始套接字会直接报错，改用 connect 扫描。
ENV NMAP_UNPRIVILEGED=1

# 固定 Playwright 浏览器目录在镜像内，供离线运行并跨容器重启保留。
ENV PLAYWRIGHT_BROWSERS_PATH=/ms-playwright

# fonts-noto-cjk 补齐中文页面渲染字体（`--with-deps` 不含 CJK 字体）。
# Kali 将 httpx 命名为 httpx-toolkit（避开 Python httpx），补建 /usr/local/bin/httpx 链接供规则与会话直接调用。
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates curl wget git openssh-client \
        nodejs npm python3 python3-pip python3-venv python-is-python3 \
        ripgrep jq file procps less unzip zip xz-utils iproute2 iputils-ping \
        fonts-noto-cjk \
        nmap naabu httpx-toolkit nuclei subfinder dnsx katana ffuf gobuster whatweb wafw00f \
        sqlmap sslscan testssl.sh openssl \
        hydra python3-impacket impacket-scripts netexec smbclient ldap-utils \
        default-mysql-client postgresql-client redis-tools \
        bind9-dnsutils whois socat netcat-openbsd tcpdump proxychains4 \
    && ln -s /usr/bin/httpx-toolkit /usr/local/bin/httpx \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

# 独立分层安装 Playwright 与配套 Chromium（匹配协议版本、下载重试免重装工具层）。
# @playwright/cli 依赖确切版本的 playwright-core，两者同步升级；浏览器服务经 NODE_PATH 解析全局 playwright-core，
# 与 CLI 共用同一 Chromium。
ARG PLAYWRIGHT_CLI_VERSION=0.1.26
ARG PLAYWRIGHT_CORE_VERSION=1.66.0-alpha-2026-12-10
ENV NODE_PATH=/usr/local/lib/node_modules
RUN npm install -g @playwright/cli@${PLAYWRIGHT_CLI_VERSION} playwright-core@${PLAYWRIGHT_CORE_VERSION} \
    && playwright-cli install-browser chromium --with-deps \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/* /root/.npm

# 规则容器里 Python 标准库的 HTTP 客户端默认接受自签名证书，工作空间里照常校验（条件见 sitecustomize.py）。
COPY sitecustomize.py /tmp/expkit-sitecustomize.py
RUN target=$(python3 -c 'import sitecustomize; print(sitecustomize.__file__)') \
    && cat /tmp/expkit-sitecustomize.py >> "$target" \
    && rm /tmp/expkit-sitecustomize.py

# 容器无 user namespace 需关闭 Chromium 沙箱，并显式指定 chromium（CLI 默认查找 chrome 频道）。
# 配置经环境变量传入以避开工作空间挂载覆盖 cwd，且规避 `--config` 仅支持全局位置的限制。
# /root 路径依赖容器以 root 运行：若 apps/server/runtime/internal/editor/sandbox/docker.go 设置非 root User，须迁至中性路径。
ENV PLAYWRIGHT_MCP_CONFIG=/root/.playwright/cli.config.json
ENV PLAYWRIGHT_MCP_BROWSER=chromium

# .hushlogin 关掉 Kali 的登录提示：命令经带伪终端的登录 shell 执行，否则每条输出前都带一段。
RUN touch /root/.hushlogin \
    && mkdir -p /root/.playwright \
    && printf '%s\n' \
       '{"browser":{"browserName":"chromium","launchOptions":{"args":["--no-sandbox","--disable-dev-shm-usage"]}}}' \
       > /root/.playwright/cli.config.json

# Expkit 规则容器把规则目录只读挂到 /rule；工作空间沙箱与浏览器容器建容器时自行覆盖 WorkingDir 与 Cmd。
WORKDIR /rule
CMD ["sleep", "infinity"]
