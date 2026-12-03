package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
	"github.com/ccobcode/ocellus/runtime/internal/event"
)

// 工作空间删除后异步清理会话, 团队, Artifact 与目录 (运行时目录移入回收站); 漏清项由启动时的 reconcileWorkspaces 补齐.

const cleanupTimeout = 15 * time.Minute

// cleanupState 托管模块级后台协程, Close 时统一取消并等待退出.
type cleanupState struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
	wg     sync.WaitGroup
}

// start 启动带 panic 恢复的后台协程; 已关闭时直接忽略.
func (c *cleanupState) start(fn func(ctx context.Context)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if c.cancel == nil {
		c.ctx, c.cancel = context.WithCancel(context.Background())
	}
	c.wg.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic recovered in background cleanup", "panic", r, "stack", string(debug.Stack()))
			}
		}()
		fn(c.ctx)
	})
}

func (c *cleanupState) stop(ctx context.Context) {
	c.mu.Lock()
	c.closed = true
	cancel := c.cancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() { c.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		slog.Warn("workspace cleanup did not exit within its deadline", "err", ctx.Err())
	}
}

// WorkspaceDeleted 记录 workspace.deleted 领域事件并异步清理该工作空间.
func (m *Module) WorkspaceDeleted(workspaceID int64) {
	m.Engine.OnDomainEvent(event.WorkspaceDeleted{WorkspaceID: workspaceID})
	m.changes.Publish(changes.Fact{Topic: changes.TopicWorkspaces, Workspace: workspaceID})
	m.cleanup.start(func(ctx context.Context) { m.cleanupOnce(ctx, workspaceID, toTrash(m.binNow())) })
}

// cleanupOnce 在 cleanupTimeout 内执行单次工作空间清理, 失败仅记日志.
func (m *Module) cleanupOnce(ctx context.Context, workspaceID int64, discard func(path string) error) {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	if err := m.cleanupWorkspace(ctx, workspaceID, discard); err != nil && ctx.Err() == nil {
		slog.Warn("clean up a deleted workspace's sessions and files; reconciled on next start", "workspace", workspaceID, "err", err)
	}
}

// reconcileWorkspaces 启动时后台核对历史 workspace_id: 存在者清理多余后台 shell 输出, 已删除者移入回收站并清库;
// 查询失败, Foreign 归属或全部缺失 (库与运行时目录不匹配) 时跳过清理.
func (m *Module) reconcileWorkspaces() {
	m.cleanup.start(func(ctx context.Context) {
		ids, err := m.Harness.SessionWorkspaces(ctx)
		if err != nil {
			slog.Warn("workspace reconcile: read the workspace ids of sessions", "err", err)
			return
		}
		ids = append(ids, m.Editor.WorkspaceIDs(ctx)...)
		switched, err := m.Engine.TeamWorkspaces(ctx)
		if err != nil {
			slog.Warn("workspace reconcile: read the workspace ids of teams", "err", err)
		}
		ids = append(ids, switched...)
		slices.Sort(ids)
		var missing, foreign []int64
		alive := 0
		for _, id := range slices.Compact(ids) {
			if ctx.Err() != nil {
				return
			}
			ws, err := m.lookupWorkspace(ctx, id)
			if err != nil {
				slog.Warn("workspace reconcile: check whether the workspace exists, skipped", "workspace", id, "err", err)
				continue
			}
			if ws.Foreign {
				foreign = append(foreign, id)
				continue
			}
			if !ws.Exists {
				missing = append(missing, id)
				continue
			}
			alive++
			if err := m.Harness.PurgeShellOutputs(ctx, id); err != nil {
				slog.Warn("workspace reconcile: remove background shell output files", "workspace", id, "err", err)
			}
		}
		if len(foreign) > 0 {
			slog.Warn("workspace reconcile: this database never created these workspaces, their data is left alone", "workspace_ids", foreign)
		}
		if alive == 0 && len(missing) > 0 {
			slog.Warn("workspace reconcile: no referenced workspace exists, likely the database and runtime directory do not match; skipped", "workspace_ids", missing)
			return
		}
		bin := m.binNow()
		for _, id := range missing {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("workspace reconcile: workspace is gone, cleaning up its sessions and data; workspace directory moved", "workspace", id, "to", bin)
			m.cleanupOnce(ctx, id, toTrash(bin))
		}
	})
}

func (m *Module) binNow() string { return filepath.Join(m.trash, time.Now().Format("20060102-150405")) }

// toTrash 将路径移至回收站 bin/<父目录名>/<名>, 路径不存在视为成功.
func toTrash(bin string) func(path string) error {
	return func(path string) error {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		dst := filepath.Join(bin, filepath.Base(filepath.Dir(path)), filepath.Base(path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.Rename(path, dst)
	}
}

// cleanupWorkspace 按序清理顶层会话 (含回收站), 团队, Artifact 与 editor 状态; 任一会话删除失败即中止, 避免数据孤立.
func (m *Module) cleanupWorkspace(ctx context.Context, workspaceID int64, discard func(path string) error) error {
	for {
		sessions, err := m.Harness.Sessions(ctx, store.ListFilter{WorkspaceID: workspaceID, TopLevel: true, WithDeleted: true, Limit: 500})
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			break
		}
		var errs []error
		for _, s := range sessions {
			if err := m.Harness.Delete(ctx, s.ID); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("workspace %d still has %d top-level sessions not deleted: %w", workspaceID, len(errs), errors.Join(errs...))
		}
	}
	if err := m.Engine.ForgetWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	if err := m.Store.DeleteWorkspaceArtifacts(ctx, workspaceID); err != nil {
		return err
	}
	forget := func() error { return m.Editor.Forget(ctx, workspaceID, discard) }
	if m.checkpoints == nil {
		return forget()
	}
	return m.checkpoints.Discard(workspaceID, forget)
}

// pruneCheckpoints 异步回收工作空间检查点仓库的无引用快照 (保留库中仍引用的提交), 同一工作空间串行去重.
func (m *Module) pruneCheckpoints(workspaceID int64) {
	m.pruningMu.Lock()
	defer m.pruningMu.Unlock()
	if _, running := m.pruning[workspaceID]; running {
		m.pruning[workspaceID] = true
		return
	}
	if m.pruning == nil {
		m.pruning = map[int64]bool{}
	}
	m.pruning[workspaceID] = false
	m.cleanup.start(func(ctx context.Context) {
		for {
			keep, err := m.Store.CheckpointCommits(ctx, workspaceID)
			if err == nil {
				err = m.checkpoints.Prune(ctx, workspaceID, keep)
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("prune checkpoints, retried after the next purge", "workspace", workspaceID, "err", err)
			}
			m.pruningMu.Lock()
			again := m.pruning[workspaceID] && ctx.Err() == nil
			if !again {
				delete(m.pruning, workspaceID)
			} else {
				m.pruning[workspaceID] = false
			}
			m.pruningMu.Unlock()
			if !again {
				return
			}
		}
	})
}
