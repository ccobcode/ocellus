// Package agent 装配运行时的 Agent 子模块, 与宿主同进程共用数据库和 HTTP 服务.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"

	"github.com/ccobcode/ocellus/runtime/internal/editor"
	editorapi "github.com/ccobcode/ocellus/runtime/internal/editor/api"

	"github.com/ccobcode/ocellus/runtime/internal/agent/api"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/checkpoint"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/mcpclient"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/agent/modelport"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/agent/webfetch"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/gitx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

type Deps struct {
	// DB 为共享连接池, 模块在 runtime schema 下维护自有表.
	DB     *sql.DB
	Config *config.Config
	// Changes 为变更流中心; 为 nil 时不上报变更.
	Changes *changes.Hub
	// Source 提供插件贡献 (必填, 无插件时传空来源).
	Source contrib.Source
	// WorkspaceIDs 返回宿主的全部工作空间 ID; 为 nil 时视作无工作空间.
	WorkspaceIDs func(ctx context.Context) ([]int64, error)
	// PluginSkills 为插件 Skill 暂存目录, 与全局 Skill 目录一同只读挂载进沙箱.
	PluginSkills string
	// LookupWorkspace 查询工作空间元信息 (必填); Agent 仅按 workspace ID 经此回调访问宿主.
	LookupWorkspace func(ctx context.Context, workspaceID int64) (WorkspaceInfo, error)
	// UserOf 从请求上下文提取操作者用户名 (可选, 缺失时记为 "user").
	UserOf func(ctx context.Context) string
	// Developer 控制开发者模式 (OCELLUS_DEVELOPER).
	Developer bool
	// WorkspaceBridge 注入宿主的统一网桥转发与策略 (可选).
	WorkspaceBridge *workspace.BridgeProvider
}

// WorkspaceInfo 为 LookupWorkspace 返回的工作空间信息.
type WorkspaceInfo = automator.WorkspaceInfo

type Module struct {
	changes    *changes.Hub
	Store      *store.Store
	Harness    *harness.Harness
	Engine     *automator.Engine
	Catalog    contrib.Catalog
	Workspaces *workspace.Provider
	Editor     *editor.Module
	api        *api.Handler
	editorAPI  *editorapi.Handler
	// checkpoints 管理各工作空间的检查点影子仓库; 会话彻底删除后异步回收无引用快照.
	checkpoints *checkpoint.Store
	// pruning 受 pruningMu 保护: true 表示回收期间有新的会话彻底删除, 需再执行一轮.
	pruning   map[int64]bool
	pruningMu sync.Mutex
	// trash 为已删除工作空间目录的回收站根目录.
	trash string

	closing     chan struct{}
	closingOnce sync.Once

	lookupWorkspace func(ctx context.Context, workspaceID int64) (WorkspaceInfo, error)
	models          *modelport.Port
	mcp             *mcpclient.Manager
	// settingsMu 串行化运行设置与回复语言的持久化及生效顺序.
	settings      atomic.Pointer[config.Settings]
	replyLanguage string
	settingsMu    sync.Mutex
	// cleanup 管理模块级后台协程 (工作空间清理, 检查点回收, 闲置沙箱停止, 回收站清理与插件会话退役重试).
	cleanup cleanupState
	// seedMu 串行化模板 Skill 补种, 避免并发写入同一工作空间.
	seedMu sync.Mutex

	// reloadMu 串行化插件原地重装配 (见 reassemble.go).
	rebuild  func(src contrib.Source) (*tool.Registry, contrib.Catalog, []automator.Automator, error)
	reloadMu sync.Mutex
	// catalog 为原子可替换的插件目录门面, 原地重装配时仅替换底层目录.
	catalog *liveCatalog
}

