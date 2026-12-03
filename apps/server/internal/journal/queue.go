package journal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Queue 管理持久订阅者的出箱投递 (至少一次语义): 单进程内每订阅者独占一个投递协程, 投完删除, 崩溃后重启重投.
type Queue struct{ db *sql.DB }

func NewQueue(db *sql.DB) *Queue { return &Queue{db: db} }

// Delivery 是一条到期的待投递行. Entry 为 nil 时是这个组织的整体重同步.
type Delivery struct {
	ID             int64
	Subscriber     string
	OrganizationID int64
	Attempts       int
	Entry          *Committed
}

// dueCols 列顺序须与 scanEntry 一致 (重同步行条目列填零值).
const dueCols = `COALESCE(j.id, 0), COALESCE(j.organization_id, 0), COALESCE(j.kind, ''), COALESCE(j.entity_id, ''), COALESCE(j.op, ''),
	COALESCE(j.actor_kind, ''), COALESCE(j.actor_id, ''), COALESCE(j.actor_team_id, 0), COALESCE(j.actor_label, ''),
	COALESCE(j.detail, '{}'::jsonb), COALESCE(j.created_at, now())`

// Due 读取到期行 (按组织与 ID 升序), 各行独立退避.
func (q *Queue) Due(ctx context.Context, subscriber string, limit int) ([]Delivery, error) {
	return q.due(ctx, subscriber, limit, "")
}

// DueOrganizations 同 Due, 但跳过存在任一退避中行的组织以保证同组织保序投递.
func (q *Queue) DueOrganizations(ctx context.Context, subscriber string, limit int) ([]Delivery, error) {
	return q.due(ctx, subscriber, limit, `
		AND NOT EXISTS (SELECT 1 FROM journal_deliveries b
			WHERE b.subscriber = d.subscriber AND b.organization_id = d.organization_id AND b.next_attempt_at > now())`)
}

func (q *Queue) due(ctx context.Context, subscriber string, limit int, gate string) ([]Delivery, error) {
	rows, err := q.db.QueryContext(ctx, `
		SELECT `+dueCols+`, d.id, d.organization_id, d.attempts, d.journal_id IS NULL
		FROM journal_deliveries d LEFT JOIN journal j ON j.id = d.journal_id
		WHERE d.subscriber = $1 AND d.next_attempt_at <= now()`+gate+`
		ORDER BY d.organization_id, d.id
		LIMIT $2`, subscriber, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		d := Delivery{Subscriber: subscriber}
		var resync bool
		c, err := scanEntry(rows.Scan, &d.ID, &d.OrganizationID, &d.Attempts, &resync)
		if err != nil {
			return nil, err
		}
		if !resync {
			d.Entry = &c
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (q *Queue) Done(ctx context.Context, ids []int64) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM journal_deliveries WHERE id = ANY($1)`, ids)
	return err
}

func (q *Queue) Retry(ctx context.Context, ids []int64, attempts int, delay time.Duration, cause string) error {
	_, err := q.db.ExecContext(ctx, `
		UPDATE journal_deliveries SET attempts = $2, next_attempt_at = now() + $3::float8 * interval '1 second', last_error = $4
		WHERE id = ANY($1)`, ids, attempts, delay.Seconds(), clip(cause))
	return err
}

// Resync 将该组织全部普通待投递行折叠为单条重同步行; 已有未到期重同步行时保持其到期时刻.
func (q *Queue) Resync(ctx context.Context, subscriber string, organizationID int64, delay time.Duration, cause string) error {
	return q.resync(ctx, subscriber, organizationID, nil, delay, cause)
}

// Fold 同 Resync, 仅折叠 ids 指定的普通行.
func (q *Queue) Fold(ctx context.Context, subscriber string, organizationID int64, ids []int64, delay time.Duration, cause string) error {
	if ids == nil {
		ids = []int64{}
	}
	return q.resync(ctx, subscriber, organizationID, ids, delay, cause)
}

func (q *Queue) resync(ctx context.Context, subscriber string, organizationID int64, ids []int64, delay time.Duration, cause string) error {
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM journal_deliveries
		WHERE subscriber = $1 AND organization_id = $2 AND journal_id IS NOT NULL AND ($3::bigint[] IS NULL OR id = ANY($3))`,
		subscriber, organizationID, ids); err != nil {
		return fmt.Errorf("journal: drop deliveries folded into a resync: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO journal_deliveries (subscriber, organization_id, next_attempt_at, last_error)
		VALUES ($1, $2, now() + $3::float8 * interval '1 second', $4)
		ON CONFLICT (subscriber, organization_id) WHERE journal_id IS NULL DO UPDATE SET
			next_attempt_at = CASE WHEN journal_deliveries.next_attempt_at <= now() THEN EXCLUDED.next_attempt_at
				ELSE journal_deliveries.next_attempt_at END,
			last_error = EXCLUDED.last_error`, subscriber, organizationID, delay.Seconds(), clip(cause)); err != nil {
		return fmt.Errorf("journal: insert a resync delivery: %w", err)
	}
	return tx.Commit()
}

// Deferred 返回最早到期且尚未到期的重同步行所属组织 ID (无则返回 0).
func (q *Queue) Deferred(ctx context.Context, subscriber string) (int64, error) {
	var org int64
	err := q.db.QueryRowContext(ctx, `
		SELECT organization_id FROM journal_deliveries
		WHERE subscriber = $1 AND journal_id IS NULL AND next_attempt_at > now()
		ORDER BY next_attempt_at LIMIT 1`, subscriber).Scan(&org)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return org, err
}

// Hasten 将订阅者全部未到期重同步行提前为立即可投.
func (q *Queue) Hasten(ctx context.Context, subscriber string) error {
	_, err := q.db.ExecContext(ctx, `
		UPDATE journal_deliveries SET next_attempt_at = now()
		WHERE subscriber = $1 AND journal_id IS NULL AND next_attempt_at > now()`, subscriber)
	return err
}

func (q *Queue) Drop(ctx context.Context, subscriber string, organizationID int64) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM journal_deliveries WHERE subscriber = $1 AND organization_id = $2`, subscriber, organizationID)
	return err
}

func (q *Queue) Pending(ctx context.Context, subscriber string, organizationID int64) ([]int64, error) {
	rows, err := q.db.QueryContext(ctx, `
		SELECT id FROM journal_deliveries WHERE subscriber = $1 AND organization_id = $2 ORDER BY id`, subscriber, organizationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func clip(s string) string {
	const limit = 2000
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "")
}
