package bridge

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
)

// PlanResource 计算资源 resourceID 当前的确定性选路计划；bridgeID > 0 时限定使用该网桥。
func (s *Service) PlanResource(ctx context.Context, resourceID, bridgeID int64) (Plan, error) {
	f := s.planFacts(ctx)
	res, ok, err := f.resource(resourceID)
	if err != nil {
		return Plan{}, err
	}
	if !ok {
		return Plan{}, notFoundf("resource %d not found", resourceID)
	}
	return planResource(f, res, bridgeID)
}

// PlanNetwork 计算组织 orgID 测绘任务到达平面 networkID 的选路计划。
func (s *Service) PlanNetwork(ctx context.Context, orgID, networkID int64) (Plan, error) {
	return planNetwork(s.planFacts(ctx), orgID, networkID)
}

// PlanDefaultExit 计算组织 orgID 经生效默认网桥的代理出口到公网的选路计划。
func (s *Service) PlanDefaultExit(ctx context.Context, orgID int64) (Plan, error) {
	return planDefaultExit(s.planFacts(ctx), orgID)
}

// PlanNetworks 批量计算多个目标平面的测绘选路计划（共享同一次事实缓存）。
func (s *Service) PlanNetworks(ctx context.Context, targets []NetworkTarget) (map[int64]Plan, error) {
	f := s.planFacts(ctx)
	out := make(map[int64]Plan, len(targets))
	for _, t := range targets {
		p, err := planNetwork(f, t.OrganizationID, t.NetworkID)
		if err != nil {
			return nil, err
		}
		out[t.NetworkID] = p
	}
	return out, nil
}

type NetworkTarget struct {
	OrganizationID int64
	NetworkID      int64
}

// AssembleRoute 在节点领取时将未脱敏点链（如 Plan.Raw）装配为跳板指令并读取 SSH 明文凭据。
// 首跳为节点时须与 executor 一致，下发其后的后缀跳板。
func (s *Service) AssembleRoute(ctx context.Context, executor int64, route []Hop, targetNetID int64, targetNetKey string) ([]nodeapi.Hop, error) {
	suffix := route
	if len(route) > 0 && route[0].Kind == HopNode {
		if route[0].NodeID != executor {
			return nil, fmt.Errorf("the route starts at node %d, not at the executing node %d", route[0].NodeID, executor)
		}
		suffix = route[1:]
	}
	hops := make([]nodeapi.Hop, 0, len(suffix))
	for _, h := range suffix {
		switch h.Kind {
		case HopProxy:
			u, err := dialer.ValidateProxyURL(h.ProxyURL)
			if err != nil {
				return nil, fmt.Errorf("proxy hop: %w", err)
			}
			hops = append(hops, nodeapi.Hop{Kind: "proxy", Host: u.Host, Address: u.Host, NetworkID: targetNetID, NetworkKey: targetNetKey, ProxyURL: h.ProxyURL})
		case HopResource:
			full, err := s.resolver.GetSSHResource(ctx, h.ResourceID)
			if err != nil {
				return nil, fmt.Errorf("SSH resource %d unavailable: %w", h.ResourceID, err)
			}
			_, _, addr := dialer.ResourceAddress("ssh", cmp.Or(h.Address, full.Address), full.HostKey)
			if addr == "" {
				return nil, fmt.Errorf("SSH resource %d has no address", h.ResourceID)
			}
			hops = append(hops, nodeapi.Hop{
				Kind:       "ssh",
				HostID:     full.HostID,
				Host:       cmp.Or(full.HostKey, addr),
				Address:    addr,
				NetworkID:  targetNetID,
				NetworkKey: targetNetKey,
				Candidates: []nodeapi.ProbeResource{{
					ID:       full.ID,
					Kind:     full.Kind,
					Address:  addr,
					Username: full.Username,
					Password: full.Password,
					Extra:    full.Extra,
				}},
			})
		default:
			return nil, fmt.Errorf("the route has a %q point after its first point", h.Kind)
		}
	}
	return hops, nil
}

// BridgeState 返回网桥当前代次与启用状态；已删除或不存在时 found 为 false。
func (s *Service) BridgeState(ctx context.Context, id int64) (generation int64, enabled, found bool, err error) {
	b, err := s.store.GetRaw(ctx, id)
	if errors.As(err, new(NotFoundError)) {
		return 0, false, false, nil
	}
	if err != nil {
		return 0, false, false, err
	}
	return b.Generation, b.Enabled, true, nil
}

func (s *Service) planFacts(ctx context.Context) *serviceFacts {
	return &serviceFacts{ctx: ctx, s: s, resources: map[int64]*ResourceInfo{}, hosts: map[int64]*HostInfo{},
		nets: map[int64]map[int64]NetworkInfo{}, loginList: map[int64][]ResourceInfo{}, planes: map[int64][]int64{}, bridgeList: map[int64][]Bridge{}}
}

