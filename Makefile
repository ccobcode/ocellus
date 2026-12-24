# Ocellus 顶层编排; deploy/ 是开发时的安装根, 与发布包同一布局.
#   make dev [hot]           构建并启动 PostgreSQL, motive, 沙箱镜像, 后端与 Vite 控制台; hot 热重载后端与 motive
#   make test                全部测试, 架构守卫, 浏览器检查, 标点, 文档与代码检查; make format-check 查格式
#   make release             打包 dist/ocellus_<版本>_<os>_<arch>.tar.gz 与 dist/SHA256SUMS
#   make db-up | db-down     启停本地 PostgreSQL (数据在 deploy/data); make test-db 建测试库 ocellus_test
#   make db-stats            累计耗时最多的 20 条 SQL
#   make clean               删除构建产物, 保留 deploy/{runtime,data,.env}

SOURCE_VERSION := $(shell sed -n 's/^ *"version": *"\(.*\)",$$/\1/p' package.json | head -1)
VERSION        ?= $(SOURCE_VERSION)
PRETTIER       ?= node_modules/.bin/prettier
GO             := go -C apps/server
HOT            := $(filter hot,$(MAKECMDGOALS))
COMPOSE        := docker compose -f deploy/compose.yaml
EXE            := $(if $(filter Windows_NT,$(OS)),.exe)
SHA256SUM       = $(if $(shell command -v sha256sum),sha256sum,shasum -a 256)
# 发布包条目的属主写成 0:0; GNU tar 与 bsdtar (macOS) 的参数不同.
TAR_OWNER       = $(if $(shell tar --version 2>/dev/null | grep 'GNU tar'),--owner=0 --group=0 --numeric-owner,--uid 0 --gid 0)

