// Package runtime 是运行时对宿主（cmd/ocellus）的公开装配门面，
// 封装运行时目录与密钥，runtime schema 数据库，插件宿主及 Agent 与 editor 生命周期。
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	agentmod "github.com/ccobcode/ocellus/runtime/internal/agent"
	agentcfg "github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/secret"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
	"github.com/ccobcode/ocellus/runtime/internal/home"
	"github.com/ccobcode/ocellus/runtime/internal/locale"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

type (
	ChangesHub = changes.Hub
	ChangeFact = changes.Fact
	Secrets    = home.Secrets

	WorkspaceInfo         = agentmod.WorkspaceInfo
	WorkspaceBridge       = workspace.BridgeProvider
	WorkspaceBridgePolicy = sandbox.BridgePolicy

	Plugin      = plugin.Plugin
	Registrar   = plugin.Registrar
	Role        = contrib.Role
	Form        = contrib.Form
	FormSession = harness.Form
	ToolEnv     = tool.Env
	ToolResult  = tool.Result
	ToolDef     = tool.Def
)

const LocaleHeader = locale.Header

// ErrNoModel 表示没有可用的模型（未配置供应商或模型，或都缺 API Key）。
var ErrNoModel = harness.ErrNoModel

// Completion 描述一次不属于任何会话的单轮模型调用：用默认模型，无工具，关闭思考；用量记在 WorkspaceID 与 Role 名下，种类为 Kind。
type Completion struct {
	WorkspaceID int64
	Role, Kind  string
	System      string
	Prompt      string
	// MaxOutput 为输出上限（0 用模型默认）。
	MaxOutput int
}

func NewChangesHub() *ChangesHub { return changes.New() }

// LocaleOf 从请求 Cookie 或 Accept-Language 解析首选语言。
func LocaleOf(r *http.Request) string { return locale.Of(r) }

// TypedTool 构造带 JSON Schema 自动推断的强类型工具定义。
func TypedTool[In any](def ToolDef, fn func(context.Context, ToolEnv, In) ToolResult) ToolDef {
	return tool.Typed(def, fn)
}

func TextResult(s string) ToolResult { return tool.Text(s) }

func ErrorResult(format string, args ...any) ToolResult { return tool.Errorf(format, args...) }

// WorkspaceHelper 返回 linux/arch 容器辅助程序（cmd/ocellus-workspace），供组织浏览器容器用于阻断宿主机访问与回环转发；构建未包含时报错。
func WorkspaceHelper(arch string) ([]byte, error) { return sandbox.HelperBinary(arch) }

// PrepareSecrets 初始化运行时目录并加载或持久化 secret.json。
func PrepareSecrets(homeDir string, seed Secrets) (Secrets, error) {
	if err := home.Ensure(homeDir); err != nil {
		return Secrets{}, fmt.Errorf("prepare runtime home %s: %w", homeDir, err)
	}
	s, err := home.LoadSecrets(homeDir, seed)
	if err != nil {
		return Secrets{}, fmt.Errorf("prepare runtime secrets: %w", err)
	}
	return s, nil
}

// Sealer 用运行时的主密钥（同供应商 API Key）加解密宿主落库的凭据。
type Sealer struct{ key []byte }

func NewSealer(s Secrets) (*Sealer, error) {
	key, err := agentcfg.MasterKey(s.AuthSecret, s.AgentSecretKey)
	if err != nil {
		return nil, err
	}
	return &Sealer{key: key}, nil
}

func (s *Sealer) Seal(plain string) (string, error) { return secret.Encrypt(s.key, plain) }

func (s *Sealer) Open(sealed string) (string, error) { return secret.Decrypt(s.key, sealed) }

func LockHome(ctx context.Context, homeDir string, interval time.Duration) (func(), error) {
	return home.Lock(ctx, homeDir, interval)
}

