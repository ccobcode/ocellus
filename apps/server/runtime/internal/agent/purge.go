package agent

import (
	"context"

	"github.com/ccobcode/ocellus/runtime/internal/agent/checkpoint"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

const KindSessionPurged = "session.purged"

// SessionPurged 在会话及其子树彻底删除时同事务写入事件表, 至少投递一次.
type SessionPurged struct {
	WorkspaceID int64 `json:"workspace_id"`
	SessionID   int64 `json:"session_id"`
}

func (SessionPurged) EventKind() string { return KindSessionPurged }

// onDelete 作为 Harness.Deps.OnDelete 回调, 在删除事务内写入 session.purged 事件.
func (m *Module) onDelete(ctx context.Context, tx *store.Store, workspaceID int64, ids []int64) error {
	for _, id := range ids {
		if err := m.Engine.EmitDomain(ctx, tx, SessionPurged{WorkspaceID: workspaceID, SessionID: id}); err != nil {
			return err
		}
	}
	return nil
}

// checkpointPort 包装检查点仓库, 在会话彻底删除后触发后台快照回收.
type checkpointPort struct {
	*checkpoint.Store
	m **Module
}

func (p checkpointPort) Release(workspaceID int64) { (*p.m).pruneCheckpoints(workspaceID) }

// Restore 直接在宿主机覆写工作空间目录, 成功后主动通知文件变更.
func (p checkpointPort) Restore(ctx context.Context, workspaceID int64, commit string) (string, error) {
	backup, err := p.Store.Restore(ctx, workspaceID, commit)
	if err == nil {
		(*p.m).Workspaces.FilesChanged(workspaceID)
	}
	return backup, err
}