DEPLOY         := $(CURDIR)/deploy
MOTIVE_DIR     := $(CURDIR)/plugins/motive
BROWSER_SRC     = $(filter-out %.test.mjs,$(wildcard apps/browser/*.mjs))
PLATFORMS      := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

# init-env.sh 生成 .env 并补齐缺的密钥.
INIT_ENV       := sh deploy/init-env.sh deploy

ifneq ($(filter-out hooks clean release,$(or $(MAKECMDGOALS),all)),)
-include deploy/.env
deploy/.env:
	@$(INIT_ENV)
endif

# 开发态的后端接 Vite 控制台, 打开开发者模式与插件热重载.
dev-backend: export OCELLUS_CONSOLE_URL  := http://127.0.0.1:10603
dev-backend: export OCELLUS_DEVELOPER    := 1
dev-backend: export OCELLUS_PLUGIN_WATCH := 1

DEV_PROCS = dev-backend dev-console $(if $(HOT),dev-motive)

# 发布的服务端与节点程序同一个版本号, 节点据此自行更新 (见 @docs/internals/node.md#自动更新).
GO_RELEASE      = CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "-X main.version=$(VERSION)"

TEST_DB           := ocellus_test
TEST_DB_URL        = postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@$(POSTGRES_HOST):$(POSTGRES_PORT)/$(TEST_DB)?sslmode=disable
test test-motive: export TEST_DATABASE_URL = $(TEST_DB_URL)

.PHONY: dev hot dev-backend dev-console dev-motive \
	workspace-helper motive-ready browser-ready sandbox-image runtime-ready \
	db-up db-down db-stats test-db release clean hooks \
	test test-client test-motive test-browser test-browser-service check-punct check-docs fix-punct format format-check lint

# ---- 构建 ----

workspace-helper:
	@node scripts/workspace-helper.mjs

motive-ready: node_modules
	@cd "$(MOTIVE_DIR)" && node dev.mjs --once --out "$(DEPLOY)/plugins/motive"

# 每个组织的浏览器容器只读挂载 deploy/browser (/opt/ocellus-browser).
browser-ready:
	@rm -rf "$(DEPLOY)/browser" && mkdir -p "$(DEPLOY)/browser" && cp $(BROWSER_SRC) "$(DEPLOY)/browser/"

sandbox-image: deploy/.env
	$(COMPOSE) build sandbox-image

runtime-ready: workspace-helper
	@docker image inspect ocellus-sandbox:latest >/dev/null 2>&1 || $(COMPOSE) build sandbox-image

# 镜像只在初始化数据目录时设口令, 所以每次把角色口令改成 .env 的 POSTGRES_PASSWORD.
db-up: deploy/.env
	@$(INIT_ENV)
	$(COMPOSE) up -d --wait postgres
	@$(COMPOSE) exec -T postgres sh -c 'echo "ALTER ROLE :\"u\" PASSWORD :'\''p'\''" | psql -qX -v ON_ERROR_STOP=1 -v u="$$POSTGRES_USER" -v p="$$POSTGRES_PASSWORD" -U "$$POSTGRES_USER" -d postgres'

db-down: deploy/.env
	$(COMPOSE) down

db-stats: db-up
	@$(COMPOSE) exec -T postgres sh -c 'psql -qX -P pager=off -U "$$POSTGRES_USER" -d "$$POSTGRES_DB"' < scripts/db-stats.sql

# pg_trgm 由两份迁移链各自按需安装, 并行的测试包会同时抢装, 这里先装好.
test-db: db-up
	@$(COMPOSE) exec -T postgres sh -c 'psql -U "$$POSTGRES_USER" -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '\''$(TEST_DB)'\''" | grep -q 1 || createdb -U "$$POSTGRES_USER" $(TEST_DB)'
	@$(COMPOSE) exec -T postgres sh -c 'psql -qX -U "$$POSTGRES_USER" -d $(TEST_DB) -c "SET client_min_messages = warning" -c "CREATE EXTENSION IF NOT EXISTS pg_trgm"'

# ---- 开发 ----

dev: deploy/.env db-up motive-ready runtime-ready browser-ready node_modules
	@$(INIT_ENV)
	@$(MAKE) --no-print-directory -j$(words $(DEV_PROCS)) $(DEV_PROCS) HOT=$(HOT)

hot:
	@:

dev-backend:
	$(if $(HOT),$(GO) run github.com/air-verse/air@v1.65.3 -c .air.toml,$(GO) build -o "$(DEPLOY)/bin/ocellus$(EXE)" ./cmd/ocellus && "$(DEPLOY)/bin/ocellus$(EXE)")

dev-console:
	pnpm -C apps/web dev

dev-motive:
	cd "$(MOTIVE_DIR)" && node dev.mjs --out "$(DEPLOY)/plugins/motive"

# ---- 发布 ----

# 每个平台一个与 deploy/ 同布局的安装根 (不含 runtime/, data/, .env); bin/nodes/ 带齐各平台的节点程序.
release: workspace-helper motive-ready browser-ready node_modules
	pnpm -C apps/web build
	@rm -rf dist && mkdir -p dist/.nodes
	@set -e; for target in $(PLATFORMS); do \
		os=$${target%/*}; arch=$${target#*/}; \
		$(GO_RELEASE) -o $(CURDIR)/dist/.nodes/ocellus-node_$${os}_$${arch} ./cmd/ocellus-node; \
	done
	@set -e; for target in $(PLATFORMS); do \
		os=$${target%/*}; arch=$${target#*/}; name=ocellus_$(VERSION)_$${os}_$${arch}; stage=$(CURDIR)/dist/$$name; \
		echo "release $$name"; \
		mkdir -p $$stage/bin $$stage/plugins; \
		$(GO_RELEASE) -o $$stage/bin/ocellus ./cmd/ocellus; \
		cp -R dist/.nodes $$stage/bin/nodes; \
		cp -R deploy/web $$stage/web; \
		cp -R deploy/plugins/motive $$stage/plugins/motive; \
		cp -R deploy/compose.yaml deploy/browser deploy/docker deploy/expkit deploy/init-env.sh deploy/.env.example $$stage/; \
		COPYFILE_DISABLE=1 tar $(TAR_OWNER) -C dist -czf dist/$$name.tar.gz $$name; \
	done
	@rm -rf dist/.nodes
	@cd dist && $(SHA256SUM) *.tar.gz > SHA256SUMS && cat SHA256SUMS

clean:
	rm -rf deploy/bin deploy/web deploy/plugins deploy/browser dist apps/server/tmp

# ---- 测试与检查 ----

test: node_modules test-db
	$(GO) vet ./...
	$(GO) test ./...
	$(MAKE) --no-print-directory test-client test-motive test-browser test-browser-service check-punct check-docs lint

test-motive: node_modules test-db
	@if [ -d "$(MOTIVE_DIR)/test" ]; then pnpm -C "$(MOTIVE_DIR)" test; fi

# 控制台的版面, 超长内容与交互: 无头 Chrome 打开构建好的控制台, 后端用 mock.
test-browser: node_modules
	pnpm -C apps/web build
	pnpm -C $(MOTIVE_DIR) build:web
	node scripts/console-browser/run.mjs

# 浏览器服务的纯逻辑.
test-browser-service:
	node --test apps/browser/

test-client: node_modules
	node --disable-warning=MODULE_TYPELESS_PACKAGE_JSON --test \
		apps/web/src/agent/feed/feed.test.mjs \
		apps/web/src/agent/harness/team-roster.test.mjs \
		apps/web/src/agent/harness/workspace/command-icons.test.mjs \
		apps/web/src/agent/harness/workspace/streaming-text.test.mjs \
		apps/web/src/agent/lib/meta.test.mjs \
		apps/web/src/agent/lib/model-ref.test.mjs \
		apps/web/src/agent/lib/question-answer.test.mjs \
		apps/web/src/agent/lib/refs.test.mjs \
		apps/web/src/agent/lib/spans.test.mjs \
		apps/web/src/agent/messages/commands.test.mjs \
		apps/web/src/agent/plugin-port.test.mjs \
		apps/web/src/components/empty-state.test.mjs \
		apps/web/src/components/list-line.test.mjs \
		apps/web/src/domains.test.mjs \
		apps/web/src/editor/address.test.mjs \
		apps/web/src/editor/git-gutter.test.mjs \
		apps/web/src/editor/unified-diff.test.mjs \
		apps/web/src/i18n/locale.test.mjs \
		apps/web/src/i18n/no-han.test.mjs \
		apps/web/src/i18n/unique-keys.test.mjs \
		apps/web/src/keyboard/keymap.test.mjs \
		apps/web/src/lib/file-icon-theme.test.mjs \
		apps/web/src/lib/highlight.test.mjs \
		apps/web/src/lib/languages.test.mjs \
		apps/web/src/lib/use-fetch.test.mjs \
		apps/web/src/ocellus/graph/derivation.test.mjs \
		apps/web/src/ocellus/graph/model.test.mjs \
		apps/web/src/ocellus/lib/client.test.mjs \
		apps/web/src/pickers.test.mjs \
		apps/web/src/plugins/tab-identity.test.mjs \
		apps/web/src/window/lib/notify-core.test.mjs \
		apps/web/src/window/lib/places.test.mjs \
		apps/web/src/window/lib/quick-open.test.mjs \
		packages/design/src/ansi.test.mjs \
		packages/design/src/code-language.test.mjs \
		packages/design/src/keywords.test.mjs \
		packages/design/src/format.test.mjs \
		packages/design/src/frontmatter.test.mjs \
		packages/design/src/graph3d/graph3d.test.mjs \
		packages/design/src/markdown-pipeline.test.mjs \
		packages/design/src/truncated-title.test.mjs \
		scripts/plugin-styles.test.mjs

check-punct: node_modules
	node scripts/fullwidth.mjs
	node scripts/copy-spacing.mjs

check-docs:
	node scripts/docs-check.mjs

fix-punct: node_modules
	node scripts/fullwidth.mjs --fix
	node scripts/copy-spacing.mjs --fix

format: node_modules
	gofmt -s -w apps/server
	$(PRETTIER) --log-level warn --write .

format-check: node_modules
	@test -z "$$(gofmt -s -l apps/server)" || (gofmt -s -l apps/server && exit 1)
	$(PRETTIER) --log-level warn --check .

lint: node_modules
	pnpm -C packages/design typecheck
	pnpm -C apps/web typecheck
	pnpm exec biome lint

hooks:
	git config core.hooksPath .githooks

node_modules: package.json pnpm-workspace.yaml pnpm-lock.yaml $(wildcard apps/*/package.json packages/*/package.json plugins/*/package.json)
	pnpm install
	@touch $@
