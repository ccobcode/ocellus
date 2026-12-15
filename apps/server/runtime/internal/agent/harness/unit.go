package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/checkpoint"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// unit 是活跃会话的唯一执行单元, 负责开轮, 续跑与收尾; 无待处理工作时退出释放资源, 外部通过入队输入或通知信号唤醒.
type unit struct {
	h  *Harness
	id int64

	rewake bool // 受 h.mu 保护: 退出前收到新唤醒
	done   chan struct{}
	// failed 记录当前步数据库错误, 仅由单元协程读写; 非空时退出后按退避重唤醒.
	failed error
	// failures 记录连续数据库失败退出次数 (受 h.mu 保护), 成功一步后归零.
	failures int

	mu     sync.Mutex
	cancel context.CancelCauseFunc // 受 u.mu 保护: 当前轮次取消函数 (执行中或排队等名额时非 nil)
	// 受 u.mu 保护: stop 为当前轮设置的停止标记, 随 setCancel 清零.
	stopMark bool
	// 受 u.mu 保护: 是否持有并发执行名额 (经 takeSlot/giveSlot 管理, 放弃时由 cutOff 归还).
	slot bool
	// 受 u.mu 保护: 是否已被 stop 超时放弃 (见 cutOff); 为 true 后所有写库经 hold 作废.
	cut bool
	// 受 u.mu 保护: 当前正在同步触发的 Stop 类 hook 输入 (见 fireEnding).
	ending *hook.Input

	// endIn 保存本轮结束前已同步触发且放行的 Stop 类 hook 输入 (见 End.In), 仅由单元协程读写.
	endIn *hook.Input
}

// wake 唤醒或启动会话执行单元; 唤醒为幂等提示, 遗漏由 reviveOrphans 兜底.
func (h *Harness) wake(id int64) { h.wakeAfter(id, 0) }

// wakeAfter 以已累计的连续数据库失败次数 failures 唤醒会话执行单元.
func (h *Harness) wakeAfter(id int64, failures int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if h.holding {
		h.held[id] = true
		return
	}
	if u := h.units[id]; u != nil {
		u.rewake = true
		return
	}
	u := &unit{h: h, id: id, done: make(chan struct{}), failures: failures}
	h.units[id] = u
	h.wg.Add(1)
	go u.run()
}

func (h *Harness) unitOf(id int64) *unit {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.units[id]
}

// reviveOrphans 在定时巡检中兜底唤醒有待处理工作或需接手运行态 (见 wakeDue) 但无执行单元的非停止中会话.
func (h *Harness) reviveOrphans() {
	if h.isClosed() {
		return
	}
	ids, err := h.st.SessionsWithWork(background())
	if err != nil {
		slog.Warn("fallback wake: read sessions with queued inputs", "err", err)
		return
	}
	running, err := h.st.SessionsByStatus(background(), session.Running)
	if err != nil {
		slog.Warn("fallback wake: read running sessions", "err", err)
		return
	}
	now := time.Now()
	for _, s := range running {
		if wakeDue(s, now) {
			ids = append(ids, s.ID)
		}
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] || h.hasUnit(id) {
			continue
		}
		seen[id] = true
		if h.orphaned(id) {
			slog.Warn("session has work but no unit, waking it", "session", id)
			h.wake(id)
		}
	}
}

func (h *Harness) hasUnit(id int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.units[id] != nil
}

// wakeDue 报告非停止中的非空闲阶段会话是否需执行单元接手 (挂起阶段仅在已超截止时间时返回 true).
func wakeDue(s *session.Session, now time.Time) bool {
	switch {
	case s.Stopping() || s.Phase == session.PhaseNone:
		return false
	case s.Suspended():
		return s.DeadlineAt != nil && !now.Before(*s.DeadlineAt)
	}
	return true
}

// orphaned 二次复核无执行单元会话是否确需唤醒, 过滤并发竞态.
func (h *Harness) orphaned(id int64) bool {
	s, err := h.st.Session(background(), id)
	if err != nil || s.Stopping() || h.hasUnit(id) {
		return false
	}
	if s.Phase != session.PhaseNone {
		return wakeDue(s, time.Now())
	}
	work, err := h.st.HasWork(background(), id)
	return err == nil && work
}

