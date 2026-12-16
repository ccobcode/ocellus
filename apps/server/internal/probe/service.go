package probe

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// Attribution 为探针回填写入其他领域时的署名: Actor 为 BackfillActor, Executor 为执行节点 ID.
type Attribution struct {
	Actor    journal.Actor
	Executor string
}

const backfillPrefix = "probe:"

// BackfillActor 构造探针回填署名 system:probe:<id>.
func BackfillActor(id int64) journal.Actor {
	return journal.System(backfillPrefix + strconv.FormatInt(id, 10))
}

func BackfillProbeID(a journal.Actor) (int64, bool) {
	if a.Kind != journal.ActorSystem || !strings.HasPrefix(a.ID, backfillPrefix) {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(a.ID, backfillPrefix), 10, 64)
	return id, err == nil && id > 0
}

// Originator 将探针回填署名还原为原探针发起人, 供归属归因与连锁自动探针沿用; 其余署名原样返回.
func (s *Service) Originator(ctx context.Context, a journal.Actor) (journal.Actor, error) {
	id, ok := BackfillProbeID(a)
	if !ok {
		return a, nil
	}
	p, err := s.store.Get(ctx, id)
	var nf NotFoundError
	if errors.As(err, &nf) {
		return a, nil
	}
	if err != nil {
		return journal.Actor{}, err
	}
	return p.originator(), nil
}

const (
	SourceRegistered = "registered"
	SourceDerived    = "derived"
)

type AdmitInput struct {
	NetworkID    int64
	Target       string
	Source       string
	Method       string
	SourceHostID int64
	Remark       string
}

// Admission 返回入组织闸门结论; Skipped 非空表示被排除或平面不可用而略过 (非错误).
type Admission struct {
	Host     *HostNode
	Skipped  string
	Joined   bool
	SurveyID int64
}

type Observed struct {
	AssetID  int64
	Label    string
	Protocol string
	Created  bool
	Changed  bool
}

type Assets interface {
	Admit(ctx context.Context, by Attribution, organizationID int64, in AdmitInput) (Admission, error)
	EnsureLocalPlane(ctx context.Context, by Attribution, organizationID, hostID int64) (NetworkNode, error)
	// EnsurePrivatePlane 创建或复用归属该组织的私网; 归属冲突时返回略过原因.
	EnsurePrivatePlane(ctx context.Context, by Attribution, organizationID int64, key, name, cidr string) (NetworkNode, string, error)
	UpsertHostNetwork(ctx context.Context, by Attribution, organizationID, hostID, networkID int64, localIP string) error
	// RecordObservation 合并写入端点观测并准入主机; 闸门拒绝时返回略过原因.
	RecordObservation(ctx context.Context, by Attribution, organizationID, networkID, sourceHostID int64, ep nodeapi.DiscoveredEndpoint) (Observed, string, error)
	// MergeNetworks 将同组织的私网 source 归并至 target; 归属不符时返回略过原因.
	MergeNetworks(ctx context.Context, by Attribution, organizationID, sourceNetworkID, targetNetworkID int64) (string, error)
}

type Surveys interface {
	Register(ctx context.Context, by Attribution, organizationID, networkID int64, h nodeapi.DiscoveredHost, sourceHostID int64) (Admission, error)
}

// ProbeOutcome 携带资源探测结论; ExpectFingerprint 非空且与现值不一致时放弃应用.
type ProbeOutcome struct {
	Valid             bool
	Summary           string
	HostID            *int64
	ExpectFingerprint string
}

type ExtractedInput struct {
	HostID           *int64
	NetworkID        *int64
	SourceHostID     *int64
	SourceResourceID int64
	Resource         rule.ExtractedResource
}

