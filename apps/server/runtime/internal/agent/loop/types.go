// Package loop 实现无状态对话循环：调用模型并执行工具，依赖由调用方注入，单次 Run 执行一轮。
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Part 是消息片段。思考片段（thinking/redacted_thinking）仅回传给产出它的模型（见 forModel）。
type Part struct {
	// Type 取值：text | thinking | redacted_thinking | tool_call | tool_result | compaction | media | ledger。
	// ledger 仅携带 Origin 记账，不发给模型（见 forModel）。
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	// Data 为供应商加密的 redacted_thinking 内容，原样回传。
	Data string `json:"data,omitempty"`
	// ToolUseID 由 Ocellus 生成，会话内唯一；ProviderID 仅用于回传给产出该调用的供应商。
	ToolUseID  string          `json:"tool_use_id,omitempty"`
	ProviderID string          `json:"provider_id,omitempty"`
	Name       string          `json:"name,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Output     string          `json:"output,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
	Summary    string          `json:"summary,omitempty"` // compaction
	// Auto 标记触发阈值的自动压缩（用户 /compact 为 false），见 CompactionText。
	Auto bool `json:"auto,omitempty"`
	// Media 为附带的图片与 PDF（media 片段来自输入、tool_result 来自工具结果）。
	Media []Media `json:"media,omitempty"`
	// Display 为控制台展示用的结构化工具结果，不发给模型。
	Display json.RawMessage `json:"display,omitempty"`
	// Origin 记录运行时注入片段的来源与账本，不发给模型。
	Origin *Origin `json:"origin,omitempty"`
	// Seen 记录本次片段读取或写入的文件快照，供 Write/Edit 先读后写校验，不发给模型。
	Seen *Seen `json:"seen,omitempty"`
}

// Seen 记录文件解引用后的绝对路径与内容 SHA-256（十六进制），同 tool.Seen。
type Seen struct {
	Path string `json:"path"`
	Sum  string `json:"sum"`
}

// Origin 记录运行时注入片段的来源与账本，供控制台识别片段并让领域追踪模型已知状态。
type Origin struct {
	Source string `json:"source"`
	// Op 为快照类领域操作：baseline | delta | overwrite | retract；一次性附带项与事件为空。
	Op string `json:"op,omitempty"`
	// State 记录快照状态或控制台展示结构；同领域单次多段仅首段携带。
	State json.RawMessage `json:"state,omitempty"`
}

// Media 表示附给模型的图片或 PDF 冻结快照。历史仅存路径与类型，每次调用模型前经 Spec.LoadMedia 读取；无法附带时改发 Note 说明。
type Media struct {
	Path      string `json:"path"`
	MediaType string `json:"media_type"`
	// Pages 为 PDF 页数（供 ContextTokens 估算），未知为 0。
	Pages int    `json:"pages,omitempty"`
	Data  []byte `json:"-"`
	Note  string `json:"-"`
}

func (m Media) IsPDF() bool { return m.MediaType == "application/pdf" }

// 单次请求附带媒体的份数与总字节上限（按时间顺序分配，超出项改发说明）；单份上限由 Spec.LoadMedia 决定。
const (
	maxMediaPerRequest = 20
	maxMediaBytes      = 24 << 20
)

// MediaNotes 定义媒体无法附带时的自定义说明（为空时使用默认文案）。
type MediaNotes struct {
	PDFUnsupported string // 模型不支持 PDF 时的说明
	Dropped        string // 超出单次请求份数或字节上限时的说明
}

// Message 是发给模型的一条消息。
type Message struct {
	// Role 取值：user | assistant | system | developer。
	// OpenAI 原样发送 system/developer；Anthropic 将两者均作为 system 发送。
	Role  string `json:"role"`
	Parts []Part `json:"parts"`
	// Kind 仅用于控制台展示分类；loop 注入的提示与通知使用 KindSynthetic。
	Kind string `json:"kind,omitempty"`
	// Meta 仅在 assistant 消息上记录模型元信息。
	Meta *MessageMeta `json:"meta,omitempty"`
}

// SourceOutputLimit 为输出截断续写提示的 Origin.Source。
const SourceOutputLimit = "output-limit"

// KindSynthetic 标记运行时注入的合成消息（hook 反馈，完成通知，跨会话消息等）。
const KindSynthetic = "synthetic"

