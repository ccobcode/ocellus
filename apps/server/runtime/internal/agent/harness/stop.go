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

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

type commandOp int

const (
	opStop commandOp = iota
	opDelete
	opTrash
)

type commandKey struct {
	op commandOp
	id int64
}

// command 表示合并执行的后台命令; done 关闭后 err 可读.
// stop 复用 kind/reason/taken/onMark: 合并的 stop 升级为较强类别, 根会话进入收尾时置 taken, onMark 仅归首个发起方.
type command struct {
	done   chan struct{}
	err    error
	kind   session.StopKind
	reason loop.EndReason
	taken  bool
	onMark OnMark
}

// OnMark 在根会话标为停止中的同事务内调用 (见 store.MarkStopping), 供外部领域原子落库关联记录; 会话已停止时不调用.
type OnMark = func(ctx context.Context, tx *store.Store) error

// wait 等待命令完成或调用方 ctx 结束 (后台命令继续执行).
func (c *command) wait(ctx context.Context) error {
	select {
	case <-c.done:
		return c.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stopRun 构造不经合并执行的单次 stop 命令 (重启矫正, 退役, 删除前停止).
func stopRun(kind session.StopKind, reason loop.EndReason) *command {
	return &command{kind: kind, reason: reason}
}

// once 在后台以 untilDone 无限退避执行不可中断命令 (stop, 删除, 回收站), 仅在 ErrNotFound 或关闭时停止重试.
// 同一 commandKey 并发调用经 join 返回 true 时合并等待同一结果; attempt > 0 表示重试.
func (h *Harness) once(key commandKey, c *command, join func(cur *command) bool, fn func(c *command, attempt int) error) (*command, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, ErrClosed
	}
	if cur := h.commands[key]; cur != nil && join(cur) {
		h.mu.Unlock()
		return cur, nil
	}
	c.done = make(chan struct{})
	h.commands[key] = c
	h.wg.Add(1)
	h.mu.Unlock()
	go func() {
		defer h.wg.Done()
		// 确保 c.err (含 panic) 在清理登记与关闭 done 前写入, 防止等待方误判成功.
		defer func() {
			h.mu.Lock()
			if h.commands[key] == c {
				delete(h.commands, key)
			}
			h.mu.Unlock()
			if f := h.seams.beforeOnceDone; f != nil {
				f(c.err)
			}
			close(c.done)
		}()
		defer func() {
			if r := recover(); r != nil {
				// panic 重试无法自愈, 直接失败返回并留待重启矫正续完.
				c.err = fmt.Errorf("the background command of session %d panicked: %v", key.id, r)
				slog.Error("harness: panic recovered", "task", "once", "op", key.op, "session", key.id, "panic", r, "stack", string(debug.Stack()))
			}
		}()
		err := backoff.Do(h.shutdown, untilDone, func(attempt int) error {
			err := fn(c, attempt)
			switch {
			case err == nil, errors.Is(err, store.ErrNotFound):
				return backoff.Permanent(err)
			case h.isClosed():
				return backoff.Permanent(ErrClosed)
			}
			slog.Warn("harness: command failed, retrying", "op", key.op, "session", key.id, "attempt", attempt+1, "err", err)
			return err
		})
		if errors.Is(err, context.Canceled) && h.isClosed() {
			err = ErrClosed
		}
		c.err = err
	}()
	return c, nil
}

// Stop 停止整棵子树: 持久化停止标记后自下而上终止未停止会话 (含排队轮), 作废未处理输入并触发 Stop/SubagentStop.
// 命令脱离调用方 ctx 后台执行至完成或 Harness 关闭 (单会话等待执行单元退出上限为 StopExitWait); 并发 Stop/Interrupt 合并并取较强类别.
func (h *Harness) Stop(ctx context.Context, id int64) error {
	return h.stopCommand(ctx, id, session.StopKindStop, nil)
}

// Interrupt 同 Stop, 保留根会话未处理的用户输入以便停后自动开下一轮; onMark 仅在首次创建命令时生效.
func (h *Harness) Interrupt(ctx context.Context, id int64, onMark OnMark) error {
	return h.stopCommand(ctx, id, session.StopKindInterrupt, onMark)
}

func (h *Harness) stopCommand(ctx context.Context, id int64, kind session.StopKind, onMark OnMark) error {
	c, err := h.startStop(id, kind, loop.EndStop, onMark)
	if err != nil {
		return err
	}
	return c.wait(ctx)
}

// startStop 启动或合并后台 stop 命令; 合并升级为 StopKindStop 时同步持久化升级类别.
func (h *Harness) startStop(id int64, kind session.StopKind, reason loop.EndReason, onMark OnMark) (*command, error) {
	join := func(cur *command) bool {
		if cur.taken {
			return false
		}
		cur.kind = cur.kind.Stronger(kind)
		return true
	}
	fresh := stopRun(kind, reason)
	fresh.onMark = onMark
	c, err := h.once(commandKey{opStop, id}, fresh, join, func(c *command, attempt int) error {
		return h.stopTree(background(), stopCmd{root: id, run: c, retried: attempt > 0})
	})
	if err == nil && c != fresh && kind == session.StopKindStop {
		if err := h.st.UpgradeStop(background(), id, kind); err != nil {
			slog.Warn("record the stronger stop kind", "session", id, "err", err)
		}
	}
	return c, err
}

// stopAsync 在后台异步执行 stop (供会话自身执行单元触发退役).
func (h *Harness) stopAsync(id int64, reason loop.EndReason) {
	defer Guard("stop")
	if _, err := h.startStop(id, session.StopKindStop, reason, nil); err != nil {
		slog.Warn("stop not done", "session", id, "reason", reason, "err", err)
	}
}

// stopCmd 描述整棵子树的停止命令; run 仅作用于 root (子会话一律按 StopKindStop), retried 标识本次为重试.
type stopCmd struct {
	root    int64
	run     *command
	retried bool
}

// stopKindOf 读取 root 当前 stop 类别 (受 h.mu 保护).
func (h *Harness) stopKindOf(cmd stopCmd) session.StopKind {
	h.mu.Lock()
	defer h.mu.Unlock()
	return cmd.run.kind
}

// takeStopKind 取出 root 的 stop 类别并置 taken (受 h.mu 保护), 后续并发 stop 将开启新命令.
func (h *Harness) takeStopKind(cmd stopCmd) session.StopKind {
	h.mu.Lock()
	defer h.mu.Unlock()
	cmd.run.taken = true
	return cmd.run.kind
}

// stop 同步停止 id 整棵子树; reason 仅记于根会话, 子会话固定记为 stop.
func (h *Harness) stop(ctx context.Context, id int64, reason loop.EndReason) error {
	return h.stopTree(ctx, stopCmd{root: id, run: stopRun(session.StopKindStop, reason)})
}

// stopPasses 为 stopTree 处理停止期间新派生/唤醒子会话的最大重扫轮数.
const stopPasses = 8

func (h *Harness) stopTree(ctx context.Context, cmd stopCmd) error {
	id := cmd.root
	for range stopPasses {
		s, err := h.st.Session(ctx, id)
		if err != nil {
			return err
		}
		desc, err := h.st.Descendants(ctx, id) // 最深优先
		if err != nil {
			return err
		}
		all := append(desc, s) // 自下而上, root 置末
		var toStop, alreadyStopped []*session.Session
		for _, x := range all {
			if x.Stopping() || x.Status != session.Stopped {
				toStop = append(toStop, x)
			} else {
				alreadyStopped = append(alreadyStopped, x)
			}
		}
		if len(toStop) == 0 {
			h.reapSessions(alreadyStopped)
			if cmd.retried {
				// 重试发现已停止通常因前次提交成功但回包丢失, 仅补唤醒父会话.
				h.afterStopCommitted(s, true)
			}
			return nil
		}
		stopIDs := make([]int64, len(toStop))
		for i, x := range toStop {
			stopIDs[i] = x.ID
		}
		if f := h.seams.afterStopSnapshot; f != nil {
			f(id)
		}
		if err := h.st.MarkStopping(ctx, stopIDs, id, h.stopKindOf(cmd), string(cmd.run.reason), cmd.run.onMark); err != nil {
			return err
		}
		// 停止标记落库后立即置子树活跃单元的停止标记以阻断新模型调用; 实际中断与收尾按自下而上顺序执行.
		for _, x := range toStop {
			if u := h.unitOf(x.ID); u != nil {
				u.markStop()
			}
		}
		if f := h.seams.afterStopMark; f != nil {
			f(id)
		}
		active := false
		for _, x := range toStop {
			if err := h.stopOne(ctx, x, cmd); err != nil {
				if errors.Is(err, store.ErrSubtreeActive) {
					active = true // 子树出现新活跃会话, 重新自下而上扫描
					break
				}
				return err
			}
		}
		if !active {
			// FinishStop 保证父会话仅在子树全停后收尾, 单遍完成即返回, 保留停后新到达的合法输入.
			h.reapSessions(alreadyStopped) // 回收已停止会话遗留的前台后台进程
			return nil
		}
	}
	return fmt.Errorf("sessions keep appearing under session %d before they stop; the stop is left for a retry", id)
}

// sessionLocks 按会话维护互斥锁 (stop 收尾与提交广播各一组), 仅在持有或等待期间占用内存.
type sessionLocks struct {
	mu sync.Mutex
	m  map[int64]chan struct{}
}

func (l *sessionLocks) lock(ctx context.Context, id int64) (func(), error) {
	for {
		l.mu.Lock()
		ch, busy := l.m[id]
		if !busy {
			ch = make(chan struct{})
			l.m[id] = ch
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				delete(l.m, id)
				l.mu.Unlock()
				close(ch)
			}, nil
		}
		l.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// stopOne 持单会话 stop 锁串行收尾: 取消在途轮 (超时 StopExitWait 则放弃单元), 终止后台 shell 并在事务内 finishStop.
func (h *Harness) stopOne(ctx context.Context, s *session.Session, cmd stopCmd) error {
	unlock, err := h.stopLocks.lock(ctx, s.ID)
	if err != nil {
		return err
	}
	defer unlock()
	target := s.ID == cmd.root

	var firing *hook.Input
	if u := h.unitOf(s.ID); u != nil {
		u.cancelRound(loop.ErrStop)
		select {
		case <-u.done:
		case <-time.After(h.cfg().StopExitWait):
			// 超时未退出则放弃单元 (后续写库经 unit.hold 作废, 执行名额同步归还), 仍按 stop 正常收尾.
			firing = u.cutOff()
			slog.Warn("the execution unit did not exit within the stop wait; ending its round without it", "session", s.ID, "wait", h.cfg().StopExitWait)
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// 单元已退出或被放弃且会话已标停止, 此时终止全部后台 shell 后无新后台 shell 产生 (见 roundOpen).
	if err := h.stopShells(ctx, s); err != nil {
		return err
	}
	kind := session.StopKindStop
	if target {
		kind = h.takeStopKind(cmd)
	}
	if f := h.seams.beforeStopTx; f != nil {
		f(s.ID)
	}
	var out roundOutcome
	if err := h.st.InTx(background(), func(tx *store.Tx) error {
		var err error
		out, err = h.finishStop(tx, s.ID, kind, firing)
		return err
	}); err != nil {
		return err // ErrSubtreeActive 时回到 stopTree 重新扫描
	}
	if out.result == AlreadyEnded {
		h.afterStopCommitted(out.s, target)
		return nil
	}
	h.afterEnd(out)
	return nil
}

// finishStop 在锁住会话行的事务内收尾单个会话: 按当前阶段补齐悬空调用结果或收拾挂起批次, 清理信箱 (Interrupt 保留根会话用户输入) 与未送达事件, 再经 endRound 落库.
// 会话已退出停止态返回 AlreadyEnded; firing 为被放弃单元已同步触发的 Stop/SubagentStop 输入, 仅写事件表而不重复触发.
func (h *Harness) finishStop(tx *store.Tx, id int64, kind session.StopKind, firing *hook.Input) (roundOutcome, error) {
	locked, err := tx.Session(background(), id)
	if err != nil {
		return roundOutcome{}, err
	}
	if !locked.Stopping() {
		return roundOutcome{result: AlreadyEnded, s: locked}, nil
	}
	if firing != nil && firing.HookEventName == hook.StopFailure { // StopFailure 不抵扣本次 stop 的 Stop hook
		firing = nil
	}
	keepUser := kind.Stronger(locked.StopKind) == session.StopKindInterrupt
	return h.endRound(tx, id, End{stop: true, In: firing, Round: locked.CurrentRound(), Reason: loop.EndReason(cmp.Or(strings.TrimSpace(locked.StopReason), string(loop.EndStop))),
		Pre: func(tx *store.Tx) (written, error) {
			var w written
			switch locked.Phase {
			case session.PhaseRunning:
				var err error
				if w, err = h.danglingResults(tx, locked, whyRestartStop); err != nil {
					return w, err
				}
			case session.PhaseSuspended:
				var batch []loop.BatchCall
				if json.Unmarshal(locked.Batch, &batch) == nil {
					if err := h.abandonBatch(tx, locked, batch, loop.EndStop); err != nil {
						return w, err
					}
				}
			}
			if err := tx.DiscardInputs(background(), id, keepUser); err != nil {
				return w, err
			}
			return w, h.life.discard(background(), tx.Store, id)
		}})
}

// afterStopCommitted 为已提交的 stop 补做取消定时器与唤醒父会话 (并发收尾或回包丢失重试场景).
func (h *Harness) afterStopCommitted(s *session.Session, target bool) {
	h.cancelDeadline(s.ID)
	if target && s.ParentSessionID != nil {
		h.wake(*s.ParentSessionID)
	}
}
