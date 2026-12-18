// Package harness 是 loop 之上的会话运行时 (见 @docs/runtime/harness.md).
// 会话事实持久化在 store 中并由事务锁保护, 内存仅持有活跃执行单元; Harness 独立于上层编排, 扩展经 hook 与生命周期事件接入.
package harness

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// Config 定义并发上限与限额兜底: Role, 工具与 hook 声明的超时受默认与硬上限约束.
type Config struct {
	MaxConcurrentRounds int // 同时执行的轮数上限
	MaxDepth            int // 子会话嵌套深度上限

	DefaultRoundTimeout time.Duration
	MaxRoundTimeout     time.Duration
	DefaultMaxTurns     int
	MaxMaxTurns         int

	DefaultToolTimeout time.Duration
	MaxToolTimeout     time.Duration
	DefaultHookTimeout time.Duration
	MaxHookTimeout     time.Duration

	// StopExitWait 为 stop 取消轮次后等待执行单元退出的时限; 超时后由 stopOne 直接接管收尾.
	StopExitWait time.Duration
	// MaxToolOutput 为单个工具结果, 子会话回复, 后台命令输出与会话间消息共用的字符预算.
	MaxToolOutput int

	// DefaultBashTimeout 为前台 Bash 默认转后台时限 (显式传参上限为 MaxBashTimeout).
	DefaultBashTimeout time.Duration
	// DefaultShellTimeout 为后台 shell 时限 (Monitor 使用自身 timeout_ms).
	DefaultShellTimeout time.Duration
	// MaxShellOutput 为单命令输出字节上限 (超限终止); MaxRunningShells 为单工作空间并发后台 shell 上限; KeepShellOutputs 为保留的已结束输出文件数.
	MaxShellOutput   int64
	MaxRunningShells int
	KeepShellOutputs int

	// ReplyLanguage 为偏好回复语言 (en 或 zh-CN), 注入 environment 上下文领域.
	ReplyLanguage string
	// AssistantName 为内置助手显示名与系统提示自称 (取自 assistant.name).
	AssistantName string
}

func DefaultConfig() Config {
	return Config{
		MaxConcurrentRounds: 8,
		MaxDepth:            3,
		DefaultRoundTimeout: 30 * time.Minute,
		MaxRoundTimeout:     4 * time.Hour,
		DefaultMaxTurns:     -1, // -1 表示不限轮次 (同 Claude Code)
		MaxMaxTurns:         500,
		DefaultToolTimeout:  2 * time.Minute,
		MaxToolTimeout:      30 * time.Minute,
		DefaultHookTimeout:  30 * time.Second,
		MaxHookTimeout:      5 * time.Minute,
		StopExitWait:        2 * time.Minute,
		MaxToolOutput:       30_000,
		DefaultBashTimeout:  2 * time.Minute,
		DefaultShellTimeout: 30 * time.Minute,
		MaxShellOutput:      5 << 30,
		MaxRunningShells:    16,
		KeepShellOutputs:    20,
		AssistantName:       "Agent",
	}
}

// Retired 为待退役顶层会话映射 (session id -> 只读原因码), 由 Recover 或 RetireSessions 停止整棵子树 (EndRetired) 并写入只读标记.
type Retired map[int64]string

// 会话只读原因码 (session.Session.ReadOnlyReason; 回收站见 store.ReadOnlyTrashed).
const (
	ReadOnlyRoleGone         = "role_gone"
	ReadOnlyOrchestratorGone = "orchestrator_gone"
)

// ModelPort 为模型调用与画像解析端口.
type ModelPort interface {
	loop.Provider
	// Resolve 解析模型画像 (空串取默认模型), 每轮开头仅解析一次.
	Resolve(ctx context.Context, model string) (loop.Profile, error)
	// Fallback 选出接替 from 的模型 (语义同 loop.Spec.Fallback): cause 为可接替的故障时先冷却 from,
	// cause 为 nil 时仅在 from 冷却中接替; 无可用模型时返回 false.
	Fallback(ctx context.Context, from loop.Profile, cause error, tokens int) (to loop.Profile, why string, ok bool)
}