// MessageMeta 记录模型回复的元信息（Stop 取值见 StopEnd 等）。
type MessageMeta struct {
	Model string `json:"model,omitempty"`
	// Provider 为产出该消息的供应商 id（早期消息未记录为 0），与 Model 一起决定思考块能否回传（见 forModel）。
	Provider int64  `json:"provider,omitempty"`
	Stop     string `json:"stop,omitempty"`
	Usage    Usage  `json:"usage"`
	// Replaced 为该消息的模型接替下来的模型，仅接替后的首条消息记录（见 Spec.Fallback）。
	Replaced *Replaced `json:"replaced,omitempty"`
}

// Replaced 记下被接替的模型与原因（Cause 取 FailureCauses 之一，模型已删除时为空）。
type Replaced struct {
	Provider int64  `json:"provider"`
	Model    string `json:"model"`
	Cause    string `json:"cause,omitempty"`
}

// ToolCall 是 assistant 消息里的一个工具调用。
type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// Profile 描述调用模型所需的无凭据参数，由模型端口 Resolve 每轮解析（缺省项取格式默认值）。
type Profile struct {
	Provider int64  // 供应商 id，供模型端口取凭据
	Format   string // anthropic | openai
	Model    string
	Window   int // 上下文窗口（token）
	// MaxOutput 为模型的输出上限（token），单次请求按窗口剩余空间收紧（见 Request.OutputLimit）；仅 openai 格式允许为 0（省略该参数）。
	MaxOutput int
	// Images 与 PDF 表示模型是否接受图片与 PDF，不支持时改发说明。
	Images, PDF bool
	// ThinkingOn / ThinkingOff 为开启（adaptive）或关闭（disabled / between_tools）思考时发送的参数，为空时省略。
	ThinkingOn, ThinkingOff string
}

// Usage 记录单次模型调用用量；Input 含缓存子项，Reasoning 为供应商单列的推理输出 token（如 OpenAI reasoning_tokens）。
type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cache_read,omitempty"`
	CacheWrite int `json:"cache_write,omitempty"`
	Reasoning  int `json:"reasoning,omitempty"`
}

// Event 是流式模型调用的增量事件。
type Event struct {
	Kind  string // text | thinking | tool_input | retry
	Text  string // text/thinking 文本增量或 tool_input 部分 JSON
	Name  string // tool_input 所属工具名
	Retry *Retry // retry 事件的重试信息
}

// Retry 描述模型调用退避重试状态：当前尝试序号（从 1 计数），上限，下次重试时间与上次错误。
type Retry struct {
	Attempt int
	Max     int
	At      time.Time
	Error   string
}

// Reply 是一次模型调用的完整结果。
type Reply struct {
	Parts []Part
	// Stop 取值见 StopEnd 等；Refusal 为 StopRefusal 时供应商返回的拒绝原因。
	Stop    string
	Refusal string
	Usage   Usage
}

// Reply.Stop 取值；StopContextWindow 同样用于请求超窗失败的 FailedRequest.Cause。
const (
	StopEnd           = "end"
	StopToolUse       = "tool_use"
	StopMaxTokens     = "max_tokens"
	StopContextWindow = "context_window"
	StopRefusal       = "refusal"
)

// FailureCauses 为适配器归类产出的 FailedRequest.Cause 全部取值；agent_failed_requests.cause 的约束须全部收下（store 测试对齐）。
var FailureCauses = []string{"auth", "billing", "rate_limit", "server", "invalid_request", StopContextWindow, "network", "timeout", "malformed", "other"}

// Request 是一次模型调用的输入。
type Request struct {
	Profile Profile
	// Thinking 为空（模型默认），enabled 或 disabled；Effort 为空或 low | medium | high | xhigh | max。
	Thinking string
	Effort   string
	// MaxOutput 非零且小于画像上限时覆盖本次输出上限（见 OutputLimit）。
	MaxOutput int
	System    []string
	Messages  []Message
	Tools     []ToolSpec
}

// OutputLimit 返回本次请求的有效输出上限（0 表示省略）。输入与输出共用上下文窗口，部分供应商拒绝两者之和超窗的请求，
// 故上限不超过窗口的剩余空间（见 outputRoom）；窗口未知时不收紧。
func (r Request) OutputLimit() int {
	limit := r.Profile.MaxOutput
	if r.MaxOutput > 0 && (limit <= 0 || r.MaxOutput < limit) {
		limit = r.MaxOutput
	}
	if limit <= 0 || r.Profile.Window <= 0 {
		return limit
	}
	return min(limit, outputRoom(r.Profile, r.inputTokens()))
}

// inputTokens 按 ContextTokens 口径估算本次请求的输入。
func (r Request) inputTokens() int {
	spec := Spec{System: r.System, Tools: make([]Tool, len(r.Tools))}
	for i, t := range r.Tools {
		spec.Tools[i] = Tool{Name: t.Name, Description: t.Description, Schema: t.Schema}
	}
	return ContextTokens(spec, r.Messages)
}

