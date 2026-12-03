package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/agent/deadline"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// hookRegistry 按注册顺序保存 hook (决定合并顺序), 受 mu 保护.
type hookRegistry struct {
	mu    sync.RWMutex
	hooks []*hook.Hook
}

func compileHook(hk hook.Hook) (*hook.Hook, error) {
	if !hk.Event.Valid() {
		return nil, fmt.Errorf("unknown hook event %q", hk.Event)
	}
	if hk.Handle == nil {
		return nil, fmt.Errorf("hook %s has no handler", hk.Name)
	}
	if err := hk.Compile(); err != nil {
		return nil, fmt.Errorf("hook %s has an invalid matcher: %w", hk.Name, err)
	}
	return &hk, nil
}

// RegisterHook 注册 hook; 作用范围由 Applies 自行判定.
func (h *Harness) RegisterHook(hk hook.Hook) error {
	compiled, err := compileHook(hk)
	if err != nil {
		return err
	}
	h.hooks.mu.Lock()
	defer h.hooks.mu.Unlock()
	h.hooks.hooks = append(h.hooks.hooks, compiled)
	return nil
}

// PrepareHooks 预校验整份 hook 清单并返回原子替换闭包; 校验失败保持原清单不变.
func (h *Harness) PrepareHooks(hooks []hook.Hook) (func(), error) {
	compiled := make([]*hook.Hook, 0, len(hooks))
	for _, hk := range hooks {
		item, err := compileHook(hk)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, item)
	}
	return func() { h.hooks.replace(compiled) }, nil
}

func (r *hookRegistry) replace(hooks []*hook.Hook) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hooks = hooks
}

// ReplaceTools 原子替换工具注册表内容, 失败时保持原注册表不变.
func (h *Harness) ReplaceTools(defs []tool.Def) error {
	return h.tools.Replace(defs)
}

func (r *hookRegistry) matching(in hook.Input) []*hook.Hook {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []*hook.Hook
	for _, hk := range r.hooks {
		if hk.Matches(in) {
			out = append(out, hk)
		}
	}
	return out
}

// fire 并行调用匹配的 hook (共享同一输入, 各自受超时约束), 按事件过滤非法决策后按注册顺序合并 (hook.Merge).
// 任意 hook 失败, panic 或超时均按放行处理, 超时后的迟到返回丢弃并告警.
func (h *Harness) fire(ctx context.Context, in hook.Input) hook.Output {
	hooks := h.hooks.matching(in)
	if len(hooks) == 0 {
		return hook.Output{}
	}
	outs := make([]hook.Output, len(hooks))
	var wg sync.WaitGroup
	for i, hk := range hooks {
		wg.Go(func() {
			out, ok := h.call(ctx, hk, in)
			if !ok {
				return
			}
			clean, dropped := in.HookEventName.Sanitize(out)
			if len(dropped) > 0 {
				slog.Warn("hook returned decisions the event does not support, ignored", "hook", hk.Name, "event", in.HookEventName, "dropped", dropped)
			}
			outs[i] = clean
		})
	}
	wg.Wait()
	return hook.Merge(in.HookEventName, outs)
}

// applies 安全调用 hk.Applies, panic 视为不生效以防止跨会话越权.
func (h *Harness) applies(ctx context.Context, hk *hook.Hook, in hook.Input) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Warn("hook Applies panicked, treated as not applying", "hook", hk.Name, "panic", r)
			ok = false
		}
	}()
	return hk.Applies(ctx, in)
}

// call 在单次超时窗口内依次执行 Applies 与 Handle (经 deadline.Run); 失败, panic 或超时返回 ok=false.
func (h *Harness) call(ctx context.Context, hk *hook.Hook, in hook.Input) (hook.Output, bool) {
	timeout := hk.Timeout
	if timeout <= 0 {
		timeout = h.cfg().DefaultHookTimeout
	}
	timeout = min(timeout, h.cfg().MaxHookTimeout)
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := deadline.Run(hctx, func() (hook.Output, error) {
		if hk.Applies != nil && !h.applies(hctx, hk, in) {
			return hook.Output{}, nil
		}
		if err := hctx.Err(); err != nil {
			return hook.Output{}, err
		}
		return hk.Handle(hctx, in)
	}, func(hook.Output, error) {
		slog.Warn("hook returned after its deadline; it ignores ctx", "hook", hk.Name)
	})
	switch {
	case errors.Is(err, deadline.ErrExpired):
		slog.Warn("hook timed out, treated as allow; a late return is dropped", "hook", hk.Name, "event", in.HookEventName, "timeout", timeout)
		return hook.Output{}, false
	case err != nil:
		slog.Warn("hook failed, treated as allow", "hook", hk.Name, "event", in.HookEventName, "err", err)
		return hook.Output{}, false
	}
	return out, true
}

