package wiring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/survey"
)

// 跨领域端口与事务参与方的形状适配器。

var errRuntimeNotReady = errors.New("the agent runtime is not open yet")

// refusedReason 将入组织或平面拒绝错误映射为标准错误键。
func refusedReason(err error) string {
	if errors.As(err, new(organization.ExcludedError)) {
		return "excluded"
	}
	var keyed interface {
		ErrorKey() (string, map[string]any)
	}
	if !errors.As(err, &keyed) {
		return err.Error()
	}
	key, _ := keyed.ErrorKey()
	return key
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// ---- 组织 ----

type orgPorts struct{ s *Services }

func (p orgPorts) Exists(ctx context.Context, id int64) (bool, error) {
	return p.s.Organizations.Exists(ctx, id)
}

func (p orgPorts) OrganizationExists(ctx context.Context, id int64) (bool, error) {
	return p.s.Organizations.Exists(ctx, id)
}

func (p orgPorts) MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error) {
	return p.s.Organizations.MatchExclusion(ctx, orgID, action, target)
}

func (p orgPorts) MatchExclusionTx(ctx context.Context, tx *journal.Tx, orgID int64, action, target string) (*rule.Exclusion, error) {
	return p.s.Organizations.MatchExclusionTx(ctx, tx, orgID, action, target)
}

func (p orgPorts) ActiveExclusions(ctx context.Context, orgID int64) ([]rule.Exclusion, error) {
	return p.s.Organizations.ActiveExclusions(ctx, orgID)
}

// nodeOrgDeletion 在组织删除事务中统计随组织平面变为无主的节点。
type nodeOrgDeletion struct{ s *Services }

func (p nodeOrgDeletion) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, _ journal.Actor) (map[string]int64, error) {
	nets, err := p.s.Assets.OrganizationNetworksTx(ctx, tx, orgID)
	if err != nil {
		return nil, err
	}
	nodes, err := p.s.Nodes.OnNetworksTx(ctx, tx, nets)
	return map[string]int64{"ownerless_nodes": int64(len(nodes))}, err
}

func (p nodeOrgDeletion) OrganizationDeletionPreview(ctx context.Context, orgID int64) (map[string]int64, map[string]any, error) {
	nets, err := p.s.Assets.OrganizationNetworks(ctx, orgID)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := p.s.Nodes.OnNetworks(ctx, nets)
	if err != nil {
		return nil, nil, err
	}
	return map[string]int64{"ownerless_nodes": int64(len(nodes))}, map[string]any{"ownerless_nodes": nodes}, nil
}

// ---- 资产：归并，移出组织，删资产，删平面的参与方 ----

type resourceMerge struct{ s *Services }

func (p resourceMerge) RebindTx(ctx context.Context, tx *journal.Tx, m asset.MergeMap, by journal.Actor) error {
	for _, from := range slices.Sorted(maps.Keys(m.Networks)) {
		if err := p.s.Resources.RebindNetworkTx(ctx, tx, by, from, m.Networks[from]); err != nil {
			return err
		}
	}
	return p.s.Resources.RebindHostsTx(ctx, tx, by, m.Hosts)
}

type surveyMerge struct{ s *Services }

func (p surveyMerge) RebindTx(ctx context.Context, tx *journal.Tx, m asset.MergeMap, by journal.Actor) error {
	return p.s.Surveys.RebindTx(ctx, tx, survey.Merge{Networks: m.Networks, Hosts: m.Hosts, Rekeyed: m.Rekeyed}, by)
}

type nodeMerge struct{ s *Services }

func (p nodeMerge) RebindTx(ctx context.Context, tx *journal.Tx, m asset.MergeMap, by journal.Actor) error {
	for _, from := range slices.Sorted(maps.Keys(m.Networks)) {
		if _, err := p.s.Nodes.RebindNetworkTx(ctx, tx, by, from, m.Networks[from]); err != nil {
			return err
		}
	}
	return nil
}

type findingMerge struct{ s *Services }

func (p findingMerge) RebindTx(ctx context.Context, tx *journal.Tx, m asset.MergeMap, by journal.Actor) error {
	if err := p.s.Findings.RewriteAssetRefsTx(ctx, tx, by, m.Assets); err != nil {
		return err
	}
	for _, from := range slices.Sorted(maps.Keys(m.Hosts)) {
		if err := p.s.Findings.RewriteHostRefsTx(ctx, tx, by, from, m.Hosts[from]); err != nil {
			return err
		}
	}
	return nil
}

type expkitMerge struct{ s *Services }

func (p expkitMerge) RebindTx(ctx context.Context, tx *journal.Tx, m asset.MergeMap, by journal.Actor) error {
	return p.s.Expkit.RewriteIntakeAssetRefsTx(ctx, tx, by, m.Assets)
}

type surveyLeaving struct{ s *Services }

func (p surveyLeaving) HostsLeavingTx(ctx context.Context, tx *journal.Tx, orgID int64, hostIDs []int64, by journal.Actor) error {
	return p.s.Surveys.HostsLeavingTx(ctx, tx, orgID, hostIDs, by)
}