// ToolSpec 是传给模型的工具定义。
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
}

// Provider 是与供应商无关的模型调用端口。
type Provider interface {
	Stream(ctx context.Context, req Request, onEvent func(Event) error) (Reply, error)
}

// FailedRequest 记录最终失败的模型调用现场（含末次尝试去敏报文），由适配器包装在返回错误上（Unwrap 返回原错误）。
type FailedRequest struct {
	Err error
	// Kind 为调用种类：turn | compaction，由 loop 填充。
	Kind   string
	Format string
	// Provider 与 Model 一起标明是哪家供应商的哪个模型失败（见 Profile.Provider）。
	Provider int64
	Model    string
	URL      string
	// Status 为末次尝试 HTTP 状态码（无响应为 0）；RequestID 来自响应头。
	Status    int
	RequestID string
	// Cause 取值见 FailureCauses。
	Cause    string
	Attempts []Attempt
	// Replaced 非空表示失败的模型是本次调用接替上来的，记下被接替的模型，由 loop 填充。
	Replaced *Replaced
	// RequestBody 仅保留末尾两条 messages（OpenAI 首条为 tool 时前补对应 assistant 消息），MessagesOmitted 记录省略条数。
	RequestHeaders  map[string]string
	RequestBody     []byte
	MessagesOmitted int
	// ResponseBody 仅保留末尾截断内容，ResponseSize 为收到的总字节数。
	ResponseHeaders map[string]string
	ResponseBody    []byte
	ResponseSize    int64
}

func (f *FailedRequest) Error() string { return f.Err.Error() }
func (f *FailedRequest) Unwrap() error { return f.Err }

// Attempt 记录单次请求尝试（无响应时 Status 为 0）。
type Attempt struct {
	At     time.Time `json:"at"`
	Ms     int64     `json:"ms"`
	Status int       `json:"status"`
	Error  string    `json:"error"`
}

// Wait 表示工具调用挂起等待的外部目标；loop 仅持久化挂起点并在恢复时接回结果，不解释 IDs 语义。
type Wait struct {
	IDs  []int64 `json:"ids,omitempty"`
	Kind string  `json:"kind,omitempty"`
}

// ToolResult 是工具执行结果。
type ToolResult struct {
	Output  string `json:"output"`
	IsError bool   `json:"is_error,omitempty"`
	// Attach 为附在整批工具结果之后的文本（按调用 id 关联），不受 MaxToolOutput 限制，对 PostToolUse 不可见。
	Attach string `json:"attach,omitempty"`
	// Interrupted 表示本轮取消，超时或停止时由 loop 补写的中断结果。
	Interrupted bool `json:"interrupted,omitempty"`
	// TimedOut 表示工具超时后由 loop 补写的结果。
	TimedOut bool `json:"timed_out,omitempty"`
	// Media 为结果附带的图片或 PDF 快照（见 Media）。
	Media []Media `json:"media,omitempty"`
	// Display 为控制台展示用的结构化 JSON，落库但不发给模型。
	Display json.RawMessage `json:"display,omitempty"`
	// Origin 记录本次调用顺带变更的上下文账本，写入 tool_result 片段。
	Origin *Origin `json:"origin,omitempty"`
	// Seen 记录本次调用访问的文件快照（见 Part.Seen）。
	Seen *Seen `json:"seen,omitempty"`
	// Pending 非空时挂起该调用并持久化等待点，退出当前执行单元。
	Pending *Wait `json:"-"`
	// EndRound 为 true 时在整批结果落库后直接结束本轮（见 End.Final），随挂起批次持久化。
	EndRound bool `json:"end_round,omitempty"`
}

// Tool 是绑定到本轮的可执行工具。
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	// Concurrent 为 true 时，批内连续的此类调用并发执行。
	Concurrent bool
	// Timeout 为 0 时使用 Limits.DefaultToolTimeout，上限为 Limits.MaxToolTimeout。
	Timeout time.Duration
	// NoTimeout 忽略工具级超时，仅受本轮 ctx 约束。
	NoTimeout bool
	Call      func(ctx context.Context, input json.RawMessage) ToolResult
}

func (t Tool) Spec() ToolSpec {
	return ToolSpec{Name: t.Name, Description: t.Description, Schema: t.Schema}
}

// Limits 定义工具执行超时兜底。
type Limits struct {
	DefaultToolTimeout time.Duration
	MaxToolTimeout     time.Duration
}

