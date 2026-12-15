package hook

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
)

// MotiveSync 将单个组织的流水批次投递给 Motive; 连续失败 motiveMaxAttempts 次后纯投影行折为整体重同步,
// 不可折叠的信号与归并行随重同步再失败至 motiveDeadAttempts 次后丢弃 (流水仍保留), 不再阻塞该组织的投影.
type MotiveSync interface {
	Sync(ctx context.Context, organizationID int64, batch MotiveBatch) error
	// Ping 发送空批次探测 Motive 是否恢复.
	Ping(ctx context.Context, organizationID int64) error
}

// MotiveBatch 是单组织的投递批次; Resync 为真时按当前状态全量重建投影.
type MotiveBatch struct {
	Resync  bool
	Entries []journal.Committed
}

var (
	// ErrMotiveAbsent 表示 Motive 未运行; 该组织待投行折叠为延迟重同步, 探测恢复后提前触发.
	ErrMotiveAbsent = errors.New("the motive plugin is not running")
	// ErrOrganizationGone 表示组织已删除, 丢弃该组织的全部待投行.
	ErrOrganizationGone = errors.New("the organization no longer exists")
)

const (
	motiveBatch        = 500
	motiveMaxAttempts  = 8
	motiveDeadAttempts = 16
	// MotiveWait 是会话写工具返回前等待 Motive 投递的超时上限.
	MotiveWait = 2 * time.Second
)

// unprojected 列出不进入 Motive 投影的字段; 仅改动这些字段的 updated 不入队.
var unprojected = map[journal.Kind]map[string]bool{
	journal.KindResource: {"route": true, "summary": true, "remark": true, "extra": true},
	journal.KindFinding:  {"body_md": true, "boundaries": true, "remark": true},
}

func motiveRoute(e journal.Entry) bool {
	switch e.Kind {
	case journal.KindHost, journal.KindAsset:
		return true
	case journal.KindResource, journal.KindFinding:
		return e.Op != journal.OpUpdated || projected(e)
	case journal.KindSurvey:
		return (e.Op == journal.OpReported || e.Op == journal.OpFinished) && e.OrganizationID > 0
	case journal.KindProbe:
		return e.Op == journal.OpFinished && e.OrganizationID > 0
	}
	return false
}

// MotiveAudience 在写入事务内查询主机所属成员组织, 用于将全局主机/资产流水扇出给各成员组织.
type MotiveAudience interface {
	HostOrganizationsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (map[int64][]int64, error)
}

func motiveAudience(a MotiveAudience) func(context.Context, *journal.Tx, []journal.Entry) ([][]int64, error) {
	return func(ctx context.Context, tx *journal.Tx, entries []journal.Entry) ([][]int64, error) {
		out := make([][]int64, len(entries))
		if a == nil {
			return out, nil
		}
		hosts := make([]int64, len(entries))
		var ids []int64
		for i, e := range entries {
			if hosts[i] = entryHost(e); hosts[i] > 0 {
				ids = append(ids, hosts[i])
			}
		}
		if len(ids) == 0 {
			return out, nil
		}
		members, err := a.HostOrganizationsTx(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
		for i, h := range hosts {
			out[i] = members[h]
		}
		return out, nil
	}
}

func entryHost(e journal.Entry) int64 {
	switch e.Kind {
	case journal.KindHost:
		if e.Op == journal.OpMerged {
			return detailID(e.Detail, "into")
		}
		id, _ := strconv.ParseInt(e.EntityID, 10, 64)
		return id
	case journal.KindAsset:
		return detailID(e.Detail, "host_id")
	}
	return 0
}

func detailID(d map[string]any, key string) int64 {
	switch v := d[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		id, _ := strconv.ParseInt(v, 10, 64)
		return id
	}
	return 0
}

// projected 报告 updated 条目是否改动了投影字段; 缺失 fields 时按已改动处理.
func projected(e journal.Entry) bool {
	fields, _ := e.Detail["fields"].([]any)
	if len(fields) == 0 {
		return true
	}
	for _, f := range fields {
		if name, _ := f.(string); !unprojected[e.Kind][name] {
			return true
		}
	}
	return false
}

// motivePass 领取未退避组织的到期行并按组织串行投递 (边车单并发), 满批返回真.
func (d *Deliverer) motivePass(ctx context.Context, m MotiveSync) bool {
	d.motiveBack(ctx, m)
	rows, err := d.queue.DueOrganizations(ctx, d.motive, d.batch)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("read due motive deliveries failed", "err", err)
		}
		return false
	}
	for rest := rows; len(rest) > 0; {
		n := 1
		for n < len(rest) && rest[n].OrganizationID == rest[0].OrganizationID {
			n++
		}
		if !d.motiveDeliver(ctx, m, rest[0].OrganizationID, rest[:n]) {
			return false
		}
		rest = rest[n:]
	}
	return len(rows) == d.batch
}