type probeLeaving struct{ s *Services }

func (p probeLeaving) HostsLeavingTx(ctx context.Context, tx *journal.Tx, orgID int64, hostIDs []int64, by journal.Actor) error {
	return p.s.Probes.HostsLeavingTx(ctx, tx, orgID, hostIDs, by)
}

func removed(ids []int64) map[int64]int64 {
	m := make(map[int64]int64, len(ids))
	for _, id := range ids {
		m[id] = 0
	}
	return m
}

type findingAssets struct{ s *Services }

func (p findingAssets) AssetsDeletedTx(ctx context.Context, tx *journal.Tx, ids []int64, by journal.Actor) error {
	return p.s.Findings.RewriteAssetRefsTx(ctx, tx, by, removed(ids))
}

type expkitAssets struct{ s *Services }

func (p expkitAssets) AssetsDeletedTx(ctx context.Context, tx *journal.Tx, ids []int64, by journal.Actor) error {
	return p.s.Expkit.RewriteIntakeAssetRefsTx(ctx, tx, by, removed(ids))
}

type nodeNetworkDeletion struct{ s *Services }

func (p nodeNetworkDeletion) NetworkDeletingTx(ctx context.Context, tx *journal.Tx, networkID int64, _ journal.Actor) error {
	_, err := p.s.Nodes.PurgeDeletedTx(ctx, tx, networkID)
	return err
}

// ---- 资源的端口 ----

type resourceNetworks struct{ s *Services }

func (p resourceNetworks) ResolveTx(ctx context.Context, tx *journal.Tx, by journal.Actor, q resource.NetworkQuery) (int64, error) {
	return p.s.Assets.ResolveNetworkTx(ctx, tx, by, asset.NetworkQuery{
		OrganizationID: q.OrganizationID, Address: q.Address, HostID: q.HostID,
		Public: q.Public, NetworkID: q.NetworkID, Current: q.Current,
	})
}

type resourceHosts struct{ s *Services }

func (p resourceHosts) IsMember(ctx context.Context, org, hostID int64) (bool, error) {
	return p.s.Assets.IsMember(ctx, org, hostID)
}

func (p resourceHosts) MemberByAddressTx(ctx context.Context, tx *journal.Tx, org, networkID int64, address string) (int64, error) {
	return p.s.Assets.MemberByAddressTx(ctx, tx, org, networkID, address)
}

func (p resourceHosts) AdmitTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, org, networkID int64, ref, origin string) (int64, string, error) {
	res, err := p.s.Assets.ResolveRefTx(ctx, tx, actor, org, networkID, ref, origin)
	if err != nil {
		return 0, "", err
	}
	if res.Refused != nil {
		return 0, refusedReason(res.Refused), nil
	}
	return res.HostID, "", nil
}

type probeResourceMerge struct{ s *Services }

func (p probeResourceMerge) MergingTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, fromID, toID int64) error {
	_, err := p.s.Probes.MergeResourceTx(ctx, tx, actor, fromID, toID)
	return err
}

type bridgeResourceMerge struct{ s *Services }

func (p bridgeResourceMerge) MergingTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, fromID, toID int64) error {
	return p.s.Bridges.RebindResourceTx(ctx, tx, actor, fromID, toID)
}

// ---- 漏洞的引用 ----

type findingRefs struct{ s *Services }

func (p findingRefs) ResolveRefTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, org int64, ref string) (finding.Ref, error) {
	res, err := p.s.Assets.ResolveRefTx(ctx, tx, actor, org, 0, ref, asset.OriginFindingRef)
	switch {
	case err != nil:
		return finding.Ref{}, err
	case res.Refused != nil:
		return finding.Ref{Skipped: refusedReason(res.Refused)}, nil
	case res.Asset != nil:
		return finding.Ref{AssetID: res.Asset.ID}, nil
	}
	return finding.Ref{HostID: res.HostID}, nil
}

// ---- 节点与网桥 ----

type nodeNetworks struct{ s *Services }

func (p nodeNetworks) NetworkExists(ctx context.Context, id int64) (bool, error) {
	_, err := p.s.Assets.GetNetwork(ctx, id)
	if errors.As(err, new(asset.NotFoundError)) {
		return false, nil
	}
	return err == nil, err
}

func hostKeys(ctx context.Context, assets *asset.Service, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	hosts, err := assets.Hosts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		if h.IP != "" {
			out[h.ID] = h.IP
		} else {
			out[h.ID] = h.Domain
		}
	}
	return out, nil
}

type bridgeDirectory struct{ s *Services }

func (p bridgeDirectory) Networks(ctx context.Context, ids []int64) (map[int64]bridge.NetworkInfo, error) {
	nets, err := p.s.Assets.NetworksByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bridge.NetworkInfo, len(nets))
	for id, n := range nets {
		out[id] = toBridgeNetwork(n)
	}
	return out, nil
}

func (p bridgeDirectory) UsableNetworks(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error) {
	return p.s.Assets.UsableNetworks(ctx, orgID, ids)
}

