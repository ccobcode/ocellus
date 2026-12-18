// Package session 定义 Agent 模块的持久化数据模型 (会话, 历史消息, 输入队列, 后台 shell, 计划步骤与事件).
package session

import (
	"encoding/json"
	"fmt"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"time"
)

// Status 是会话运行状态, 由 Phase 与存活依赖推导; 已停止会话可继续接收输入, 单轮失败仅记录于 EndReason.
type Status string

const (
	// Running 表示 Phase 非 none (执行中, 挂起, 排队或压缩中).
	Running Status = "running"
	// Idle 表示无进行中轮次, 但存在未停止的直接子会话或运行中的后台 shell.
	Idle Status = "idle"
	// Stopped 表示无进行中轮次且无存活子会话或后台 shell (含新建会话).
	Stopped Status = "stopped"
)

// Session 是承载会话运行状态的实体.
type Session struct {
	ID int64 `json:"id"`
	// WorkspaceID 按值关联工作空间 (组织), 跨模块不建外键.
	WorkspaceID int64 `json:"workspace_id"`
	// ParentSessionID 为直接父会话 id (顶层会话为 nil); RootSessionID 为顶层会话 id (顶层会话指向自身).
	ParentSessionID *int64 `json:"parent_session_id,omitempty"`
	RootSessionID   int64  `json:"root_session_id"`
	// ParentToolUseID 为派生该子会话的 SessionSpawn 调用 tool_use_id.
	ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
	Depth           int    `json:"depth"`
	// Role 绑定后不可变更; 对应 Role 缺失时会话转只读.
	Role string `json:"role"`
	// Model, Thinking ("" | disabled | enabled) 与 Effort ("" | low | medium | high | xhigh | max) 为会话级覆盖; 空串跟随 Role 声明或全局默认, 下一轮生效.
	Model       string `json:"model"`
	Thinking    string `json:"thinking"`
	Effort      string `json:"effort"`
	Title       string `json:"title"`
	TitleManual bool   `json:"title_manual"`
	TitleSeq    int    `json:"-"`
	Status      Status `json:"status"`
	Phase       Phase  `json:"phase"`
	// Round 为最近已开跑或未开跑即结束的轮序号 (从 1 计数, 初始 0); 排队轮在开跑或取消结束时递增.
	Round int `json:"round"`
	// StopKind 非空表示会话处于 stop 流程, 重启后据此续做.
	StopKind StopKind `json:"stop_kind,omitempty"`
	// StopReason 为最近一次 stop 的原因 (如 stop, retired), 保留至下一轮开跑.
	StopReason string `json:"stop_reason,omitempty"`
	// EndReason 为最近结束一轮的结束原因 (loop.EndReason 与 harness 扩展值, 见 harness/rounds.go).
	EndReason string `json:"end_reason"`
	// Error, ErrorModel, ErroredAt 仅在最近一轮失败 (见 store.FailedEndReasons) 且当前非运行中时填充; 运行超时消息为 "the round timed out".
	Error      string     `json:"error,omitempty"`
	ErrorModel string     `json:"error_model,omitempty"`
	ErroredAt  *time.Time `json:"errored_at,omitempty"`
	// DeadlineAt 为当前轮墙钟截止时间, 仅执行与挂起阶段有效 (等待用户答复期间暂停并置 nil, 停机期间时间继续流逝).
	DeadlineAt *time.Time `json:"deadline_at,omitempty"`
	// Batch 在 PhaseSuspended 阶段保存挂起工具调用批次 (loop.BatchCall JSON 数组).
	Batch json.RawMessage `json:"batch,omitempty"`
	// ReadOnlyReason 非空表示会话只读 (role_gone, orchestrator_gone, 读取时含 trashed), 拒绝新输入.
	ReadOnlyReason string `json:"read_only_reason,omitempty"`
	// ArchivedAt 标记顶层会话归档时间, 仅影响列表展示, 可继续接收输入.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	// DeletedAt 标记回收站删除时间 (子树同时间戳), 拒绝新输入; ExpiresAt 为到期彻底删除时间.
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Internal 标记内部会话 (子会话随顶层会话): 工作空间里的非内部会话经 SessionList, SessionTrace 与 SendMessage 看不到它, 它看得到全部会话.
	Internal bool `json:"internal"`
	// UserInputAt 仅记录用户直接输入时间 (列表默认排序键), 排除后台通知与外部投递.
	UserInputAt *time.Time `json:"user_input_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type Phase string

const (
	PhaseNone Phase = "none"
	// PhaseQueued 表示存在待处理输入或未消费事件, 等待开跑.
	PhaseQueued  Phase = "queued"
	PhaseRunning Phase = "running"
	// PhaseSuspended 表示轮次挂起在工具等待点 (子会话或用户提问).
	PhaseSuspended Phase = "suspended"
	// PhaseCompacting 表示正在执行 /compact 压缩 (独立于轮次).
	PhaseCompacting Phase = "compacting"
)

type StopKind string

const (
	// StopKindStop 停止并作废全部排队输入.
	StopKindStop StopKind = "stop"
	// StopKindInterrupt 停止当前轮但保留被指向会话的用户排队输入以续跑.
	StopKindInterrupt StopKind = "interrupt"
)

// Stronger 返回较强的 stop 类别 (stop 强于 interrupt).
func (k StopKind) Stronger(o StopKind) StopKind {
	if k == StopKindStop || o == StopKindStop {
		return StopKindStop
	}
	if k == "" {
		return o
	}
	return k
}

func (s *Session) Stopping() bool { return s.StopKind != "" }

func (s *Session) Queued() bool { return s.Phase == PhaseQueued }

func (s *Session) Suspended() bool { return s.Phase == PhaseSuspended }

func (s *Session) InRound() bool { return s.Phase == PhaseRunning || s.Phase == PhaseSuspended }

// CurrentRound 返回当前逻辑轮号 (排队轮为 Round+1), 供 store.Tx.EndRound 按轮号幂等结束.
func (s *Session) CurrentRound() int {
	if s.Queued() {
		return s.Round + 1
	}
	return s.Round
}

// Round 对应 agent_rounds 记录; Kind 为 run 或 unstarted.
type Round struct {
	Round     int        `json:"round"`
	Kind      string     `json:"kind"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	EndReason string     `json:"end_reason,omitempty"`
}

