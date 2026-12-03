package store

import (
	"context"
	"encoding/json"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// AppendEvent 写入事件并在提交后唤醒 WatchEvents 观察者; 生命周期事件须与对应状态变更同事务写入.
func (s *Store) AppendEvent(ctx context.Context, e *session.Event) error {
	if err := s.q.QueryRowContext(ctx, `
INSERT INTO agent_events (source, kind, session_id, payload) VALUES ($1,$2,$3,$4) RETURNING id, created_at`,
		e.Source, e.Kind, nullID(e.SessionID), nullJSON(e.Payload)).Scan(&e.ID, &e.CreatedAt); err != nil {
		return err
	}
	s.changed(func(c *Commit) { c.Events = true })
	return nil
}

// AppendWorkspaceEventOnce 在不存在同 (source, kind, workspace_id) 待处理事件时写入一条, 返回是否插入.
func (s *Store) AppendWorkspaceEventOnce(ctx context.Context, source, kind string, workspaceID int64) (bool, error) {
	res, err := s.q.ExecContext(ctx, `
INSERT INTO agent_events (source, kind, payload)
SELECT $1::text, $2::text, json_build_object('workspace_id', $3::bigint)
WHERE NOT EXISTS (SELECT 1 FROM agent_events WHERE source = $1 AND kind = $2 AND payload->>'workspace_id' = $3::bigint::text)`, source, kind, workspaceID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		s.changed(func(c *Commit) { c.Events = true })
	}
	return n > 0, err
}

// Events 按 id 升序读取最早的 limit 条事件; 消费方处理完成后按 id 删除, 避免并发提交乱序漏读.
func (s *Store) Events(ctx context.Context, limit int) ([]session.Event, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT id, source, kind, COALESCE(session_id,0), payload, created_at FROM agent_events ORDER BY id LIMIT $1`, limit)
	return Collect(nil, rows, err, func(r Scanner) (session.Event, error) {
		var e session.Event
		var payload []byte
		err := r.Scan(&e.ID, &e.Source, &e.Kind, &e.SessionID, &payload, &e.CreatedAt)
		e.Payload = json.RawMessage(payload)
		return e, err
	})
}

func (s *Store) DeleteEvent(ctx context.Context, id int64) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM agent_events WHERE id=$1`, id)
	return err
}

func nullID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}