// motiveBack 在 Motive 不可用期间按 scan 节流探测恢复, 恢复后将延迟重同步提前到期.
func (d *Deliverer) motiveBack(ctx context.Context, m MotiveSync) {
	if !d.absent.Load() || time.Since(d.pinged) < d.scan {
		return
	}
	d.pinged = time.Now()
	org, err := d.queue.Deferred(ctx, d.motive)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("read the deferred motive resyncs failed", "err", err)
		}
		return
	}
	if org > 0 {
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		err = m.Ping(callCtx, org)
		cancel()
		if err != nil {
			return
		}
		if err := d.queue.Hasten(ctx, d.motive); err != nil {
			if ctx.Err() == nil {
				slog.Warn("bring the deferred motive resyncs forward failed", "err", err)
			}
			return
		}
	}
	d.absent.Store(false)
}

// motiveDeliver 投递单组织批次并按结果确认, 折叠重同步或退避; 停机或队列写入失败返回假.
func (d *Deliverer) motiveDeliver(ctx context.Context, m MotiveSync, org int64, rows []journal.Delivery) bool {
	ids := make([]int64, len(rows))
	var batch MotiveBatch
	attempts := 0
	for i, r := range rows {
		ids[i] = r.ID
		attempts = max(attempts, r.Attempts)
		if r.Entry == nil {
			batch.Resync = true
		} else {
			batch.Entries = append(batch.Entries, *r.Entry)
		}
	}
	attempts++
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	err := m.Sync(callCtx, org, batch)
	cancel()
	if ctx.Err() != nil {
		return false // 停机: 保留待投行供下次启动重投
	}
	var qerr error
	switch {
	case err == nil:
		if qerr = d.queue.Done(ctx, ids); qerr == nil {
			d.absent.Store(false)
			d.settle(org, ids, false)
		}
	case errors.Is(err, ErrMotiveAbsent):
		d.absent.Store(true)
		d.pinged = time.Now()
		if qerr = d.queue.Resync(ctx, d.motive, org, d.resyncRetry, err.Error()); qerr == nil {
			d.settle(org, nil, true)
		}
	case errors.Is(err, ErrOrganizationGone):
		if qerr = d.queue.Drop(ctx, d.motive, org); qerr == nil {
			d.settle(org, nil, true)
		}
	case batch.Resync && attempts >= motiveDeadAttempts && len(batch.Entries) > 0:
		var dead, resync, journalIDs []int64
		for _, r := range rows {
			if r.Entry == nil {
				resync = append(resync, r.ID)
			} else {
				dead, journalIDs = append(dead, r.ID), append(journalIDs, r.Entry.ID)
			}
		}
		slog.Error("motive kept rejecting an organization's signals and merges; they are dropped and the projection rebuild retries alone",
			"organization_id", org, "dropped_journal_ids", journalIDs, "attempts", attempts, "err", err)
		if qerr = d.queue.Done(ctx, dead); qerr == nil {
			d.settle(org, dead, false)
			qerr = d.queue.Retry(ctx, resync, attempts, d.resyncRetry, err.Error())
		}
	case batch.Resync:
		slog.Error("rebuild the motive projection of an organization failed", "organization_id", org, "attempts", attempts, "err", err)
		qerr = d.queue.Retry(ctx, ids, attempts, d.resyncRetry, err.Error())
	case attempts >= motiveMaxAttempts:
		var fold, kept []int64
		for _, r := range rows {
			if folds(r.Entry.Entry) {
				fold = append(fold, r.ID)
			} else {
				kept = append(kept, r.Entry.ID)
			}
		}
		slog.Error("motive delivery failed repeatedly; rebuilding the organization's projection instead, its signals and merges go with it",
			"organization_id", org, "kept_journal_ids", kept, "attempts", attempts, "err", err)
		if qerr = d.queue.Fold(ctx, d.motive, org, fold, 0, err.Error()); qerr == nil {
			d.settle(org, fold, false)
		}
	default:
		slog.Warn("motive delivery failed, retrying", "organization_id", org, "attempts", attempts, "err", err)
		qerr = d.queue.Retry(ctx, ids, attempts, d.backoff(attempts), err.Error())
	}
	if qerr != nil {
		if ctx.Err() == nil {
			slog.Warn("record the motive delivery outcome failed", "organization_id", org, "err", qerr)
		}
		return false
	}
	return true
}

