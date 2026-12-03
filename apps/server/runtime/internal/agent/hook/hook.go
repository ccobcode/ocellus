// Package hook 定义沿用 Claude Code 语义的 hook 契约与多处理器结果合并规则.
// 同一事件上匹配的 Go 处理器以同一份原始输入并行调用, 输出按注册顺序合并.
package hook

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Event string

const (
	SessionStart       Event = "SessionStart"
	UserPromptSubmit   Event = "UserPromptSubmit"
	PreToolUse         Event = "PreToolUse"
	PostToolUse        Event = "PostToolUse"
	PostToolUseFailure Event = "PostToolUseFailure"
	PostToolBatch      Event = "PostToolBatch"
	SubagentStart      Event = "SubagentStart"
	SubagentStop       Event = "SubagentStop"
	Stop               Event = "Stop"
	StopFailure        Event = "StopFailure"
	PreCompact         Event = "PreCompact"
	PostCompact        Event = "PostCompact"
)

// Events 列出支持挂接 hook 处理器的全部事件类型.
var Events = []Event{
	SessionStart, UserPromptSubmit, PreToolUse, PostToolUse, PostToolUseFailure, PostToolBatch,
	SubagentStart, SubagentStop, Stop, StopFailure,
	PreCompact, PostCompact,
}

func (e Event) Valid() bool { return slices.Contains(Events, e) }

// BackgroundTask 表示 Stop / SubagentStop 时尚未结束的直接子会话 ("subagent") 或后台 shell ("shell").
type BackgroundTask struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Description string `json:"description"`
	Command     string `json:"command,omitempty"`
	AgentType   string `json:"agent_type,omitempty"`
}

// Input 为 hook 载荷, 仅填充与 HookEventName 相关的字段.
// SubagentStart / SubagentStop 在父会话触发 (SessionID 为父会话, AgentID 与 AgentType 为子会话); 其余事件均为所在会话自身.
type Input struct {
	SessionID     int64  `json:"session_id"`
	Cwd           string `json:"cwd,omitempty"`
	HookEventName Event  `json:"hook_event_name"`
	AgentID       int64  `json:"agent_id,omitempty"`
	AgentType     string `json:"agent_type,omitempty"`

	// UserPromptSubmit
	Prompt string `json:"prompt,omitempty"`

	// Pre/PostToolUse, PostToolUseFailure
	ToolName     string          `json:"tool_name,omitempty"`
	ToolInput    json.RawMessage `json:"tool_input,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	ToolResponse string          `json:"tool_response,omitempty"`
	// Error 在 PostToolUseFailure 中为失败文本, 在 StopFailure 中为错误类型常量.
	Error        string      `json:"error,omitempty"`
	ErrorDetails string      `json:"error_details,omitempty"`
	ToolCalls    []BatchCall `json:"tool_calls,omitempty"`

	// BackgroundTasks 仅包含直接子会话与后台 shell, 为空不代表整个子树均已停止.
	BackgroundTasks []BackgroundTask `json:"background_tasks,omitempty"`
	// StopHookActive 标记本次 Stop / SubagentStop 是否紧接在前次被阻止之后触发.
	StopHookActive *bool `json:"stop_hook_active,omitempty"`

	// SessionStart 取值 "startup"; PreCompact / PostCompact 取值 "auto" 或 "manual".
	Source             string `json:"source,omitempty"`
	Trigger            string `json:"trigger,omitempty"`
	CustomInstructions string `json:"custom_instructions,omitempty"`
	CompactSummary     string `json:"compact_summary,omitempty"`
}

// StopFailure 错误类型常量.
const (
	ErrorAuthentication  = "authentication_failed"
	ErrorBilling         = "billing_error"
	ErrorRateLimit       = "rate_limit"
	ErrorInvalidRequest  = "invalid_request"
	ErrorServer          = "server_error"
	ErrorMaxOutputTokens = "max_output_tokens"
	ErrorUnknown         = "unknown"
)

type BatchCall struct {
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input,omitempty"`
	ToolUseID    string          `json:"tool_use_id"`
	ToolResponse string          `json:"tool_response"`
}

