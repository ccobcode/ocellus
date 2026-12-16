package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/prober"
)

const (
	strandedEvery = 15 * time.Second
	strandedGrace = 2 * nodeapi.LeaseTTL
)

// Claim 为节点 nodeID 领取至多 limit 条排队探针, 逐条校验路线, 排除规则与成员闸门并装配任务.
// 路线改道至其他节点时退回队列并退还尝试次数; 装配失败则消耗尝试次数后退回重算.
func (s *Service) Claim(ctx context.Context, nodeID int64, limit int) ([]nodeapi.ProbeTask, error) {
	if limit <= 0 || nodeID <= 0 {
		return nil, nil
	}
	if err := s.sweepDue(ctx); err != nil {
		return nil, err
	}
	claimed, err := s.claim(ctx, nodeID, limit)
	if err != nil {
		return nil, err
	}
	out := []nodeapi.ProbeTask{}
	for _, p := range claimed {
		if task, ok := s.prepare(ctx, p, nodeID); ok {
			out = append(out, task)
		}
	}
	return out, nil
}

func (s *Service) claim(ctx context.Context, executor int64, limit int) ([]Probe, error) {
	cond := "assigned_node_id = $1"
	var out []Probe
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		rows, err := scanProbes(tx.QueryContext(ctx, `
			UPDATE probes SET status = 'running', node_id = NULLIF($1, 0), attempts = attempts + 1,
				lease_expires_at = now() + $3::interval, claimed_at = now(), started_at = COALESCE(started_at, now())
			WHERE id IN (SELECT id FROM probes WHERE status = 'queued' AND `+cond+` ORDER BY id FOR UPDATE SKIP LOCKED LIMIT $2)
			RETURNING `+returningProbe, executor, limit, leaseInterval))
		if err != nil {
			return err
		}
		for _, p := range rows {
			tx.Record(probeEntry(p, journal.OpClaimed, p.originator(), map[string]any{"node_id": p.NodeID, "attempt": p.Attempts}))
		}
		out = rows
		return nil
	})
	return out, err
}

func (s *Service) prepare(ctx context.Context, p Probe, executor int64) (nodeapi.ProbeTask, bool) {
	actor := p.originator()
	resource, err := s.topo.GetResource(ctx, p.ResourceID)
	if err != nil {
		var nf NotFoundError
		if errors.As(err, &nf) {
			s.finishHeld(ctx, actor, p, executor, "the resource was deleted")
			return nodeapi.ProbeTask{}, false
		}
		s.assemblyFailed(ctx, actor, p, executor, fmt.Errorf("read resource %d: %w", p.ResourceID, err))
		return nodeapi.ProbeTask{}, false
	}
	plan, why, err := s.routeStale(ctx, p, resource)
	if err != nil {
		s.assemblyFailed(ctx, actor, p, executor, err)
		return nodeapi.ProbeTask{}, false
	}
	if why != "" {
		next, keep, err := s.rerouteClaimed(ctx, actor, p, executor, resource, &plan, why)
		if err != nil {
			if !errors.As(err, new(LeaseLostError)) {
				s.assemblyFailed(ctx, actor, p, executor, err)
			}
			return nodeapi.ProbeTask{}, false
		}
		if !keep {
			return nodeapi.ProbeTask{}, false
		}
		p = next
	}
	if err := s.gate(ctx, resource); err != nil {
		s.finishHeld(ctx, actor, p, executor, err.Error())
		return nodeapi.ProbeTask{}, false
	}
	if why, err := s.notMember(ctx, resource); err != nil || why != "" {
		if err != nil {
			why = "the membership of the anchored host could not be read: " + err.Error()
		}
		s.finishHeld(ctx, actor, p, executor, why)
		return nodeapi.ProbeTask{}, false
	}
	task, err := s.assembleWireTask(ctx, p, plan, executor)
	var fp string
	if err == nil {
		if cfg, cerr := s.store.EffectiveSettings(ctx, p.OrganizationID); cerr == nil && cfg.MaxKeys > 0 {
			task.Budget.MaxKeys = cfg.MaxKeys
		}
		fp, err = s.resources.Fingerprint(ctx, p.ResourceID)
	}
	if err != nil {
		prober.ZeroResources(&task)
		s.assemblyFailed(ctx, actor, p, executor, err)
		return nodeapi.ProbeTask{}, false
	}
	res, err := s.store.db.ExecContext(ctx, `UPDATE probes SET resource_fingerprint = $3 WHERE id = $1 AND status = 'running' AND `+holder,
		p.ID, executor, fp)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			err = LeaseLostError{ProbeID: p.ID}
		}
	}
	if err != nil {
		prober.ZeroResources(&task)
		slog.Warn("record the resource fingerprint of a claimed probe failed", "probe_id", p.ID, "err", err)
		return nodeapi.ProbeTask{}, false
	}
	return task, true
}

