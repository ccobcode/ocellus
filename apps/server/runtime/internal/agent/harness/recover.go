package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// Recover 在启动时按序矫正重启前状态: 退役失效会话 -> 续完停止中子树 -> 结束运行中后台 shell -> 自下而上终止执行中与已超时的轮
// (restart 结束原因同 Claude Code 省略 Stop 事件) -> 恢复挂起定时器并唤醒待处理会话 -> 续完挂起的删除与回收站操作.
// 调用顺序: 装配 Plugin -> 注册 hook -> Recover -> 开放入口; retired 为 nil 时仅写入只读标记并保留已有标记.
func (h *Harness) Recover(ctx context.Context, retired Retired) error {
	h.holdWakes(true)
	defer h.holdWakes(false)

	// 1. 同步失效 Role 与 retired 的只读标记并停止活跃子树; 写入失败中止启动.
	if err := h.retireSessions(ctx, retired); err != nil {
		return err
	}

	// 2. 同步续完停止中子树, 避免后台重试与步骤 3 并发.
	roots, err := h.st.StoppingRoots(ctx)
	if err != nil {
		return err
	}
	for _, id := range roots {
		err := backoff.Do(ctx, writeRetry, func(int) error {
			s, err := h.st.Session(ctx, id)
			if err != nil || !s.Stopping() {
				return err
			}
			return h.stopTree(ctx, stopCmd{root: id, run: stopRun(s.StopKind, loop.EndReason(s.StopReason))})
		})
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("resume the stop of session %d after restart: %w", id, err)
		}
	}

	// 后台 shell 位于会话之下须先按 restart 结束; 残留进程在开放入口后异步回收.
	recovered, err := h.recoverShells(ctx)
	if err != nil {
		return err
	}
	defer h.reapRecovered(recovered)

	// 3. 自下而上 (最深优先) 结束执行中与已超时挂起轮, 确保子会话事件先于父会话.
	running, err := h.st.SessionsByStatus(ctx, session.Running)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, s := range running {
		if s.Stopping() || !s.InRound() {
			continue
		}
		expired := s.DeadlineAt != nil && !now.Before(*s.DeadlineAt)
		if s.Phase == session.PhaseRunning {
			end := EndRestart
			if expired {
				end = loop.EndTimeout
			}
			h.terminateLeaf(ctx, s, end)
			continue
		}
		if !expired {
			continue
		}
		var batch []loop.BatchCall
		if err := json.Unmarshal(s.Batch, &batch); err != nil {
			slog.Error("suspended batch is corrupt, left for activation", "session", s.ID, "err", err)
			continue
		}
		_, _ = h.finishRound(ctx, writeRetry, s, h.directEnd(s, batch, loop.EndTimeout, endErr(loop.EndTimeout)))
	}

	// 4. 恢复挂起会话的截止定时器并暂存唤醒, 以便检查等待点是否已就绪.
	suspended, err := h.st.SuspendedSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range suspended {
		if s.Stopping() {
			continue
		}
		if s.DeadlineAt != nil {
			h.scheduleDeadline(s.ID, *s.DeadlineAt)
		}
		h.mu.Lock()
		h.held[s.ID] = true
		h.mu.Unlock()
	}

	// 5. 暂存有待处理工作的会话, 在 holdWakes(false) 时统一唤醒.
	ids, err := h.st.SessionsWithWork(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	for _, id := range ids {
		h.held[id] = true
	}
	h.mu.Unlock()
	h.startScheduler()

	// 6. 续完持久化的删除与移入回收站命令 (见 store.MarkRemoval).
	removals, err := h.st.PendingRemovals(ctx)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(removals)) {
		start := h.startTrash
		if removals[id] == store.RemovalDelete {
			start = h.startDelete
		}
		if _, err := start(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("resume the removal of session %d after restart: %w", id, err)
		}
	}
	return nil
}

// retireSessions 同步失效会话的只读标记 (retired 非 nil 时清除已恢复定义的标记) 并停止其活跃子树.
// 会话行只读标记为后续拒绝输入的唯一依据.
func (h *Harness) retireSessions(ctx context.Context, retired Retired) error {
	all, err := h.st.AllRoles(ctx)
	if err != nil {
		return err
	}
	goneRoles := map[string]string{}
	var gone []string
	for _, r := range all {
		if _, ok := h.catalog.Role(r); !ok {
			goneRoles[r] = ReadOnlyRoleGone
			gone = append(gone, r)
		}
	}
	ids := slices.Sorted(maps.Keys(retired))
	if err := backoff.Do(ctx, writeRetry, func(int) error { return h.st.SyncReadOnly(ctx, retired, goneRoles, retired != nil) }); err != nil {
		return fmt.Errorf("write the sessions' read-only marks: %w", err)
	}
	sessions, err := h.st.SessionsOfRoles(ctx, gone)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		slog.Warn("session's role no longer exists, stopping", "session", s.ID, "role", s.Role)
		if err := backoff.Do(ctx, writeRetry, func(int) error { return h.stop(ctx, s.ID, EndRetired) }); err != nil {
			return fmt.Errorf("stop session %d whose role no longer exists: %w", s.ID, err)
		}
	}
	for _, id := range ids {
		slog.Warn("session's definition is gone, stopping", "session", id, "read_only", retired[id])
		if err := backoff.Do(ctx, writeRetry, func(int) error { return h.stop(ctx, id, EndRetired) }); err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("stop retired session %d: %w", id, err)
		}
	}
	return nil
}

// RetireSessions 用于动态卸载插件后的运行时退役; 调用方须先更新 Catalog, 过程正常唤醒等待中的父会话.
func (h *Harness) RetireSessions(ctx context.Context, retired Retired) error {
	return h.retireSessions(ctx, retired)
}

// holdWakes 在矫正期间暂存唤醒, 避免父会话先于子会话完成矫正而启动.
func (h *Harness) holdWakes(on bool) {
	h.mu.Lock()
	if on {
		h.holding = true
		h.mu.Unlock()
		return
	}
	h.holding = false
	ids := make([]int64, 0, len(h.held))
	for id := range h.held {
		ids = append(ids, id)
	}
	h.held = map[int64]bool{}
	h.mu.Unlock()
	for _, id := range ids {
		h.wake(id)
	}
}

// terminateLeaf 终止重启遗留的叶子执行轮, 同事务补齐悬空工具调用结果并按 writeRetry 重试.
func (h *Harness) terminateLeaf(ctx context.Context, s *session.Session, reason loop.EndReason) {
	why := whyRestart
	if reason == loop.EndTimeout {
		why = whyRestartTimeout
	}
	_, _ = h.finishRound(ctx, writeRetry, s, End{Round: s.CurrentRound(), Reason: reason, Err: endErr(reason),
		Pre: func(tx *store.Tx) (written, error) { return h.danglingResults(tx, s, why) }})
}