// run 循环执行单步直至无工作可做; 遇数据库错误退出并按 untilDone 退避重唤醒, 被 cutOff 移出后仅结束当前步即退出.
func (u *unit) run() {
	h := u.h
	counted := true
	defer func() {
		if counted {
			h.wg.Done()
		}
	}()
	defer close(u.done)
	for {
		u.failed = nil
		worked := u.safeStep()
		h.mu.Lock()
		if h.units[u.id] != u {
			counted = false
			h.mu.Unlock()
			return
		}
		if worked {
			u.failures = 0
		}
		if (worked || u.rewake) && !h.closed {
			u.rewake = false
			h.mu.Unlock()
			continue
		}
		delete(h.units, u.id)
		failed, failures, closed := u.failed, u.failures, h.closed
		h.mu.Unlock()
		if failed != nil && !closed {
			delay := untilDone.Delay(failures)
			slog.Warn("unit hit a database error, waking it again later", "session", u.id, "retry_in", delay, "attempt", failures+1, "err", failed)
			time.AfterFunc(delay, func() { h.wakeAfter(u.id, failures+1) })
		}
		return
	}
}

// fail 记录数据库错误供退出后退避重试; 忽略 ErrNotFound, ErrStopping 与 errCutOff.
func (u *unit) fail(err error) {
	if err == nil || errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrStopping) || errors.Is(err, errCutOff) {
		return
	}
	if u.failed == nil {
		u.failed = err
	}
}

// safeStep 捕获单步 panic 并经 endPanicked 按 API 错误收尾运行中的轮.
func (u *unit) safeStep() (worked bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic recovered in a unit", "session", u.id, "panic", r, "stack", string(debug.Stack()))
			worked = u.endPanicked(r)
		}
	}()
	return u.step()
}

// endPanicked 在单步 panic 后按 loop.EndAPIError ("internal error: <panic>") 经 endDirect 收尾活跃轮 (含挂起批次); 关闭或停止中跳过.
func (u *unit) endPanicked(r any) (ended bool) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("panic recovered while cleaning up a unit", "session", u.id, "panic", p)
			ended = false
		}
	}()
	h := u.h
	u.setCancel(nil) // 清理可能残留的取消函数, 避免后续 cancel 失效
	if h.isClosed() {
		return false
	}
	s, err := h.st.Session(background(), u.id)
	if err != nil || !s.InRound() || s.Stopping() {
		return false
	}
	var batch []loop.BatchCall
	if len(s.Batch) > 0 {
		_ = json.Unmarshal(s.Batch, &batch) // 批次损坏时退化为空批次, 由 danglingResults 补齐悬空调用
	}
	return u.endDirect(s, batch, loop.EndAPIError, fmt.Errorf("internal error: %v", r))
}

