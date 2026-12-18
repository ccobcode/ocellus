package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

const (
	// EndRestart 表示进程重启中断了执行中的轮次.
	EndRestart loop.EndReason = "restart"
	// EndRetired 表示会话因定义失效而被停止并置为只读 (原因见 Session.ReadOnlyReason).
	EndRetired      loop.EndReason = "retired"
	endInputBlocked loop.EndReason = "input_blocked"
)

// selfEnded 报告结束原因是否属于自主结束; 自主结束的轮按自身原因落库, 随后由 stop 流程再收尾.
func selfEnded(r loop.EndReason) bool {
	switch r {
	case loop.EndStop, EndRestart, EndRetired, loop.EndShutdown, loop.EndSuspended:
		return false
	}
	return true
}

// stopHookInput 构造 Stop / SubagentStop / StopFailure 的 hook 输入; background_tasks 由调用方补齐 (见 withBackground, withBackgroundNow).
func (h *Harness) stopHookInput(s *session.Session, reason loop.EndReason, err error) hook.Input {
	if reason == loop.EndAPIError {
		in := h.hookInput(s, hook.StopFailure)
		in.Error = errorType(err)
		if err != nil {
			in.ErrorDetails = store.CleanErrorText(err.Error())
		}
		return in
	}
	in := h.hookInput(s, hook.Stop)
	if s.ParentSessionID != nil {
		in = h.childHookInput(s, hook.SubagentStop)
	}
	in.StopHookActive = new(bool) // 默认 false; 轮次结束前同步触发时由 unit.onEnd 覆写
	return in
}

// errorType 将错误归类为 Claude Code StopFailure 错误类型.
func errorType(err error) string {
	if errors.Is(err, loop.ErrMaxOutputTokens) {
		return hook.ErrorMaxOutputTokens
	}
	var fr *loop.FailedRequest
	if !errors.As(err, &fr) {
		return hook.ErrorUnknown
	}
	switch fr.Cause {
	case "auth":
		return hook.ErrorAuthentication
	case "billing":
		return hook.ErrorBilling
	case "rate_limit":
		return hook.ErrorRateLimit
	case "invalid_request", "context_window":
		return hook.ErrorInvalidRequest
	case "server":
		return hook.ErrorServer
	}
	return hook.ErrorUnknown
}

// withBackgroundNow 在事务外补齐 Stop / SubagentStop 的 background_tasks; 查询失败时返回错误以跳过本次同步触发.
func (h *Harness) withBackgroundNow(ctx context.Context, s *session.Session, in *hook.Input) error {
	if in.HookEventName == hook.StopFailure {
		return nil
	}
	bg, err := h.backgroundTasks(ctx, s)
	if err != nil {
		return err
	}
	in.BackgroundTasks = bg
	return nil
}

type EndResult int

const (
	Ended EndResult = iota
	// AlreadyEnded 表示目标轮已结束 (或 stop 已退出停止态).
	AlreadyEnded
	// StopOwns 表示该轮归 stop 流程收尾 (自主结束除外).
	StopOwns
)

// End 描述一次轮次结束; 写库重试复用同一份 End 而不重新推断.
type End struct {
	// Round 为目标轮序号 (session.CurrentRound).
	Round  int
	Reason loop.EndReason
	// Err 为失败原因; api_error 写入历史, 失败结束原因 (store.FailedEnd) 记入会话错误.
	Err error
	// Pre 在结束前于同事务内执行 (收拾挂起批次, 补齐悬空调用, 消费被阻止输入).
	Pre func(tx *store.Tx) (written, error)
	// In 为轮次结束前已同步触发的 Stop 类 hook 输入; 非空时仅写事件表, 为空时在提交后按 stop_hook_fired 触发.
	In *hook.Input
	// stop 标识由 stop 流程收尾 (见 finishStop).
	stop bool
	// roundErr 在事务外预先解析 (模型解析需读连接池, 禁止在事务内执行).
	roundErr *roundError
	// late 在锁住会话行后检查执行单元是否已被 stop 放弃 (返回 true 时结果为 StopOwns).
	late func() bool
}

// written 记录事务内补齐结果的调用, 提交后写入调用记录.
type written struct {
	calls []loop.CallRecord
}

type roundOutcome struct {
	written
	result     EndResult
	s          *session.Session
	res        loop.Result
	in         hook.Input
	fire       bool
	wakeParent bool
}

