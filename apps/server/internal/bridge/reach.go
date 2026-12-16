package bridge

import (
	"context"
	"slices"
)

const PublicNetworkID int64 = 1

// Footprint 记录单跳所在的平面集合; Known 为 false 表示该跳的实体不可查.
type Footprint struct {
	Planes []int64
	Known  bool
}

// ChainReach 由链尾跳推导点链可达平面 (去重并保持顺序); 代理尾跳固定返回公网平面.
func ChainReach(hops []Hop, last Footprint) []int64 {
	if len(hops) == 0 {
		return nil
	}
	if hops[len(hops)-1].Kind == HopProxy {
		return []int64{PublicNetworkID}
	}
	if !last.Known {
		return nil
	}
	out := make([]int64, 0, len(last.Planes))
	for _, id := range last.Planes {
		if id > 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func tailReach(hops []Hop, nodes map[int64]NodeState, resource func(id int64) (c ResourceInfo, planes map[int64][]int64, ok bool, err error)) ([]int64, error) {
	if len(hops) == 0 {
		return nil, nil
	}
	var fp Footprint
	switch last := hops[len(hops)-1]; last.Kind {
	case HopNode:
		fp = nodeFootprint(nodes, last.NodeID)
	case HopResource:
		c, planes, ok, err := resource(last.ResourceID)
		if err != nil {
			return nil, err
		}
		if ok {
			fp = resourceFootprint(c, planes)
		}
	}
	return ChainReach(hops, fp), nil
}

func readFacts(resources map[int64]ResourceInfo, planes map[int64][]int64) func(int64) (ResourceInfo, map[int64][]int64, bool, error) {
	return func(id int64) (ResourceInfo, map[int64][]int64, bool, error) {
		c, ok := resources[id]
		return c, planes, ok, nil
	}
}

func nodeFootprint(nodes map[int64]NodeState, id int64) Footprint {
	if n, ok := nodes[id]; ok && !n.Deleted && n.Status == "active" {
		return Footprint{Known: true, Planes: []int64{max(n.NetworkID, PublicNetworkID)}}
	}
	return Footprint{}
}

func resourceFootprint(c ResourceInfo, planes map[int64][]int64) Footprint {
	if p, found := planes[c.HostID]; c.HostID > 0 && found {
		return Footprint{Known: true, Planes: p}
	}
	if c.NetworkID > 0 {
		return Footprint{Known: true, Planes: []int64{c.NetworkID}}
	}
	return Footprint{}
}

func Covers(reach []int64, netID int64) bool {
	return netID > 0 && slices.Contains(reach, netID)
}

// Reach 批量计算各网桥由链尾推导出的原始可达平面 (未按作用域裁剪).
func (s *Service) Reach(ctx context.Context, bs []Bridge) (map[int64][]int64, error) {
	var nodeIDs, resourceIDs []int64
	for _, b := range bs {
		if len(b.Hops) == 0 {
			continue
		}
		switch last := b.Hops[len(b.Hops)-1]; last.Kind {
		case HopNode:
			nodeIDs = append(nodeIDs, last.NodeID)
		case HopResource:
			resourceIDs = append(resourceIDs, last.ResourceID)
		}
	}
	nodes, err := s.dir.Nodes(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	resources, err := s.dir.Resources(ctx, resourceIDs)
	if err != nil {
		return nil, err
	}
	var hostIDs []int64
	for _, c := range resources {
		if c.HostID > 0 {
			hostIDs = append(hostIDs, c.HostID)
		}
	}
	planes, err := s.dir.HostPlanes(ctx, hostIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]int64, len(bs))
	for _, b := range bs {
		if len(b.Hops) > 0 {
			out[b.ID], _ = tailReach(b.Hops, nodes, readFacts(resources, planes))
		}
	}
	return out, nil
}

// ReachWithin 将 reach 裁剪为组织 orgID 可用的平面 (组织 0 仅含公网), 防止全局网桥跨组织暴露私网.
func (s *Service) ReachWithin(ctx context.Context, orgID int64, reach map[int64][]int64) (map[int64][]int64, error) {
	var all []int64
	for _, planes := range reach {
		all = append(all, planes...)
	}
	usable, err := s.dir.UsableNetworks(ctx, orgID, all)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]int64, len(reach))
	for id, planes := range reach {
		out[id] = slices.DeleteFunc(slices.Clone(planes), func(p int64) bool { return !usable[p] })
	}
	return out, nil
}

// ReachInScope 按各网桥自身的作用域裁剪其可达平面.
func (s *Service) ReachInScope(ctx context.Context, bs []Bridge) (map[int64][]int64, error) {
	reach, err := s.Reach(ctx, bs)
	if err != nil {
		return nil, err
	}
	byScope := map[int64]map[int64][]int64{}
	for _, b := range bs {
		if byScope[b.OrganizationID] == nil {
			byScope[b.OrganizationID] = map[int64][]int64{}
		}
		byScope[b.OrganizationID][b.ID] = reach[b.ID]
	}
	out := make(map[int64][]int64, len(bs))
	for scope, group := range byScope {
		within, err := s.ReachWithin(ctx, scope, group)
		if err != nil {
			return nil, err
		}
		for id, planes := range within {
			out[id] = planes
		}
	}
	return out, nil
}

// RoutingCoverage 用于按平面自动匹配网桥: 链可达私网平面时排除公网, 避免覆盖默认网桥/直连策略.
// 显式指定网桥与资源覆盖路由直接校验完整 reach.
func RoutingCoverage(reach []int64) []int64 {
	private := slices.ContainsFunc(reach, func(id int64) bool { return id > PublicNetworkID })
	if !private {
		return reach
	}
	return slices.DeleteFunc(slices.Clone(reach), func(id int64) bool { return id == PublicNetworkID })
}

// CountByNetwork 统计每个平面被启用网桥覆盖的数量 (orgID 为 0 时统计全部网桥).
func (s *Service) CountByNetwork(ctx context.Context, orgID int64) (map[int64]int64, error) {
	enabled, err := s.store.ListEnabled(ctx, orgID)
	if err != nil {
		return nil, err
	}
	reach, err := s.ReachInScope(ctx, enabled)
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, planes := range reach {
		for _, p := range planes {
			out[p]++
		}
	}
	return out, nil
}