// step 执行单步状态推进 (处理只读拒收, 挂起续跑, 异常阶段兜底, 压缩或开启新轮); 无工作返回 false.
func (u *unit) step() bool {
	h := u.h
	if h.isClosed() {
		return false
	}
	s, err := h.st.Session(background(), u.id)
	if err != nil {
		u.fail(err)
		return false
	}
	if s.Stopping() {
		return false // 停止中会话归 stop 流程收尾 (以库状态为准)
	}
	if s.ReadOnlyReason != "" {
		// 只读会话拒收漏入的待处理输入并作废未送达事件.
		if work, err := h.st.HasWork(background(), u.id); err != nil || !work {
			u.fail(err)
			return false
		}
		in, err := h.st.PeekInput(background(), u.id)
		if errors.Is(err, store.ErrNotFound) {
			in, err = nil, nil
		}
		if err != nil {
			u.fail(err)
			return false
		}
		return u.rejectReadOnly(s, in, s.ReadOnlyReason, "")
	}
	switch s.Phase {
	case session.PhaseSuspended:
		return u.stepSuspended(s)
	case session.PhaseRunning:
		// 单会话仅有当前一个执行单元, 处于 PhaseRunning 说明前次轮次收尾中断, 直接按 API 错误结束以解除阻塞.
		return u.endDirect(s, nil, loop.EndAPIError, errors.New("the round was interrupted before its end was recorded"))
	case session.PhaseCompacting:
		// 处于 PhaseCompacting 说明进程在压缩中途退出, 清除压缩态后下一步重跑队列中的 /compact.
		if err := h.st.InTx(background(), func(tx *store.Tx) error {
			if _, err := u.hold(tx, "compaction end"); err != nil {
				return err
			}
			return tx.EndCompaction(background(), s.ID)
		}); err != nil {
			u.fail(err)
			return false
		}
		return true
	}
	work, err := h.st.HasWork(background(), u.id)
	if err != nil {
		u.fail(err)
		return false
	}
	ins, err := h.st.QueuedInputs(background(), u.id)
	if err != nil {
		u.fail(err)
		return false
	}
	if !work {
		if s.Queued() {
			// 排队态无待处理工作时收回排队标记, 避免长期滞留运行中状态.
			u.fail(h.st.InTx(background(), func(tx *store.Tx) error {
				if _, err := u.hold(tx, "unqueue"); err != nil {
					return err
				}
				return tx.Unqueue(background(), u.id)
			}))
		}
		return false
	}
	r, ok := h.sessionRole(background(), s)
	if !ok {
		var first *session.Input
		if len(ins) > 0 {
			first = ins[0]
		}
		return u.rejectReadOnly(s, first, ReadOnlyRoleGone, EndRetired)
	}
	if len(ins) > 0 && ins[0].Kind == session.InputCompact {
		return u.compact(s, ins[0], r)
	}
	ins = beforeCompact(ins)
	return u.newRound(s, ins, r)
}

// rejectReadOnly 消费只读会话的待处理输入或作废未送达事件以防死循环; stopAs 非空且会话未停止时异步补停.
func (u *unit) rejectReadOnly(s *session.Session, in *session.Input, reason string, stopAs loop.EndReason) bool {
	h := u.h
	if in == nil {
		if err := h.st.InTx(background(), func(tx *store.Tx) error {
			if _, err := u.hold(tx, "read-only discard"); err != nil {
				return err
			}
			if err := h.life.discard(background(), tx.Store, s.ID); err != nil {
				return err
			}
			return tx.Unqueue(background(), s.ID)
		}); err != nil {
			return false
		}
		slog.Warn("session is read-only, undelivered events discarded", "session", s.ID, "reason", reason)
	} else {
		if err := h.st.InTx(background(), func(tx *store.Tx) error {
			if _, err := u.hold(tx, "read-only refusal"); err != nil {
				return err
			}
			if _, err := tx.MarkInputProcessed(background(), in.ID); err != nil {
				return err
			}
			return tx.Unqueue(background(), s.ID)
		}); err != nil {
			return false
		}
		slog.Warn("session is read-only, input refused", "session", s.ID, "reason", reason, "input", in.ID)
		h.say(readOnlyRefused(s, reason))
	}
	if !s.Queued() && s.Status != session.Stopped && stopAs != "" {
		go h.stopAsync(s.ID, stopAs) // 兜底停止尚未停止的只读会话 (脱离当前单元执行)
	}
	return true
}