func (p bridgeDirectory) Nodes(ctx context.Context, ids []int64) (map[int64]bridge.NodeState, error) {
	out := map[int64]bridge.NodeState{}
	if len(ids) == 0 {
		return out, nil
	}
	nodes, err := p.s.Nodes.List(ctx)
	if err != nil {
		return nil, err
	}
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, n := range nodes {
		if want[n.ID] {
			out[n.ID] = toNodeState(n)
		}
	}
	return out, nil
}

func (p bridgeDirectory) Resources(ctx context.Context, ids []int64) (map[int64]bridge.ResourceInfo, error) {
	resources, err := p.s.Resources.ByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var hostIDs []int64
	for _, c := range resources {
		if c.HostID != nil {
			hostIDs = append(hostIDs, *c.HostID)
		}
	}
	keys, err := hostKeys(ctx, p.s.Assets, hostIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bridge.ResourceInfo, len(resources))
	for id, c := range resources {
		out[id] = toResourceInfo(c, keys)
	}
	return out, nil
}

func toResourceInfo(c resource.Resource, keys map[int64]string) bridge.ResourceInfo {
	return bridge.ResourceInfo{ID: c.ID, OrganizationID: c.OrganizationID, Kind: c.Kind, Status: c.Status, Address: c.Address,
		HostKey: keys[deref(c.HostID)], HostID: deref(c.HostID), NetworkID: deref(c.NetworkID), Label: c.DisplayLabel()}
}

func toBridgeNetwork(n asset.Network) bridge.NetworkInfo {
	return bridge.NetworkInfo{ID: n.ID, Key: n.Key, Kind: n.Kind, Name: n.Name, CIDR: n.CIDR, OrganizationID: n.OrganizationID,
		OwnerHostID: deref(n.OwnerHostID)}
}

func toNodeState(n node.Node) bridge.NodeState {
	return bridge.NodeState{ID: n.ID, Name: n.Name, NetworkID: n.NetworkID, Status: n.Status, Online: n.Online && !n.NeedsUpgrade}
}

func toHostInfo(h asset.Host) bridge.HostInfo {
	return bridge.HostInfo{ID: h.ID, NetworkID: h.NetworkID, NetworkKey: h.NetworkKey, Key: h.Key, IP: h.IP, Domain: h.Domain}
}

type bridgeTopology struct{ s *Services }

func (p bridgeTopology) Hosts(ctx context.Context, ids []int64) (map[int64]bridge.HostInfo, error) {
	items, err := p.s.Assets.Hosts(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bridge.HostInfo, len(items))
	for _, h := range items {
		out[h.ID] = toHostInfo(h)
	}
	return out, nil
}

func (p bridgeTopology) HostInNetwork(ctx context.Context, networkID int64, addr string) (*bridge.HostInfo, error) {
	h, err := p.s.Assets.FindHostInNetwork(ctx, networkID, addr)
	if err != nil || h == nil {
		return nil, err
	}
	hi := toHostInfo(*h)
	return &hi, nil
}

func (p bridgeTopology) HostsByAddress(ctx context.Context, orgID int64, addr string) ([]bridge.HostInfo, error) {
	items, err := p.s.Assets.FindHostsAcrossNetworks(ctx, orgID, addr)
	if err != nil {
		return nil, err
	}
	out := make([]bridge.HostInfo, len(items))
	for i, h := range items {
		out[i] = toHostInfo(h)
	}
	return out, nil
}

func (p bridgeTopology) VisibleNetworks(ctx context.Context, orgID int64) ([]bridge.NetworkInfo, error) {
	items, err := p.s.Assets.VisibleNetworks(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]bridge.NetworkInfo, len(items))
	for i, n := range items {
		out[i] = toBridgeNetwork(n)
	}
	return out, nil
}

func (p bridgeTopology) AllNodes(ctx context.Context) (map[int64]bridge.NodeState, error) {
	items, err := p.s.Nodes.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bridge.NodeState, len(items))
	for _, n := range items {
		out[n.ID] = toNodeState(n)
	}
	return out, nil
}