type Resources interface {
	// LockLiveTx 以 FOR SHARE 锁住存活资源; 已删除时返回 404.
	LockLiveTx(ctx context.Context, tx *journal.Tx, id int64) (ResourceMeta, error)
	Fingerprint(ctx context.Context, id int64) (string, error)
	// RecordProbeOutcome 在指纹匹配 ExpectFingerprint 时应用结论; 指纹不符时 applied 为 false.
	RecordProbeOutcome(ctx context.Context, by Attribution, resourceID int64, o ProbeOutcome) (applied bool, err error)
	// Upsert 按统一去重键写入次生资源并尊重墓碑; 已存在或命中墓碑时 created 为 false.
	Upsert(ctx context.Context, by Attribution, organizationID int64, in ExtractedInput) (id int64, created bool, err error)
	// AnchoredTx 在调用方事务内返回组织中锚定在 hostIDs 上的资源编号 (含已删除行).
	AnchoredTx(ctx context.Context, tx *journal.Tx, organizationID int64, hostIDs []int64) ([]int64, error)
}

type Routes interface {
	PlanResource(ctx context.Context, resourceID, bridgeID int64) (RoutePlan, error)
	Assemble(ctx context.Context, executor int64, plan RoutePlan) ([]nodeapi.Hop, error)
	BridgeState(ctx context.Context, id int64) (generation int64, enabled, found bool, err error)
}

type Organizations interface {
	Exists(ctx context.Context, id int64) (bool, error)
}

type Ports struct {
	Resources     Resources
	Assets        Assets
	Surveys       Surveys
	Routes        Routes
	Organizations Organizations
}

type Service struct {
	store     *store
	topo      Topology
	journal   *journal.Writer
	resources Resources
	assets    Assets
	surveys   Surveys
	routes    Routes
	orgs      Organizations

	queued  signal
	sweptAt atomic.Int64 // 上次领取前 Sweep 的 UnixNano, 全节点共用节拍
}

func NewService(db *sql.DB, topo Topology, w *journal.Writer, p Ports) *Service {
	if topo == nil || w == nil || p.Resources == nil || p.Assets == nil || p.Surveys == nil || p.Routes == nil || p.Organizations == nil {
		panic("probe.NewService: a topology, the journal writer and every port are required")
	}
	return &Service{
		store: newStore(db), topo: topo, journal: w,
		resources: p.Resources, assets: p.Assets, surveys: p.Surveys, routes: p.Routes, orgs: p.Organizations,
	}
}

func (p Probe) originator() journal.Actor {
	return journal.Actor{Kind: journal.ActorKind(p.CreatedByKind), ID: p.CreatedByID, TeamID: p.CreatedByTeamID, Label: p.CreatedByLabel}
}

// probeEntry 构造探针流水条目; probe.finished 附加 resource_id 供下游定位待测资源.
func probeEntry(p Probe, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	if op == journal.OpFinished {
		detail["resource_id"] = p.ResourceID
	}
	return journal.Entry{OrganizationID: p.OrganizationID, Kind: journal.KindProbe, EntityID: journal.ID(p.ID), Op: op, Actor: actor, Detail: detail}
}

func (s *Service) plan(ctx context.Context, resource ResourceMeta, requested int64) (RoutePlan, error) {
	return s.routes.PlanResource(ctx, resource.ID, requested)
}

// gate 校验资源地址与锚定主机是否命中组织排除规则 (规则读取失败时按拒绝处理).
func (s *Service) gate(ctx context.Context, resource ResourceMeta) error {
	targets := []string{}
	if resource.Address != "" {
		host, _, _ := dialer.ResourceAddress(resource.Kind, resource.Address, "")
		targets = uniqueNonEmpty(resource.Address, host)
	}
	if resource.HostID != nil && *resource.HostID > 0 {
		h, err := s.topo.GetHost(ctx, *resource.HostID)
		if err != nil {
			return err
		}
		if h.Key != "" {
			targets = append(targets, h.Key)
		}
	}
	for _, target := range targets {
		m, err := s.topo.MatchExclusion(ctx, resource.OrganizationID, rule.ExclusionActionProbe, target)
		if err != nil {
			return fmt.Errorf("the exclusions could not be read: %w", err)
		}
		if m != nil {
			return organization.Excluded(target, *m)
		}
	}
	return nil
}