// newRound 获取执行名额 (queueForSlot), 读取待处理输入 (非指令/触发类逐条过 UserPromptSubmit) 与未送达事件, 再经 beginRound 事务开轮.
// 无事件且全部输入被阻止时直接按 endInputBlocked 收尾.
func (u *unit) newRound(s *session.Session, ins []*session.Input, r *role.Role) bool {
	h := u.h
	waitCtx, waitCancel, worked := u.queueForSlot(s)
	if waitCtx == nil {
		return worked
	}
	// 保证异常返回或 panic 时归还名额 (runRound 结束时提前归还一次, giveSlot 幂等).
	defer u.giveSlot()
	unregister := func() {
		u.setCancel(nil)
		waitCancel(nil)
	}

	hist, err := h.st.MessagesForRun(background(), s.ID)
	if err != nil {
		slog.Error("read the history before a round", "session", s.ID, "err", err)
		unregister()
		u.fail(err)
		return false
	}
	ledger, first := ledgerOf(hist), len(hist) == 0
	var start string
	if first {
		if start, err = u.startContext(s); err != nil { // SessionStart hook 先于 UserPromptSubmit 触发
			slog.Error("read the session start hook's context", "session", s.ID, "err", err)
			unregister()
			u.fail(err)
			return false
		}
	}
	batch, runnable := u.prepareInputs(s, r, ins, ledger)
	if waitCtx.Err() != nil {
		unregister() // hook 期间收到 stop 或关闭, 交由对应流程收尾
		return true
	}
	ev, err := h.pullEvents(s, r)
	if err != nil {
		slog.Error("read undelivered events", "session", s.ID, "err", err)
		unregister()
		u.fail(err)
		return false
	}
	if runnable == 0 && len(batch) > 0 && len(ev.evs) == 0 {
		unregister()
		u.giveSlot()
		u.endBlocked(s, batch)
		return true
	}
	starts := u.roundContext(s, r, batch, first, start, ledger)
	// 截止时间自拿到执行名额起算, 排除排队耗时.
	deadline := time.Now().Add(h.roundTimeout(r))
	tctx, cancelDeadline := withDeadline(waitCtx, deadline)
	cancel := func(cause error) { cancelDeadline(cause); waitCancel(cause) }

	if f := h.seams.beforeBegin; f != nil {
		f(s.ID)
	}
	op, err := u.beginRound(s, batch, starts, ev, deadline)
	if err != nil || !op.started {
		u.setCancel(nil)
		cancel(nil)
		return u.notBegun(s, ev, err)
	}
	// 开轮事务已提交, 重试读取最新会话快照以供后续执行.
	var began *session.Session
	err = backoff.Do(h.closingCtx(), writeRetry, func(int) error {
		var rerr error
		began, rerr = h.st.Session(background(), s.ID)
		return rerr
	})
	if err != nil {
		slog.Error("read the session after beginning a round", "session", s.ID, "err", err)
		u.setCancel(nil)
		cancel(nil)
		u.fail(err)
		return false
	}
	s = began
	for _, reason := range op.blocked {
		h.say(hookBlocked(s.ID, reason))
	}
	u.snapshotRound(tctx, s, op.first)
	u.runRound(tctx, cancel, s, r, nil)
	return true
}

// queueForSlot 登记轮次取消函数并排队获取执行名额; 遇 stop/关闭放弃开轮, 遇读库失败记录 fail 退避重试.
func (u *unit) queueForSlot(s *session.Session) (context.Context, context.CancelCauseFunc, bool) {
	h := u.h
	waitCtx, waitCancel := context.WithCancelCause(background())
	u.setCancel(waitCancel)
	// 登记 cancel 后复查停止与关闭标记, 消除读库与登记间的取消竞态.
	fresh, err := h.st.Session(background(), s.ID)
	if h.isClosed() || err != nil || fresh.Stopping() {
		u.setCancel(nil)
		waitCancel(nil)
		if err != nil {
			u.fail(err)
			return nil, nil, false
		}
		return nil, nil, true
	}
	err = u.takeSlot(waitCtx)
	if err == nil && waitCtx.Err() != nil {
		// select 同时就绪时优先响应已到达的取消, 避免作废输入写入历史.
		u.giveSlot()
		err = context.Cause(waitCtx)
	}
	if err != nil {
		u.setCancel(nil)
		waitCancel(nil)
		return nil, nil, true
	}
	return waitCtx, waitCancel, true
}

// opening 记录 beginRound 事务结果; first 为本轮首条业务消息 seq (用于挂载工作空间检查点).
type opening struct {
	blocked []string
	started bool
	first   int
}