// New 按顺序装配插件, Automator, 启动恢复, 事件投递, 后台清理与 MCP 连接; 返回后可开放 HTTP 入口.
func New(ctx context.Context, d Deps) (*Module, error) {
	st, err := store.Open(ctx, d.DB)
	if err != nil {
		return nil, err
	}
	settings, err := loadSettings(ctx, st)
	if err != nil {
		return nil, err
	}
	prefs, err := st.Preferences(ctx)
	if err != nil {
		return nil, fmt.Errorf("read preferences: %w", err)
	}

	// engine 延迟捕获供插件宿主回调使用, 原地重装配沿用同一实例.
	var engine *automator.Engine
	var m *Module
	figures := &overviewFigures{workspaceIDs: d.WorkspaceIDs}
	agent := &agentScope{lookup: d.LookupWorkspace, figures: figures}

	c := d.Config
	if err := ensureHome(c); err != nil {
		return nil, err
	}
	ws := &workspace.Provider{Root: filepath.Join(c.Home, layout.RootDir), Network: c.WorkspaceNetwork, Bridge: d.WorkspaceBridge}

	// h 延迟捕获供 WebFetch 调用当前会话的模型并计入其用量.
	var h *harness.Harness
	ask := func(ctx context.Context, sessionID int64, prompt string) (string, error) {
		return h.Complete(ctx, harness.Completion{SessionID: sessionID, Kind: webfetch.UsageKind, Prompt: prompt})
	}
	// rebuild 基于插件来源重建工具注册表, 目录与 Automator, 供启动与原地重装配复用.
	services := contrib.Services{Host: &contrib.EngineHost{Changes: d.Changes, Engine: func() *automator.Engine { return engine }},
		ExternalSkills: skill.At(os.DirFS(c.Home), c.Home), ProjectSkills: func(workspaceID int64) fs.FS { return projectSkills(ws.OcellusDir(workspaceID)) }}
	rebuild := func(src contrib.Source) (*tool.Registry, contrib.Catalog, []automator.Automator, error) {
		reg := tool.NewRegistry()
		if err := harness.RegisterBuiltins(reg); err != nil {
			return nil, nil, nil, err
		}
		if err := fstools.Register(reg); err != nil {
			return nil, nil, nil, err
		}
		if err := webfetch.Register(reg, ask); err != nil {
			return nil, nil, nil, err
		}
		for _, def := range agentTools(agent) {
			if err := reg.Register(def); err != nil {
				return nil, nil, nil, err
			}
		}
		cat, automators, err := src.Assemble(services, reg)
		if err != nil {
			return nil, nil, nil, err
		}
		return reg, cat, automators, nil
	}
	if d.Source == nil {
		return nil, errors.New("the source of plugin contributions (Deps.Source) is missing")
	}
	if d.LookupWorkspace == nil {
		return nil, errors.New("agent: Deps.LookupWorkspace is required")
	}
	reg, assembled, automators, err := rebuild(d.Source)
	if err != nil {
		return nil, err
	}
	catalog := &liveCatalog{}
	catalog.set(assembled)
	ws.ReadOnly = []string{c.SkillsDir(), d.PluginSkills}

	models := &modelport.Port{Store: st, Key: c.SecretKey, LLM: llmConfig(settings)}
	// stdio MCP 服务器的工作目录位于运行时 mcp/<name>, 与工作空间隔离.
	mcps := mcpclient.New(st, c.SecretKey, c.MCPDir())
	mcps.Changes = d.Changes
	checkpts := &checkpoint.Store{GitDir: func(id int64) string { return filepath.Join(ws.OcellusDir(id), layout.Checkpoints) },
		Dir: ws.Dir, Ensure: ws.EnsureDir}
	memories := &memory.Store{Home: c.Home, OcellusDir: ws.OcellusDir, OcellusPath: ws.OcellusPath, EnsureWorkspace: ws.EnsureDir,
		GlobalEnabled: func(id int64) bool { return !ws.UsesSandbox(id) },
	}
	deps := harness.Deps{Memories: memories, Changes: d.Changes, Store: st, Tools: reg, Catalog: catalog, Workspaces: ws, Model: models, Config: harnessConfig(settings, prefs.ReplyLanguage), Checkpoints: checkpointPort{Store: checkpts, m: &m}, MCP: mcps, Scope: agent.Role,
		Snapshots: agent.snapshots()}
	deps.PluginMentions = pluginMentions{catalog}
	// 会话彻底删除时在同事务写入 session.purged 事件 (见 purge.go).
	deps.OnDelete = func(ctx context.Context, tx *store.Store, workspaceID int64, ids []int64) error {
		return m.onDelete(ctx, tx, workspaceID, ids)
	}
	h = harness.New(deps)

	engine, err = automator.NewEngine(st, h, automators...)
	if err != nil {
		return nil, err
	}
	if err := engine.Register(); err != nil {
		return nil, err
	}
	engine.LookupWorkspace = d.LookupWorkspace
	engine.OnSessionChanged = func(workspaceID int64) {
		d.Changes.Publish(changes.Fact{Topic: changes.TopicSession, Workspace: workspaceID})
	}
	figures.engine, figures.harness = engine, h
	if !d.Developer {
		figures.hidden = func() []string { return contrib.FormRoles(catalog.Roles()) }
	}
	closing := make(chan struct{})
	m = &Module{
		changes: d.Changes,
		Store:   st, Harness: h, Engine: engine, Catalog: catalog, Workspaces: ws, checkpoints: checkpts, trash: c.TrashDir(), closing: closing, lookupWorkspace: d.LookupWorkspace, models: models, mcp: mcps,
		rebuild: rebuild, catalog: catalog, replyLanguage: prefs.ReplyLanguage,
	}
	ensureTeamSkills := func(ctx context.Context, workspaceID int64, automatorID, template string) {
		if template == "" {
			return
		}
		if err := ws.EnsureDir(workspaceID); err != nil {
			slog.Warn("create the workspace directory before seeding team template skills", "workspace", workspaceID, "err", err)
			return
		}
		m.seedTeamSkillsLogged(context.WithoutCancel(ctx), workspaceID, automatorID, template)
	}
	engine.OnTeamActive = ensureTeamSkills
	engine.LocaleOf = contrib.LocaleOf
	apiDeps := api.Deps{Memories: memories, Harness: h, Engine: engine, UserOf: d.UserOf, Catalog: catalog, Models: models, MCP: mcps, SkillsDir: c.SkillsDir(), Closing: closing,
		LookupWorkspace: d.LookupWorkspace, WorkspaceIDs: d.WorkspaceIDs, Config: m, Overview: figures.overview, Developer: d.Developer}
	m.api = api.New(apiDeps)
	// 工作空间文件变更时标脏 git 状态缓存并发布变更事件.
	status := &gitx.StatusCache{}
	ws.Changed = func(id int64) {
		status.Dirty(id)
		d.Changes.Publish(changes.Fact{Topic: changes.TopicFiles, Workspace: id})
	}
	m.Editor = &editor.Module{Store: st, Workspaces: ws, Status: status, Global: func() editor.Global {
		g := m.settings.Load().Sandbox
		return editor.Global{Env: g.Env, Mode: g.Mode, Image: g.Image}
	}}
	m.editorAPI = m.Editor.API(func(ctx context.Context, id int64) (bool, error) {
		ws, err := d.LookupWorkspace(ctx, id)
		return ws.Exists, err
	}, closing)
	// 沙箱模式与镜像优先采用工作空间覆盖配置, Docker socket 始终取全局配置.
	ws.Sandbox = func(workspaceID int64) (sandbox.Mode, string, string) {
		sp := m.settings.Load()
		if sp == nil {
			return "", "", ""
		}
		mode, image := sp.Sandbox.Mode, sp.Sandbox.Image
		if om, oi := ws.Overrides.ModeImage(workspaceID); om != nil || oi != nil {
			if om != nil {
				mode = *om
			}
			if oi != nil {
				image = *oi
			}
		}
		return sandbox.Mode(mode), image, sp.Sandbox.DockerSocket
	}
	m.applySettings(settings)
	if err := m.Editor.Load(ctx); err != nil {
		return nil, err
	}

	// 先由 Automator 计算定义已移除的退役会话, 再交由 Harness 统一执行重启恢复与退役标记.
	retired, err := engine.RetiredSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("find the sessions whose Automator is gone: %w", err)
	}
	if err := h.Recover(ctx, retired); err != nil {
		return nil, fmt.Errorf("reconcile the state left before the restart: %w", err)
	}
	// 异步启动事件投递与定时恢复, 不阻塞模块启动.
	if err := engine.Start(ctx); err != nil {
		return nil, fmt.Errorf("start the Automator engine: %w", err)
	}
	m.reconcileWorkspaces()
	m.sweepTrash()
	m.cleanup.start(func(ctx context.Context) {
		ws.StopIdle(ctx, func() time.Duration { return time.Duration(m.settings.Load().Sandbox.IdleStop) })
	})
	// MCP 在后台建立连接, 失败仅记日志, 不阻塞启动.
	if err := mcps.Start(ctx); err != nil {
		slog.Warn("start MCP servers", "err", err)
	}
	return m, nil
}