type Permission string

const Deny Permission = "deny"

// Output 为 hook 决策输出, 与 Claude Code JSON 输出结构一致.
type Output struct {
	// Continue 为 false 时以 hook_stop 终止当前轮 (仅限轮内工具事件).
	Continue   *bool  `json:"continue,omitempty"`
	StopReason string `json:"stopReason,omitempty"`
	// Decision 为 "block" 时阻止对应动作 (仅限 UserPromptSubmit, Stop, SubagentStop, PreCompact).
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`

	Specific *Specific `json:"hookSpecificOutput,omitempty"`
}

type Specific struct {
	HookEventName            Event           `json:"hookEventName,omitempty"`
	PermissionDecision       Permission      `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string          `json:"permissionDecisionReason,omitempty"`
	UpdatedInput             json.RawMessage `json:"updatedInput,omitempty"`
	UpdatedToolOutput        *string         `json:"updatedToolOutput,omitempty"`
	// AdditionalContext 追加给模型的上下文; 在 Stop / SubagentStop 上会带着反馈继续本轮.
	AdditionalContext string `json:"additionalContext,omitempty"`
}

type allowed struct{ block, stop, deny, rewrite, replace, context bool }

func (e Event) allowed() allowed {
	switch e {
	case SessionStart, SubagentStart:
		return allowed{context: true}
	case UserPromptSubmit:
		return allowed{block: true, context: true}
	case PreToolUse:
		return allowed{deny: true, rewrite: true, context: true, stop: true}
	case PostToolUse:
		return allowed{replace: true, context: true, stop: true}
	case PostToolUseFailure, PostToolBatch:
		return allowed{context: true, stop: true}
	case SubagentStop, Stop:
		return allowed{block: true, context: true}
	case PreCompact:
		return allowed{block: true}
	}
	return allowed{} // StopFailure, PostCompact 仅通知
}

// Sanitize 过滤掉当前事件不允许的决策字段, 并在 dropped 中列出被丢弃项.
func (e Event) Sanitize(out Output) (clean Output, dropped []string) {
	a := e.allowed()
	switch {
	case out.Blocked() && a.block:
		clean.Decision, clean.Reason = "block", out.Reason
	case out.Blocked():
		dropped = append(dropped, "block")
	}
	switch {
	case out.Stopped() && a.stop:
		clean.Continue, clean.StopReason = out.Continue, out.StopReason
	case out.Stopped():
		dropped = append(dropped, "continue:false")
	}
	sp := out.Specific
	if sp == nil {
		return clean, dropped
	}
	cs := Specific{HookEventName: e}
	switch {
	case sp.PermissionDecision == Deny && a.deny:
		cs.PermissionDecision, cs.PermissionDecisionReason = Deny, sp.PermissionDecisionReason
	case sp.PermissionDecision == Deny:
		dropped = append(dropped, "permissionDecision:deny")
	}
	switch {
	case len(sp.UpdatedInput) > 0 && a.rewrite:
		cs.UpdatedInput = sp.UpdatedInput
	case len(sp.UpdatedInput) > 0:
		dropped = append(dropped, "updatedInput")
	}
	switch {
	case sp.UpdatedToolOutput != nil && a.replace:
		cs.UpdatedToolOutput = sp.UpdatedToolOutput
	case sp.UpdatedToolOutput != nil:
		dropped = append(dropped, "updatedToolOutput")
	}
	switch {
	case sp.AdditionalContext != "" && a.context:
		cs.AdditionalContext = sp.AdditionalContext
	case sp.AdditionalContext != "":
		dropped = append(dropped, "additionalContext")
	}
	if cs.PermissionDecision != "" || len(cs.UpdatedInput) > 0 || cs.UpdatedToolOutput != nil || cs.AdditionalContext != "" {
		clean.Specific = &cs
	}
	return clean, dropped
}

func (o Output) Blocked() bool { return o.Decision == "block" }