func (h *Harness) hookInput(s *session.Session, ev hook.Event) hook.Input {
	return hook.Input{SessionID: s.ID, AgentType: s.Role, HookEventName: ev, Cwd: h.workspaces.Dir(s.WorkspaceID)}
}

// childHookInput 构造父会话上触发的 SubagentStart/SubagentStop 输入 (AgentID 与 AgentType 为子会话).
func (h *Harness) childHookInput(child *session.Session, ev hook.Event) hook.Input {
	return hook.Input{SessionID: *child.ParentSessionID, AgentID: child.ID, AgentType: child.Role, HookEventName: ev, Cwd: h.workspaces.Dir(child.WorkspaceID)}
}

// backgroundTasks 查询活跃直接子会话 (按 untilDone 重试, 响应 ctx 与关闭) 与运行中后台 shell.
// 查询失败时返回错误以跳过本次 hook 触发, 避免传入不完整的空列表.
func (h *Harness) backgroundTasks(ctx context.Context, s *session.Session) ([]hook.BackgroundTask, error) {
	var children []store.ChildInfo
	err := backoff.Do(ctx, untilDone, func(int) error {
		var err error
		if children, err = h.st.LiveChildren(background(), s.ID); err != nil && h.isClosed() {
			return backoff.Permanent(err)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	shells, err := h.st.RunningShells(background(), s.ID)
	if err != nil {
		return nil, err
	}
	return taskList(children, shells), nil
}

func taskList(children []store.ChildInfo, shells []*session.Shell) []hook.BackgroundTask {
	var out []hook.BackgroundTask
	for _, c := range children {
		ref := childTask(c.ID)
		out = append(out, hook.BackgroundTask{ID: ref.String(), Type: ref.Kind(), Status: string(c.Status), Description: clip.Runes(c.Title, 1000), AgentType: c.Role})
	}
	for _, sh := range shells {
		ref := shellTask(sh.ID)
		out = append(out, hook.BackgroundTask{ID: ref.String(), Type: ref.Kind(), Status: sh.Status, Description: clip.Runes(sh.Description, 1000), Command: clip.Runes(sh.Command, 1000)})
	}
	return out
}

// loopHooks 将 hook 端口适配给 loop; 宿主记忆作用域校验与写后整理排在外部 hook 之后执行.
type loopHooks struct {
	h *Harness
	s *session.Session
	// env 为当前轮工具上下文, /compact 场景为 nil.
	env *sessionEnv
	// manual 区分手动 /compact (trigger=manual) 与自动压缩.
	manual       bool
	instructions string
}

func (l loopHooks) trigger() string {
	if l.manual {
		return "manual"
	}
	return "auto"
}

func (l loopHooks) PreToolUse(ctx context.Context, call loop.ToolCall) loop.ToolHookDecision {
	in := l.h.hookInput(l.s, hook.PreToolUse)
	in.ToolName, in.ToolInput, in.ToolUseID = call.Name, call.Input, call.ID
	out := l.h.fire(ctx, in)
	d := loop.ToolHookDecision{Decision: loop.DecisionAllow}
	if out.Stopped() {
		d.Stop = cmp.Or(strings.TrimSpace(out.StopReason), "A PreToolUse hook stopped the round.")
	}
	if s := out.Specific; s != nil {
		d.UpdatedInput, d.Context = s.UpdatedInput, s.AdditionalContext
		if s.PermissionDecision == hook.Deny {
			d.Decision, d.Reason = loop.DecisionDeny, s.PermissionDecisionReason
			return d
		}
	}
	input := call.Input
	if len(d.UpdatedInput) > 0 {
		input = d.UpdatedInput
	}
	if err := l.h.memoryBeforeTool(l.env, call.Name, input); err != nil {
		d.Decision, d.Reason = loop.DecisionDeny, err.Error()
	}
	return d
}

func (l loopHooks) PostToolUse(ctx context.Context, call loop.ToolCall, res loop.ToolResult) loop.ToolHookOutcome {
	ev := hook.PostToolUse
	if res.IsError {
		ev = hook.PostToolUseFailure
	}
	in := l.h.hookInput(l.s, ev)
	in.ToolName, in.ToolInput, in.ToolUseID = call.Name, call.Input, call.ID
	if ev == hook.PostToolUseFailure {
		in.Error = res.Output // 失败调用写入 Error 字段
	} else {
		in.ToolResponse = res.Output
	}
	var reminder string
	var origin *loop.Origin
	if !res.IsError {
		var note string
		if note, origin = l.h.memoryAfterTool(l.env, call.Name, call.Input); note != "" {
			reminder = reminderPart(note).Text
		}
	}
	if call.Name == skillToolName {
		origin = l.h.skillLoaded(ctx, l.s.ID, call, res)
	}
	out := l.h.fire(ctx, in)
	o := loop.ToolHookOutcome{Feedback: reminder, Origin: origin}
	if out.Stopped() {
		o.Stop = cmp.Or(strings.TrimSpace(out.StopReason), "A "+string(ev)+" hook stopped the round.")
	}
	if s := out.Specific; s != nil {
		if ev == hook.PostToolUse { // 替换结果仅 PostToolUse 可用
			o.UpdatedOutput = s.UpdatedToolOutput
		}
		if s.AdditionalContext != "" {
			o.Feedback = strings.TrimSpace(reminder + "\n\n" + s.AdditionalContext)
		}
	}
	return o
}

func (l loopHooks) PostToolBatch(ctx context.Context, batch []loop.BatchCall) loop.BatchHookOutcome {
	in := l.h.hookInput(l.s, hook.PostToolBatch)
	for _, b := range batch {
		c := hook.BatchCall{ToolName: b.Call.Name, ToolInput: b.Call.Input, ToolUseID: b.Call.ID}
		if b.Result != nil {
			c.ToolResponse = b.Result.Output
		}
		in.ToolCalls = append(in.ToolCalls, c)
	}
	out := l.h.fire(ctx, in)
	var o loop.BatchHookOutcome
	if out.Stopped() {
		o.Stop = cmp.Or(strings.TrimSpace(out.StopReason), "A PostToolBatch hook stopped the round.")
	}
	if s := out.Specific; s != nil && s.AdditionalContext != "" {
		o.Context = []string{s.AdditionalContext}
	}
	return o
}

// PreCompact 与 PostCompact 仅执行同步 hook 回调; 对应生命周期事件随摘要在 persistCompaction 同事务落库.
func (l loopHooks) PreCompact(ctx context.Context) string {
	in := l.h.hookInput(l.s, hook.PreCompact)
	in.Trigger, in.CustomInstructions = l.trigger(), l.instructions
	out := l.h.fire(ctx, in)
	if out.Blocked() {
		return cmp.Or(strings.TrimSpace(out.Reason), "A PreCompact hook blocked compaction.")
	}
	return ""
}

func (l loopHooks) PostCompact(ctx context.Context, summary string) {
	in := l.h.hookInput(l.s, hook.PostCompact)
	in.Trigger, in.CompactSummary = l.trigger(), summary
	l.h.fire(ctx, in)
}

// hookContext 将 SessionStart/SubagentStart (ContextStart) 与 UserPromptSubmit (RoundInput) 的附加文本包装为 <system-reminder>.
type hookContext struct{}

const hooksSource = "hooks"

// stopEvents 为可阻止轮结束的 hook 事件名 (记于续跑反馈的 origin.state, 见 unit.onEnd).
var stopEvents = []string{string(hook.Stop), string(hook.SubagentStop)}

func (c hookContext) register(l *lifecycle) {
	l.on(ContextStart, hooksSource, c.attach)
	l.on(RoundInput, hooksSource, c.attach)
}

func (hookContext) attach(_ context.Context, o *Occasion) Contribution {
	if o.HookContext == "" {
		return Contribution{}
	}
	event := hook.UserPromptSubmit
	if o.Moment == ContextStart {
		event = startEvent(o.Session)
	}
	return Contribution{Parts: []loop.Part{reminderPart(string(event) + " hook additional context: " + o.HookContext)}}
}

func startEvent(s *session.Session) hook.Event {
	if s.ParentSessionID != nil {
		return hook.SubagentStart
	}
	return hook.SessionStart
}