// stickyExecutor 保持抬升计划 (Lifted) 的原锁定公网节点, 避免编号更小的新公网节点上线时触发批量改道.
func (s *Service) stickyExecutor(ctx context.Context, p Probe, plan *RoutePlan) error {
	if !plan.Lifted || p.AssignedNodeID == nil {
		return nil
	}
	nodes, err := s.topo.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.ID == *p.AssignedNodeID && n.Active && n.Online && max(n.NetworkID, publicNetID) == publicNetID {
			id := n.ID
			plan.EntryNodeID, plan.EntryNodeName = &id, n.Name
			return nil
		}
	}
	return nil
}

// routeStale 按当前拓扑重算计划并与落库路线比对, 返回过时原因 (空串表示一致).
func (s *Service) routeStale(ctx context.Context, p Probe, resource ResourceMeta) (RoutePlan, string, error) {
	requested := int64(0)
	if p.RequestedBridgeID != nil {
		requested = *p.RequestedBridgeID
	}
	plan, err := s.plan(ctx, resource, requested)
	if err != nil {
		return RoutePlan{}, "", err
	}
	if !plan.Reachable {
		return plan, "no route is available now: " + plan.Reason, nil
	}
	if err := s.stickyExecutor(ctx, p, &plan); err != nil {
		return RoutePlan{}, "", err
	}
	if sameRoute(p, plan) {
		return plan, "", nil
	}
	return plan, "the route changed", nil
}

func (s *Service) rerouteClaimed(ctx context.Context, actor journal.Actor, p Probe, executor int64, resource ResourceMeta, plan *RoutePlan, why string) (Probe, bool, error) {
	if !plan.Reachable {
		s.finishHeld(ctx, actor, p, executor, fmt.Sprintf("the route is no longer valid (%s) and no route is available: %s", why, plan.Reason))
		return p, false, nil
	}
	keep := plan.EntryNodeID != nil && *plan.EntryNodeID == executor
	var out Probe
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := lockHeldTx(ctx, tx, executor, p.ID)
		if err != nil {
			return err
		}
		reason := ""
		if !keep {
			reason = "rerouted at claim: " + why
		}
		if err := setPlanTx(ctx, tx, cur.ID, *plan, !keep, reason); err != nil {
			return err
		}
		tx.Record(probeEntry(cur, journal.OpRerouted, actor, map[string]any{
			"from": routeDetail(cur.BridgeID, cur.AssignedNodeID), "to": routeDetail(plan.BridgeID, plan.EntryNodeID),
			"cause": "claim: " + why}))
		if !keep {
			tx.Record(probeEntry(cur, journal.OpRequeued, actor, map[string]any{"reason": why, "refund": true, "attempt": max(cur.Attempts-1, 0), "executor": journal.ID(executor)}))
		}
		out, err = getProbeTx(ctx, tx, cur.ID)
		return err
	})
	var inv InvalidError
	if errors.As(err, &inv) {
		s.finishHeld(ctx, actor, p, executor, inv.Msg)
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if !keep {
		s.queued.notify()
	}
	return out, keep, nil
}