func (p bridgeTopology) SSHLogins(ctx context.Context, orgID int64) ([]bridge.ResourceInfo, error) {
	items, err := p.s.Resources.Logins(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var hostIDs []int64
	for _, c := range items {
		if c.HostID != nil {
			hostIDs = append(hostIDs, *c.HostID)
		}
	}
	keys, err := hostKeys(ctx, p.s.Assets, hostIDs)
	if err != nil {
		return nil, err
	}
	out := make([]bridge.ResourceInfo, len(items))
	for i, c := range items {
		out[i] = toResourceInfo(c, keys)
	}
	return out, nil
}

func (p bridgeDirectory) HostPlanes(ctx context.Context, hostIDs []int64) (map[int64][]int64, error) {
	return p.s.Assets.HostPlanes(ctx, hostIDs)
}

type expkitRules struct{ s *Services }

func (p expkitRules) HasRule(id string) bool { return p.s.Expkit.HasRule(id) }

type bridgeResolver struct{ s *Services }

func (p bridgeResolver) OrganizationExists(ctx context.Context, id int64) (bool, error) {
	return p.s.Organizations.Exists(ctx, id)
}

func (p bridgeResolver) GetSSHResource(ctx context.Context, id int64) (bridge.SSHResourceInfo, error) {
	v, err := p.s.Resources.Secret(ctx, id)
	if err != nil {
		return bridge.SSHResourceInfo{}, err
	}
	keys, err := hostKeys(ctx, p.s.Assets, []int64{deref(v.HostID)})
	if err != nil {
		return bridge.SSHResourceInfo{}, err
	}
	return bridge.SSHResourceInfo{ID: v.ID, OrganizationID: v.OrganizationID, Kind: v.Kind, Address: v.Address, Username: v.Username,
		Password: v.Password, Extra: v.Extra, Status: v.Status, Label: v.DisplayLabel(), HostID: deref(v.HostID), HostKey: keys[deref(v.HostID)]}, nil
}

type bridgePolicy struct{ s *Services }

func (p bridgePolicy) Policy(ctx context.Context, orgID int64) (hasDefault, strict bool, err error) {
	pol, err := p.s.Bridges.OrgPolicy(ctx, orgID)
	return pol.HasDefault, pol.Strict, err
}

func findBridge(ctx context.Context, s *Services, orgID int64, ref string) (bridge.Bridge, bool, error) {
	b, err := s.Bridges.FindNamed(ctx, orgID, ref)
	if errors.As(err, new(bridge.NotFoundError)) {
		return bridge.Bridge{}, false, nil
	}
	return b, err == nil, err
}

type expkitBridges struct{ s *Services }

func (p expkitBridges) Ref(ctx context.Context, orgID int64, ref string) (expkit.BridgeRef, bool, error) {
	b, found, err := findBridge(ctx, p.s, orgID, ref)
	if !found {
		return expkit.BridgeRef{}, false, err
	}
	return expkit.BridgeRef{ID: b.ID, Name: b.Name, OrganizationID: b.OrganizationID, Enabled: b.Enabled, Strict: b.Strict}, true, nil
}

func (p expkitBridges) Policy(ctx context.Context, orgID int64) (hasDefault, strict bool, err error) {
	return bridgePolicy(p).Policy(ctx, orgID)
}

type browserBridges struct{ s *Services }

func (p browserBridges) Ref(ctx context.Context, orgID int64, ref string) (browser.BridgeRef, bool, error) {
	b, found, err := findBridge(ctx, p.s, orgID, ref)
	if !found {
		return browser.BridgeRef{}, false, err
	}
	return browser.BridgeRef{ID: b.ID, Name: b.Name, OrganizationID: b.OrganizationID, Enabled: b.Enabled}, true, nil
}

func (p browserBridges) DialForOrg(ctx context.Context, orgID int64, bridgeRef, network, addr string) (net.Conn, error) {
	return p.s.Bridges.DialForOrg(ctx, orgID, bridgeRef, network, addr)
}

// ---- 测绘的端口 ----

func surveyHost(h asset.Host) survey.Host {
	addr := h.IP
	if addr == "" {
		addr = h.Domain
	}
	return survey.Host{
		ID: h.ID, NetworkID: h.NetworkID, Key: h.Key, Addr: addr,
		IsIP: h.Kind == asset.HostKindIP, Edge: h.Edge(), CDN: h.CDN,
		SourceHost: h.SourceHost, Scanned: h.ScannedAt != nil, Probed: h.ProbedAt != nil,
	}
}

func surveyHosts(hs []asset.Host) []survey.Host {
	out := make([]survey.Host, len(hs))
	for i, h := range hs {
		out[i] = surveyHost(h)
	}
	return out
}

type surveyAssetsTx struct{ s *Services }

func (p surveyAssetsTx) RegisterHostTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in survey.HostRegister) (survey.Host, bool, error) {
	h, created, err := p.s.Assets.RecordHostTx(ctx, tx, by, asset.HostRegisterInput{
		NetworkID: in.NetworkID, Key: in.Key, SourceMethod: in.SourceMethod, SourceHostID: in.SourceHostID, SourceSurveyID: in.SourceSurveyID,
	})
	return surveyHost(h), created, err
}

func (p surveyAssetsTx) AdmitTx(ctx context.Context, tx *journal.Tx, by journal.Actor, in survey.Admission) (survey.Admitted, error) {
	res, err := p.s.Assets.AdmitTx(ctx, tx, by, asset.AdmitInput{
		OrganizationID: in.OrganizationID, Target: asset.HostRef{ID: in.HostID}, SourceHostID: in.SourceHostID, Origin: in.Origin, Remark: in.Remark,
	})
	switch {
	case err != nil:
		return survey.Admitted{}, err
	case res.Excluded != nil:
		return survey.Admitted{Excluded: res.Excluded}, nil
	case res.Refused != nil:
		return survey.Admitted{}, res.Refused
	}
	return survey.Admitted{Joined: res.Joined}, nil
}

