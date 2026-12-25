package wiring

import (
	"cmp"
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// 统一网络与资产拓扑快照（/api/v1/graph/topology）：经各领域只读 Service 组装平面，网桥，主机，资源，资产与漏洞。

const (
	topologyLeafHosts     = 8
	topologyLeafResources = 8
	topologyUnlocated     = 24
	topologyMaxFindings   = 24
	topologyFocusAssets   = 12
	topologyPage          = 200
)

// TopologyView 是统一网络拓扑快照；UnlocatedResources 为未定位资源总数（Resources 仅含前 topologyUnlocated 条）。
type TopologyView struct {
	OrganizationID     int64              `json:"organization_id"`
	Organization       *TopologyOrg       `json:"organization,omitempty"`
	EffectiveBridgeID  int64              `json:"effective_bridge_id,omitempty"`
	Nodes              []TopologyNode     `json:"nodes"`
	Bridges            []TopologyBridge   `json:"bridges"`
	Networks           []TopologyNetwork  `json:"networks"`
	Hosts              []TopologyHost     `json:"hosts"`
	Resources          []TopologyResource `json:"resources"`
	Assets             []TopologyAsset    `json:"assets"`
	Findings           []TopologyFinding  `json:"findings"`
	UnlocatedResources int                `json:"unlocated_resources"`
}

type TopologyOrg struct {
	ID   int64  `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

type TopologyNode struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	NetworkID       int64      `json:"network_id"`
	Status          string     `json:"status"`
	Online          bool       `json:"online"`
	NeedsUpgrade    bool       `json:"needs_upgrade"`
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at,omitempty"`
	InstanceName    string     `json:"instance_name,omitempty"`
}

type TopologyBridge struct {
	ID               int64        `json:"id"`
	OrganizationID   int64        `json:"organization_id"`
	Name             string       `json:"name"`
	Enabled          bool         `json:"enabled"`
	IsDefault        bool         `json:"is_default"`
	EffectiveDefault bool         `json:"effective_default"`
	Strict           bool         `json:"strict"`
	Ready            bool         `json:"ready"`
	Problem          string       `json:"problem,omitempty"`
	Hops             []bridge.Hop `json:"hops"`
	Reach            []int64      `json:"reach"`
}

// TopologyNetwork 中 Hosts 与 Resources 为该平面经 member 与 in_network 关联的总数。
type TopologyNetwork struct {
	ID             int64       `json:"id"`
	Key            string      `json:"key"`
	Kind           string      `json:"kind"`
	Name           string      `json:"name,omitempty"`
	CIDR           string      `json:"cidr,omitempty"`
	OrganizationID *int64      `json:"organization_id,omitempty"`
	OwnerHostID    *int64      `json:"owner_host_id,omitempty"`
	Hosts          int         `json:"hosts"`
	Resources      int         `json:"resources"`
	Plan           bridge.Plan `json:"plan"`
}

type TopologyHost struct {
	ID                 int64   `json:"id"`
	Key                string  `json:"key"`
	Kind               string  `json:"kind"`
	NetworkID          int64   `json:"network_id"`
	AttachedNetworkIDs []int64 `json:"attached_network_ids,omitempty"`
	LocalNetworkID     int64   `json:"local_network_id,omitempty"`
	CDN                string  `json:"cdn,omitempty"`
	SourceHostID       *int64  `json:"source_host_id,omitempty"`
	Assets             int64   `json:"assets"`
}

// TopologyResource 中 Foothold 表示资源有效且可作为跳板（dialer.HopResourceKinds）。
type TopologyResource struct {
	ID               int64        `json:"id"`
	OrganizationID   int64        `json:"organization_id"`
	Kind             string       `json:"kind"`
	Label            string       `json:"label"`
	Address          string       `json:"address,omitempty"`
	Username         string       `json:"username,omitempty"`
	Status           string       `json:"status"`
	NetworkID        *int64       `json:"network_id,omitempty"`
	HostID           *int64       `json:"host_id,omitempty"`
	Route            []bridge.Hop `json:"route,omitempty"`
	SourceHostID     *int64       `json:"source_host_id,omitempty"`
	SourceResourceID *int64       `json:"source_resource_id,omitempty"`
	SourceMethod     string       `json:"source_method,omitempty"`
	Summary          string       `json:"summary,omitempty"`
	Foothold         bool         `json:"foothold,omitempty"`
}

type TopologyAsset struct {
	ID       int64  `json:"id"`
	HostID   int64  `json:"host_id"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Detail   string `json:"detail,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Status   string `json:"status"`
}

type TopologyFinding struct {
	ID             int64   `json:"id"`
	OrganizationID int64   `json:"organization_id"`
	Title          string  `json:"title"`
	Severity       string  `json:"severity"`
	Category       string  `json:"category"`
	Status         string  `json:"status"`
	AssetIDs       []int64 `json:"asset_ids,omitempty"`
	HostIDs        []int64 `json:"host_ids,omitempty"`
}

func parseFocus(raw string) (kind string, id int64) {
	k, v, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return "", 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return "", 0
	}
	return k, n
}

