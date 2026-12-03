package agent

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 定期彻底删除回收站中超过 store.TrashRetention 的顶层会话及其子树.

const trashSweepEvery = time.Hour

func (m *Module) sweepTrash() {
	m.cleanup.start(func(ctx context.Context) {
		t := time.NewTicker(trashSweepEvery)
		defer t.Stop()
		for {
			m.purgeExpiredTrash(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}

// purgeExpiredTrash 分页彻底删除到期回收站会话; 单页出现删除失败即结束本轮, 留待下次重试.
func (m *Module) purgeExpiredTrash(ctx context.Context, now time.Time) {
	f := store.ListFilter{TopLevel: true, Deleted: true, DeletedBefore: now.Add(-store.TrashRetention), Limit: store.MaxListLimit}
	purged := 0
	defer func() {
		if purged > 0 {
			slog.Info("trash: purged expired sessions", "count", purged, "retention", store.TrashRetention)
		}
	}()
	for ctx.Err() == nil {
		expired, err := m.Harness.Sessions(ctx, f)
		if err != nil {
			slog.Warn("trash: list expired sessions, retried next pass", "err", err)
			return
		}
		if len(expired) == 0 {
			return
		}
		failed := false
		for _, s := range expired {
			err := m.Harness.Delete(ctx, s.ID)
			switch {
			case err == nil:
				purged++
			case errors.Is(err, harness.ErrNotFound): // 已被工作空间清理等路径先行删除
			case ctx.Err() != nil:
				return
			default:
				failed = true
				slog.Warn("trash: purge session, retried next pass", "session", s.ID, "err", err)
			}
		}
		if failed {
			return
		}
	}
}