// Message 为历史消息记录; Parts 为 loop.Part JSON 数组.
type Message struct {
	SessionID int64 `json:"session_id"`
	Seq       int   `json:"seq"`
	// Round 为消息所属轮号, 非轮内消息为 0.
	Round     int             `json:"round"`
	Role      string          `json:"role"`
	Kind      string          `json:"kind,omitempty"`
	Parts     json.RawMessage `json:"parts"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

const (
	InputUser = "user"
	// InputExternal 为外部领域经端口投递的输入, Sender 记入消息 meta.sender.
	InputExternal = "external"
	// InputParent 为父会话经派生或 SendMessage 投递的输入.
	InputParent = "parent"
	// InputPeer 为同工作空间其他会话经 SendMessage 发送的消息.
	InputPeer = "peer"
	// InputSchedule 为定时任务触发的输入, 经过 UserPromptSubmit.
	InputSchedule = "schedule"
	// InputCompact 为 /compact 压缩请求 (Text 为摘要重点), 仅会话空闲时入队且独立于轮次.
	InputCompact = "compact"
	// InputReplay 触发最近失败轮的重放 (仅写入 kindRetry 历史标记, 绕过 UserPromptSubmit), 仅空闲且上轮失败时入队.
	InputReplay = "replay"
	// InputContinue 触发新轮但不自身写入历史, 绕过 UserPromptSubmit; 实际上下文在调模型前注入 (见 harness.PreModelCall).
	InputContinue = "continue"
)

// InputKinds 列出全部输入种类, 与控制台输入种类登记表保持一致.
var InputKinds = []string{InputUser, InputExternal, InputParent, InputPeer, InputSchedule, InputCompact, InputReplay, InputContinue}

// Input 为会话信箱队列条目; 运行时事件 (子会话, 后台 shell, Monitor) 由各领域另行记录并在调模型前拉取.
type Input struct {
	ID        int64  `json:"id"`
	SessionID int64  `json:"session_id"`
	Kind      string `json:"kind"`
	// Role 为写入历史的消息角色: user (默认), system 或 developer.
	Role string `json:"role"`
	Text string `json:"text"`
	// Sender 为投递方标识: api, schedule:<id>, session:<id>, 或 InputExternal 传入的不透明标记.
	Sender    string    `json:"sender,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// FromSessionID 为 InputPeer 来源顶层会话 id.
	FromSessionID int64 `json:"from_session_id,omitempty"`
	// Attachments 为输入附带文件 (图片与 PDF 直接送模型, 其余供模型读取).
	Attachments []Attachment `json:"attachments,omitempty"`
	// NextRound 为 true 时仅在当前轮结束后随下一轮消费; 无进行中轮次时立即开跑.
	NextRound bool `json:"next_round,omitempty"`
	// Screen 记录控制台当前视图上下文 (仅 InputUser 携带), 消费时以 <system-reminder> 置于正文前.
	Screen string `json:"screen,omitempty"`
	// PromptHook 持久化 UserPromptSubmit 执行结果, 重试或重启消费时复用以保证单条输入仅触发一次.
	PromptHook *PromptHook `json:"-"`
}