func assetGraphLabel(a asset.Asset) string {
	addr := a.Hostname
	if a.Kind == asset.KindEndpoint && a.IP != nil {
		addr = *a.IP
	}
	if addr == "" {
		addr = a.Host
	}
	return net.JoinHostPort(addr, strconv.Itoa(a.Port))
}

func topologyAsset(a asset.Asset) TopologyAsset {
	return TopologyAsset{
		ID:       a.ID,
		HostID:   a.HostID,
		Kind:     a.Kind,
		Label:    assetGraphLabel(a),
		Detail:   cmp.Or(a.HTTPTitle, a.Protocol),
		Protocol: a.Protocol,
		Status:   a.Status,
	}
}

func foothold(c resource.Resource) bool {
	if c.Status != "valid" {
		return false
	}
	for hop := range dialer.HopResourceKinds {
		if dialer.ResourceServesHop(hop, c.Kind) {
			return true
		}
	}
	return false
}

func readAll[T any](read func(limit, offset int) (httpx.Page[T], error)) ([]T, error) {
	var out []T
	for {
		page, err := read(topologyPage, len(out))
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(page.Items) < topologyPage || len(out) >= page.Total {
			return out, nil
		}
	}
}

type idSet struct {
	seen map[int64]bool
	list []int64
}

func (s *idSet) add(ids ...int64) {
	if s.seen == nil {
		s.seen = map[int64]bool{}
	}
	for _, id := range ids {
		if id > 0 && !s.seen[id] {
			s.seen[id] = true
			s.list = append(s.list, id)
		}
	}
}

func chunks(ids []int64) [][]int64 {
	var out [][]int64
	for len(ids) > 0 {
		n := min(len(ids), topologyPage)
		out = append(out, ids[:n])
		ids = ids[n:]
	}
	return out
}