func (p surveyAssetsTx) RelateTx(ctx context.Context, tx *journal.Tx, by journal.Actor, kind string, hostID, targetHostID int64) error {
	return p.s.Assets.RelateTx(ctx, tx, by, kind, hostID, targetHostID)
}

// RecordObservationTx 严格解码节点观测（拒绝未知字段）并按平面合并写入。
func (p surveyAssetsTx) RecordObservationTx(ctx context.Context, tx *journal.Tx, by journal.Actor, networkID int64, raw json.RawMessage) (survey.Recorded, error) {
	var o asset.Observation
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return survey.Recorded{}, asset.InvalidError{Msg: "observation: " + err.Error()}
	}
	o.NetworkID = max(networkID, asset.PublicNetworkID)
	res, err := p.s.Assets.RecordObservationTx(ctx, tx, by, o)
	if err != nil {
		return survey.Recorded{}, err
	}
	a := res.Asset
	return survey.Recorded{ID: a.ID, Kind: a.Kind, Label: a.Ref().Label, Protocol: a.Protocol, Created: res.Created, Changed: res.Changed}, nil
}

func (p surveyAssetsTx) MarkScannedTx(ctx context.Context, tx *journal.Tx, hostID int64) error {
	return p.s.Assets.MarkScannedTx(ctx, tx, hostID)
}

func (p surveyAssetsTx) MarkProbedTx(ctx context.Context, tx *journal.Tx, hostID int64) error {
	return p.s.Assets.MarkProbedTx(ctx, tx, hostID)
}

func (p surveyAssetsTx) FindHostTx(ctx context.Context, tx *journal.Tx, networkID int64, addr string) (survey.Host, bool, error) {
	h, ok, err := p.s.Assets.FindHostTx(ctx, tx, networkID, addr)
	return surveyHost(h), ok, err
}

func (p surveyAssetsTx) HostTx(ctx context.Context, tx *journal.Tx, id int64) (survey.Host, error) {
	h, err := p.s.Assets.HostTx(ctx, tx, id)
	return surveyHost(h), err
}

func (p surveyAssetsTx) MemberTx(ctx context.Context, tx *journal.Tx, organizationID, hostID int64) (bool, error) {
	return p.s.Assets.MemberTx(ctx, tx, organizationID, hostID)
}

func (p surveyAssetsTx) ResolvedTx(ctx context.Context, tx *journal.Tx, domainID int64) ([]survey.Host, error) {
	hs, err := p.s.Assets.ResolvedTx(ctx, tx, domainID)
	return surveyHosts(hs), err
}

func (p surveyAssetsTx) JoinedFromTx(ctx context.Context, tx *journal.Tx, orgID, sourceHostID int64, since time.Time, limit int) ([]string, int, error) {
	return p.s.Assets.JoinedFromTx(ctx, tx, orgID, sourceHostID, since, limit)
}

func (p surveyAssetsTx) WebPortsTx(ctx context.Context, tx *journal.Tx, hostID int64) ([]int, error) {
	return p.s.Assets.WebPortsTx(ctx, tx, hostID)
}

func (p surveyAssetsTx) HasAssetTx(ctx context.Context, tx *journal.Tx, hostID int64, port int) (bool, error) {
	return p.s.Assets.HasAssetTx(ctx, tx, hostID, port)
}

func (p surveyAssetsTx) CountAssetsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (int64, error) {
	return p.s.Assets.CountAssetsTx(ctx, tx, hostIDs)
}

func (p surveyAssetsTx) OrganizationNetworksTx(ctx context.Context, tx *journal.Tx, organizationID int64) ([]int64, error) {
	return p.s.Assets.OrganizationNetworksTx(ctx, tx, organizationID)
}

func (p surveyAssetsTx) OrganizationNetworks(ctx context.Context, organizationID int64) ([]int64, error) {
	return p.s.Assets.OrganizationNetworks(ctx, organizationID)
}

// surveyRoutes 规划测绘路线：公网平面（.onion）经组织默认网桥，其余平面入口节点已驻留目标平面且无后续跳时不锁定执行节点。
type surveyRoutes struct{ s *Services }

func (p surveyRoutes) StrictEgress(ctx context.Context, organizationID int64) (bool, error) {
	pol, err := p.s.Bridges.OrgPolicy(ctx, organizationID)
	return pol.Strict, err
}

func (p surveyRoutes) Route(ctx context.Context, organizationID, networkID int64) (survey.Route, error) {
	var plan bridge.Plan
	var err error
	if networkID == bridge.PublicNetworkID {
		plan, err = p.s.Bridges.PlanDefaultExit(ctx, organizationID)
	} else {
		plan, err = p.s.Bridges.PlanNetwork(ctx, organizationID, networkID)
	}
	if err != nil || !plan.Reachable {
		return survey.Route{Reason: plan.Reason}, err
	}
	out := survey.Route{Reachable: true}
	after := plan.Route
	if len(after) > 0 && after[0].Kind == bridge.HopNode {
		after = after[1:]
	}
	if plan.EntryNodeID != nil && (len(after) > 0 || plan.EntryNetworkID != networkID) {
		steps, err := json.Marshal(plan.Route)
		if err != nil {
			return survey.Route{}, err
		}
		raw, err := json.Marshal(plan.Raw)
		if err != nil {
			return survey.Route{}, err
		}
		out.EntryNodeID, out.BridgeID, out.BridgeGeneration, out.Steps, out.Raw = *plan.EntryNodeID, plan.BridgeID, plan.BridgeGeneration, steps, raw
	}
	return out, nil
}

