package notification

import (
	"context"
	"fmt"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
)

// StopGrace 为判定工作停止前须持续空闲的时长：大于 Automator 的 60 秒对账间隔，任务交接的空档不算停止。
const StopGrace = 2 * time.Minute

// Work 为组织的一段工作，IdleAt 为转入空闲的时刻。
type Work struct {
	OrganizationID    int64
	StartedAt, IdleAt time.Time
}

// ObserveWork 按当前仍在工作的组织推进各组织的工作起止记录，返回已持续空闲满 StopGrace、待汇报的工作。
func (s *Service) ObserveWork(ctx context.Context, working []int64) ([]Work, error) {
	if working == nil {
		working = []int64{}
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO notification_work (organization_id) SELECT unnest($1::bigint[])
		ON CONFLICT (organization_id) DO UPDATE SET idle_at = NULL WHERE notification_work.idle_at IS NOT NULL`, working); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE notification_work SET idle_at = now() WHERE idle_at IS NULL AND organization_id <> ALL($1::bigint[])`, working); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT organization_id, started_at, idle_at FROM notification_work WHERE idle_at <= $1 ORDER BY organization_id`, time.Now().Add(-StopGrace))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Work
	for rows.Next() {
		var w Work
		if err := rows.Scan(&w.OrganizationID, &w.StartedAt, &w.IdleAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// CloseWork 了结一段工作并在同一事务内通知汇报；r 为 nil 时只了结。
func (s *Service) CloseWork(ctx context.Context, w Work, organization string, r *Report) error {
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM notification_work WHERE organization_id = $1`, w.OrganizationID); err != nil {
			return err
		}
		if r == nil {
			return nil
		}
		return s.enqueue(ctx, tx, notice{event: EventWorkStopped, key: fmt.Sprintf("work:%d:%d", w.OrganizationID, w.IdleAt.UnixMilli()),
			org: w.OrganizationID, at: w.IdleAt, message: func(locale string) Message { return r.message(locale, organization) }})
	})
	if err != nil {
		return err
	}
	s.poke()
	return nil
}

// ForgetWork 清空工作起止记录；没有渠道订阅工作停止时调用，之后订阅的渠道从新的一段工作算起。
func (s *Service) ForgetWork(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notification_work`)
	return err
}
