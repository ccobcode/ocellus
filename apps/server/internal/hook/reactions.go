package hook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/journal"
	ocnode "github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/notification"
	"github.com/ccobcode/ocellus/internal/probe"
)

// Reaction 定义一条幂等领域反应（订阅者名 reaction.<Name>）：单行独立退避重试，连续失败 reactionMaxAttempts 次后丢弃。
type Reaction struct {
	Name string
	Kind journal.Kind
	Ops  []journal.Op
	When func(journal.Entry) bool
	Run  func(ctx context.Context, deps ReactionDeps, c journal.Committed) error
}

// ReactionDeps 汇总领域反应所需的各领域入口。
type ReactionDeps struct {
	Nodes         ReactionNodes
	Bridges       ReactionBridges
	Surveys       ReactionSurveys
	Probes        ReactionProbes
	Browser       ReactionBrowser
	Fingerprints  ReactionFingerprintIntakes
	Expkit        ReactionExpkitIntakes
	Workspaces    ReactionWorkspaces
	Organizations ReactionOrganizations
	Notifications ReactionNotifications
}

type ReactionNodes interface {
	List(ctx context.Context) ([]ocnode.Node, error)
}

type ReactionBridges interface {
	NodeMoved(ctx context.Context, nodeID int64) error
	CloseOrganizationPool(ctx context.Context, orgID int64) (int, error)
	EvictResource(id int64)
}

type ReactionSurveys interface {
	ReleaseNode(ctx context.Context, by journal.Actor, nodeID int64, cause string) (int64, error)
	RouteSoon()
}

type ReactionProbes interface {
	ReleaseNode(ctx context.Context, actor journal.Actor, nodeID int64, cause string) error
	ReplanNode(ctx context.Context, actor journal.Actor, nodeID int64, cause string) error
	BridgeChanged(ctx context.Context, actor journal.Actor, c probe.BridgeChange) error
	ReplanResource(ctx context.Context, actor journal.Actor, resourceID int64, cause string) error
	FailForResource(ctx context.Context, actor journal.Actor, resourceID int64) error
	AutoTrigger(ctx context.Context, actor journal.Actor, resourceID, causeJournalID int64, onlyUnverified bool) error
}

type ReactionBrowser interface {
	RemoveContainer(ctx context.Context, orgID int64)
}

type ReactionFingerprintIntakes interface {
	CloseFingerprintIntakeForm(ctx context.Context, id int64) error
}

type ReactionExpkitIntakes interface {
	CloseIntakeForm(ctx context.Context, id int64) error
}

// ReactionWorkspaces 通知运行时回收已删除组织的工作空间，并在出口策略变更后停止仍能直连的沙箱。
type ReactionWorkspaces interface {
	WorkspaceDeleted(workspaceID int64)
	EgressChanged(ctx context.Context) error
}

type ReactionOrganizations interface {
	WorkspaceIDs(ctx context.Context) ([]int64, error)
}

// ReactionNotifications 按漏洞现值把一次变化交给通知渠道。
type ReactionNotifications interface {
	FindingChanged(ctx context.Context, c notification.FindingChange) error
}