// errBlockedOnly 表示本轮仅剩被 UserPromptSubmit 阻止的输入, 回滚开轮事务并转由 endBlocked 结束.
var errBlockedOnly = errors.New("only blocked inputs are left")

// beginRound 在事务内持会话行锁消费输入, 复查关闭与停止状态, 写入上下文起点, 未送达事件与输入并开启新轮.
// 无内容可交付模型时收回排队态 (仅剩被阻止输入返回 errBlockedOnly); 关闭或停止中回滚.
func (u *unit) beginRound(s *session.Session, batch []taken, starts []Contribution, ev pulled, deadline time.Time) (opening, error) {
	h := u.h
	var op opening
	err := h.beginTx(func(tx *store.Tx) error {
		op = opening{}
		locked, err := u.hold(tx, "round begin")
		if err != nil {
			return err
		}
		var msgs []taken
		for _, t := range batch {
			ok, err := tx.MarkInputProcessed(background(), t.in.ID)
			if err != nil {
				return err
			}
			switch {
			case !ok: // 已被别处作废 (如 stop), 跳过
			case t.trigger: // 触发类输入不写入历史
			case t.msg == nil:
				op.blocked = append(op.blocked, t.blocked)
			default:
				msgs = append(msgs, t)
			}
		}
		// 持会话行锁后复查关闭与停止状态.
		if h.isClosed() {
			return ErrClosed
		}
		if locked.Stopping() {
			return store.ErrStopping
		}
		seq, err := tx.NextSeq(background(), s.ID)
		if err != nil {
			return err
		}
		// 消息顺序: 轮次起始上下文 -> 未送达事件 -> 本轮输入.
		first := seq + len(starts)
		evMsgs, err := h.writeEvents(tx, s.ID, first, ev)
		if err != nil {
			return err
		}
		if len(msgs) == 0 && len(evMsgs) == 0 {
			if len(op.blocked) > 0 {
				return errBlockedOnly
			}
			return tx.Unqueue(background(), s.ID) // 无消息开轮, 收回排队态
		}
		if _, err := tx.BeginRound(background(), s.ID, deadline); err != nil {
			return err
		}
		op.first = first
		for i, c := range starts {
			if _, err := h.appendMessageMeta(tx, s.ID, seq+i, loop.Message{Role: "user", Kind: loop.KindSynthetic, Parts: c.Parts}, nil); err != nil {
				return err
			}
		}
		for i, t := range msgs {
			if _, err := h.appendInput(tx, s.ID, first+len(evMsgs)+i, t); err != nil {
				return err
			}
		}
		op.started = true
		return nil
	})
	return op, err
}

// notBegun 处理 beginRound 未开轮的分支: 写库错误或事件未读全时记 fail 退避重试, 仅剩被阻止输入时先确认通知序号.
func (u *unit) notBegun(s *session.Session, ev pulled, err error) bool {
	h := u.h
	switch {
	case err == nil:
		if ev.partial {
			u.fail(errEventsUnread) // 存在未读全领域, 保留待确认通知并退避重试
			return false
		}
		return true
	case errors.Is(err, errBlockedOnly):
		// 确认当前通知序号, 下一步直接进入 endBlocked (hook 结果已持久化于输入行).
		if ev.partial {
			u.fail(errEventsUnread)
			return false
		}
		if err := h.st.AckEvents(background(), s.ID, ev.rung); err != nil {
			u.fail(err)
			return false
		}
		return true
	case errors.Is(err, ErrClosed), errors.Is(err, store.ErrStopping), errors.Is(err, errCutOff):
		return true // 交由关闭与 stop 收尾
	default:
		slog.Error("begin a round", "session", s.ID, "err", err)
		u.fail(err)
		return false
	}
}

