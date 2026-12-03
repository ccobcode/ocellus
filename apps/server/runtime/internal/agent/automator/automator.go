// Package automator 实现跨会话事件驱动编排层: 由插件清单声明, 为工作空间物化常驻团队 (agent_teams), 按团队路由事件并执行动作.
package automator

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

var (
	pluginPartRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	namePartRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// ValidateID 校验 Automator 完整 id (<plugin>:<id>).
func ValidateID(id string) error {
	plugin, short, ok := strings.Cut(id, ":")
	if !ok || !pluginPartRE.MatchString(plugin) || !namePartRE.MatchString(short) {
		return fmt.Errorf("invalid Automator id %q: write <plugin>:<id>, the plugin in lowercase letters, digits and hyphens (starting with a letter), "+
			"the id in lowercase letters, digits, underscores and hyphens (they go into schedule keys, so separators such as / | : cannot appear in them)", id)
	}
	return nil
}

func ValidateRuleName(name string) error {
	if !namePartRE.MatchString(name) {
		return fmt.Errorf("invalid rule name %q: use lowercase letters, digits, underscores and hyphens, starting with a letter or digit (separators such as / | : cannot appear in it)", name)
	}
	return nil
}

// PluginOf 提取 Automator 完整 id 中的插件名.
func PluginOf(automatorID string) string {
	plugin, _, _ := strings.Cut(automatorID, ":")
	return plugin
}

// Automator 声明一组规则, hook 与可选团队端口.
type Automator struct {
	ID          string
	Name        string
	Description string
	// Roles 声明允许在团队设置中预设模型与推理参数的 Role 完整名.
	Roles []string
	// Team 非空时启用团队模板协议 (team.templates / team.skills / team.template.*).
	Team  *TeamPort
	Rules []Rule
	Hooks []hook.Hook
}

type triggerKind int

const (
	triggerHook triggerKind = iota + 1
	triggerDomain
	triggerTimer
	triggerWake
	triggerActionFailed
)

// Trigger 表示规则的事件订阅.
type Trigger struct {
	kind   triggerKind
	hook   string
	tools  []string
	domain string
	every  time.Duration
}

func OnHook(kind string, tools ...string) Trigger {
	return Trigger{kind: triggerHook, hook: kind, tools: tools}
}
func OnDomain(kind string) Trigger  { return Trigger{kind: triggerDomain, domain: kind} }
func Every(d time.Duration) Trigger { return Trigger{kind: triggerTimer, every: d} }
func OnWake() Trigger               { return Trigger{kind: triggerWake} }
func OnActionFailed() Trigger       { return Trigger{kind: triggerActionFailed} }

func (t Trigger) Validate() error {
	switch t.kind {
	case triggerHook:
		if !harness.IsLifecycleEvent(t.hook) {
			return fmt.Errorf("a rule cannot subscribe to hook event %q (only facts that happened can be: %v; intervene with Automator.Hooks)", t.hook, harness.LifecycleEvents)
		}
		if len(t.tools) > 0 && t.hook != harness.ToolCompleted {
			return fmt.Errorf("only a %s subscription can name tools, %s cannot", harness.ToolCompleted, t.hook)
		}
		if slices.Contains(t.tools, "") {
			return fmt.Errorf("the %s subscription names an empty tool", t.hook)
		}
	case triggerDomain:
		if t.domain == "" {
			return fmt.Errorf("the domain event subscription has no event name")
		}
	case triggerTimer:
		if t.every < time.Second {
			return fmt.Errorf("the schedule interval cannot be under 1 second")
		}
	case triggerWake, triggerActionFailed:
	default:
		return fmt.Errorf("the rule declares no subscription")
	}
	return nil
}

// Event.Source 取值.
const (
	SourceHarness   = session.SourceHarness
	SourceDomain    = session.SourceDomain
	SourceTimer     = session.SourceTimer
	SourceWake      = "wake"
	SourceAutomator = "automator"
)

// 团队唤醒, 会话交互与引擎事件种类.
const (
	KindWake               = "wake"
	KindActionFailed       = "action.failed"
	KindSessionInterrupted = "session.interrupted"
	KindSessionInput       = "session.input"
)

// SessionInterrupted 在控制台手动中断团队顶层会话时写入 (同事务, 早于 Stop 事件).
type SessionInterrupted struct {
	WorkspaceID int64  `json:"workspace_id"`
	TeamID      int64  `json:"team_id"`
	SessionID   int64  `json:"session_id"`
	Label       string `json:"label"`
}

func (SessionInterrupted) EventKind() string { return KindSessionInterrupted }

// SessionInput 在控制台向团队顶层会话发送输入或重试时同事务写入.
type SessionInput struct {
	WorkspaceID int64  `json:"workspace_id"`
	TeamID      int64  `json:"team_id"`
	SessionID   int64  `json:"session_id"`
	Label       string `json:"label"`
}

func (SessionInput) EventKind() string { return KindSessionInput }

// ActionFailure 为 action.failed 事件载荷.
type ActionFailure struct {
	TeamID      int64  `json:"team_id,omitempty"`
	AutomatorID string `json:"automator_id"`
	WorkspaceID int64  `json:"workspace_id"`
	EventID     int64  `json:"event_id"`
	Rule        string `json:"rule"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Key         string `json:"key"`
	SessionID   int64  `json:"session_id,omitempty"`
	Error       string `json:"error"`
}

type Event struct {
	ID        int64
	Source    string
	Kind      string
	SessionID int64
	Payload   json.RawMessage
	At        time.Time
}

func (e Event) Decode(v any) error {
	if len(e.Payload) == 0 {
		return nil
	}
	return json.Unmarshal(e.Payload, v)
}

type Info struct {
	SessionID int64  `json:"session_id"`
	AgentID   int64  `json:"agent_id"`
	AgentType string `json:"agent_type"`
}

func (e Event) Tool() string {
	var p struct {
		ToolName string `json:"tool_name"`
	}
	_ = e.Decode(&p)
	return p.ToolName
}

func (e Event) Info() Info {
	var i Info
	_ = e.Decode(&i)
	return i
}

// Rule 定义单条流转规则 (订阅, 条件与动作).
type Rule struct {
	Name string
	On   Trigger
	When func(Event) bool
	Do   func(ctx context.Context, s *Scope, ev Event) ([]Action, error)
}

// Action.Type 取值.
const (
	ActionStartSession  = "start_session"
	ActionSend          = "send"
	ActionStopSession   = "stop_session"
	ActionSetRetry      = "set_retry"
	ActionSetSession    = "set_session"
	ActionNotifySession = "notify_session"
)

// Action 为规则返回的单个动作, 由引擎顺序执行.
type Action struct {
	Type      string  `json:"type"`
	Label     string  `json:"label"`
	Role      string  `json:"role,omitempty"`
	Title     string  `json:"title,omitempty"`
	Input     string  `json:"input,omitempty"`
	Text      string  `json:"text,omitempty"`
	Key       string  `json:"key,omitempty"`       // send 与 notify_session 去重键
	Pinned    *bool   `json:"pinned,omitempty"`    // start_session 与 set_session 置顶标记
	Attention *string `json:"attention,omitempty"` // set_session 左栏标注: "", "paused", "failed"

	// set_retry 参数.
	Attempt int        `json:"attempt,omitempty"`
	Max     int        `json:"max,omitempty"`
	NextAt  *time.Time `json:"next_at,omitempty"`

	SessionID int64 `json:"session_id,omitempty"` // notify_session 目标会话 id

	bad error
}

func (a *Action) UnmarshalJSON(raw []byte) error {
	type plain Action
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		var head struct{ Type, Label, Key string }
		_ = json.Unmarshal(raw, &head)
		*a = Action{Type: head.Type, Label: head.Label, Key: head.Key, bad: err}
		return nil
	}
	*a = Action(p)
	return nil
}

func (a Action) subject() string {
	switch {
	case a.Label != "":
		return a.Label
	case a.SessionID > 0:
		return fmt.Sprintf("session#%d", a.SessionID)
	case a.Key != "":
		return a.Key
	}
	return ""
}
