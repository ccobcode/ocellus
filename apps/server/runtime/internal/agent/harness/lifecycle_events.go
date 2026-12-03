package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 生命周期事件写入 agent_events (来源 harness), 与状态变更同事务提交以保证至少投递一次; 仅写入已订阅种类 (见 SubscribeLifecycle).

// ToolCompleted 为工具结果落库时同事务写入的生命周期事件 (payload 见 ToolCompletion).
const ToolCompleted = "tool.completed"

// LifecycleEvents 为全部可订阅生命周期事件种类 (其余 hook 事件仅作同步回调).
var LifecycleEvents = []string{
	string(hook.SessionStart), string(hook.SubagentStart), string(hook.SubagentStop), string(hook.Stop), string(hook.StopFailure),
	string(hook.PreCompact), string(hook.PostCompact), ToolCompleted,
}

func IsLifecycleEvent(kind string) bool { return slices.Contains(LifecycleEvents, kind) }

// ToolCompletion 为 ToolCompleted 事件 payload; 工具输出存于历史消息, 订阅方按 tool_use_id 查询.
type ToolCompletion struct {
	SessionID       int64  `json:"session_id"`
	ParentSessionID int64  `json:"parent_session_id,omitempty"`
	RootSessionID   int64  `json:"root_session_id"`
	AgentType       string `json:"agent_type,omitempty"`
	WorkspaceID     int64  `json:"workspace_id,omitempty"`
	ToolName        string `json:"tool_name"`
	ToolUseID       string `json:"tool_use_id"`
	Success         bool   `json:"success"`
}

// Subscription 声明生命周期事件订阅; Tools 仅用于 ToolCompleted 过滤工具名 (为空表示全部工具).
type Subscription struct {
	Kind  string
	Tools []string
}

type subscribed struct {
	kinds    map[string]bool
	allTools bool
	tools    map[string]bool
}

type subscriptions struct{ cur atomic.Pointer[subscribed] }

// SubscribeLifecycle 原子替换生命周期事件订阅清单; 包含未知种类时报错且保持原订阅不变.
func (h *Harness) SubscribeLifecycle(subs []Subscription) error {
	next := &subscribed{kinds: map[string]bool{}, tools: map[string]bool{}}
	for _, s := range subs {
		if !IsLifecycleEvent(s.Kind) {
			return fmt.Errorf("%q is not a lifecycle event (subscribable: %v)", s.Kind, LifecycleEvents)
		}
		next.kinds[s.Kind] = true
		if s.Kind == ToolCompleted {
			next.allTools = next.allTools || len(s.Tools) == 0
			for _, t := range s.Tools {
				next.tools[t] = true
			}
		}
	}
	h.subs.cur.Store(next)
	return nil
}

func (h *Harness) wants(kind, tool string) bool {
	cur := h.subs.cur.Load()
	if cur == nil || !cur.kinds[kind] {
		return false
	}
	return kind != ToolCompleted || cur.allTools || cur.tools[tool]
}

// appendLifecycle 在事务内写入已订阅的 hook 生命周期事件 (归属 in.SessionID, 子会话事件归属父会话).
func (h *Harness) appendLifecycle(ctx context.Context, st *store.Store, in hook.Input) error {
	if !h.wants(string(in.HookEventName), "") {
		return nil
	}
	raw, _ := json.Marshal(in)
	return st.AppendEvent(ctx, &session.Event{Source: session.SourceHarness, Kind: string(in.HookEventName), SessionID: in.SessionID, Payload: raw})
}

// appendToolCompletions 在消息落库事务内为已订阅的工具结果写入 ToolCompleted 事件.
func (h *Harness) appendToolCompletions(st *store.Tx, sessionID int64, seq int, m loop.Message) error {
	if !h.anyToolCompletion() {
		return nil
	}
	var ss *session.Session
	for _, part := range m.Parts {
		if part.Type != "tool_result" {
			continue
		}
		name, err := st.ToolCallName(background(), sessionID, seq, part.ToolUseID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !h.wants(ToolCompleted, name) {
			continue
		}
		if ss == nil {
			if ss, err = st.Session(background(), sessionID); err != nil {
				return err
			}
		}
		c := ToolCompletion{SessionID: ss.ID, RootSessionID: ss.RootSessionID, AgentType: ss.Role, WorkspaceID: ss.WorkspaceID,
			ToolName: name, ToolUseID: part.ToolUseID, Success: !part.IsError}
		if ss.ParentSessionID != nil {
			c.ParentSessionID = *ss.ParentSessionID
		}
		raw, _ := json.Marshal(c)
		if err := st.AppendEvent(background(), &session.Event{Source: session.SourceHarness, Kind: ToolCompleted, SessionID: sessionID, Payload: raw}); err != nil {
			return err
		}
	}
	return nil
}

func (h *Harness) anyToolCompletion() bool {
	cur := h.subs.cur.Load()
	return cur != nil && cur.kinds[ToolCompleted]
}
