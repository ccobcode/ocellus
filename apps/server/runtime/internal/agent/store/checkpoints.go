package store

import (
	"context"
	"time"
)

// Checkpoint 记录一轮开始时工作空间影子仓库的提交快照.
type Checkpoint struct {
	Seq       int       `json:"seq"`
	Commit    string    `json:"commit"`
	CreatedAt time.Time `json:"created_at"`
}

// RecordCheckpoint 按 (session_id, seq) 幂等记录检查点.
func (s *Store) RecordCheckpoint(ctx context.Context, sessionID int64, seq int, commit string) error {
	_, err := s.q.ExecContext(ctx, `INSERT INTO agent_checkpoints (session_id, seq, commit_hash) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, sessionID, seq, commit)
	return err
}

func (s *Store) Checkpoints(ctx context.Context, sessionID int64) ([]Checkpoint, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT seq, commit_hash, created_at FROM agent_checkpoints WHERE session_id=$1 ORDER BY seq`, sessionID)
	return Collect([]Checkpoint{}, rows, err, func(r Scanner) (Checkpoint, error) {
		var c Checkpoint
		err := r.Scan(&c.Seq, &c.Commit, &c.CreatedAt)
		return c, err
	})
}

// CheckpointCommits 返回工作空间全部会话 (含回收站) 检查点引用的去重提交哈希.
func (s *Store) CheckpointCommits(ctx context.Context, workspaceID int64) ([]string, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT DISTINCT c.commit_hash FROM agent_checkpoints c JOIN agent_sessions s ON s.id = c.session_id WHERE s.workspace_id=$1`, workspaceID)
	return Collect([]string{}, rows, err, ScanValue[string])
}

// WorkspaceBusy 检查工作空间是否存在运行中会话或后台 shell.
func (s *Store) WorkspaceBusy(ctx context.Context, workspaceID int64) (bool, error) {
	var busy bool
	err := s.q.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM agent_sessions WHERE workspace_id=$1 AND status='running')
    OR EXISTS (SELECT 1 FROM agent_shells sh JOIN agent_sessions a ON a.id = sh.session_id WHERE a.workspace_id=$1 AND sh.status='running')`, workspaceID).Scan(&busy)
	return busy, err
}

// CopyHistory 复制会话 from 中 seq < before 的消息, 检查点及对应 agent_rounds 至会话 to (未结束轮按末条消息时间以 stop 封口), 并复制失败记录.
func (s *Store) CopyHistory(ctx context.Context, from, to int64, before int) (int, error) {
	res, err := s.q.ExecContext(ctx, `
INSERT INTO agent_messages (session_id, seq, round, role, kind, parts, meta, created_at)
SELECT $2, seq, round, role, kind, parts, meta, created_at FROM agent_messages WHERE session_id=$1 AND seq < $3`, from, to, before)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.q.ExecContext(ctx, `
INSERT INTO agent_rounds (session_id, round, kind, started_at, ended_at, end_reason, stop_hook_fired)
SELECT $2, r.round, r.kind, r.started_at,
  COALESCE(r.ended_at, (SELECT max(m.created_at) FROM agent_messages m WHERE m.session_id=$2 AND m.round=r.round)),
  CASE WHEN r.ended_at IS NULL THEN 'stop' ELSE r.end_reason END, r.stop_hook_fired
FROM agent_rounds r
WHERE r.session_id=$1 AND r.round <= (SELECT COALESCE(max(round), 0) FROM agent_messages WHERE session_id=$2)`, from, to); err != nil {
		return 0, err
	}
	if _, err := s.q.ExecContext(ctx, `
UPDATE agent_sessions AS t SET round = (SELECT COALESCE(max(round), 0) FROM agent_rounds WHERE session_id=$2),
  error = f.error, error_model = f.error_model, errored_at = f.errored_at
FROM agent_sessions AS f WHERE f.id=$1 AND t.id=$2`, from, to); err != nil {
		return 0, err
	}
	s.touch(to, AspectRow)
	if _, err := s.q.ExecContext(ctx, `
INSERT INTO agent_checkpoints (session_id, seq, commit_hash, created_at)
SELECT $2, seq, commit_hash, created_at FROM agent_checkpoints WHERE session_id=$1 AND seq < $3`, from, to, before); err != nil {
		return 0, err
	}
	return int(n), nil
}