// ---- 探针的端口 ----

func toResourceMeta(c resource.Resource) probe.ResourceMeta {
	return probe.ResourceMeta{
		ID: c.ID, OrganizationID: c.OrganizationID, HostID: c.HostID, NetworkID: c.NetworkID, SourceHostID: c.SourceHostID,
		SourceResourceID: c.SourceResourceID, Kind: c.Kind, Title: c.Title, Summary: c.Summary, Address: c.Address,
		Username: c.Username, Extra: c.Extra, Status: c.Status, Label: c.DisplayLabel(),
	}
}

func toProbeHost(h asset.Host) probe.HostNode {
	return probe.HostNode{ID: h.ID, NetworkID: h.NetworkID, NetworkKey: h.NetworkKey, Key: h.Key, IP: h.IP, Domain: h.Domain}
}

func toProbeNetwork(n asset.Network) probe.NetworkNode {
	return probe.NetworkNode{ID: n.ID, Key: n.Key, Kind: n.Kind, Name: n.Name, CIDR: n.CIDR, OrganizationID: n.OrganizationID, OwnerHostID: n.OwnerHostID}
}

func resourceErr(err error) error {
	switch {
	case errors.Is(err, resource.ErrNotFound):
		return probe.NotFoundError{Msg: err.Error()}
	case errors.Is(err, resource.ErrInvalid):
		return probe.InvalidError{Msg: err.Error()}
	}
	return err
}

type probeTopology struct{ s *Services }

func (t probeTopology) GetResource(ctx context.Context, id int64) (probe.ResourceMeta, error) {
	c, err := t.s.Resources.Get(ctx, 0, id)
	if err != nil {
		return probe.ResourceMeta{}, resourceErr(err)
	}
	return toResourceMeta(c), nil
}

func (t probeTopology) GetResourceSecret(ctx context.Context, id int64) (probe.ResourceSecret, error) {
	v, err := t.s.Resources.Secret(ctx, id)
	if err != nil {
		return probe.ResourceSecret{}, resourceErr(err)
	}
	return probe.ResourceSecret{ResourceMeta: toResourceMeta(v.Resource), Password: v.Password}, nil
}

func (t probeTopology) GetHost(ctx context.Context, id int64) (probe.HostNode, error) {
	items, err := t.s.Assets.Hosts(ctx, []int64{id})
	if err != nil {
		return probe.HostNode{}, err
	}
	if len(items) == 0 {
		return probe.HostNode{}, probe.NotFoundError{Msg: "host not found"}
	}
	return toProbeHost(items[0]), nil
}

func (t probeTopology) FindHostInNetwork(ctx context.Context, networkID int64, addr string) (*probe.HostNode, error) {
	h, err := t.s.Assets.FindHostInNetwork(ctx, networkID, addr)
	if err != nil || h == nil {
		return nil, err
	}
	hn := toProbeHost(*h)
	return &hn, nil
}

func (t probeTopology) NetworkByKey(ctx context.Context, key string) (*probe.NetworkNode, error) {
	n, err := t.s.Assets.NetworkByKey(ctx, key)
	if errors.As(err, new(asset.NotFoundError)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	nn := toProbeNetwork(n)
	return &nn, nil
}

func (t probeTopology) HostNetworks(ctx context.Context, organizationID, hostID int64) ([]probe.HostNetworkEdge, error) {
	items, err := t.s.Assets.HostNetworksOf(ctx, hostID)
	if err != nil {
		return nil, err
	}
	out := []probe.HostNetworkEdge{}
	for _, e := range items {
		if e.Kind != asset.NetworkKindPublic && (e.OrganizationID == nil || *e.OrganizationID != organizationID) {
			continue
		}
		out = append(out, probe.HostNetworkEdge{HostID: e.HostID, NetworkID: e.NetworkID, NetworkKey: e.NetworkKey, LocalIP: e.LocalIP})
	}
	return out, nil
}

func (t probeTopology) ListNodes(ctx context.Context) ([]probe.OnlineNode, error) {
	items, err := t.s.Nodes.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]probe.OnlineNode, len(items))
	for i, n := range items {
		out[i] = probe.OnlineNode{ID: n.ID, Name: n.Name, NetworkID: n.NetworkID, Online: n.Online && !n.NeedsUpgrade, Active: n.Status == node.Active}
		if n.LastHeartbeatAt != nil {
			out[i].LastSeenAt = *n.LastHeartbeatAt
		}
	}
	return out, nil
}