// notMember 校验资源锚定的主机仍为该组织成员, 否则返回拒绝原因.
func (s *Service) notMember(ctx context.Context, resource ResourceMeta) (string, error) {
	if resource.HostID == nil || *resource.HostID <= 0 {
		return "", nil
	}
	ok, err := s.topo.IsMember(ctx, resource.OrganizationID, *resource.HostID)
	if err != nil || ok {
		return "", err
	}
	return fmt.Sprintf("host %d is not in the organization: register it again, or clear the resource's host_id", *resource.HostID), nil
}

func uniqueNonEmpty(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// Trigger 经排除规则, 组织成员校验与选路后, 在事务内以 FOR SHARE 锁住存活资源并入队探针 (同资源单飞约束 409).
func (s *Service) Trigger(ctx context.Context, actor journal.Actor, in TriggerInput) (Probe, RoutePlan, error) {
	if in.ResourceID <= 0 {
		return Probe{}, RoutePlan{}, invalidf("resource_id is required")
	}
	resource, err := s.topo.GetResource(ctx, in.ResourceID)
	if err != nil {
		return Probe{}, RoutePlan{}, err
	}
	if err := s.gate(ctx, resource); err != nil {
		return Probe{}, RoutePlan{}, err
	}
	if why, err := s.notMember(ctx, resource); err != nil {
		return Probe{}, RoutePlan{}, err
	} else if why != "" {
		return Probe{}, RoutePlan{}, InvalidError{Msg: why, Key: "probe.hostNotMember"}
	}
	plan, err := s.plan(ctx, resource, in.BridgeID)
	if err != nil {
		return Probe{}, RoutePlan{}, err
	}
	if !plan.Reachable {
		return Probe{}, plan, InvalidError{Msg: plan.Reason, Key: "probe.unreachable"}
	}
	var p Probe
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		live, err := s.resources.LockLiveTx(ctx, tx, resource.ID)
		if err != nil {
			return err
		}
		if in.OnlyUnverified {
			var verified bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM probes WHERE resource_id = $1 AND status = 'succeeded')`, live.ID).Scan(&verified); err != nil {
				return err
			}
			if verified {
				return conflictf("resource %d has already been verified", live.ID)
			}
		}
		p, err = insertProbeTx(ctx, tx, newProbe{OrganizationID: live.OrganizationID, ResourceID: live.ID, ResourceKind: live.Kind,
			Actor: actor, Plan: plan, RequestedID: in.BridgeID, CauseJournalID: in.CauseJournalID, Remark: in.Remark})
		if err != nil {
			return err
		}
		tx.Record(probeEntry(p, journal.OpCreated, actor, map[string]any{
			"resource_id": p.ResourceID, "bridge_id": p.BridgeID, "requested_bridge_id": p.RequestedBridgeID,
			"assigned_node_id": p.AssignedNodeID, "auto": in.CauseJournalID > 0}))
		return nil
	})
	if err != nil {
		return Probe{}, plan, err
	}
	s.queued.notify()
	return p, plan, nil
}

// Replan 重算排队探针的路线 (沿用 RequestedBridgeID): 路线变化时更新并记 probe.rerouted, 不可达时置为失败并释放单飞.
func (s *Service) Replan(ctx context.Context, actor journal.Actor, probeID int64, cause string) error {
	p, err := s.store.Get(ctx, probeID)
	if err != nil || p.Status != StatusQueued {
		return err
	}
	resource, err := s.topo.GetResource(ctx, p.ResourceID)
	var nf NotFoundError
	if errors.As(err, &nf) {
		return s.failQueued(ctx, actor, p.ID, "the resource was deleted", cause)
	}
	if err != nil {
		return err
	}
	requested := int64(0)
	if p.RequestedBridgeID != nil {
		requested = *p.RequestedBridgeID
	}
	plan, err := s.plan(ctx, resource, requested)
	if err != nil {
		return err
	}
	if !plan.Reachable {
		return s.failQueued(ctx, actor, p.ID, plan.Reason, cause)
	}
	rewritten := false
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, ok, err := lockQueuedTx(ctx, tx, p.ID)
		if err != nil || !ok {
			return err
		}
		if sameRoute(cur, plan) {
			return nil
		}
		if err := setPlanTx(ctx, tx, cur.ID, plan, false, ""); err != nil {
			return err
		}
		rewritten = true
		tx.Record(probeEntry(cur, journal.OpRerouted, actor, map[string]any{
			"from": routeDetail(cur.BridgeID, cur.AssignedNodeID), "to": routeDetail(plan.BridgeID, plan.EntryNodeID), "cause": cause}))
		return nil
	})
	if err == nil && rewritten {
		s.queued.notify()
	}
	return err
}

func (s *Service) failQueued(ctx context.Context, actor journal.Actor, id int64, reason, cause string) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, ok, err := lockQueuedTx(ctx, tx, id)
		if err != nil || !ok {
			return err
		}
		if err := finishTx(ctx, tx, id, StatusFailed, nil, reason); err != nil {
			return err
		}
		tx.Record(probeEntry(cur, journal.OpFinished, actor, map[string]any{"status": StatusFailed, "reason": reason, "cause": cause}))
		return nil
	})
}

// Cancel 终止排队或执行中的探针 (已结束返回 409), 释放单飞并使持有租约的节点后续回报返回 LeaseLostError.
func (s *Service) Cancel(ctx context.Context, actor journal.Actor, probeID int64) (Probe, error) {
	var p Probe
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := scanProbe(tx.QueryRowContext(ctx, `SELECT `+probeCols+` FROM probes p WHERE p.id = $1 FOR UPDATE`, probeID).Scan)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return notFoundf("probe %d not found", probeID)
			}
			return err
		}
		if cur.Status != StatusQueued && cur.Status != StatusRunning {
			return ConflictError{Msg: fmt.Sprintf("probe %d has already finished", probeID), Key: "probe.finished"}
		}
		reason := "cancelled by " + string(actor.Kind) + " " + actor.ID
		if err := finishTx(ctx, tx, cur.ID, StatusFailed, nil, reason); err != nil {
			return err
		}
		tx.Record(probeEntry(cur, journal.OpFinished, actor, map[string]any{"status": StatusFailed, "reason": reason, "cancelled": true}))
		p, err = getProbeTx(ctx, tx, cur.ID)
		return err
	})
	return p, err
}

// FailForResource 终止指定资源全部在途探针 (幂等), 阻断已删除资源的后续回填.
func (s *Service) FailForResource(ctx context.Context, actor journal.Actor, resourceID int64) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		_, err := failForResourceTx(ctx, tx, actor, resourceID, "the resource was deleted", "resource.deleted")
		return err
	})
}

// MergeResourceTx 在资源归并事务内终止 from 的在途探针 (维持单飞约束), 再将其全部历史探针改指 to.
func (s *Service) MergeResourceTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, from, to int64) (int, error) {
	n, err := failForResourceTx(ctx, tx, actor, from, "the resource was merged into another", "resource.merged")
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE probes SET resource_id = $2 WHERE resource_id = $1`, from, to)
	return n, err
}

func failForResourceTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, resourceID int64, reason, cause string) (int, error) {
	failed, err := scanProbes(tx.QueryContext(ctx, `
		UPDATE probes SET status = 'failed', error = $2, finished_at = now(), lease_expires_at = NULL
		WHERE resource_id = $1 AND status IN ('queued', 'running')
		RETURNING `+returningProbe, resourceID, reason))
	if err != nil {
		return 0, err
	}
	for _, p := range failed {
		tx.Record(probeEntry(p, journal.OpFinished, actor, map[string]any{"status": StatusFailed, "reason": reason, "cause": cause}))
	}
	return len(failed), nil
}

// HostsLeavingTx 在主机移出组织事务内终止该组织锚定于 hostIDs 的在途探针.
func (s *Service) HostsLeavingTx(ctx context.Context, tx *journal.Tx, orgID int64, hostIDs []int64, by journal.Actor) error {
	if len(hostIDs) == 0 {
		return nil
	}
	resources, err := s.resources.AnchoredTx(ctx, tx, orgID, hostIDs)
	if err != nil || len(resources) == 0 {
		return err
	}
	const reason = "the host left the organization"
	failed, err := scanProbes(tx.QueryContext(ctx, `
		UPDATE probes SET status = 'failed', error = $3, finished_at = now(), lease_expires_at = NULL
		WHERE organization_id = $1 AND resource_id = ANY($2) AND status IN ('queued', 'running')
		RETURNING `+returningProbe, orgID, resources, reason))
	if err != nil {
		return err
	}
	for _, p := range failed {
		tx.Record(probeEntry(p, journal.OpFinished, by, map[string]any{"status": StatusFailed, "reason": reason, "cause": "host.left"}))
	}
	return nil
}