// Catalog 为 Role 与 Skill 目录端口.
type Catalog interface {
	PluginPrompts() []role.PluginPrompt
	Role(name string) (*role.Role, bool)
	// Roles 按名排序返回全部 Role.
	Roles() []*role.Role
	// Skills 返回插件与全局 Skill (不含项目级).
	Skills() []skill.Skill
	// SkillsFor 按稳定顺序返回 Role 在工作空间内可见的 Skill (workspaceID 为 0 时仅含插件与全局).
	SkillsFor(r *role.Role, workspaceID int64) []skill.Skill
	// ProjectSkills 返回工作空间项目级 Skill (workspaceID 为 0 时为空).
	ProjectSkills(workspaceID int64) []skill.Skill
}

// Workspaces 为工作空间目录与沙箱执行端口.
type Workspaces interface {
	Open(ctx context.Context, workspaceID int64) (tool.Workspace, error)
	// Dir 返回工作空间的工作目录 (hook 输入 cwd), 不触发创建.
	Dir(workspaceID int64) string
	// Environment 返回工作空间的执行环境说明, 注入 environment 上下文领域.
	Environment(workspaceID int64) string
	// WorkspaceNote 返回工作空间须知 (为空则跳过), 注入 project 上下文领域.
	WorkspaceNote(workspaceID int64) string
	// Files 返回工作空间文件系统视图 (与文件工具一致); create 为 false 且目录不存在时报错.
	Files(ctx context.Context, workspaceID int64, create bool) (fsx.FS, error)
	// OcellusRoot 返回宿主机工作空间目录根 (存放运行时产物); create 语义同 Files.
	OcellusRoot(ctx context.Context, workspaceID int64, create bool) (*fsx.Root, error)
	// OcellusPath 将工作空间相对路径转为会话侧绝对路径 (不打开工作空间).
	OcellusPath(workspaceID int64, rel string) string
	// Reap 回收沙箱内带 mark 环境变量的进程; 容器不存在视为已回收, 不触发创建.
	Reap(ctx context.Context, workspaceID int64, mark string) error
}

// Checkpoints 为工作空间检查点端口 (影子 git 仓库).
type Checkpoints interface {
	// Release 在会话彻底删除后异步回收工作空间无引用快照.
	Release(workspaceID int64)
	Enabled(workspaceID int64) bool
	Snapshot(ctx context.Context, workspaceID int64, message string) (string, error)
	Restore(ctx context.Context, workspaceID int64, commit string) (string, error)
	Changed(ctx context.Context, workspaceID int64, from, to string, limit int) ([]string, error)
}

type Deps struct {
	// OnDelete 在彻底删除会话的同一事务中调用 (ids 为待删整棵子树, 顶层在前), 用于原子写入 session.purged 等删除副作用; 返回错误则回滚.
	OnDelete func(ctx context.Context, tx *store.Store, workspaceID int64, ids []int64) error
	Memories *memory.Store
	// Changes 接收提交后的变更事实; 为空时跳过广播.
	Changes    *changes.Hub
	Store      *store.Store
	Tools      *tool.Registry
	Catalog    Catalog
	Model      ModelPort
	Workspaces Workspaces
	Config     Config
	// Checkpoints 为空时禁用检查点与文件恢复.
	Checkpoints Checkpoints
	// PluginMentions 解析 @ 插件引用 (见 mentions.go); 为空时保留原文.
	PluginMentions PluginMentions
	// MCP 为外部 MCP 服务器端口; 为空时禁用 MCP 工具.
	MCP MCP
	// Scope 按工作空间动态扩展 Role 工具集; 为空时保持原样.
	Scope func(ctx context.Context, s *session.Session, r *role.Role) *role.Role
	// Snapshots 为装配方注册的快照类上下文领域 (见 Snapshot).
	Snapshots []NamedSnapshot
}

// MCP 为外部 MCP 服务器端口; 每轮启动时读取已连接服务器的工具与说明.
type MCP interface {
	Tools() []tool.Def
	// Instructions 返回已连接服务器说明 (按服务器名索引), 注入 mcp 上下文领域.
	Instructions() map[string]string
}