func (m *Module) Handler() http.Handler { return m.api.Handler() }

// SandboxDocker 返回当前全局沙箱镜像与 Docker socket 配置.
func (m *Module) SandboxDocker() (image, dockerSocket string) {
	sp := m.settings.Load()
	if sp == nil {
		return defaultWorkspaceImage, ""
	}
	img := strings.TrimSpace(sp.Sandbox.Image)
	if img == "" {
		img = defaultWorkspaceImage
	}
	return img, strings.TrimSpace(sp.Sandbox.DockerSocket)
}

// StartForm 在指定工作空间启动表单 Role 会话并返回初始快照.
func (m *Module) StartForm(ctx context.Context, workspaceID int64, roleName, input string) (*harness.Form, error) {
	ro, ok := m.Catalog.Role(strings.TrimSpace(roleName))
	if !ok || ro.Form == nil {
		return nil, fmt.Errorf("%w: %q", harness.ErrNotForm, roleName)
	}
	s, err := m.Harness.CreateSession(ctx, harness.CreateParams{
		WorkspaceID: workspaceID,
		Role:        ro.Name,
		Alone:       ro.Form.Alone,
		Input:       strings.TrimSpace(input),
		Sender:      "api",
	})
	if err != nil {
		return nil, err
	}
	return m.Harness.Form(ctx, s.ID)
}