// endRound 在事务内完成轮次结束: 锁会话行并校验所有权, 执行 Pre, 写错误消息与轮结束状态, 清理已完成步骤, 记 Stop 类事件并向父会话投递.
func (h *Harness) endRound(tx *store.Tx, id int64, e End) (roundOutcome, error) {
	locked, err := tx.Session(background(), id)
	if err != nil {
		return roundOutcome{}, err
	}
	if e.late != nil && e.late() {
		return roundOutcome{result: StopOwns, s: locked}, nil
	}
	rend := store.RoundEnd{Round: e.Round, Reason: string(e.Reason), AllowStopping: selfEnded(e.Reason)}
	if !e.stop {
		switch err := store.CheckRoundEnd(locked, rend); {
		case errors.Is(err, store.ErrRoundEnded):
			return roundOutcome{result: AlreadyEnded, s: locked}, nil
		case errors.Is(err, store.ErrStopping):
			return roundOutcome{result: StopOwns, s: locked}, nil
		}
	}
	out := roundOutcome{result: Ended, res: loop.Result{End: e.Reason, Err: e.Err}}
	if e.Pre != nil {
		w, err := e.Pre(tx)
		if err != nil {
			return roundOutcome{}, err
		}
		out.written = w
	}
	if e.Reason == loop.EndAPIError && e.Err != nil {
		errMsg, err := h.appendRoundError(tx, id, e.Err)
		if err != nil {
			return roundOutcome{}, err
		}
		h.recordFailedRequest(tx, locked, e.Err, errMsg)
	}
	if e.roundErr != nil {
		if err := tx.SetRoundError(background(), id, e.roundErr.message, e.roundErr.model); err != nil {
			return roundOutcome{}, err
		}
	}
	var claimed bool
	if e.stop {
		out.s, claimed, err = tx.FinishStop(background(), id)
	} else {
		out.s, claimed, err = tx.EndRound(background(), id, rend)
	}
	if err != nil {
		return roundOutcome{}, err // ErrSubtreeActive 时由 stopTree 重新扫描
	}
	// 仅已启动的轮结束时清理全员 completed 的步骤清单 (以结束前阶段为准).
	if locked.InRound() {
		if err := tx.ClearCompletedSteps(background(), id); err != nil {
			return roundOutcome{}, err
		}
	}
	// 压缩中 stop (非轮次) 与 restart (同 Claude Code 退出语义) 跳过 Stop 类事件.
	if !(e.stop && locked.Phase == session.PhaseCompacting) && e.Reason != EndRestart {
		in := h.stopHookInput(locked, e.Reason, e.Err)
		if e.In != nil {
			in = *e.In
		}
		if out.in, err = withBackground(tx, in, out.s); err != nil {
			return roundOutcome{}, err
		}
		if err := h.appendLifecycle(background(), tx.Store, out.in); err != nil {
			return roundOutcome{}, err
		}
		out.fire = claimed && e.In == nil
	}
	if out.s.ParentSessionID != nil {
		if out.wakeParent, err = h.deliverTx(tx, out.s); err != nil {
			return roundOutcome{}, err
		}
	}
	return out, nil
}

// finishRound 按策略 p 重试 endRound 事务并在提交后执行 afterEnd.
// 重试遇 AlreadyEnded 且前一次事务已完成构造 (回包丢失) 时, 按前一次 outcome 执行对外动作.
func (h *Harness) finishRound(ctx context.Context, p backoff.Policy, s *session.Session, e End) (EndResult, error) {
	if store.FailedEnd(string(e.Reason)) {
		e.roundErr = h.roundErrorOf(s, loop.Result{End: e.Reason, Err: e.Err})
	}
	var out roundOutcome
	var last *roundOutcome
	err := backoff.Do(ctx, p, func(attempt int) error {
		var try roundOutcome
		err := h.st.InTx(background(), func(tx *store.Tx) error {
			var err error
			try, err = h.endRound(tx, s.ID, e)
			return err
		})
		if err != nil {
			if try.result == Ended && try.s != nil {
				last = &try
			}
			slog.Warn("write the round end, retrying", "session", s.ID, "attempt", attempt+1, "err", err)
			return err
		}
		out = try
		return nil
	})
	if err != nil {
		slog.Error("write the round end, giving up; reconciled on next start", "session", s.ID, "err", err)
		return 0, err
	}
	if out.result == AlreadyEnded && last != nil {
		out = *last
	}
	h.afterEnd(out)
	return out.result, nil
}

// afterEnd 执行轮次结束提交后的对外动作: 写调用统计, 触发 Stop 类 hook, 取消截止定时器, 自然结束时刷新标题并唤醒排队会话与父会话.
// AlreadyEnded 仅补唤醒父会话; StopOwns 跳过.
func (h *Harness) afterEnd(out roundOutcome) {
	switch out.result {
	case StopOwns:
		return
	case AlreadyEnded:
		if out.s != nil && out.s.ParentSessionID != nil {
			h.wake(*out.s.ParentSessionID)
		}
		return
	}
	s := out.s
	h.recordToolCalls(s, out.calls)
	if out.fire {
		h.fire(background(), out.in)
	}
	h.cancelDeadline(s.ID)
	if out.res.End == loop.EndNatural {
		h.refreshTitle(s.ID)
	}
	if s.Queued() {
		h.wake(s.ID)
	}
	if s.ParentSessionID != nil && out.wakeParent {
		h.wake(*s.ParentSessionID)
	}
}

type roundError struct{ message, model string }