func (o Output) Stopped() bool { return o.Continue != nil && !*o.Continue }

// Merge 按注册顺序合并已过滤的处理器输出: 任一阻止/拒绝/停止即生效, 理由与 additionalContext 顺序拼接, updatedInput 与 updatedToolOutput 后写覆盖.
func Merge(e Event, outs []Output) Output {
	var acc Output
	var sp Specific
	join := func(a, b string) string {
		switch {
		case b == "":
			return a
		case a == "":
			return b
		}
		return a + "\n" + b
	}
	for _, out := range outs {
		if out.Blocked() {
			acc.Decision, acc.Reason = "block", join(acc.Reason, out.Reason)
		}
		if out.Stopped() {
			acc.Continue, acc.StopReason = out.Continue, join(acc.StopReason, out.StopReason)
		}
		o := out.Specific
		if o == nil {
			continue
		}
		if o.PermissionDecision == Deny {
			sp.PermissionDecision, sp.PermissionDecisionReason = Deny, join(sp.PermissionDecisionReason, o.PermissionDecisionReason)
		}
		if len(o.UpdatedInput) > 0 {
			sp.UpdatedInput = o.UpdatedInput
		}
		if o.UpdatedToolOutput != nil {
			sp.UpdatedToolOutput = o.UpdatedToolOutput
		}
		sp.AdditionalContext = join(sp.AdditionalContext, o.AdditionalContext)
	}
	if sp.PermissionDecision != "" || len(sp.UpdatedInput) > 0 || sp.UpdatedToolOutput != nil || sp.AdditionalContext != "" {
		sp.HookEventName = e
		acc.Specific = &sp
	}
	return acc
}

// Handler 执行单个 hook; 错误, panic 与超时均按放行处理.
type Handler func(ctx context.Context, in Input) (Output, error)

type Hook struct {
	Name  string
	Event Event
	// Matcher 为空或 "*" 匹配全部; 仅含字母/数字/_/| 时按精确名列表匹配, 其余作为非锚定正则编译.
	Matcher string
	// Timeout 为 0 使用 harness 默认值, 受全局上限约束; 超时按放行处理.
	Timeout time.Duration
	// Applies 可选过滤目标会话, 为 nil 时匹配全部会话.
	Applies func(ctx context.Context, in Input) bool
	Handle  Handler

	re    *regexp.Regexp
	names []string
}

var plainMatcher = regexp.MustCompile(`^[A-Za-z0-9_|]+$`)

func (h *Hook) Compile() error {
	h.re, h.names = nil, nil
	switch {
	case h.Matcher == "" || h.Matcher == "*":
		return nil
	case plainMatcher.MatchString(h.Matcher):
		h.names = strings.Split(h.Matcher, "|")
		return nil
	}
	re, err := regexp.Compile(h.Matcher)
	if err != nil {
		return err
	}
	h.re = re
	return nil
}

// MatchTarget 返回各事件对应的匹配目标字段 (工具名, 子会话 Role, source, trigger 或错误类型).
func MatchTarget(in Input) string {
	switch in.HookEventName {
	case PreToolUse, PostToolUse, PostToolUseFailure:
		return in.ToolName
	case SubagentStart, SubagentStop:
		return in.AgentType
	case SessionStart:
		return in.Source
	case PreCompact, PostCompact:
		return in.Trigger
	case StopFailure:
		return in.Error
	}
	return ""
}

func (e Event) UsesMatcher() bool {
	switch e {
	case UserPromptSubmit, PostToolBatch, Stop:
		return false
	}
	return true
}

// Matches 报告 hook 是否匹配输入; 不支持匹配器的事件忽略 Matcher.
func (h *Hook) Matches(in Input) bool {
	if h.Event != in.HookEventName {
		return false
	}
	if (h.re == nil && h.names == nil) || !h.Event.UsesMatcher() {
		return true
	}
	if h.names != nil {
		return slices.Contains(h.names, MatchTarget(in))
	}
	return h.re.MatchString(MatchTarget(in))
}