func (m *Module) ArchiveSession(ctx context.Context, sessionID int64) error {
	return m.Harness.SetArchived(ctx, sessionID, true)
}

// Complete 以默认模型执行一次无会话的旁路单轮调用 (无工具, 关闭思考), 用量记在工作空间与 role 名下; 模型未配置时返回 harness.ErrNoModel.
func (m *Module) Complete(ctx context.Context, workspaceID int64, role, kind, system, prompt string, maxOutput int) (string, error) {
	return m.Harness.Complete(ctx, harness.Completion{WorkspaceID: workspaceID, Role: role, Kind: kind, System: system, Prompt: prompt, MaxOutput: maxOutput})
}

// StopSession 停止会话及其子树并作废排队输入.
func (m *Module) StopSession(ctx context.Context, sessionID int64) error {
	return m.Harness.Stop(ctx, sessionID)
}

// FormSnapshot 返回表单会话的当前折叠表单项; 非表单会话返回 harness.ErrNotForm.
func (m *Module) FormSnapshot(ctx context.Context, sessionID int64) ([]json.RawMessage, error) {
	f, err := m.Harness.Form(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return f.Items, nil
}

// EditorHandler 返回 editor HTTP 入口 (/api/v1/editor, 见 @docs/architecture.md).
func (m *Module) EditorHandler() http.Handler { return m.editorAPI.Routes() }

// BeginShutdown 幂等关闭 closing 通道, 通知 SSE 长连接退出以便 HTTP 优雅停机.
func (m *Module) BeginShutdown() { m.closingOnce.Do(func() { close(m.closing) }) }

// Close 依次停止后台任务, Automator 引擎, Harness 与 MCP; 引擎仅分得部分关闭期限以预留落库时间.
func (m *Module) Close(ctx context.Context) error {
	m.BeginShutdown()
	m.cleanup.stop(ctx)
	ectx, cancel := engineShutdownCtx(ctx)
	defer cancel()
	if err := m.Engine.Shutdown(ectx); err != nil {
		slog.Warn("automator engine did not exit within its deadline, closing the harness anyway", "err", err)
	}
	err := m.Harness.Close(ctx)
	m.mcp.Close(ctx) // Harness 已结束在途工具调用, 随后关闭 stdio MCP 子进程
	return err
}

const maxEngineShutdown = 30 * time.Second

// engineShutdownCtx 为引擎分配不超过剩余期限一半且上限为 maxEngineShutdown 的关闭超时.
func engineShutdownCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	share := maxEngineShutdown
	if dl, ok := ctx.Deadline(); ok {
		share = min(share, max(0, time.Until(dl))/2)
	}
	return context.WithTimeout(ctx, share)
}

// projectSkills 经 fsx.DirFS 读取工作空间项目 Skill, 阻止符号链接逃逸与非普通文件读取.
func projectSkills(dir string) fs.FS {
	return skill.At(fsx.DirFS(dir), dir)
}