func (t probeTopology) IsMember(ctx context.Context, organizationID, hostID int64) (bool, error) {
	return t.s.Assets.IsMember(ctx, organizationID, hostID)
}

func (t probeTopology) MatchExclusion(ctx context.Context, organizationID int64, action, target string) (*rule.Exclusion, error) {
	return t.s.Organizations.MatchExclusion(ctx, organizationID, action, target)
}

type probeResources struct{ s *Services }

func (p probeResources) LockLiveTx(ctx context.Context, tx *journal.Tx, id int64) (probe.ResourceMeta, error) {
	c, err := p.s.Resources.LockLiveTx(ctx, tx, id)
	if err != nil {
		return probe.ResourceMeta{}, resourceErr(err)
	}
	return toResourceMeta(c), nil
}

func (p probeResources) AnchoredTx(ctx context.Context, tx *journal.Tx, organizationID int64, hostIDs []int64) ([]int64, error) {
	return p.s.Resources.AnchoredTx(ctx, tx, organizationID, hostIDs)
}

func (p probeResources) Fingerprint(ctx context.Context, id int64) (string, error) {
	v, err := p.s.Resources.Secret(ctx, id)
	if err != nil {
		return "", resourceErr(err)
	}
	return v.Fingerprint, nil
}

func (p probeResources) RecordProbeOutcome(ctx context.Context, by probe.Attribution, resourceID int64, o probe.ProbeOutcome) (bool, error) {
	applied, err := p.s.Resources.RecordVerification(ctx, by.Actor, resourceID, resource.Verification{
		Valid: o.Valid, Summary: o.Summary, HostID: deref(o.HostID), Fingerprint: o.ExpectFingerprint,
	})
	return applied, resourceErr(err)
}

func (p probeResources) Upsert(ctx context.Context, by probe.Attribution, organizationID int64, in probe.ExtractedInput) (int64, bool, error) {
	c := in.Resource
	res, err := p.s.Resources.Upsert(ctx, by.Actor, resource.NewInput{
		OrganizationID: organizationID, Kind: c.Kind, Title: c.Title, Address: c.Address, Username: c.Username, Password: c.Password,
		Extra: c.Extra, Source: c.SourcePath, HostID: deref(in.HostID), NetworkID: deref(in.NetworkID),
		Provenance:       &resource.Provenance{Method: c.SourceMethod, HostID: deref(in.SourceHostID), ResourceID: in.SourceResourceID},
		RespectTombstone: true,
	})
	if err != nil || res.Tombstone {
		return 0, false, resourceErr(err)
	}
	return res.Resource.ID, res.Created, nil
}

type probeAssets struct{ s *Services }

func (p probeAssets) Admit(ctx context.Context, by probe.Attribution, organizationID int64, in probe.AdmitInput) (probe.Admission, error) {
	origin, source := asset.OriginProbeAnchor, int64(0)
	if in.Source == probe.SourceDerived {
		origin, source = asset.OriginProbeDiscovered, in.SourceHostID
	}
	res, err := p.s.Assets.Admit(ctx, by.Actor, asset.AdmitInput{
		OrganizationID: organizationID, Target: asset.HostRef{NetworkID: max(in.NetworkID, asset.PublicNetworkID), Key: in.Target},
		SourceHostID: source, Method: in.Method, Origin: origin, Remark: in.Remark,
	})
	if err != nil {
		return probe.Admission{}, err
	}
	if res.Refused != nil {
		return probe.Admission{Skipped: refusedReason(res.Refused)}, nil
	}
	h := toProbeHost(res.Host)
	return probe.Admission{Host: &h, Joined: res.Joined}, nil
}

func (p probeAssets) EnsureLocalPlane(ctx context.Context, by probe.Attribution, organizationID, hostID int64) (probe.NetworkNode, error) {
	n, err := p.s.Assets.EnsureLocalPlane(ctx, by.Actor, organizationID, hostID)
	return toProbeNetwork(n), err
}

func (p probeAssets) EnsurePrivatePlane(ctx context.Context, by probe.Attribution, organizationID int64, key, name, cidr string) (probe.NetworkNode, string, error) {
	res, err := p.s.Assets.EnsurePrivatePlane(ctx, by.Actor, organizationID, key, name, cidr)
	if errors.As(err, new(asset.RefusedError)) {
		return probe.NetworkNode{}, refusedReason(err), nil
	}
	return toProbeNetwork(res.Network), "", err
}

func (p probeAssets) UpsertHostNetwork(ctx context.Context, by probe.Attribution, organizationID, hostID, networkID int64, localIP string) error {
	return p.s.Assets.AttachHostNetwork(ctx, by.Actor, organizationID, hostID, networkID, localIP)
}