type Harness struct {
	life       *lifecycle
	snapshots  []NamedSnapshot
	memories   *memory.Store
	changes    *changes.Hub
	conf       atomic.Pointer[Config] // 经 SetConfig 原子替换, 经 cfg() 读取
	subs       subscriptions
	st         *store.Store
	tools      *tool.Registry
	catalog    Catalog
	model      ModelPort
	workspaces Workspaces
	checkpts   Checkpoints
	onDelete   func(ctx context.Context, tx *store.Store, workspaceID int64, ids []int64) error
	plugins    PluginMentions
	mcp        MCP
	scope      func(ctx context.Context, s *session.Session, r *role.Role) *role.Role

	hooks *hookRegistry
	// feed 为会话流, spaces 为工作空间流; pubLocks 序列化单会话的提交快照读取与广播.
	feed     *feed
	spaces   *feed
	pubLocks sessionLocks
	sem      *slots

	mu     sync.Mutex // 保护以下字段至 closed (stopLocks 自带锁, wg.Add 在锁内)
	units  map[int64]*unit
	titles map[int64]bool
	// stopLocks 序列化单会话 stop 收尾 (见 stopOne).
	stopLocks sessionLocks
	// execs 跟踪运行中的前台与后台命令, shells 按 id 索引后台命令 (仅存内存).
	execs  map[*shellExec]struct{}
	shells map[int64]*shellExec
	// commands 按种类与会话去重后台 stop/删除/回收站命令 (见 once).
	commands  map[commandKey]*command
	timers    map[int64]*time.Timer // 挂起会话截止时间唤醒定时器
	held      map[int64]bool        // Recover 期间暂存的唤醒
	holding   bool
	closed    bool
	wg        sync.WaitGroup
	schedOnce sync.Once // 保证定时调度循环仅在 Recover 后启动一次

	// shutdown 在 Close 时取消, 用于终止收尾重试循环.
	shutdown       context.Context
	shutdownCancel context.CancelFunc
	// beginGate 互斥开轮事务 (读锁) 与 Close (写锁), 确保关闭后停止开启新轮.
	beginGate sync.RWMutex

	// seams 仅用于测试在并发窗口注入钩子, 生产环境全为 nil.
	seams seams
}

type seams struct {
	beforeBegin       func(id int64)  // 排队轮取得名额后, 开轮事务前
	afterStopSnapshot func(id int64)  // stopTree 读完子树快照后, 标记停止中前
	afterStopMark     func(id int64)  // stopTree 标记停止中后, 自下而上收尾前
	beforeStopTx      func(id int64)  // stopOne 等执行单元与后台 shell 结束后, 收尾事务前
	beforeOnceDone    func(err error) // once 后台任务关闭 done 前 (err 为此刻 c.err)
}

type ListFilter = store.ListFilter

type MessageMatch = store.MessageMatch

var (
	ErrNotFound    = store.ErrNotFound
	ErrStopped     = errors.New("the session has stopped")
	ErrNoSuchRole  = errors.New("no such role")
	ErrClosed      = errors.New("the harness is closed")
	ErrNotTopLevel = errors.New("only top-level sessions take this (a child session lives in its parent's tree)")
	ErrRoleRunning = errors.New("a session of this Role is already running in the workspace")
	ErrReadOnly    = errors.New("the session is read-only; new input is refused")
	ErrRoleGone    = fmt.Errorf("the session's role no longer exists: %w", ErrReadOnly)
	ErrStopping    = errors.New("the session is stopping; new input is dropped")
	ErrBusy        = store.ErrBusy
	ErrEmptyInput  = errors.New("the input is empty")
	ErrNoWorkspace = errors.New("workspace_id is required")

	// errShutdown 为进程关闭的 cancel cause, 触发在途轮次跳过收尾, 交由启动矫正处理.
	errShutdown = loop.ErrShutdown
)