// Topology 组装指定组织（0 为全局）的拓扑快照；focus（<kind>:<id>）确保目标实体包含在结果中。
func (s *Services) Topology(ctx context.Context, organizationID int64, focus string) (TopologyView, error) {
	focusKind, focusID := parseFocus(focus)
	out := TopologyView{
		OrganizationID: organizationID,
		Nodes:          []TopologyNode{},
		Bridges:        []TopologyBridge{},
		Networks:       []TopologyNetwork{},
		Hosts:          []TopologyHost{},
		Resources:      []TopologyResource{},
		Assets:         []TopologyAsset{},
		Findings:       []TopologyFinding{},
	}
	if organizationID > 0 {
		org, err := s.Organizations.Get(ctx, organizationID)
		if err != nil {
			return TopologyView{}, err
		}
		out.Organization = &TopologyOrg{ID: org.ID, Key: org.Key, Name: org.Name}
	}

	// 1. 可见平面及各平面第一页主机与资源
	nets, err := readAll(func(limit, offset int) (httpx.Page[asset.Network], error) {
		return s.Assets.ListNetworks(ctx, asset.NetworkFilter{OrganizationID: organizationID, Limit: limit, Offset: offset})
	})
	if err != nil {
		return TopologyView{}, err
	}
	visibleNet := map[int64]bool{}
	localByOwner := map[int64]int64{}
	netIDs := make([]int64, 0, len(nets))
	for _, n := range nets {
		visibleNet[n.ID] = true
		netIDs = append(netIDs, n.ID)
		if n.Kind == asset.NetworkKindLocal && n.OwnerHostID != nil {
			localByOwner[*n.OwnerHostID] = n.ID
		}
	}
	first := func(links func(context.Context, string, pgdb.LinkQuery) (pgdb.Links, error), edge string, limit int) (pgdb.Links, error) {
		if len(netIDs) == 0 {
			return pgdb.Links{}, nil
		}
		return links(ctx, edge, pgdb.LinkQuery{OrganizationID: organizationID, Out: true, Anchors: netIDs, Limit: limit, Each: true})
	}
	members, err := first(s.Assets.GraphLinks, asset.GraphMember, topologyLeafHosts)
	if err != nil {
		return TopologyView{}, err
	}
	placed, err := first(s.Resources.GraphLinks, resource.GraphInNetwork, topologyLeafResources)
	if err != nil {
		return TopologyView{}, err
	}

	// 2. 网桥与生效默认网桥
	brs, err := readAll(func(limit, offset int) (httpx.Page[bridge.Bridge], error) {
		return s.Bridges.List(ctx, bridge.Filter{OrganizationID: organizationID, IncludeGlobal: true, Limit: limit, Offset: offset})
	})
	if err != nil {
		return TopologyView{}, err
	}
	brViews, err := s.BridgeViews(ctx, brs)
	if err != nil {
		return TopologyView{}, err
	}
	eff, err := s.Bridges.Effective(ctx, organizationID)
	if err != nil {
		return TopologyView{}, err
	}
	if eff.Effective != nil {
		out.EffectiveBridgeID = eff.Effective.ID
	}
	referencedNodes := map[int64]bool{}
	var wantRes idSet
	for _, b := range brViews {
		reach := []int64{}
		for _, id := range b.Reach {
			if visibleNet[id] {
				reach = append(reach, id)
			}
		}
		for _, h := range b.Hops {
			if h.Kind == bridge.HopNode {
				referencedNodes[h.NodeID] = true
			}
			if h.Kind == bridge.HopResource {
				wantRes.add(h.ResourceID)
			}
		}
		out.Bridges = append(out.Bridges, TopologyBridge{
			ID:               b.ID,
			OrganizationID:   b.OrganizationID,
			Name:             b.Name,
			Enabled:          b.Enabled,
			IsDefault:        b.IsDefault,
			EffectiveDefault: b.ID == out.EffectiveBridgeID,
			Strict:           b.Strict,
			Ready:            b.Ready,
			Problem:          b.Problem,
			Hops:             b.Hops,
			Reach:            reach,
		})
	}

	// 3. 资源集合（平面首页，跳板，覆盖路由，网桥引用，聚焦与未定位样本）
	for _, id := range netIDs {
		wantRes.add(placed.Pages[id]...)
	}
	for _, kinds := range dialer.HopResourceKinds {
		for _, kind := range kinds {
			list, err := readAll(func(limit, offset int) (httpx.Page[resource.Resource], error) {
				return s.Resources.List(ctx, organizationID, resource.Filter{Kind: kind, Status: "valid", Limit: limit, Offset: offset})
			})
			if err != nil {
				return TopologyView{}, err
			}
			for _, c := range list {
				wantRes.add(c.ID)
			}
		}
	}
	routed, err := s.Bridges.RoutedResources(ctx, organizationID)
	if err != nil {
		return TopologyView{}, err
	}
	wantRes.add(routed...)
	if focusKind == resource.GraphKind {
		wantRes.add(focusID)
	}
	unlocated, err := s.Resources.List(ctx, organizationID, resource.Filter{Unlocated: true, Limit: topologyUnlocated})
	if err != nil {
		return TopologyView{}, err
	}
	out.UnlocatedResources = unlocated.Total
	for _, c := range unlocated.Items {
		wantRes.add(c.ID)
	}
	views := map[int64]ResourceView{}
	readResources := func(ids []int64) error {
		var todo []int64
		for _, id := range ids {
			if _, ok := views[id]; !ok {
				todo = append(todo, id)
			}
		}
		for _, batch := range chunks(todo) {
			page, err := s.Resources.List(ctx, organizationID, resource.Filter{IDs: batch, Limit: len(batch)})
			if err != nil {
				return err
			}
			vs, err := s.ResourceViews(ctx, page.Items)
			if err != nil {
				return err
			}
			for _, v := range vs {
				views[v.ID] = v
			}
		}
		return nil
	}
	if err := readResources(wantRes.list); err != nil {
		return TopologyView{}, err
	}
	// 补全覆盖路由引用的资源及聚焦资源的一层来源
	var more idSet
	for _, id := range wantRes.list {
		v, ok := views[id]
		if !ok {
			continue
		}
		for _, h := range v.Route {
			if h.Kind == bridge.HopResource {
				more.add(h.ResourceID)
			}
		}
		if focusKind == resource.GraphKind && v.ID == focusID && v.SourceResourceID != nil {
			more.add(*v.SourceResourceID)
		}
	}
	wantRes.add(more.list...)
	if err := readResources(more.list); err != nil {
		return TopologyView{}, err
	}
	referencedHosts := map[int64]bool{}
	for _, id := range wantRes.list {
		v, ok := views[id]
		if !ok {
			continue
		}
		for _, h := range v.Route {
			if h.Kind == bridge.HopNode {
				referencedNodes[h.NodeID] = true
			}
		}
		if v.HostID != nil {
			referencedHosts[*v.HostID] = true
		}
		if v.SourceHostID != nil {
			referencedHosts[*v.SourceHostID] = true
		}
		out.Resources = append(out.Resources, TopologyResource{
			ID:               v.ID,
			OrganizationID:   v.OrganizationID,
			Kind:             v.Kind,
			Label:            v.Resource.Label(),
			Address:          v.Address,
			Username:         v.Username,
			Status:           v.Status,
			NetworkID:        v.NetworkID,
			HostID:           v.HostID,
			Route:            v.Route,
			SourceHostID:     v.SourceHostID,
			SourceResourceID: v.SourceResourceID,
			SourceMethod:     v.SourceMethod,
			Summary:          v.Summary,
			Foothold:         foothold(v.Resource),
		})
	}

	// 4. 各平面实时可达计划
	planTargets := make([]bridge.NetworkTarget, 0, len(nets))
	for _, n := range nets {
		planOrg := organizationID
		if planOrg == 0 {
			if n.OrganizationID != nil && *n.OrganizationID > 0 {
				planOrg = *n.OrganizationID
			} else if n.Kind == asset.NetworkKindLocal && n.OwnerHostID != nil {
				if orgs, err := s.Assets.HostOrganizations(ctx, *n.OwnerHostID); err == nil && len(orgs) > 0 {
					planOrg = orgs[0]
				}
			}
		}
		planTargets = append(planTargets, bridge.NetworkTarget{OrganizationID: planOrg, NetworkID: n.ID})
	}
	plans, err := s.Bridges.PlanNetworks(ctx, planTargets)
	if err != nil {
		return TopologyView{}, err
	}
	for _, n := range nets {
		plan := plans[n.ID]
		if plan.EntryNodeID != nil {
			referencedNodes[*plan.EntryNodeID] = true
		}
		out.Networks = append(out.Networks, TopologyNetwork{
			ID:             n.ID,
			Key:            n.Key,
			Kind:           n.Kind,
			Name:           n.Name,
			CIDR:           n.CIDR,
			OrganizationID: n.OrganizationID,
			OwnerHostID:    n.OwnerHostID,
			Hosts:          members.Counts[n.ID],
			Resources:      placed.Counts[n.ID],
			Plan:           plan,
		})
	}

	// 5. 可见平面在用节点及被引用或聚焦节点
	allNodes, err := s.Nodes.List(ctx)
	if err != nil {
		return TopologyView{}, err
	}
	for _, n := range allNodes {
		if (n.Status != node.Active || !visibleNet[n.NetworkID]) && !referencedNodes[n.ID] && (focusKind != node.GraphKind || n.ID != focusID) {
			continue
		}
		out.Nodes = append(out.Nodes, TopologyNode{
			ID:              n.ID,
			Name:            n.Name,
			NetworkID:       n.NetworkID,
			Status:          n.Status,
			Online:          n.Online,
			NeedsUpgrade:    n.NeedsUpgrade,
			LastHeartbeatAt: n.LastHeartbeatAt,
			InstanceName:    n.InstanceName,
		})
	}

	// 6. 开放漏洞（含聚焦漏洞）及关联资产
	findPage, err := s.Findings.List(ctx, organizationID, finding.Filter{Limit: topologyMaxFindings})
	if err != nil {
		return TopologyView{}, err
	}
	findings := findPage.Items
	if focusKind == finding.GraphKind && !slices.ContainsFunc(findings, func(f finding.Finding) bool { return f.ID == focusID }) {
		if f, err := s.Findings.Get(ctx, organizationID, focusID); err == nil {
			findings = append(findings, f)
		}
	}
	var wantAssets idSet
	if focusKind == asset.GraphKindAsset {
		wantAssets.add(focusID)
	}
	for _, f := range findings {
		if !finding.Open(f.Status) && (focusKind != finding.GraphKind || f.ID != focusID) {
			continue
		}
		out.Findings = append(out.Findings, TopologyFinding{
			ID:             f.ID,
			OrganizationID: f.OrganizationID,
			Title:          f.Title,
			Severity:       f.Severity,
			Category:       f.Category,
			Status:         f.Status,
			AssetIDs:       f.AssetIDs,
			HostIDs:        f.HostIDs,
		})
		wantAssets.add(f.AssetIDs...)
		for _, id := range f.HostIDs {
			referencedHosts[id] = true
		}
	}
	assets := map[int64]TopologyAsset{}
	for _, id := range wantAssets.list {
		a, err := s.Assets.Asset(ctx, id)
		if err != nil {
			continue
		}
		referencedHosts[a.HostID] = true
		assets[a.ID] = topologyAsset(a)
	}
	if focusKind == asset.GraphKindHost {
		referencedHosts[focusID] = true
		if list, _, err := s.Assets.HostAssets(ctx, focusID, topologyFocusAssets); err == nil {
			for _, a := range list {
				if _, ok := assets[a.ID]; !ok {
					assets[a.ID] = topologyAsset(a)
				}
			}
		}
	}

	// 7. 主机集合（平面首页、局部平面宿主、多平面主机及被引用主机；非成员引用主机以裸信息补齐）
	var wantHosts idSet
	for _, id := range netIDs {
		wantHosts.add(members.Pages[id]...)
	}
	for owner := range localByOwner {
		wantHosts.add(owner)
	}
	multi, err := s.Assets.MultiPlaneHostIDs(ctx, netIDs)
	if err != nil {
		return TopologyView{}, err
	}
	wantHosts.add(multi...)
	for id := range referencedHosts {
		wantHosts.add(id)
	}
	rows := map[int64]asset.HostRow{}
	for _, batch := range chunks(wantHosts.list) {
		page, err := s.Assets.ListHosts(ctx, asset.HostFilter{OrganizationID: organizationID, IDs: batch, Limit: len(batch)})
		if err != nil {
			return TopologyView{}, err
		}
		for _, r := range page.Items {
			rows[r.ID] = r
		}
	}
	var outside []int64
	for id := range referencedHosts {
		if _, ok := rows[id]; !ok {
			outside = append(outside, id)
		}
	}
	if len(outside) > 0 {
		bare, err := s.Assets.Hosts(ctx, outside)
		if err != nil {
			return TopologyView{}, err
		}
		for _, h := range bare {
			rows[h.ID] = asset.HostRow{Host: h}
		}
	}
	hostIDs := make([]int64, 0, len(rows))
	for id := range rows {
		hostIDs = append(hostIDs, id)
	}
	slices.Sort(hostIDs)
	planes, err := s.Assets.HostPlanes(ctx, hostIDs)
	if err != nil {
		return TopologyView{}, err
	}
	for _, id := range hostIDs {
		row := rows[id]
		local := localByOwner[id]
		var attached []int64
		for _, pid := range planes[id] {
			if pid != row.NetworkID && pid != local && visibleNet[pid] {
				attached = append(attached, pid)
			}
		}
		out.Hosts = append(out.Hosts, TopologyHost{
			ID:                 row.ID,
			Key:                row.Key,
			Kind:               row.Kind,
			NetworkID:          row.NetworkID,
			AttachedNetworkIDs: attached,
			LocalNetworkID:     local,
			CDN:                row.CDN,
			SourceHostID:       row.SourceHostID,
			Assets:             row.Assets,
		})
	}

	assetIDs := make([]int64, 0, len(assets))
	for id := range assets {
		assetIDs = append(assetIDs, id)
	}
	slices.Sort(assetIDs)
	for _, id := range assetIDs {
		out.Assets = append(out.Assets, assets[id])
	}
	return out, nil
}