// reactions 为全部领域反应登记表，服务端与 CLI 均据此生成订阅路由。
var reactions = []Reaction{
	{Name: "node_routes", Kind: journal.KindNode, Ops: []journal.Op{journal.OpCreated, journal.OpUpdated, journal.OpRevoked, journal.OpDeleted},
		When: nodeMoved, Run: forgetNodeRoutes},
	{Name: "node_release_surveys", Kind: journal.KindNode, Ops: []journal.Op{journal.OpUpdated, journal.OpRevoked, journal.OpDeleted},
		When: nodeMoved, Run: releaseNodeSurveys},
	{Name: "node_release_probes", Kind: journal.KindNode, Ops: []journal.Op{journal.OpUpdated, journal.OpRevoked, journal.OpDeleted},
		When: nodeMoved, Run: releaseNodeProbes},
	{Name: "node_replan_probes", Kind: journal.KindNode, Ops: []journal.Op{journal.OpUpdated, journal.OpRevoked, journal.OpDeleted},
		When: nodeMoved, Run: replanNodeProbes},
	{Name: "network_node_routes", Kind: journal.KindNetwork, Ops: []journal.Op{journal.OpAssigned, journal.OpMerged}, Run: forgetNetworkNodeRoutes},
	{Name: "resource_auto_probe", Kind: journal.KindResource, Ops: []journal.Op{journal.OpCreated, journal.OpUpdated},
		When: resourceFresh, Run: autoProbe},
	{Name: "resource_replan_probes", Kind: journal.KindResource, Ops: []journal.Op{journal.OpUpdated, journal.OpDeleted},
		When: resourceRouted, Run: replanResourceProbes},
	{Name: "resource_deleted_probes", Kind: journal.KindResource, Ops: []journal.Op{journal.OpDeleted},
		When: resourceNotMerged, Run: failDeletedResourceProbes},
	{Name: "resource_bridge_pool", Kind: journal.KindResource, Ops: []journal.Op{journal.OpUpdated, journal.OpDeleted},
		When: resourceUsabilityChanged, Run: evictResourcePool},
	{Name: "bridge_probes", Kind: journal.KindBridge, Ops: []journal.Op{journal.OpCreated, journal.OpUpdated, journal.OpDeleted},
		When: bridgeRouted, Run: bridgeChanged},
	{Name: "bridge_browser", Kind: journal.KindBridge, Ops: []journal.Op{journal.OpCreated, journal.OpUpdated, journal.OpDeleted},
		When: bridgePolicyChanged, Run: bridgeBrowser},
	{Name: "bridge_sandbox", Kind: journal.KindBridge, Ops: []journal.Op{journal.OpCreated, journal.OpUpdated, journal.OpDeleted},
		When: bridgePolicyChanged, Run: bridgeSandbox},
	{Name: "fingerprint_intake_form", Kind: journal.KindFingerprintIntake, Ops: []journal.Op{journal.OpRejected, journal.OpInstalled},
		Run: closeFingerprintIntakeForm},
	{Name: "expkit_intake_form", Kind: journal.KindExpkitIntake, Ops: []journal.Op{journal.OpRejected, journal.OpInstalled},
		Run: closeExpkitIntakeForm},
	{Name: "organization_workspace", Kind: journal.KindOrganization, Ops: []journal.Op{journal.OpDeleted}, Run: deleteWorkspace},
	{Name: "organization_browser", Kind: journal.KindOrganization, Ops: []journal.Op{journal.OpDeleted}, Run: removeOrganizationBrowser},
	{Name: "organization_pool", Kind: journal.KindOrganization, Ops: []journal.Op{journal.OpDeleted}, Run: closeOrganizationPool},
	{Name: "finding_notice", Kind: journal.KindFinding, Ops: []journal.Op{journal.OpCreated, journal.OpUpdated, journal.OpStatusChanged},
		When: findingNotable, Run: notifyFinding},
}

func cause(e journal.Entry) string { return string(e.Kind) + "." + string(e.Op) }

func nodeMoved(e journal.Entry) bool {
	if e.Op != journal.OpUpdated {
		return true
	}
	_, ok := e.Detail["network_id"]
	return ok
}

func forgetNodeRoutes(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	return deps.Bridges.NodeMoved(ctx, entityID(c))
}

func releaseNodeSurveys(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	if _, err := deps.Surveys.ReleaseNode(ctx, c.Entry.Actor, entityID(c), cause(c.Entry)); err != nil {
		return err
	}
	deps.Surveys.RouteSoon()
	return nil
}

func releaseNodeProbes(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	return deps.Probes.ReleaseNode(ctx, c.Entry.Actor, entityID(c), cause(c.Entry))
}

func replanNodeProbes(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	return deps.Probes.ReplanNode(ctx, c.Entry.Actor, entityID(c), cause(c.Entry))
}