// New 构造 Harness; 调用方须先经 RegisterBuiltins 注册内置工具, 并在装配完成后调用 Recover.
func New(d Deps) *Harness {
	h := &Harness{
		memories: d.Memories,
		changes:  d.Changes,
		titles:   map[int64]bool{},
		st:       d.Store, tools: d.Tools, catalog: d.Catalog, model: d.Model, workspaces: d.Workspaces, checkpts: d.Checkpoints, onDelete: d.OnDelete, plugins: d.PluginMentions, mcp: d.MCP,
		scope: d.Scope, snapshots: d.Snapshots, hooks: &hookRegistry{}, feed: newFeed(), spaces: newFeed(),
		units: map[int64]*unit{}, stopLocks: sessionLocks{m: map[int64]chan struct{}{}}, pubLocks: sessionLocks{m: map[int64]chan struct{}{}}, execs: map[*shellExec]struct{}{}, shells: map[int64]*shellExec{}, commands: map[commandKey]*command{}, timers: map[int64]*time.Timer{},
		held: map[int64]bool{},
	}
	cfg := d.Config
	h.conf.Store(&cfg)
	h.life = newLifecycle(h.contextDomains()...)
	h.shutdown, h.shutdownCancel = context.WithCancel(background())
	h.sem = newSlots(cfg.MaxConcurrentRounds)
	if h.st != nil { // 仅测 hook 链时允许无 store
		h.st.Observe(h.publishCommit)
	}
	return h
}

// Close 拒收新工作, 取消在途轮次与命令并等待退出 (跳过中断收尾, 留待启动矫正).
func (h *Harness) Close(ctx context.Context) error {
	// 先置 closed 再等 beginGate 写锁, 防止等待期间排队轮次继续开轮.
	h.mu.Lock()
	h.closed = true
	h.shutdownCancel()
	h.mu.Unlock()
	if h.lockBeginGate(ctx) {
		h.beginGate.Unlock()
	}
	h.mu.Lock()
	units := make([]*unit, 0, len(h.units))
	for _, u := range h.units {
		units = append(units, u)
	}
	for _, t := range h.timers {
		t.Stop()
	}
	h.timers = map[int64]*time.Timer{}
	execs := make([]*shellExec, 0, len(h.execs))
	for x := range h.execs {
		execs = append(execs, x)
	}
	h.mu.Unlock()
	for _, u := range units {
		u.cancelRound(errShutdown)
	}
	for _, x := range execs {
		x.cancel(errShutdown)
	}
	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
	}
	// ctx 到期后额外预留 flushGrace 等待已完成工具结果落库, 避免重启后重复执行.
	flush := time.NewTimer(flushGrace)
	defer flush.Stop()
	select {
	case <-done:
		return nil
	case <-flush.C:
		return ctx.Err()
	}
}

func (h *Harness) lockBeginGate(ctx context.Context) bool {
	for {
		if h.beginGate.TryLock() {
			return true
		}
		select {
		case <-time.After(2 * time.Millisecond):
		case <-ctx.Done():
			return false
		}
	}
}

const flushGrace = 5 * time.Second

func (h *Harness) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

// background 为运行时持久化专用 ctx, 独立于单轮取消.
func background() context.Context { return context.Background() }

// closingCtx 仅在 Harness 关闭时取消, 用于终止收尾重试.
func (h *Harness) closingCtx() context.Context { return h.shutdown }

// writeRetry 为有限次数关键写库重试策略 (重启矫正, 等待点与后台 shell 结束).
var writeRetry = backoff.Policy{Initial: 200 * time.Millisecond, Max: 2 * time.Second, Attempts: 5}

// untilDone 为无限次退避重试策略 (后台命令, 轮末落库, 子会话查询与单元重试), 随 Harness 关闭放弃.
var untilDone = backoff.Policy{Initial: 100 * time.Millisecond, Max: 5 * time.Second}

// beginTx 在 beginGate 读锁内执行开轮事务, 与 Close 互斥.
func (h *Harness) beginTx(fn func(tx *store.Tx) error) error {
	h.beginGate.RLock()
	defer h.beginGate.RUnlock()
	return h.st.InTx(background(), fn)
}

// Guard 捕获后台协程 panic 并记录堆栈 (配合 defer 使用).
func Guard(what string) {
	if r := recover(); r != nil {
		slog.Error("harness: panic recovered", "task", what, "panic", r, "stack", string(debug.Stack()))
	}
}