type serviceFacts struct {
	ctx        context.Context
	s          *Service
	resources  map[int64]*ResourceInfo // nil 缓存不存在的资源
	hosts      map[int64]*HostInfo
	nets       map[int64]map[int64]NetworkInfo
	nodeMap    map[int64]NodeState
	loginList  map[int64][]ResourceInfo
	planes     map[int64][]int64
	bridgeList map[int64][]Bridge
}

func (f *serviceFacts) preloadResources(ids []int64) error {
	var missing []int64
	for _, id := range ids {
		if _, ok := f.resources[id]; !ok && id > 0 {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	got, err := f.s.dir.Resources(f.ctx, missing)
	if err != nil {
		return err
	}
	routes, err := f.s.store.resourceRoutesRaw(f.ctx, missing)
	if err != nil {
		return err
	}
	for _, id := range missing {
		if r, ok := got[id]; ok {
			cp := r
			cp.Route = routes[id]
			f.resources[id] = &cp
		} else {
			f.resources[id] = nil
		}
	}
	return nil
}

func (f *serviceFacts) resource(id int64) (ResourceInfo, bool, error) {
	if r, ok := f.resources[id]; ok {
		if r == nil {
			return ResourceInfo{}, false, nil
		}
		return *r, true, nil
	}
	got, err := f.s.dir.Resources(f.ctx, []int64{id})
	if err != nil {
		return ResourceInfo{}, false, err
	}
	r, ok := got[id]
	if !ok {
		f.resources[id] = nil
		return ResourceInfo{}, false, nil
	}
	routes, err := f.s.store.resourceRoutesRaw(f.ctx, []int64{id})
	if err != nil {
		return ResourceInfo{}, false, err
	}
	r.Route = routes[id]
	f.resources[id] = &r
	return r, true, nil
}

func (f *serviceFacts) host(id int64) (HostInfo, bool, error) {
	if h, ok := f.hosts[id]; ok {
		if h == nil {
			return HostInfo{}, false, nil
		}
		return *h, true, nil
	}
	got, err := f.s.topo.Hosts(f.ctx, []int64{id})
	if err != nil {
		return HostInfo{}, false, err
	}
	h, ok := got[id]
	if !ok {
		f.hosts[id] = nil
		return HostInfo{}, false, nil
	}
	f.hosts[id] = &h
	return h, true, nil
}

func (f *serviceFacts) hostInNetwork(networkID int64, addr string) (*HostInfo, error) {
	return f.s.topo.HostInNetwork(f.ctx, networkID, addr)
}

func (f *serviceFacts) hostsByAddress(org int64, addr string) ([]HostInfo, error) {
	return f.s.topo.HostsByAddress(f.ctx, org, addr)
}

func (f *serviceFacts) networks(org int64) (map[int64]NetworkInfo, error) {
	if n, ok := f.nets[org]; ok {
		return n, nil
	}
	list, err := f.s.topo.VisibleNetworks(f.ctx, org)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]NetworkInfo, len(list))
	for _, n := range list {
		out[n.ID] = n
	}
	f.nets[org] = out
	return out, nil
}

func (f *serviceFacts) nodes() (map[int64]NodeState, error) {
	if f.nodeMap != nil {
		return f.nodeMap, nil
	}
	m, err := f.s.topo.AllNodes(f.ctx)
	if err != nil {
		return nil, err
	}
	f.nodeMap = m
	return m, nil
}

func (f *serviceFacts) logins(org int64) ([]ResourceInfo, error) {
	if l, ok := f.loginList[org]; ok {
		return l, nil
	}
	l, err := f.s.topo.SSHLogins(f.ctx, org)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(l))
	for i := range l {
		ids[i] = l[i].ID
	}
	routes, err := f.s.store.resourceRoutesRaw(f.ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range l {
		l[i].Route = routes[l[i].ID]
		r := l[i]
		f.resources[r.ID] = &r
	}
	f.loginList[org] = l
	return l, nil
}

func (f *serviceFacts) hostPlanes(ids []int64) (map[int64][]int64, error) {
	var missing []int64
	for _, id := range ids {
		if _, ok := f.planes[id]; !ok && id > 0 {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		got, err := f.s.dir.HostPlanes(f.ctx, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range missing {
			f.planes[id] = got[id]
		}
	}
	out := make(map[int64][]int64, len(ids))
	for _, id := range ids {
		if p := f.planes[id]; p != nil {
			out[id] = p
		}
	}
	return out, nil
}

func (f *serviceFacts) bridges(org int64) ([]Bridge, error) {
	if b, ok := f.bridgeList[org]; ok {
		return b, nil
	}
	b, err := f.s.ListForOrg(f.ctx, org)
	if err != nil {
		return nil, err
	}
	f.bridgeList[org] = b
	return b, nil
}

func (f *serviceFacts) bridge(id int64) (Bridge, bool, error) {
	b, err := f.s.store.GetRaw(f.ctx, id)
	if errors.As(err, new(NotFoundError)) {
		return Bridge{}, false, nil
	}
	return b, err == nil, err
}