// snapshotRound 在轮次开始时记录工作空间检查点至首条消息 first, 失败仅告警.
func (u *unit) snapshotRound(ctx context.Context, s *session.Session, first int) {
	h := u.h
	if h.checkpts == nil || !h.checkpts.Enabled(s.WorkspaceID) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	commit, err := h.checkpts.Snapshot(ctx, s.WorkspaceID, fmt.Sprintf("session %d round %d start", s.ID, s.CurrentRound()))
	if err != nil {
		if !errors.Is(err, checkpoint.ErrUnavailable) && ctx.Err() == nil {
			slog.Warn("snapshot the workspace at round start", "session", s.ID, "err", err)
		}
		return
	}
	if err := h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "checkpoint"); err != nil {
			return err
		}
		return tx.RecordCheckpoint(background(), s.ID, first, commit)
	}); err != nil && !errors.Is(err, errCutOff) {
		slog.Warn("record the snapshot", "session", s.ID, "err", err)
	}
}

// endBlocked 结束输入全被 UserPromptSubmit 阻止的空轮 (占一个轮序号), 提交后触发 Stop/SubagentStop 并向父会话投递.
func (u *unit) endBlocked(s *session.Session, batch []taken) {
	res, ok := u.finish(s, End{Round: s.Round + 1, Reason: endInputBlocked, Pre: func(tx *store.Tx) (written, error) {
		for _, t := range batch {
			if _, err := tx.MarkInputProcessed(background(), t.in.ID); err != nil {
				return written{}, err
			}
		}
		return written{}, nil
	}})
	if ok && res == Ended {
		for _, t := range batch {
			u.h.say(hookBlocked(s.ID, t.blocked))
		}
	}
}

// finish 按 untilDone 原样重试轮次结束事务 (仅关闭时放弃), 并在事务锁行后经 u.late 防护被 stop 放弃后的迟到写入.
func (u *unit) finish(s *session.Session, e End) (EndResult, bool) {
	e.late = func() bool { return u.late("round end") }
	res, err := u.h.finishRound(u.h.shutdown, untilDone, s, e)
	return res, err == nil
}

// endOf 构造 loop 结束时的 End, 附带 onEnd 已同步触发的 Stop 类 hook 输入.
func (u *unit) endOf(s *session.Session, res loop.Result) End {
	return End{Round: s.CurrentRound(), Reason: res.End, Err: res.Err, In: u.endIn}
}

// resumeRound 续跑已就绪的挂起批次 (沿用原轮与原截止时间; 无截止时间时自当前起算).
func (u *unit) resumeRound(s *session.Session, r *role.Role, batch []loop.BatchCall) bool {
	h := u.h
	deadline := time.Now().Add(h.roundTimeout(r))
	if s.DeadlineAt != nil {
		deadline = *s.DeadlineAt
	}
	tctx, cancel := withDeadline(background(), deadline)
	u.setCancel(cancel)
	// 登记 cancel 后复查停止与关闭标记, 消除取消竞态.
	fresh, ferr := h.st.Session(background(), s.ID)
	if h.isClosed() || ferr != nil || fresh.Stopping() {
		u.setCancel(nil)
		cancel(nil)
		if ferr != nil {
			u.fail(ferr) // 读库失败按退避重试
			return false
		}
		return true
	}
	acquireErr := u.takeSlot(tctx)
	if acquireErr == nil && tctx.Err() != nil {
		u.giveSlot() // 取消或截止时间已到达, 归还名额
		acquireErr = context.Cause(tctx)
	}
	if acquireErr != nil {
		// 排队等名额期间超时直接结束本轮; stop 与关闭交由各自流程.
		cause := context.Cause(tctx)
		u.setCancel(nil)
		cancel(nil)
		if errors.Is(cause, context.DeadlineExceeded) {
			u.endSuspended(s, batch, loop.EndTimeout)
		}
		return true
	}
	u.runRound(tctx, cancel, s, r, batch)
	return true
}

// withDeadline 构造同时支持截止超时 (cause 为 DeadlineExceeded) 与手动带因取消的 ctx.
func withDeadline(parent context.Context, deadline time.Time) (context.Context, context.CancelCauseFunc) {
	dctx, dcancel := context.WithDeadline(parent, deadline)
	tctx, cancel := context.WithCancelCause(dctx)
	return tctx, func(cause error) { cancel(cause); dcancel() }
}