func forgetNetworkNodeRoutes(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	network := entityID(c)
	if c.Entry.Op == journal.OpMerged {
		network = detailID(c.Entry.Detail, "into")
	}
	nodes, err := deps.Nodes.List(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, n := range nodes {
		if n.NetworkID != network || n.Status != ocnode.Active {
			continue
		}
		if err := deps.Bridges.NodeMoved(ctx, n.ID); err != nil {
			errs = append(errs, fmt.Errorf("forget the routes of node %d: %w", n.ID, err))
		}
	}
	return errors.Join(errs...)
}

func changedFields(e journal.Entry) []string {
	switch f := e.Detail["fields"].(type) {
	case []any:
		out := make([]string, 0, len(f))
		for _, v := range f {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return f
	case map[string]any:
		return slices.Sorted(maps.Keys(f))
	}
	return nil
}

var resourceReachabilityFields = []string{"network_id", "host_id", "route"}

// resourceFresh 匹配新建、密钥变更或补齐可达性字段的资源流水（跳过探针回填与清空 route）。
func resourceFresh(e journal.Entry) bool {
	if e.Op == journal.OpCreated {
		return true
	}
	if _, byProbe := probe.BackfillProbeID(e.Actor); byProbe {
		return false
	}
	fields := changedFields(e)
	if slices.Contains(fields, "secret") {
		return true
	}
	for _, f := range fields {
		if f == "route" && e.Detail["route_cleared"] == true {
			continue
		}
		if slices.Contains(resourceReachabilityFields, f) {
			return true
		}
	}
	return false
}

// autoProbe 触发自动探针；仅补齐可达性字段时只对未验证资源生效。
func autoProbe(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	e := c.Entry
	onlyUnverified := e.Op != journal.OpCreated && !slices.Contains(changedFields(e), "secret")
	return deps.Probes.AutoTrigger(ctx, e.Actor, entityID(c), c.ID, onlyUnverified)
}

var routedResourceFields = []string{"host_id", "network_id", "route", "address", "kind", "status", "secret"}

func resourceRouted(e journal.Entry) bool {
	if e.Op == journal.OpDeleted {
		return true
	}
	return slices.ContainsFunc(changedFields(e), func(f string) bool { return slices.Contains(routedResourceFields, f) })
}

func replanResourceProbes(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	if err := deps.Probes.ReplanResource(ctx, c.Entry.Actor, entityID(c), cause(c.Entry)); err != nil {
		return err
	}
	deps.Surveys.RouteSoon()
	return nil
}

// resourceNotMerged 排除归并删除的资源（归并已在 MergeResourceTx 内收尾）。
func resourceNotMerged(e journal.Entry) bool {
	return detailID(e.Detail, "merged_into") == 0
}

func failDeletedResourceProbes(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	return deps.Probes.FailForResource(ctx, c.Entry.Actor, entityID(c))
}

var usabilityResourceFields = []string{"kind", "secret", "address", "username", "status"}

func resourceUsabilityChanged(e journal.Entry) bool {
	if e.Op == journal.OpDeleted {
		return true
	}
	return slices.ContainsFunc(changedFields(e), func(f string) bool { return slices.Contains(usabilityResourceFields, f) })
}

func evictResourcePool(_ context.Context, deps ReactionDeps, c journal.Committed) error {
	deps.Bridges.EvictResource(entityID(c))
	return nil
}

func bridgeRouted(e journal.Entry) bool {
	return e.Op == journal.OpDeleted || e.Detail["route_changed"] == true || e.Detail["default_changed"] == true
}

func bridgeChanged(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	e := c.Entry
	err := deps.Probes.BridgeChanged(ctx, e.Actor, probe.BridgeChange{
		BridgeID:       entityID(c),
		OrganizationID: e.OrganizationID,
		RouteChanged:   e.Op == journal.OpDeleted || e.Detail["route_changed"] == true,
		DefaultChanged: e.Detail["default_changed"] == true,
		Cause:          cause(e),
	})
	if err != nil {
		return err
	}
	deps.Surveys.RouteSoon()
	return nil
}

func bridgePolicyChanged(e journal.Entry) bool {
	return e.Detail["default_changed"] == true || slices.Contains(changedFields(e), "tun")
}

// bridgeBrowser 移除受默认或 tun 策略变更影响的浏览器容器（全局网桥影响全部组织），下次使用时重建。
func bridgeBrowser(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	if org := c.Entry.OrganizationID; org > 0 {
		deps.Browser.RemoveContainer(ctx, org)
		return nil
	}
	orgs, err := deps.Organizations.WorkspaceIDs(ctx)
	if err != nil {
		return err
	}
	for _, org := range orgs {
		deps.Browser.RemoveContainer(ctx, org)
	}
	return nil
}

func bridgeSandbox(ctx context.Context, deps ReactionDeps, _ journal.Committed) error {
	return deps.Workspaces.EgressChanged(ctx)
}

func closeFingerprintIntakeForm(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	return deps.Fingerprints.CloseFingerprintIntakeForm(ctx, entityID(c))
}

func closeExpkitIntakeForm(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	return deps.Expkit.CloseIntakeForm(ctx, entityID(c))
}

func deleteWorkspace(_ context.Context, deps ReactionDeps, c journal.Committed) error {
	deps.Workspaces.WorkspaceDeleted(entityID(c))
	return nil
}

func removeOrganizationBrowser(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	deps.Browser.RemoveContainer(ctx, entityID(c))
	return nil
}

func closeOrganizationPool(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	_, err := deps.Bridges.CloseOrganizationPool(ctx, entityID(c))
	return err
}

// findingEvents 返回漏洞流水带来的通知事由，取确认、修复与重新打开。新建与等级改动也按 "确认" 处理：漏洞可以直接登记为已确认，
// 等级上调会让它进入更多渠道的接收范围；是否已确认由投递时的现值判断，已通知过的渠道不重复。
func findingEvents(e journal.Entry) []notification.FindingEvent {
	var out []notification.FindingEvent
	if e.Op == journal.OpCreated || slices.Contains(changedFields(e), "severity") {
		out = append(out, notification.FindingConfirmed)
	}
	if e.Op != journal.OpStatusChanged {
		return out
	}
	from, _ := e.Detail["from"].(string)
	to, _ := e.Detail["to"].(string)
	switch {
	case !finding.Open(from) && finding.Open(to):
		out = append(out, notification.FindingReopened)
	case to == "confirmed":
		out = append(out, notification.FindingConfirmed)
	case to == "fixed":
		out = append(out, notification.FindingFixed)
	}
	return out
}

func findingNotable(e journal.Entry) bool { return len(findingEvents(e)) > 0 }

func notifyFinding(ctx context.Context, deps ReactionDeps, c journal.Committed) error {
	var at time.Time // 只有状态改动以此刻为准，改动等级不算新近确认
	if c.Entry.Op == journal.OpStatusChanged {
		at = c.CreatedAt
	}
	for _, what := range findingEvents(c.Entry) {
		err := deps.Notifications.FindingChanged(ctx, notification.FindingChange{FindingID: entityID(c), What: what, JournalID: c.ID, At: at})
		if err != nil {
			return err
		}
	}
	return nil
}

const (
	reactionBatch       = 100
	reactionMaxAttempts = 10
)

func (r Reaction) subscriber() string { return "reaction." + r.Name }

func (r Reaction) match(e journal.Entry) bool {
	return e.Kind == r.Kind && slices.Contains(r.Ops, e.Op) && (r.When == nil || r.When(e))
}

func (d *Deliverer) reactionPass(ctx context.Context, r Reaction, deps ReactionDeps) bool {
	sub := r.subscriber()
	rows, err := d.queue.Due(ctx, sub, reactionBatch)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("read due journal deliveries failed", "subscriber", sub, "err", err)
		}
		return false
	}
	for _, row := range rows {
		var err error
		if row.Entry != nil {
			err = d.react(ctx, r, deps, *row.Entry)
		}
		if ctx.Err() != nil {
			return false // 停机：保留待投行供下次启动重投
		}
		attempts := row.Attempts + 1
		var qerr error
		switch {
		case err == nil:
			qerr = d.queue.Done(ctx, []int64{row.ID})
		case attempts >= reactionMaxAttempts:
			slog.Error("journal reaction failed repeatedly and is dropped", "subscriber", sub, "journal_id", row.Entry.ID, "attempts", attempts, "err", err)
			qerr = d.queue.Done(ctx, []int64{row.ID})
		default:
			slog.Warn("journal reaction failed, retrying", "subscriber", sub, "journal_id", row.Entry.ID, "attempts", attempts, "err", err)
			qerr = d.queue.Retry(ctx, []int64{row.ID}, attempts, d.backoff(attempts), err.Error())
		}
		if qerr != nil {
			if ctx.Err() == nil {
				slog.Warn("record the journal delivery outcome failed", "subscriber", sub, "err", qerr)
			}
			return false
		}
	}
	return len(rows) == reactionBatch
}

// react 在单次超时内执行反应，将 panic 转为行失败。
func (d *Deliverer) react(ctx context.Context, r Reaction, deps ReactionDeps, c journal.Committed) (err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("reaction panicked: %v", p)
		}
	}()
	return r.Run(ctx, deps, c)
}
