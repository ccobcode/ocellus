package store

import (
	"context"
	"errors"
	"time"
)

// Schedule 为会话定时任务; Cron 为空 (ScheduleWakeup) 或 Recurring 为 false 时为一次性任务.
type Schedule struct {
	ID          int64     `json:"id"`
	SessionID   int64     `json:"session_id"`
	WorkspaceID int64     `json:"workspace_id"`
	Cron        string    `json:"cron"`
	Prompt      string    `json:"prompt"`
	Reason      string    `json:"reason,omitempty"`
	Recurring   bool      `json:"recurring"`
	NextAt      time.Time `json:"next_at"`
	Fired       int       `json:"fired"`
	CreatedAt   time.Time `json:"created_at"`
}

var ErrTooManySchedules = errors.New("this workspace has too many schedules; delete unused ones first")

const scheduleCols = `id, session_id, workspace_id, cron, prompt, reason, recurring, next_at, fired, created_at`

func scanSchedule(r Scanner) (Schedule, error) {
	var s Schedule
	err := r.Scan(&s.ID, &s.SessionID, &s.WorkspaceID, &s.Cron, &s.Prompt, &s.Reason, &s.Recurring, &s.NextAt, &s.Fired, &s.CreatedAt)
	return s, err
}

// CreateSchedule 在写事务内校验工作空间定时数量上限 limit 后插入, 达到上限返回 ErrTooManySchedules.
func (s *Store) CreateSchedule(ctx context.Context, sc *Schedule, limit int) error {
	return s.InTx(ctx, func(tx *Tx) error {
		var n int
		if err := tx.q.QueryRowContext(ctx, `SELECT count(*) FROM agent_schedules WHERE workspace_id=$1`, sc.WorkspaceID).Scan(&n); err != nil {
			return err
		}
		if n >= limit {
			return ErrTooManySchedules
		}
		if err := tx.q.QueryRowContext(ctx, `
INSERT INTO agent_schedules (session_id, workspace_id, cron, prompt, reason, recurring, next_at) VALUES ($1,$2,$3,$4,$5,$6,$7)
RETURNING id, created_at`, sc.SessionID, sc.WorkspaceID, sc.Cron, sc.Prompt, sc.Reason, sc.Recurring, sc.NextAt).Scan(&sc.ID, &sc.CreatedAt); err != nil {
			return err
		}
		tx.touch(sc.SessionID, AspectSchedules)
		return nil
	})
}

func (s *Store) Schedules(ctx context.Context, sessionID int64) ([]Schedule, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+scheduleCols+` FROM agent_schedules WHERE session_id=$1 ORDER BY next_at, id`, sessionID)
	return Collect([]Schedule{}, rows, err, scanSchedule)
}

func (s *Store) Schedule(ctx context.Context, id int64) (*Schedule, error) {
	sc, err := scanSchedule(s.q.QueryRowContext(ctx, `SELECT `+scheduleCols+` FROM agent_schedules WHERE id=$1`, id))
	if err != nil {
		return nil, NotFound(err)
	}
	return &sc, nil
}

// DueSchedules 按触发时间升序列出 next_at <= now 的到期定时, 排除回收站会话 (恢复后按单次补触发).
func (s *Store) DueSchedules(ctx context.Context, now time.Time) ([]Schedule, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+scheduleCols+` FROM agent_schedules WHERE next_at <= $1
AND NOT EXISTS (SELECT 1 FROM agent_sessions s WHERE s.id = agent_schedules.session_id AND s.deleted_at IS NOT NULL) ORDER BY next_at, id`, now)
	return Collect(nil, rows, err, scanSchedule)
}

func (s *Store) DeleteSchedule(ctx context.Context, id int64) error {
	return s.touchOne(ctx, AspectSchedules, `DELETE FROM agent_schedules WHERE id=$1 RETURNING session_id`, id)
}

// FireSchedule 以 next_at == sc.NextAt 作为 CAS 条件推进循环定时或删除一次性定时 (next 为 nil), 并发重复触发返回 false.
func (s *Store) FireSchedule(ctx context.Context, sc Schedule, next *time.Time) (bool, error) {
	var ids []int64
	var err error
	if next == nil {
		ids, err = s.touchReturned(ctx, AspectSchedules, `DELETE FROM agent_schedules WHERE id=$1 AND next_at=$2 RETURNING session_id`, sc.ID, sc.NextAt)
	} else {
		ids, err = s.touchReturned(ctx, AspectSchedules, `UPDATE agent_schedules SET next_at=$3, fired=fired+1, updated_at=now() WHERE id=$1 AND next_at=$2 RETURNING session_id`, sc.ID, sc.NextAt, *next)
	}
	return len(ids) > 0, err
}