func (u *unit) runRound(tctx context.Context, cancel context.CancelCauseFunc, s *session.Session, r *role.Role, batch []loop.BatchCall) {
	defer u.giveSlot()
	defer u.setCancel(nil)
	defer cancel(nil)

	u.endIn = nil
	spec, err := u.buildSpec(tctx, s, r, batch)
	if err != nil {
		// 续跑构建 loop 失败时按 API 错误直接结束本轮并补写挂起批次结果.
		u.endDirect(s, batch, loop.EndAPIError, err)
		return
	}
	res := loop.Run(tctx, spec)
	cause := context.Cause(tctx)
	if errors.Is(cause, errShutdown) {
		return // 关闭跳过收尾, 现场留待启动矫正
	}
	if errors.Is(cause, loop.ErrStop) {
		// 若轮次在 stop 到达前已自主结束且完成同步 hook, 按原结束原因落库; stopOne 随后再对其补发一次 stop 收尾.
		if selfEnded(res.End) && u.endIn != nil {
			u.finish(s, u.endOf(s, res))
			return
		}
		// 被 stop 中断的轮归 stopOne 收尾; 若返回挂起态, 须先将内存中已完成的批次结果落盘.
		if res.End == loop.EndSuspended {
			u.closeBatchForStop(s, res.Batch)
		}
		return
	}
	if res.End == loop.EndSuspended {
		u.suspend(tctx, s, res)
		return
	}
	u.finish(s, u.endOf(s, res))
}

// onEnd 在轮次结束前同步触发 Stop / SubagentStop / StopFailure hook 并记录输入至 u.endIn (提交后写事件表而不重复触发).
// 仅自然结束且非 end.Final 允许 hook 阻止或补充上下文继续执行; 后台任务或状态查库失败时跳过同步触发, 留待提交后按事务准确值触发.
func (u *unit) onEnd(tctx context.Context, s *session.Session, end loop.End) []loop.Part {
	h := u.h
	u.endIn = nil
	in := h.stopHookInput(s, end.Reason, end.Err)
	var activeErr error
	if in.StopHookActive != nil {
		// 按本轮历史记录计算 stop_hook_active (跨挂起续跑与重启有效).
		*in.StopHookActive, activeErr = h.st.HookContinued(h.closingCtx(), s.ID, s.CurrentRound(), hooksSource, stopEvents)
		if activeErr != nil {
			slog.Warn("hook not fired: reading whether a Stop hook already blocked this round failed", "session", s.ID, "event", in.HookEventName, "err", activeErr)
		}
	}
	// 查库绑定 closingCtx, 避免超时或中断时 tctx 已取消导致查询失败.
	bgErr := h.withBackgroundNow(h.closingCtx(), s, &in)
	if bgErr != nil {
		slog.Warn("hook not fired: listing the session's background tasks failed, so background_tasks would be wrong", "session", s.ID, "event", in.HookEventName, "err", bgErr)
	}
	// 查库重试期间收到 stop/关闭或查库失败时放弃同步触发.
	if cause := context.Cause(tctx); errors.Is(cause, errShutdown) || errors.Is(cause, loop.ErrStop) || bgErr != nil || activeErr != nil {
		return nil
	}
	out := u.fireEnding(in)
	var parts []loop.Part
	canContinue := end.Reason.Natural() && !end.Final
	if canContinue && out.Blocked() {
		parts = append(parts, loop.Part{Type: "text", Text: cmp.Or(strings.TrimSpace(out.Reason), "A Stop hook blocked ending the round; continue.")})
	}
	if sp := out.Specific; canContinue && sp != nil && sp.AdditionalContext != "" {
		parts = append(parts, reminderPart(string(in.HookEventName)+" hook additional context: "+sp.AdditionalContext))
	}
	if len(parts) > 0 {
		// hook 阻止或补充上下文时继续本轮 (受 maxTurns 约束), 并在首段记录来源供后续 stop_hook_active 判定.
		state, _ := json.Marshal(map[string]string{"event": string(in.HookEventName)})
		for i := range parts {
			parts[i].Origin = &loop.Origin{Source: hooksSource}
		}
		parts[0].Origin.State = state
		return parts
	}
	u.endIn = &in
	return nil
}