func (s *Service) finishHeld(ctx context.Context, actor journal.Actor, p Probe, executor int64, reason string) {
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := lockHeldTx(ctx, tx, executor, p.ID)
		if err != nil {
			return err
		}
		if err := finishTx(ctx, tx, cur.ID, StatusFailed, nil, reason); err != nil {
			return err
		}
		tx.Record(probeEntry(cur, journal.OpFinished, actor, map[string]any{"status": StatusFailed, "reason": reason, "executor": journal.ID(executor)}))
		return nil
	})
	if err != nil && !errors.As(err, new(LeaseLostError)) {
		slog.Warn("fail a claimed probe failed", "probe_id", p.ID, "err", err)
	}
}

func (s *Service) assemblyFailed(ctx context.Context, actor journal.Actor, p Probe, executor int64, cause error) {
	reason := "assemble probe resources failed: " + cause.Error()
	requeued := false
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := lockHeldTx(ctx, tx, executor, p.ID)
		if err != nil {
			return err
		}
		if cur.Attempts >= MaxAttempts {
			msg := fmt.Sprintf("probe #%d failed on all %d attempts: %s", cur.ID, MaxAttempts, reason)
			if err := finishTx(ctx, tx, cur.ID, StatusFailed, nil, msg); err != nil {
				return err
			}
			tx.Record(probeEntry(cur, journal.OpFinished, actor, map[string]any{"status": StatusFailed, "reason": msg, "executor": journal.ID(executor)}))
			return nil
		}
		if err := requeueTx(ctx, tx, cur.ID, reason, false); err != nil {
			return err
		}
		requeued = true
		tx.Record(probeEntry(cur, journal.OpRequeued, actor, map[string]any{"reason": reason, "refund": false, "attempt": cur.Attempts, "executor": journal.ID(executor)}))
		return nil
	})
	if err != nil {
		if !errors.As(err, new(LeaseLostError)) {
			slog.Warn("record a probe assembly failure failed", "probe_id", p.ID, "err", err)
		}
		return
	}
	if requeued {
		if err := s.Replan(ctx, actor, p.ID, "assembly failed"); err != nil {
			slog.Warn("replan a probe after an assembly failure failed", "probe_id", p.ID, "err", err)
		}
		s.queued.notify()
	}
}

func (s *Service) Renew(ctx context.Context, nodeID, probeID int64, progress json.RawMessage) (Probe, error) {
	return s.store.hold(ctx, nodeID, probeID, progress)
}

// Fail 记录执行期故障 (保持待测资源状态不变): 未满 MaxAttempts 退回队列, 否则置为失败.
func (s *Service) Fail(ctx context.Context, nodeID, probeID int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "the node reported a probe failure without a reason"
	}
	requeued := false
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := lockHeldTx(ctx, tx, nodeID, probeID)
		if err != nil {
			return err
		}
		actor := cur.originator()
		if cur.Attempts < MaxAttempts {
			requeued = true
			if err := requeueTx(ctx, tx, cur.ID, reason, false); err != nil {
				return err
			}
			tx.Record(probeEntry(cur, journal.OpRequeued, actor, map[string]any{"reason": reason, "refund": false, "attempt": cur.Attempts, "executor": journal.ID(nodeID)}))
			return nil
		}
		msg := fmt.Sprintf("probe #%d failed on all %d attempts: %s", cur.ID, MaxAttempts, reason)
		if err := finishTx(ctx, tx, cur.ID, StatusFailed, nil, msg); err != nil {
			return err
		}
		tx.Record(probeEntry(cur, journal.OpFinished, actor, map[string]any{"status": StatusFailed, "reason": msg, "executor": journal.ID(nodeID)}))
		return nil
	})
	if err == nil && requeued {
		s.queued.notify()
	}
	return err
}