type PromptHook struct {
	Blocked bool   `json:"blocked,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Context string `json:"context,omitempty"`
}

// Attachment 为输入附件; Snapshot 为冻结副本的会话侧绝对路径 (图片与 PDF 经 tool.SaveMedia 冻结).
type Attachment struct {
	Path     string `json:"path"`
	Snapshot string `json:"snapshot,omitempty"`
	// Pages 为 PDF 快照页数, 用于上下文估算 (未知为 0).
	Pages int `json:"pages,omitempty"`
}

const (
	ShellRunning = "running"
	ShellEnded   = "ended"
)

// Shell 为会话派生的后台命令记录, 进程退出即终结且不可续跑.
type Shell struct {
	ID          int64 `json:"id"`
	SessionID   int64 `json:"session_id"`
	WorkspaceID int64 `json:"workspace_id"`
	// ToolUseID 为发起命令的 Bash 调用 id, 同步用作沙箱进程回收标记.
	ToolUseID   string `json:"tool_use_id"`
	Command     string `json:"command"`
	Description string `json:"description"`
	// Monitor 标记由 Monitor 工具发起, 输出新增行作为事件送达会话.
	Monitor bool   `json:"monitor"`
	Status  string `json:"status"`
	// EndReason 为结束原因 (natural, timeout, output_limit, stop, restart, lost), 运行中为空.
	EndReason string `json:"end_reason"`
	// ExitCode 为进程退出码; 非正常退出时为 nil.
	ExitCode *int `json:"exit_code"`
	// OutputPurged 表示输出文件已回收, 记录本身保留.
	OutputPurged bool       `json:"output_purged"`
	CreatedAt    time.Time  `json:"created_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
}

func (s *Shell) OutputPath() string { return ShellOutputPath(s.ID) }

const ShellOutputDir = layout.Shells

// ShellOutputPath 返回后台 shell 输出文件相对工作空间目录的路径 (shells/<id>.output).
func ShellOutputPath(id int64) string { return fmt.Sprintf("%s/%d.output", ShellOutputDir, id) }

// Step 为会话计划条目, 仅由模型经 Step 工具维护.
type Step struct {
	SessionID   int64          `json:"session_id"`
	ID          int            `json:"id"`
	Subject     string         `json:"subject"`
	Description string         `json:"description,omitempty"`
	ActiveForm  string         `json:"active_form,omitempty"`
	Status      string         `json:"status"`
	Blocks      []int          `json:"blocks"`
	BlockedBy   []int          `json:"blocked_by"`
	Owner       string         `json:"owner,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

const (
	StepPending    = "pending"
	StepInProgress = "in_progress"
	StepCompleted  = "completed"
)

const (
	SourceHarness = "harness"
	SourceDomain  = "domain"
	SourceTimer   = "timer"
)

// Event 为事件表队列条目 (Harness 生命周期, 领域事件与定时触发), 消费完成后删除.
type Event struct {
	ID        int64           `json:"id"`
	Source    string          `json:"source"`
	Kind      string          `json:"kind"`
	SessionID int64           `json:"session_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}