// ReplanNode 重算锁定于 nodeID 的排队探针 (节点变更, 吊销或删除反应).
func (s *Service) ReplanNode(ctx context.Context, actor journal.Actor, nodeID int64, cause string) error {
	queued, err := ids(s.store.db.QueryContext(ctx, `SELECT id FROM probes WHERE status = 'queued' AND assigned_node_id = $1 ORDER BY id`, nodeID))
	if err != nil {
		return err
	}
	return s.replanAll(ctx, actor, queued, cause)
}

func (s *Service) replanAll(ctx context.Context, actor journal.Actor, probeIDs []int64, cause string) error {
	var errs []error
	for _, id := range probeIDs {
		if err := s.Replan(ctx, actor, id, cause); err != nil {
			errs = append(errs, fmt.Errorf("replan probe %d: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// ReleaseNode 将 nodeID 持有租约的执行中探针退回队列 (退还尝试次数) 并重算路线.
func (s *Service) ReleaseNode(ctx context.Context, actor journal.Actor, nodeID int64, cause string) error {
	var released []int64
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		rows, err := scanProbes(tx.QueryContext(ctx, `
			UPDATE probes SET status = 'queued', node_id = NULL, lease_expires_at = NULL, attempts = greatest(attempts - 1, 0),
				error = 'released: the entry node changed'
			WHERE status = 'running' AND node_id = $1
			RETURNING `+returningProbe, nodeID))
		if err != nil {
			return err
		}
		for _, p := range rows {
			released = append(released, p.ID)
			tx.Record(probeEntry(p, journal.OpRequeued, actor, map[string]any{"reason": "the entry node changed", "refund": true, "attempt": p.Attempts, "cause": cause}))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(released) > 0 {
		s.queued.notify()
	}
	return s.replanAll(ctx, actor, released, cause)
}

type BridgeChange struct {
	BridgeID       int64
	OrganizationID int64
	RouteChanged   bool
	DefaultChanged bool
	Cause          string
}

// BridgeChanged 响应网桥变更: 退回受影响的执行中探针 (代次不符或网桥已停用/删除, 退还尝试), 并重算相关排队探针.
func (s *Service) BridgeChanged(ctx context.Context, actor journal.Actor, c BridgeChange) error {
	var targets []int64
	if c.RouteChanged {
		current := sql.NullInt64{}
		gen, enabled, found, err := s.routes.BridgeState(ctx, c.BridgeID)
		if err != nil {
			return err
		}
		if found && enabled {
			current = sql.NullInt64{Int64: gen, Valid: true}
		}
		err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
			rows, err := scanProbes(tx.QueryContext(ctx, `
				UPDATE probes SET status = 'queued', node_id = NULL, lease_expires_at = NULL, attempts = greatest(attempts - 1, 0),
					error = 'released: the bridge changed'
				WHERE status = 'running' AND bridge_id = $1 AND ($2::bigint IS NULL OR bridge_generation IS DISTINCT FROM $2)
				RETURNING `+returningProbe, c.BridgeID, current))
			if err != nil {
				return err
			}
			for _, p := range rows {
				tx.Record(probeEntry(p, journal.OpRequeued, actor, map[string]any{"reason": "the bridge changed", "refund": true, "attempt": p.Attempts, "cause": c.Cause}))
			}
			return nil
		})
		if err != nil {
			return err
		}
		queued, err := ids(s.store.db.QueryContext(ctx, `
			SELECT id FROM probes WHERE status = 'queued' AND (bridge_id = $1 OR requested_bridge_id = $1) ORDER BY id`, c.BridgeID))
		if err != nil {
			return err
		}
		targets = append(targets, queued...)
	}
	if c.DefaultChanged {
		queued, err := ids(s.store.db.QueryContext(ctx, `
			SELECT id FROM probes WHERE status = 'queued' AND ($1 = 0 OR organization_id = $1) ORDER BY id`, c.OrganizationID))
		if err != nil {
			return err
		}
		for _, id := range queued {
			if !slices.Contains(targets, id) {
				targets = append(targets, id)
			}
		}
	}
	if len(targets) > 0 {
		s.queued.notify()
	}
	return s.replanAll(ctx, actor, targets, c.Cause)
}

// ReplanResource 重算目标为 resourceID 或路线以 resourceID 为 SSH 跳的排队探针.
func (s *Service) ReplanResource(ctx context.Context, actor journal.Actor, resourceID int64, cause string) error {
	queued, err := ids(s.store.db.QueryContext(ctx, `
		SELECT id FROM probes WHERE status = 'queued'
			AND (resource_id = $1 OR route @> jsonb_build_array(jsonb_build_object('resource_id', $1::bigint)))
		ORDER BY id`, resourceID))
	if err != nil {
		return err
	}
	return s.replanAll(ctx, actor, queued, cause)
}

// AutoTrigger 按组织生效的探针策略自动触发探针 (幂等按 causeJournalID 去重).
// 策略禁止, 已在途, 不可达或命中排除规则均视为正常略过并返回 nil; onlyUnverified 为 true 时仅对状态为 valid 且无成功探针的资源生效.
func (s *Service) AutoTrigger(ctx context.Context, actor journal.Actor, resourceID, causeJournalID int64, onlyUnverified bool) error {
	actor, err := s.Originator(ctx, actor)
	if err != nil {
		return err
	}
	resource, err := s.topo.GetResource(ctx, resourceID)
	var nf NotFoundError
	if errors.As(err, &nf) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg, err := s.store.EffectiveSettings(ctx, resource.OrganizationID)
	if err != nil {
		return err
	}
	if !cfg.AutoProbe || !cfg.AllowsKind(resource.Kind) {
		return nil
	}
	if depth, err := s.derivationDepth(ctx, resource); err != nil {
		return err
	} else if depth >= autoProbeMaxDepth {
		slog.Info("auto-probe stops at the derivation depth limit; probe deeper resources by hand",
			"organization_id", resource.OrganizationID, "resource_id", resourceID, "depth", depth)
		return nil
	}
	if onlyUnverified {
		if resource.Status != "valid" {
			return nil
		}
		var verified bool
		if err := s.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM probes WHERE resource_id = $1 AND status = 'succeeded')`, resourceID).Scan(&verified); err != nil {
			return err
		}
		if verified {
			return nil
		}
	}
	if causeJournalID > 0 {
		var done bool
		if err := s.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM probes WHERE cause_journal_id = $1)`, causeJournalID).Scan(&done); err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	_, _, err = s.Trigger(ctx, actor, TriggerInput{ResourceID: resourceID, Remark: "auto-probe", CauseJournalID: causeJournalID, OnlyUnverified: onlyUnverified})
	var inv InvalidError
	var conflict ConflictError
	var excluded organization.ExcludedError
	if errors.As(err, &inv) || errors.As(err, &conflict) || errors.As(err, &nf) || errors.As(err, &excluded) {
		slog.Debug("auto-probe skipped", "organization_id", resource.OrganizationID, "resource_id", resourceID, "reason", err)
		return nil
	}
	return err
}

// autoProbeMaxDepth 限制自动探针沿资源派生链 (source_resource_id) 连锁的深度: 探针回填的新资源再触发自动探针,
// 链深达到上限后停止自动触发, 防止目标持续吐出新凭据时无限连锁.
const autoProbeMaxDepth = 8

// derivationDepth 返回资源沿 source_resource_id 向上的派生层数 (至多数到 autoProbeMaxDepth, 来源已删除时止于该处).
func (s *Service) derivationDepth(ctx context.Context, r ResourceMeta) (int, error) {
	seen := map[int64]bool{r.ID: true}
	depth := 0
	for r.SourceResourceID != nil && *r.SourceResourceID > 0 && depth < autoProbeMaxDepth {
		id := *r.SourceResourceID
		if seen[id] {
			break
		}
		seen[id] = true
		depth++
		var err error
		if r, err = s.topo.GetResource(ctx, id); err != nil {
			var nf NotFoundError
			if errors.As(err, &nf) {
				break
			}
			return 0, err
		}
	}
	return depth, nil
}

func (s *Service) List(ctx context.Context, f Filter) (httpx.Page[Probe], error) {
	return s.store.List(ctx, f)
}

func (s *Service) Get(ctx context.Context, id int64) (Probe, error) { return s.store.Get(ctx, id) }

func (s *Service) ActiveCount(ctx context.Context) (int64, error) { return s.store.ActiveCount(ctx) }

func (s *Service) RunningByOrganization(ctx context.Context) (map[int64]int64, error) {
	return s.store.RunningByOrganization(ctx)
}

func (s *Service) RunningByNode(ctx context.Context) (map[int64]int, error) {
	return s.store.RunningByNode(ctx)
}

// WaitSignal 返回探针队列唤醒通道, 供节点长轮询等待新任务.
func (s *Service) WaitSignal() <-chan struct{} { return s.queued.wait() }

type signal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (g *signal) wait() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch == nil {
		g.ch = make(chan struct{})
	}
	return g.ch
}

func (g *signal) notify() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch != nil {
		close(g.ch)
		g.ch = nil
	}
}

const sweepEvery = 2 * time.Second

type TriggerInput struct {
	ResourceID     int64
	BridgeID       int64
	Remark         string
	CauseJournalID int64
	// OnlyUnverified 为 true 时在入队事务内复核资源尚无成功探针记录.
	OnlyUnverified bool
}

// assembleWireTask 依据领取时计算的计划装配节点下发任务, 在此时读取待测资源明文口令并装配跳板.
func (s *Service) assembleWireTask(ctx context.Context, p Probe, plan RoutePlan, executor int64) (nodeapi.ProbeTask, error) {
	sec, err := s.topo.GetResourceSecret(ctx, p.ResourceID)
	if err != nil {
		return nodeapi.ProbeTask{}, err
	}
	var targetHostKey, fallbackAddr string
	targetNetID, targetNetKey := plan.TargetNetworkID, plan.TargetNetwork
	if sec.HostID != nil && *sec.HostID > 0 {
		if h, herr := s.topo.GetHost(ctx, *sec.HostID); herr == nil {
			targetHostKey = h.Key
			fallbackAddr = cmp.Or(h.IP, h.Domain)
			if targetNetID <= 0 {
				targetNetID, targetNetKey = max(h.NetworkID, publicNetID), cmp.Or(h.NetworkKey, "public")
			}
		}
	}
	if targetNetID <= 0 {
		targetNetID, targetNetKey = publicNetID, "public"
	}
	_, _, normAddr := dialer.ResourceAddress(sec.Kind, sec.Address, fallbackAddr)
	hops, err := s.routes.Assemble(ctx, executor, plan)
	if err != nil {
		return nodeapi.ProbeTask{}, err
	}
	return nodeapi.ProbeTask{
		ID:         p.ID,
		Attempts:   p.Attempts,
		TargetHost: targetHostKey,
		NetworkID:  targetNetID,
		NetworkKey: targetNetKey,
		Resource: nodeapi.ProbeResource{
			ID:       sec.ID,
			Kind:     sec.Kind,
			Address:  normAddr,
			Username: sec.Username,
			Password: sec.Password,
			Extra:    sec.Extra,
		},
		Hops: hops,
	}, nil
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func addrInPrefixes(ip netip.Addr, prefixes []netip.Prefix) bool {
	for _, pfx := range prefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}