// RecordObservation 写入探针观测；目标主机未通过入组织闸门时返回拒绝原因且不写入。
func (p probeAssets) RecordObservation(ctx context.Context, by probe.Attribution, organizationID, networkID, sourceHostID int64, ep nodeapi.DiscoveredEndpoint) (probe.Observed, string, error) {
	o := asset.Observation{
		NetworkID: max(networkID, asset.PublicNetworkID), Hostname: ep.Hostname, Port: ep.Port, Transport: ep.Transport,
		Security: ep.Security, Protocol: ep.Protocol, RawBanner: ep.RawBanner, OS: ep.OS,
	}
	if ip := strings.TrimSpace(ep.IP); ip != "" {
		o.IP = &ip
	}
	res, err := p.s.Assets.UpsertAsset(ctx, by.Actor, asset.AssetWrite{OrganizationID: organizationID, Observation: o, SourceHostID: sourceHostID,
		Origin: asset.OriginProbeDiscovered})
	if errors.As(err, new(asset.RefusedError)) {
		return probe.Observed{}, refusedReason(err), nil
	}
	if err != nil {
		return probe.Observed{}, "", err
	}
	a := res.Asset
	return probe.Observed{AssetID: a.ID, Label: a.Ref().Label, Protocol: a.Protocol, Created: res.Created, Changed: res.Changed}, "", nil
}

func (p probeAssets) MergeNetworks(ctx context.Context, by probe.Attribution, organizationID, sourceNetworkID, targetNetworkID int64) (string, error) {
	_, err := p.s.Assets.MergeNetworks(ctx, by.Actor, sourceNetworkID, targetNetworkID, organizationID)
	if errors.As(err, new(asset.RefusedError)) {
		return refusedReason(err), nil
	}
	return "", err
}

// probeSurveys 将探针发现的主机交由测绘登记；4xx 闸门拒绝转为略过原因。
type probeSurveys struct{ s *Services }

func (p probeSurveys) Register(ctx context.Context, by probe.Attribution, organizationID, networkID int64, h nodeapi.DiscoveredHost, sourceHostID int64) (probe.Admission, error) {
	reg, err := p.s.Surveys.Register(ctx, by.Actor, survey.RegisterInput{
		OrganizationID: organizationID, NetworkID: max(networkID, asset.PublicNetworkID), SourceMethod: h.Method, SourceHostID: sourceHostID,
		RegisterItem: survey.RegisterItem{Target: h.Target, Remark: h.Method},
	})
	var status interface{ HTTPStatus() int }
	if errors.As(err, &status) && status.HTTPStatus() < 500 {
		return probe.Admission{Skipped: refusedReason(err)}, nil
	}
	if err != nil {
		return probe.Admission{}, err
	}
	items, err := p.s.Assets.Hosts(ctx, []int64{reg.Host.ID})
	if err != nil {
		return probe.Admission{}, err
	}
	if len(items) == 0 {
		return probe.Admission{}, fmt.Errorf("host %d registered for the probe is gone", reg.Host.ID)
	}
	hn := toProbeHost(items[0])
	out := probe.Admission{Host: &hn, Joined: !reg.AlreadyRegistered}
	if reg.Survey != nil {
		out.SurveyID = reg.Survey.ID
	}
	return out, nil
}

type probeRoutes struct{ s *Services }

func (p probeRoutes) PlanResource(ctx context.Context, resourceID, bridgeID int64) (probe.RoutePlan, error) {
	plan, err := p.s.Bridges.PlanResource(ctx, resourceID, bridgeID)
	if errors.As(err, new(bridge.NotFoundError)) {
		return probe.RoutePlan{}, probe.NotFoundError{Msg: err.Error()}
	}
	if err != nil {
		return probe.RoutePlan{}, err
	}
	route, err := json.Marshal(plan.Route)
	if err != nil {
		return probe.RoutePlan{}, err
	}
	raw, err := json.Marshal(plan.Raw)
	if err != nil {
		return probe.RoutePlan{}, err
	}
	return probe.RoutePlan{
		Reachable: plan.Reachable, Mode: plan.Mode, BridgeID: plan.BridgeID, BridgeName: plan.BridgeName, BridgeGeneration: plan.BridgeGeneration,
		TargetHostID: plan.TargetHostID, TargetHost: plan.TargetHost, TargetAddress: plan.TargetAddress, TargetNetworkID: plan.TargetNetworkID,
		TargetNetwork: plan.TargetNetwork, EntryNodeID: plan.EntryNodeID, EntryNodeName: plan.EntryNodeName, EntryNetworkID: plan.EntryNetworkID,
		EntryNetwork: plan.EntryNetwork, Route: route, Summary: plan.Summary, Reason: plan.Reason, Raw: raw, Lifted: plan.Lifted,
	}, nil
}

func (p probeRoutes) Assemble(ctx context.Context, executor int64, plan probe.RoutePlan) ([]nodeapi.Hop, error) {
	var raw []bridge.Hop
	if len(plan.Raw) > 0 {
		if err := json.Unmarshal(plan.Raw, &raw); err != nil {
			return nil, err
		}
	}
	return p.s.Bridges.AssembleRoute(ctx, executor, raw, plan.TargetNetworkID, plan.TargetNetwork)
}

func (p probeRoutes) BridgeState(ctx context.Context, id int64) (int64, bool, bool, error) {
	return p.s.Bridges.BridgeState(ctx, id)
}