// Release 将节点持有的探针交还队列并退还尝试次数.
func (s *Service) Release(ctx context.Context, nodeID, probeID int64) error {
	const reason = "released by the node"
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := lockHeldTx(ctx, tx, nodeID, probeID)
		if err != nil {
			return err
		}
		if err := requeueTx(ctx, tx, cur.ID, reason, true); err != nil {
			return err
		}
		tx.Record(probeEntry(cur, journal.OpRequeued, cur.originator(), map[string]any{"reason": reason, "refund": true, "attempt": max(cur.Attempts-1, 0), "executor": journal.ID(nodeID)}))
		return nil
	})
	if err == nil {
		s.queued.notify()
	}
	return err
}

func (s *Service) sweepDue(ctx context.Context) error {
	if last := s.sweptAt.Load(); time.Since(time.Unix(0, last)) >= sweepEvery && s.sweptAt.CompareAndSwap(last, time.Now().UnixNano()) {
		return s.Sweep(ctx)
	}
	return nil
}

// Sweep 回收租约过期的探针: 未满 MaxAttempts 退回队列, 用满则置为失败.
func (s *Service) Sweep(ctx context.Context) error {
	requeued := false
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		rows, err := scanProbes(tx.QueryContext(ctx, `
			UPDATE probes SET
				status = CASE WHEN attempts >= $1 THEN 'failed' ELSE 'queued' END,
				error = CASE WHEN attempts >= $1 THEN $2 ELSE 'lease expired' END,
				finished_at = CASE WHEN attempts >= $1 THEN now() END,
				node_id = NULL, lease_expires_at = NULL
			WHERE status = 'running' AND lease_expires_at < now()
			RETURNING `+returningProbe, MaxAttempts, fmt.Sprintf("lease expired on all %d attempts", MaxAttempts)))
		if err != nil {
			return err
		}
		for _, p := range rows {
			if p.Status == StatusQueued {
				requeued = true
				tx.Record(probeEntry(p, journal.OpRequeued, p.originator(), map[string]any{"reason": "lease expired", "refund": false, "attempt": p.Attempts}))
				continue
			}
			tx.Record(probeEntry(p, journal.OpFinished, p.originator(), map[string]any{"status": StatusFailed, "reason": p.Error}))
		}
		return nil
	})
	if err == nil && requeued {
		s.queued.notify()
	}
	return err
}

func (s *Service) replanStranded(ctx context.Context) error {
	nodes, err := s.topo.ListNodes(ctx)
	if err != nil {
		return err
	}
	queued, err := scanProbes(s.store.db.QueryContext(ctx, `
		SELECT `+probeCols+` FROM probes p WHERE p.status = 'queued' ORDER BY p.id`))
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range stranded(queued, nodes, time.Now()) {
		if err := s.Replan(ctx, p.originator(), p.ID, "stranded"); err != nil {
			errs = append(errs, fmt.Errorf("replan stranded probe %d: %w", p.ID, err))
		}
	}
	return errors.Join(errs...)
}

// stranded 筛选缺失入口节点或目标节点失效/离线超过 strandedGrace 的排队探针.
func stranded(queued []Probe, nodes []OnlineNode, now time.Time) []Probe {
	byID := make(map[int64]OnlineNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var out []Probe
	for _, p := range queued {
		if p.AssignedNodeID == nil {
			out = append(out, p)
			continue
		}
		n, ok := byID[*p.AssignedNodeID]
		if ok && n.Active && (n.Online || (!n.LastSeenAt.IsZero() && now.Sub(n.LastSeenAt) < strandedGrace)) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// RunMaintenance 周期回收过期租约并重算滞留探针, 直到 ctx 取消.
func (s *Service) RunMaintenance(ctx context.Context) {
	tick := time.NewTicker(strandedEvery)
	defer tick.Stop()
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("probe lease sweep failed", "err", err)
		}
		if err := s.replanStranded(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("replan stranded probes failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
