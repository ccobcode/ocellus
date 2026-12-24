package journal

import (
	"context"
	"log/slog"
	"time"
)

const Retention = 180 * 24 * time.Hour

const (
	retentionFirst = time.Minute
	retentionEvery = 24 * time.Hour
	retentionBatch = 10000
	retentionPause = 100 * time.Millisecond
)

// RunRetention 定时清理超过保留期且无待投递行的流水。
func (w *Writer) RunRetention(ctx context.Context) {
	t := time.NewTimer(retentionFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n, err := w.sweep(ctx, time.Now().Add(-Retention))
		switch {
		case err != nil && ctx.Err() == nil:
			slog.Warn("journal retention sweep failed", "deleted", n, "err", err)
		case err == nil:
			slog.Info("journal retention sweep", "deleted", n)
		}
		t.Reset(retentionEvery)
	}
}

func (w *Writer) sweep(ctx context.Context, before time.Time) (int64, error) {
	var total int64
	for {
		res, err := w.db.ExecContext(ctx, `
			DELETE FROM journal WHERE id IN (
				SELECT j.id FROM journal j
				WHERE j.created_at < $1 AND NOT EXISTS (SELECT 1 FROM journal_deliveries d WHERE d.journal_id = j.id)
				ORDER BY j.id LIMIT $2)`, before, retentionBatch)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < retentionBatch {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(retentionPause):
		}
	}
}