type Options struct {
	Home string
	// DatabaseURL 为宿主 PostgreSQL 连接串；运行时使用 runtime schema，带迁移的插件各用独立 schema。
	DatabaseURL      string
	AuthSecret       string
	AgentSecretKey   string
	WorkspaceNetwork bool
	Developer        bool
	PluginsDirs      []string
	PluginWatch      bool
	Builtins         []Plugin
	Changes          *ChangesHub
	// WorkspaceIDs 返回宿主全部工作空间 ID，用于首页概览统计。
	WorkspaceIDs    func(ctx context.Context) ([]int64, error)
	LookupWorkspace func(ctx context.Context, workspaceID int64) (WorkspaceInfo, error)
	UserOf          func(ctx context.Context) string
	WorkspaceBridge *WorkspaceBridge
}

type Host struct {
	db      io.Closer
	plugins *plugin.Manager
	module  *agentmod.Module
	closed  atomic.Bool
}

// Open 初始化运行时目录，runtime schema 数据库，插件宿主与 Agent 及 editor 模块。
func Open(ctx context.Context, opts Options) (*Host, error) {
	if err := home.Ensure(opts.Home); err != nil {
		return nil, fmt.Errorf("prepare runtime home %s: %w", opts.Home, err)
	}
	acfg, err := agentcfg.Load(opts.AuthSecret, opts.AgentSecretKey, opts.Home, opts.WorkspaceNetwork)
	if err != nil {
		return nil, err
	}
	runtimeDB, err := sqldb.Open(ctx, opts.DatabaseURL, sqldb.RuntimeSchema)
	if err != nil {
		return nil, fmt.Errorf("open the runtime database: %w", err)
	}

	installRoot, dataRoot, skillsRoot, err := plugin.EnsureDirs(opts.Home)
	if err != nil {
		_ = runtimeDB.Close()
		return nil, fmt.Errorf("prepare plugin directories: %w", err)
	}

	pluginHost := plugin.NewManager(plugin.ManagerConfig{
		Launch: &plugin.Launch{
			Env:         map[string]string{"OCELLUS_PLUGIN_DATA_ROOT": dataRoot},
			DatabaseURL: opts.DatabaseURL,
		},
		Builtins:    opts.Builtins,
		InstallRoot: installRoot,
		Mounted:     opts.PluginsDirs,
		SkillsRoot:  skillsRoot,
	})
	pluginHost.LoadAll(ctx)

	agentModule, err := agentmod.New(ctx, agentmod.Deps{
		DB:              runtimeDB,
		Config:          acfg,
		Changes:         opts.Changes,
		WorkspaceIDs:    opts.WorkspaceIDs,
		Source:          pluginHost.Source(),
		PluginSkills:    skillsRoot,
		LookupWorkspace: opts.LookupWorkspace,
		UserOf:          opts.UserOf,
		Developer:       opts.Developer,
		WorkspaceBridge: opts.WorkspaceBridge,
	})
	if err != nil {
		pluginHost.Close(context.Background())
		_ = runtimeDB.Close()
		return nil, fmt.Errorf("assemble agent runtime: %w", err)
	}
	if err := pluginHost.MountedFailures(); err != nil {
		pluginHost.Close(context.Background())
		_ = runtimeDB.Close()
		return nil, fmt.Errorf("built-in plugin failed to start: %w", err)
	}

	pluginHost.Attach(agentModule)
	if opts.PluginWatch {
		go pluginHost.WatchInstalled(time.Second)
		slog.Info("plugin hot reload enabled", "dirs", strings.Join(append([]string{installRoot}, opts.PluginsDirs...), ", "))
	}

	return &Host{
		db:      runtimeDB,
		plugins: pluginHost,
		module:  agentModule,
	}, nil
}

// AgentHandler 返回 Agent HTTP 处理器（挂载于 StripPrefix("/api/v1/agent")），停机时返回 503。
func (h *Host) AgentHandler() http.Handler { return h.open(h.module.Handler()) }