// folds 报告条目能否由重同步代替: 事件信号与主机归并 (需迁移 Motive 侧关系) 保留不折叠.
func folds(e journal.Entry) bool {
	return signalKind(e) == "" && !(e.Kind == journal.KindHost && e.Op == journal.OpMerged)
}

// waiter 跟踪一次 AwaitMotive 等待; pending 读取前完成的投递先记入 early.
type waiter struct {
	org     int64
	pending map[int64]bool
	early   map[int64]bool
	done    chan struct{}
	closed  bool
}

// AwaitMotive 等待组织当前全部待投 Motive 行完成 (至多 within), 由投递协程事件唤醒; Motive 未运行或不可用时立即返回.
func (d *Deliverer) AwaitMotive(ctx context.Context, organizationID int64, within time.Duration) {
	if !d.running.Load() || d.absent.Load() {
		return
	}
	w := &waiter{org: organizationID, early: map[int64]bool{}, done: make(chan struct{})}
	d.mu.Lock()
	d.waiters[w] = struct{}{}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.waiters, w)
		d.mu.Unlock()
	}()
	ids, err := d.queue.Pending(ctx, d.motive, organizationID)
	if err != nil {
		return
	}
	d.mu.Lock()
	w.pending = map[int64]bool{}
	for _, id := range ids {
		if !w.early[id] {
			w.pending[id] = true
		}
	}
	w.early = nil
	if len(w.pending) == 0 {
		w.close()
	}
	d.mu.Unlock()
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-w.done:
	case <-t.C:
	case <-ctx.Done():
	}
}

func (d *Deliverer) settle(org int64, ids []int64, all bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for w := range d.waiters {
		if w.org != org || w.closed {
			continue
		}
		switch {
		case all:
			w.close()
		case w.pending == nil:
			for _, id := range ids {
				w.early[id] = true
			}
		default:
			for _, id := range ids {
				delete(w.pending, id)
			}
			if len(w.pending) == 0 {
				w.close()
			}
		}
	}
}

func (w *waiter) close() {
	if !w.closed {
		w.closed = true
		close(w.done)
	}
}

// motiveActor 映射发起人到 Motive 词表 (user, session, automator).
type motiveActor struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	SessionID int64  `json:"session_id,omitempty"`
	TeamID    int64  `json:"team_id,omitempty"`
	TaskLabel string `json:"task_label,omitempty"`
}

func toMotiveActor(a journal.Actor) motiveActor {
	switch a.Kind {
	case journal.ActorUser:
		return motiveActor{Kind: "user", ID: a.ID}
	case journal.ActorSession:
		return motiveActor{Kind: "session", ID: a.ID, SessionID: a.SessionID(), TeamID: a.TeamID, TaskLabel: a.Label}
	case journal.ActorAutomator:
		return motiveActor{Kind: "automator", ID: a.ID}
	case journal.ActorNode:
		return motiveActor{Kind: "automator", ID: "ocellus:node:" + a.ID}
	}
	return motiveActor{Kind: "automator", ID: "ocellus"}
}
