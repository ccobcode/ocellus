package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// loop.Wait 的等待点类型.
const (
	waitSessions = "sessions" // 等待子会话停止
	waitQuestion = "question" // 等待用户答复提问
)

// stepSuspended 处理挂起会话: 超时优先结束本轮, 否则推进等待点并在批次全员就绪后续跑.
func (u *unit) stepSuspended(s *session.Session) bool {
	h := u.h
	var batch []loop.BatchCall
	if err := json.Unmarshal(s.Batch, &batch); err != nil {
		// 批次 JSON 损坏时按超时结束本轮, 防止持续阻塞.
		slog.Error("suspended batch is corrupt, ending the round", "session", s.ID, "end", loop.EndTimeout, "err", err)
		u.endSuspended(s, nil, loop.EndTimeout)
		return true
	}
	if s.DeadlineAt != nil && !time.Now().Before(*s.DeadlineAt) {
		u.endSuspended(s, batch, loop.EndTimeout)
		return true
	}
	changed, err := u.resolveWaits(s, batch)
	if err != nil {
		if !errors.Is(err, store.ErrStopping) && !errors.Is(err, errCutOff) {
			slog.Error("read the awaited child sessions", "session", s.ID, "err", err)
		}
		u.fail(err)
		return false
	}
	// 批次写回可能更新截止时间 (如答复到达后恢复计时, 见 store.SetBatch), 下一步重读.
	if changed {
		return true
	}
	if slices.ContainsFunc(batch, loop.BatchCall.Unresolved) {
		h.armDeadline(s) // 同步截止定时器 (答复到达后可能恢复了截止时间)
		return false
	}
	r, ok := h.sessionRole(background(), s)
	if !ok {
		go h.stopAsync(s.ID, EndRetired)
		return false
	}
	return u.resumeRound(s, r, batch)
}

// resolveWaits 读取各等待点结果并写回批次 Arrived; 仅已停止且非停止中的子会话视为完成, 同事务清除其未送达通知.
func (u *unit) resolveWaits(s *session.Session, batch []loop.BatchCall) (bool, error) {
	h := u.h
	var resolved []int64
	changed := false
	for i := range batch {
		b := &batch[i]
		if b.Result != nil || b.Arrived != nil || b.Waiting == nil {
			continue
		}
		if b.Waiting.Kind == waitQuestion {
			if len(b.Waiting.IDs) != 1 {
				return false, errors.New("invalid user question wait")
			}
			output, isErr, done, err := h.st.UserQuestionResult(background(), b.Waiting.IDs[0], s.ID)
			if err != nil {
				return false, err
			}
			if done {
				b.Arrived = &loop.ToolResult{Output: output, IsError: isErr}
				b.Waiting = nil
				changed = true
			}
			continue
		}
		var res loop.ToolResult
		done := true
		for _, id := range b.Waiting.IDs {
			child, err := h.st.Session(background(), id)
			if err != nil {
				return false, err
			}
			if child.Status != session.Stopped || child.Stopping() {
				done = false
				break
			}
			r := childResult(h.st, child)
			res.Output = strings.TrimSpace(res.Output + "\n\n" + r.Output)
			res.IsError = res.IsError || r.IsError
		}
		if !done {
			continue
		}
		res.Output = clip.Runes(res.Output, h.cfg().MaxToolOutput) // 与通知 <result> 共享 MaxToolOutput 预算
		b.Arrived = &res
		resolved = append(resolved, b.Waiting.IDs...)
		b.Waiting = nil
	}
	if len(resolved) == 0 && !changed {
		return false, nil
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return false, err
	}
	err = h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "batch"); err != nil {
			return err
		}
		if err := tx.SetBatch(background(), s.ID, raw); err != nil {
			return err
		}
		return tx.ClearChildNotifications(background(), s.ID, resolved)
	})
	return err == nil, err
}

// endSuspended 结束无运行 loop 实例的挂起轮 (超时场景).
func (u *unit) endSuspended(s *session.Session, batch []loop.BatchCall, reason loop.EndReason) {
	u.endDirect(s, batch, reason, endErr(reason))
}

func (u *unit) endDirect(s *session.Session, batch []loop.BatchCall, reason loop.EndReason, cause error) bool {
	res, ok := u.finish(s, u.h.directEnd(s, batch, reason, cause))
	return ok && res == Ended
}

// directEnd 构造无运行 loop 实例时的结束动作 (超时, 续跑建环失败, panic, 重启矫正), 同事务收拾批次或补齐悬空调用.
func (h *Harness) directEnd(s *session.Session, batch []loop.BatchCall, reason loop.EndReason, cause error) End {
	return End{Round: s.CurrentRound(), Reason: reason, Err: cause, Pre: func(tx *store.Tx) (written, error) {
		if len(batch) == 0 {
			return h.danglingResults(tx, s, whyRoundEnded)
		}
		return written{}, h.abandonBatch(tx, s, batch, reason)
	}}
}