// EditorHandler 返回工作空间文件与终端 HTTP 处理器（挂载于 StripPrefix("/api/v1/editor")），停机时返回 503。
func (h *Host) EditorHandler() http.Handler { return h.open(h.module.EditorHandler()) }

// open 在宿主关闭（库已关）后对请求返回 503，否则交给 next。
func (h *Host) open(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.closed.Load() {
			httpx.Fail(w, http.StatusServiceUnavailable, "server.closing", "Ocellus is shutting down", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// PluginsHandler 返回插件管理与边车转发 HTTP 处理器（挂载于 StripPrefix("/api/v1")）。
func (h *Host) PluginsHandler() http.Handler { return h.plugins }

// SandboxDocker 返回设置页当前的默认容器镜像与 Docker socket。
func (h *Host) SandboxDocker() (image, dockerSocket string) { return h.module.SandboxDocker() }

// StartForm 在指定工作空间启动表单 Role 会话并返回初始快照。
func (h *Host) StartForm(ctx context.Context, workspaceID int64, roleName, input string) (*FormSession, error) {
	return h.module.StartForm(ctx, workspaceID, roleName, input)
}

func (h *Host) ArchiveSession(ctx context.Context, sessionID int64) error {
	return h.module.ArchiveSession(ctx, sessionID)
}

// Complete 执行一次不属于任何会话的单轮模型调用并返回文本回复；默认模型冷却或失败时按模型优先级接替一次，无可用模型时返回 ErrNoModel。
func (h *Host) Complete(ctx context.Context, c Completion) (string, error) {
	return h.module.Complete(ctx, c.WorkspaceID, c.Role, c.Kind, c.System, c.Prompt, c.MaxOutput)
}

// StopSession 停止会话及其子树，并作废排队输入。
func (h *Host) StopSession(ctx context.Context, sessionID int64) error {
	return h.module.StopSession(ctx, sessionID)
}

// FormSnapshot 返回表单会话当前的只读表单项快照，宿主直接以此落库。
func (h *Host) FormSnapshot(ctx context.Context, sessionID int64) ([]json.RawMessage, error) {
	return h.module.FormSnapshot(ctx, sessionID)
}

// ReadTools 返回可在会话外调用的插件只读工具（按名称序），供宿主对外提供检索。
func (h *Host) ReadTools() []ToolDef { return h.module.Harness.ReadTools() }

// CallReadTool 在会话外以指定工作空间调用 ReadTools 中的一个工具；停机后返回错误结果。
func (h *Host) CallReadTool(ctx context.Context, workspaceID int64, name string, input json.RawMessage) ToolResult {
	if h.closed.Load() {
		return tool.Errorf("Ocellus is shutting down")
	}
	return h.module.Harness.CallReadTool(ctx, workspaceID, name, input)
}

// WorkspaceDeleted 在宿主删除工作空间后同步调用，异步清理其会话，团队与沙箱。
func (h *Host) WorkspaceDeleted(workspaceID int64) { h.module.WorkspaceDeleted(workspaceID) }

// EgressChanged 在宿主的出口策略变更后调用：立即停止现行策略要求 TUN 模式而仍能直连的沙箱，可重复调用。
func (h *Host) EgressChanged(ctx context.Context) error {
	return h.module.Editor.Workspaces.StopOutsideTun(ctx)
}

// WorkingWorkspaces 返回仍在工作的工作空间编号：有执行中或等待子会话、后台命令的会话，或有会话在等退避重试。
func (h *Host) WorkingWorkspaces(ctx context.Context) ([]int64, error) {
	return h.module.WorkingWorkspaces(ctx)
}

// BeginShutdown 通知 Agent 模块停止接受新轮次。
func (h *Host) BeginShutdown() { h.module.BeginShutdown() }

// Close 标记停机并依次关闭插件宿主（含 Agent 模块）与运行时数据库连接池。
func (h *Host) Close(ctx context.Context) {
	h.closed.Store(true)
	h.plugins.Close(ctx)
	_ = h.db.Close()
}