func (h *Harness) acquire(ctx context.Context) error { return h.sem.acquire(ctx) }

func (h *Harness) release() { h.sem.release() }

// slots 为 FIFO 动态容量信号量: 扩容立即唤醒等待者, 缩容仅限制新申请.
type slots struct {
	mu      sync.Mutex
	used    int
	limit   int
	waiters []chan struct{}
}

func newSlots(limit int) *slots { return &slots{limit: limit} }

// acquire 申请名额, ctx 取消时退队; 分配与取消并发发生时返回 nil, 由调用方检查 ctx 决定是否归还.
func (s *slots) acquire(ctx context.Context) error {
	s.mu.Lock()
	if len(s.waiters) == 0 && s.used < s.limit {
		s.used++
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	s.waiters = append(s.waiters, ch)
	s.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		defer s.mu.Unlock()
		if i := slices.Index(s.waiters, ch); i >= 0 {
			s.waiters = slices.Delete(s.waiters, i, i+1)
			return context.Cause(ctx)
		}
		return nil // 已获分配
	}
}

func (s *slots) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used--
	s.grant()
}

func (s *slots) resize(limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limit = limit
	s.grant()
}

// grant 按队序分发空余名额; 调用方持有 s.mu.
func (s *slots) grant() {
	for len(s.waiters) > 0 && s.used < s.limit {
		s.used++
		close(s.waiters[0])
		s.waiters = s.waiters[1:]
	}
}

func (h *Harness) cfg() *Config { return h.conf.Load() }

// SetConfig 原子更新运行时配置并同步调整并发上限.
func (h *Harness) SetConfig(c Config) {
	h.conf.Store(&c)
	h.sem.resize(c.MaxConcurrentRounds)
}

func (h *Harness) roundTimeout(r *role.Role) time.Duration {
	d := r.RoundTimeout
	if d <= 0 {
		d = h.cfg().DefaultRoundTimeout
	}
	return min(d, h.cfg().MaxRoundTimeout)
}

// RoleInfo 为 Role 的运行时生效配置 (含展开后的工具集与兜底限额).
type RoleInfo struct {
	DisplayName  string
	Tools        []string
	MaxTurns     int
	RoundTimeout time.Duration
}

// RoleInfo 计算 Role 生效配置 (不含工作空间项目级 Skill 及子会话祖先链工具交集, 见 sessionTools).
func (h *Harness) RoleInfo(r *role.Role) RoleInfo {
	tools := []string{}
	for _, rt := range h.roleTools(r, 0) {
		tools = append(tools, rt.def.Name)
	}
	name := r.DisplayName
	if r.Name == role.BaseName {
		name = h.cfg().AssistantName
	}
	return RoleInfo{DisplayName: name, Tools: tools, MaxTurns: h.maxTurns(r), RoundTimeout: h.roundTimeout(r)}
}

func (h *Harness) maxTurns(r *role.Role) int {
	n := r.MaxTurns
	if n == 0 || n < -1 {
		n = h.cfg().DefaultMaxTurns
	}
	if n == -1 {
		return -1
	}
	if max := h.cfg().MaxMaxTurns; max > 0 {
		return min(n, max)
	}
	return n
}

// scheduleDeadline 注册或替换截止时间唤醒定时器; 定时器仅触发唤醒, 过期判定由 step 读库确认.
func (h *Harness) scheduleDeadline(id int64, deadline time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if t := h.timers[id]; t != nil {
		t.Stop()
	}
	d := time.Until(deadline)
	if d < 0 {
		d = 0
	}
	h.timers[id] = time.AfterFunc(d, func() { defer Guard("deadline wake"); h.wake(id) })
}

func (h *Harness) armDeadline(s *session.Session) {
	if s.DeadlineAt != nil {
		h.scheduleDeadline(s.ID, *s.DeadlineAt)
		return
	}
	h.cancelDeadline(s.ID)
}

func (h *Harness) cancelDeadline(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.timers[id]; t != nil {
		t.Stop()
		delete(h.timers, id)
	}
}
