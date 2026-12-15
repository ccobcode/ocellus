package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

var ErrTooManyShells = errors.New("too many background shells are running")

const shellCols = `id, session_id, workspace_id, tool_use_id, command, description, monitor, status, end_reason, exit_code, output_purged, created_at, ended_at`

func scanShell(r Scanner) (*session.Shell, error) {
	var sh session.Shell
	var exit sql.NullInt32
	var ended sql.NullTime
	if err := r.Scan(&sh.ID, &sh.SessionID, &sh.WorkspaceID, &sh.ToolUseID, &sh.Command, &sh.Description, &sh.Monitor, &sh.Status, &sh.EndReason, &exit, &sh.OutputPurged, &sh.CreatedAt, &ended); err != nil {
		return nil, NotFound(err)
	}
	if exit.Valid {
		code := int(exit.Int32)
		sh.ExitCode = &code
	}
	if ended.Valid {
		sh.EndedAt = &ended.Time
	}
	return &sh, nil
}

// CreateShell 在写事务内校验工作空间运行中后台 shell 上限 maxRunning (超限返回 ErrTooManyShells), 写入记录并同步会话状态.
func (tx *Tx) CreateShell(ctx context.Context, sh *session.Shell, maxRunning int) error {
	var running int
	if err := tx.q.QueryRowContext(ctx, `SELECT count(*) FROM agent_shells WHERE workspace_id=$1 AND status='running'`, sh.WorkspaceID).Scan(&running); err != nil {
		return err
	}
	if running >= maxRunning {
		return ErrTooManyShells
	}
	created, err := scanShell(tx.q.QueryRowContext(ctx, `
INSERT INTO agent_shells (session_id, workspace_id, tool_use_id, command, description, monitor) VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+shellCols,
		sh.SessionID, sh.WorkspaceID, sh.ToolUseID, sh.Command, sh.Description, sh.Monitor))
	if err != nil {
		return err
	}
	*sh = *created
	tx.touch(sh.SessionID, AspectShells)
	return tx.syncStatus(ctx, sh.SessionID)
}

func (s *Store) Shell(ctx context.Context, id int64) (*session.Shell, error) {
	return scanShell(s.q.QueryRowContext(ctx, `SELECT `+shellCols+` FROM agent_shells WHERE id=$1`, id))
}

func (s *Store) SessionShells(ctx context.Context, sessionID int64) ([]*session.Shell, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+shellCols+` FROM agent_shells WHERE session_id=$1 ORDER BY id DESC`, sessionID)
	return Collect([]*session.Shell{}, rows, err, scanShell)
}

func (s *Store) RunningShells(ctx context.Context, sessionID int64) ([]*session.Shell, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+shellCols+` FROM agent_shells WHERE session_id=$1 AND status='running' ORDER BY id`, sessionID)
	return Collect(nil, rows, err, scanShell)
}

func (s *Store) AllRunningShells(ctx context.Context) ([]*session.Shell, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+shellCols+` FROM agent_shells WHERE status='running' ORDER BY id`)
	return Collect(nil, rows, err, scanShell)
}

// EndShell 幂等结束运行中的后台 shell 并同步会话状态; 已结束时返回 nil.
func (tx *Tx) EndShell(ctx context.Context, id int64, reason string, exit *int) (*session.Shell, error) {
	sh, err := scanShell(tx.q.QueryRowContext(ctx, `
UPDATE agent_shells SET status='ended', end_reason=$2, exit_code=$3, ended_at=now(), updated_at=now() WHERE id=$1 AND status='running' RETURNING `+shellCols, id, reason, exit))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tx.touch(sh.SessionID, AspectShells)
	return sh, tx.syncStatus(ctx, sh.SessionID)
}

// ExpiredShellOutputs 列出工作空间超出最近 keep 条保留上限且尚未回收输出文件的已结束 shell id.
func (s *Store) ExpiredShellOutputs(ctx context.Context, workspaceID int64, keep int) ([]int64, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT id FROM agent_shells WHERE workspace_id=$1 AND status='ended' AND NOT output_purged ORDER BY id DESC OFFSET $2`, workspaceID, keep)
	return Collect(nil, rows, err, ScanValue[int64])
}

func (s *Store) MarkShellOutputsPurged(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.q.ExecContext(ctx, `UPDATE agent_shells SET output_purged=TRUE WHERE id = ANY($1)`, ids)
	return err
}

func (s *Store) ExistingShells(ctx context.Context, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q.QueryContext(ctx, `SELECT id FROM agent_shells WHERE id = ANY($1)`, ids)
	found, err := Collect(nil, rows, err, ScanValue[int64])
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(found))
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}