// EndReason 是一轮的结束原因。
type EndReason string

const (
	EndNatural  EndReason = "natural"
	EndMaxTurns EndReason = "max_turns"
	EndTimeout  EndReason = "timeout"
	EndStop     EndReason = "stop"
	EndHookStop EndReason = "hook_stop"
	EndAPIError EndReason = "api_error"
	// EndShutdown 表示进程关闭取消本轮，不写入中断记录。
	EndShutdown EndReason = "shutdown"
	// EndSuspended 表示本轮挂起于工具等待点，现场交由调用方持久化。
	EndSuspended EndReason = "suspended"
)

// Natural 报告是否自然结束；仅自然结束时 Stop hook 可阻止退出。
func (r EndReason) Natural() bool { return r == EndNatural }

// ctx cancel cause：区分主动停止与进程关闭（超时对应 context.DeadlineExceeded）。
var (
	ErrStop = errors.New("stopped")
	// ErrShutdown 取消在途轮次且不写入中断记录。
	ErrShutdown = errors.New("shutdown")
	// ErrMaxOutputTokens 在连续输出截断超过 maxOutputRecoveries 次时作为 api_error 原因返回。
	ErrMaxOutputTokens = errors.New("the model's replies kept hitting the output token limit (max_tokens)")
)

// Decision 为 PreToolUse 放行或拒绝决定。
type Decision string

const (
	DecisionAllow Decision = "allow"
	DecisionDeny  Decision = "deny"
)

// BatchCall 记录批内单项工具调用的进度。每项在执行前触发 PreToolUse；Result 为 nil 且 Waiting 非空表示挂起等待 Resume。
type BatchCall struct {
	Call     ToolCall    `json:"call"`
	Decision Decision    `json:"decision"`
	Reason   string      `json:"reason,omitempty"`
	Result   *ToolResult `json:"result,omitempty"`
	Waiting  *Wait       `json:"waiting,omitempty"`
	// Arrived 为外部等待到达且尚未过 PostToolUse 的结果；Resume 时走与同步结果相同的 settle 流程（崩溃恢复时至少执行一次）。
	Arrived *ToolResult `json:"arrived,omitempty"`
	// StartedAt 与 Ms 记录实际执行起点与耗时（未执行项为零值；挂起项随批次持久化后接续计时）。
	StartedAt time.Time `json:"started_at,omitzero"`
	Ms        int64     `json:"ms,omitempty"`
	// Feedback 为 PreToolUse 追加的上下文，拼在结果后且排在 PostToolUse 反馈之前。
	Feedback string `json:"feedback,omitempty"`
}

// CallOutcome 是一次工具调用的结局（写入调用记录）。
type CallOutcome string

const (
	CallOK          CallOutcome = "ok"
	CallError       CallOutcome = "error"       // 工具报错或入参非法（未执行）
	CallDenied      CallOutcome = "denied"      // PreToolUse 拒绝（未执行）
	CallTimeout     CallOutcome = "timeout"     // 超过工具超时
	CallInterrupted CallOutcome = "interrupted" // 本轮被取消，超时或停止
	CallUnknown     CallOutcome = "unknown"     // 工具不存在
)

// CallRecord 是传递给 Spec.OnToolCalls 的单次调用记录。
type CallRecord struct {
	Call    ToolCall
	Outcome CallOutcome
	// Ms 仅在 Executed 为 true 时有效。
	Ms       int64
	Executed bool
	Result   ToolResult
}

// Outcome 返回已确定的结果（优先 Result，其次未过 hook 的 Arrived），未解决返回 nil。
func (b BatchCall) Outcome() *ToolResult {
	if b.Result != nil {
		return b.Result
	}
	return b.Arrived
}

// Unresolved 报告该项是否尚未取得结果。
func (b BatchCall) Unresolved() bool { return b.Outcome() == nil }

// Resume 从批内中断处续跑：跳过已有 Result 项，对 Arrived 项补做 PostToolUse，保持 Waiting 项挂起。
type Resume struct {
	Batch []BatchCall
}

// ToolHookDecision 为 PreToolUse 合并结果。
type ToolHookDecision struct {
	Decision     Decision
	Reason       string
	UpdatedInput json.RawMessage
	// Context 追加至本次调用结果之后。
	Context string
	// Stop 非空时跳过本次调用，并在整批结束后以 hook_stop 终止本轮。
	Stop string
}