// abandonBatch 在结束事务内补写挂起批次结果 (保留已有结果, 未完成项标为中断); 非 stop 结束时将已停止子会话的结果转为待投递通知.
func (h *Harness) abandonBatch(tx *store.Tx, s *session.Session, batch []loop.BatchCall, reason loop.EndReason) error {
	locked, err := tx.Session(background(), s.ID) // 先锁自身会话行再读子会话, 与子会话投递串行
	if err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	stopping := reason == loop.EndStop || locked.Stopping()
	parts := make([]loop.Part, 0, len(batch))
	for _, b := range batch {
		if r := b.Outcome(); r != nil { // 含已到达但尚未过 PostToolUse 的结果, 保留内容不丢失
			parts = append(parts, loop.ResultPart(b.Call.ID, *r))
			continue
		}
		note := loop.Unfinished(fmt.Sprintf("the round ended: %s", reason)) + " The child session is not affected; its result arrives as a task notification."
		if stopping {
			note = loop.Unfinished("the round was stopped") + " The child session was stopped with it; its result stays in its own history, read it with SessionTrace."
		}
		parts = append(parts, loop.ResultPart(b.Call.ID, loop.ToolResult{Output: note, IsError: true}))
	}
	parts = append(parts, loop.AttachParts(batch)...)
	seq, err := tx.NextSeq(background(), s.ID)
	if err != nil {
		return err
	}
	if _, err := h.appendMessageOut(tx, s.ID, seq, loop.Message{Role: "user", Parts: parts}); err != nil {
		return err
	}
	if stopping {
		return nil
	}
	notified := map[int64]bool{}
	for _, b := range batch {
		if b.Outcome() != nil || b.Waiting == nil || b.Waiting.Kind != waitSessions {
			continue
		}
		for _, id := range b.Waiting.IDs {
			if notified[id] {
				continue
			}
			child, err := tx.Session(background(), id)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if child.Status != session.Stopped || child.Stopping() {
				continue
			}
			notified[id] = true
			if err := h.oweChildNotification(tx, s.ID, child); err != nil {
				return err
			}
		}
	}
	return nil
}

func endErr(reason loop.EndReason) error {
	switch reason {
	case loop.EndTimeout:
		return errors.New("timed out")
	case loop.EndStop:
		return errors.New("stopped")
	}
	return nil
}

// suspend 持久化挂起批次并挂载截止定时器; 已就绪的等待点在后续激活时由 resolveWaits 合成.
func (u *unit) suspend(tctx context.Context, s *session.Session, res loop.Result) {
	h := u.h
	batch := res.Batch
	if tctx.Err() != nil {
		// 批次执行期间到达超时, stop 或关闭时跳过挂起; stop 场景先将已完成结果落盘.
		if errors.Is(context.Cause(tctx), loop.ErrStop) {
			u.closeBatchForStop(s, batch)
			return
		}
		u.abandonedBatch(tctx, s, batch)
		return
	}
	raw, _ := json.Marshal(batch)
	stopping := false
	err := backoff.Do(background(), writeRetry, func(int) error {
		err := h.st.InTx(background(), func(tx *store.Tx) error {
			if _, err := u.hold(tx, "batch"); err != nil {
				return err
			}
			return tx.SetBatch(background(), s.ID, raw)
		})
		if errors.Is(err, errCutOff) {
			return backoff.Permanent(err) // 单元已被 stop 放弃, 批次归 finishStop 收尾
		}
		stopping = errors.Is(err, store.ErrStopping)
		if stopping {
			return nil
		}
		return err
	})
	if errors.Is(err, errCutOff) {
		return
	}
	if stopping {
		// stop 已在执行期间开始但尚未轮到本会话, 先落盘已完成结果以防丢失.
		u.closeBatchForStop(s, batch)
		return
	}
	if err != nil {
		// 挂起批次写库重试用尽时按 API 错误直接结束本轮.
		slog.Error("save the suspended batch, retries exhausted; ending the round as an API error", "session", s.ID, "err", err)
		u.endDirect(s, batch, loop.EndAPIError, err)
		return
	}
	// 顺序不可颠倒: 先注销 cancel 再检查 tctx, 确保注销前到达的取消被下方检查捕获, 注销后到达的由唤醒链路接管.
	u.setCancel(nil)
	if tctx.Err() != nil {
		u.abandonedBatch(tctx, s, batch) // 批次已落库, stop 场景由 stopOne 从库中收尾
		return
	}
	fresh, err := h.st.Session(background(), s.ID)
	if err != nil {
		return
	}
	h.armDeadline(fresh)
}

// abandonedBatch 处理挂起阶段已取消的轮: 超时直接结束, stop 交由 stopOne, 关闭留待重启矫正.
func (u *unit) abandonedBatch(tctx context.Context, s *session.Session, batch []loop.BatchCall) {
	if errors.Is(context.Cause(tctx), context.DeadlineExceeded) {
		u.endSuspended(s, batch, loop.EndTimeout)
	}
}

// closeBatchForStop 在 stop 中断且挂起批次尚未落库时幂等补写批次结果, 避免内存中已完成结果丢失.
func (u *unit) closeBatchForStop(s *session.Session, batch []loop.BatchCall) {
	h := u.h
	err := backoff.Do(background(), writeRetry, func(int) error {
		err := h.st.InTx(background(), func(tx *store.Tx) error {
			cur, err := u.hold(tx, "batch results")
			if err != nil {
				return err
			}
			if len(batch) > 0 {
				if done, err := tx.ToolResultExists(background(), s.ID, batch[0].Call.ID, cur.Round); err != nil || done {
					return err
				}
			}
			return h.abandonBatch(tx, s, batch, loop.EndStop)
		})
		if errors.Is(err, errCutOff) {
			return backoff.Permanent(err) // 单元已被 stop 放弃, 由 stop 收尾补齐
		}
		return err
	})
	if errors.Is(err, errCutOff) {
		return
	}
	if err != nil {
		slog.Error("write the batch's tool results on stop, retries exhausted; results lost", "session", s.ID, "err", err)
		return
	}
}