// roundErrorOf 解析失败轮的错误信息与模型名 (优先取 FailedRequest.Model).
func (h *Harness) roundErrorOf(s *session.Session, res loop.Result) *roundError {
	f := &roundError{message: "the round timed out"}
	if res.End == loop.EndAPIError {
		f.message = "the model call failed"
		if res.Err != nil {
			f.message = res.Err.Error()
		}
	}
	var fr *loop.FailedRequest
	if errors.As(res.Err, &fr) && fr.Model != "" {
		f.model = fr.Model
		return f
	}
	r, _ := h.catalog.Role(s.Role)
	f.model, _, _ = effective(s, r)
	if t, err := h.model.Resolve(background(), f.model); err == nil && t.Model != "" {
		f.model = t.Model
	}
	return f
}

// appendRoundError 将 API 错误记为 kindError 助手消息 (供展示与子会话回复读取, 构建模型上下文时由 toLoopMessages 过滤).
func (h *Harness) appendRoundError(tx *store.Tx, sessionID int64, cause error) (*session.Message, error) {
	seq, err := tx.NextSeq(background(), sessionID)
	if err != nil {
		return nil, err
	}
	m := loop.Message{Role: "assistant", Kind: kindError, Parts: []loop.Part{{Type: "text", Text: store.CleanErrorText(cause.Error())}}}
	// 失败的是接替上来的模型时, 记下它和被接替的模型, 控制台据此说明这一轮为什么用了另一个模型.
	var fr *loop.FailedRequest
	if errors.As(cause, &fr) && fr.Replaced != nil {
		m.Meta = &loop.MessageMeta{Model: fr.Model, Provider: fr.Provider, Replaced: fr.Replaced}
	}
	return h.appendMessageOut(tx, sessionID, seq, m)
}

// withBackground 在结束事务内查询会话直属后台任务以保持与状态一致; 查库失败回滚事务, 避免误报空列表.
func withBackground(tx *store.Tx, in hook.Input, ss *session.Session) (hook.Input, error) {
	if in.HookEventName == hook.StopFailure {
		return in, nil
	}
	cs, err := tx.LiveChildren(background(), ss.ID)
	if err != nil {
		return in, err
	}
	shells, err := tx.RunningShells(background(), ss.ID)
	if err != nil {
		return in, err
	}
	in.BackgroundTasks = taskList(cs, shells)
	return in, nil
}

// deliverTx 在事务内向父会话投递子会话结果, 返回是否唤醒父会话:
//   - 父会话停止中: 清除等待标记 (TakeAwaited), 跳过投递.
//   - 父会话挂起等待该子会话: 子会话已停止时清除等待标记, 提交后唤醒父会话合成调用结果.
//   - 子会话未停止: 仅本轮存在父会话 SendMessage (ParentAsked) 时写入待投递通知.
//   - 子会话已停止且被等待: 消费等待标记并写入待投递通知 (见 childNotifications).
func (h *Harness) deliverTx(tx *store.Tx, child *session.Session) (bool, error) {
	parent, err := tx.Session(background(), *child.ParentSessionID)
	if err != nil {
		if err == store.ErrNotFound {
			return false, nil
		}
		return false, err
	}
	if parent.Stopping() {
		_, err := tx.TakeAwaited(background(), child.ID)
		return false, err
	}
	if parent.Suspended() && waitsOn(parent.Batch, child.ID) {
		if child.Status == session.Stopped {
			if _, err := tx.TakeAwaited(background(), child.ID); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if child.Status != session.Stopped {
		asked, err := tx.ParentAsked(background(), child.ID, child.Round)
		if err != nil || !asked {
			return false, err
		}
		return true, h.oweChildNotification(tx, parent.ID, child)
	}
	awaited, err := tx.TakeAwaited(background(), child.ID)
	if err != nil || !awaited {
		return false, err
	}
	return true, h.oweChildNotification(tx, parent.ID, child)
}

func waitsOn(raw json.RawMessage, childID int64) bool {
	var batch []loop.BatchCall
	if json.Unmarshal(raw, &batch) != nil {
		return false
	}
	for _, b := range batch {
		if b.Result == nil && b.Waiting != nil && b.Waiting.Kind == waitSessions && slices.Contains(b.Waiting.IDs, childID) {
			return true
		}
	}
	return false
}

// childResult 构造同步 SessionSpawn 等待结果的回复文本; 非自然结束附加摘要, API 错误标为 IsError.
func childResult(st *store.Store, child *session.Session) loop.ToolResult {
	reply := cmp.Or(strings.TrimSpace(roundReply(st, child)), "(no output)")
	if child.EndReason == string(loop.EndNatural) {
		return loop.ToolResult{Output: reply}
	}
	status, summary := childOutcome(child)
	return loop.ToolResult{Output: summary + "\n\n" + reply, IsError: status == "failed"}
}

// roundReply 读取本轮最后一条含文本的助手消息 (API 错误时为错误消息).
func roundReply(st *store.Store, child *session.Session) string {
	m, err := st.LastAssistantWithText(background(), child.ID, child.Round)
	if err != nil || m == nil {
		return ""
	}
	return textOfParts(m.Parts)
}

func textOfParts(raw json.RawMessage) string {
	var parts []loop.Part
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return strings.TrimSpace(b.String())
}