// ToolHookOutcome 为 PostToolUse / PostToolUseFailure 合并结果。
type ToolHookOutcome struct {
	UpdatedOutput *string
	Feedback      string
	Origin        *Origin
	// Stop 非空时在整批结束后以 hook_stop 终止本轮。
	Stop string
}

// BatchHookOutcome 为 PostToolBatch 合并结果。
type BatchHookOutcome struct {
	Stop    string
	Context []string
}

// Hooks 是 loop 的 hook 端口；匹配，超时，链式执行与失败放行由实现方负责。
type Hooks interface {
	PreToolUse(ctx context.Context, call ToolCall) ToolHookDecision
	PostToolUse(ctx context.Context, call ToolCall, res ToolResult) ToolHookOutcome
	PostToolBatch(ctx context.Context, batch []BatchCall) BatchHookOutcome
	// PreCompact 返回非空字符串时阻止压缩。
	PreCompact(ctx context.Context) string
	PostCompact(ctx context.Context, summary string)
}

// End 描述一轮的结束，传给 Spec.OnEnd。
type End struct {
	Reason EndReason
	Err    error
	// Final 为 true 时忽略 OnEnd 返回值并强制结束本轮（由 ToolResult.EndRound 触发）。
	Final bool
}

// Spec 是一轮执行的完整输入；未标注可选的接口与回调均须提供。
type Spec struct {
	Provider Provider
	Profile  Profile
	Thinking string
	Effort   string

	System []string
	// History 为已持久化历史（含调用方落库的本轮初始输入）。
	History  []Message
	Resume   *Resume
	Tools    []Tool
	MaxTurns int // -1 表示不限轮次
	// Turns 为本轮已消耗轮次（挂起续跑时传入接续计数，新轮次为 0）。
	Turns int
	// MaxToolOutput 为单个工具结果传给模型的字符上限。
	MaxToolOutput int
	Limits        Limits

	Hooks Hooks
	// StopRequested 在步骤间轮询；返回 true 时以 EndStop 结束本轮。
	StopRequested func() bool
	// OnEnd 在非挂起结束路径上调用一次；仅 EndNatural 时返回非空片段会作为合成消息追加并继续循环。
	OnEnd func(ctx context.Context, end End) []Part

	// LoadMedia 读取媒体快照内容（单份上限由调用方控制）；为 nil 时全部改发说明。
	LoadMedia  func(m Media) ([]byte, error)
	MediaNotes MediaNotes

	// TakeInputs 在每次模型调用前与自然结束前拉取新输入，从 seq 起连续落库；结束前拉到输入则继续本轮。可为 nil。
	TakeInputs func(seq int) []Message

	StartSeq int // OnMessage 起始序号
	// OnMessage 持久化新消息；返回错误即终止本轮。
	OnMessage func(seq int, m Message) error
	// OnCompact 持久化压缩摘要（调用方在同一事务内记录压缩事件）。
	OnCompact func(seq int, m Message) error
	// AfterCompact 在压缩后调用，返回非空片段时作为合成消息追加在摘要之后。
	AfterCompact func() []Part
	// OnUsage 在每次模型调用后回调，kind 为 turn | compaction。
	OnUsage func(kind string, u Usage)
	// OnToolCalls 在整批工具结果落库后回调（进程关闭时仅含已完成项）；可为 nil。
	OnToolCalls     func(calls []CallRecord)
	OnTextDelta     func(text string)
	OnThinkingDelta func(text string)
	// OnToolInputDelta 接收工具参数流式 JSON 增量；可为 nil。
	OnToolInputDelta func(name, text string)
	// OnRetry 在适配器退避重试前回调；可为 nil。
	OnRetry func(r Retry)
	// Fallback 在每次模型调用前（cause 为 nil）与调用失败且未流出内容后（cause 为该错误）询问是否改由其他模型接替 Profile；
	// tokens 为当前上下文 token 估算；why 为 from 被接替的原因（FailureCauses 之一，调用前接替时取冷却原因）。
	// 返回 false 时沿用原模型（调用前）或以该错误结束（失败后）。可为 nil。
	Fallback func(ctx context.Context, from Profile, cause error, tokens int) (to Profile, why string, ok bool)
	// Replaced 为开轮前已接替的模型（会话记下的模型已不存在），与轮内接替一样记入接替后的首条助手消息；可为 nil。
	Replaced *Replaced
	// OnSwitch 在接替模型首次调用成功后回调一次（此后本轮沿用该模型）；可为 nil。
	OnSwitch func(to Profile)
}

// Result 是一轮的终态。
type Result struct {
	End EndReason
	Err error
	// Batch 仅在 End == EndSuspended 时非空。
	Batch []BatchCall
}