// setCancel 登记或注销当前轮取消函数并清零 stopMark (受 u.mu 保护).
func (u *unit) setCancel(cancel context.CancelCauseFunc) {
	u.mu.Lock()
	u.cancel, u.stopMark = cancel, false
	u.mu.Unlock()
}

// markStop 为活跃轮设置停止标记 (受 u.mu 保护).
func (u *unit) markStop() {
	u.mu.Lock()
	if u.cancel != nil {
		u.stopMark = true
	}
	u.mu.Unlock()
}

func (u *unit) stopRequested() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.stopMark
}

// cancelRound 在 u.mu 锁内取消当前轮, 与 setCancel(nil) 互斥以保证返回值与取消生效一致.
func (u *unit) cancelRound(cause error) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cancel == nil {
		return false
	}
	u.cancel(cause)
	return true
}

// takeSlot 获取执行名额并记于 u.slot; 单元已被 cutOff 时立即归还并返回 loop.ErrStop.
func (u *unit) takeSlot(ctx context.Context) error {
	if err := u.h.acquire(ctx); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cut {
		u.h.release()
		return loop.ErrStop
	}
	u.slot = true
	return nil
}

// giveSlot 幂等归还 u.slot 持有的执行名额.
func (u *unit) giveSlot() {
	u.mu.Lock()
	held := u.slot
	u.slot = false
	u.mu.Unlock()
	if held {
		u.h.release()
	}
}

// errCutOff 表示写入来自已被 stop 超时放弃的执行单元.
var errCutOff = errors.New("the execution unit was given up by a stop; its write is dropped")

// cutOff 在 stop 等待超时后放弃当前单元: 置 cut, 归还名额并移出 h.units 与 h.wg, 返回其正在触发的 Stop 类 hook 输入.
// 原协程后续写库均经 hold 作废, 当前步完成后自行退出.
func (u *unit) cutOff() *hook.Input {
	h := u.h
	u.mu.Lock()
	u.cut = true
	held, ending := u.slot, u.ending
	u.slot = false
	u.mu.Unlock()
	if held {
		h.release()
	}
	h.mu.Lock()
	detached := h.units[u.id] == u // 已自行退出的单元已不在表与 h.wg 中
	if detached {
		delete(h.units, u.id)
	}
	h.mu.Unlock()
	if detached {
		h.wg.Done()
	}
	return ending
}

// fireEnding 同步触发 Stop 类 hook 并在执行期间记入 u.ending, 供 cutOff 转交 finishStop 避免重复触发.
func (u *unit) fireEnding(in hook.Input) hook.Output {
	u.mu.Lock()
	u.ending = &in
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.ending = nil
		u.mu.Unlock()
	}()
	return u.h.fire(background(), in)
}

// hold 为单元写库事务的围栏: 先锁会话行再检查 u.late, 被 stop 放弃的迟到写入返回 errCutOff.
// stop 先 cutOff 再锁同一行收尾 (finishStop), 保证放弃后锁行的写入全数作废, 放弃前锁行的写入先于收尾提交.
func (u *unit) hold(tx *store.Tx, what string) (*session.Session, error) {
	locked, err := tx.Session(background(), u.id)
	if err != nil {
		return nil, err
	}
	if u.late(what) {
		return nil, errCutOff
	}
	return locked, nil
}

// late 在持会话行锁后检查单元是否已被 stop 放弃, 迟到写入记告警并返回 true.
func (u *unit) late(what string) bool {
	if !u.isCut() {
		return false
	}
	slog.Warn("late write from an execution unit the stop gave up on, dropped", "session", u.id, "write", what)
	return true
}

func (u *unit) isCut() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.cut
}

// say 广播实时反馈, 已被 stop 放弃的单元静默丢弃.
func (u *unit) say(fb Feedback) {
	if !u.isCut() {
		u.h.say(fb)
	}
}
