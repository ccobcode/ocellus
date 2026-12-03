package probe

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

// fakeTopo 是探针读别的领域的只读视图: 资源, 主机, 平面, 主机接入的平面与节点由测试给出.
type fakeTopo struct {
	resources map[int64]ResourceMeta
	hosts     map[int64]HostNode
	nets      []NetworkNode
	edges     []HostNetworkEdge
	nodes     []OnlineNode
	// left 是已移出组织的主机 (IsMember 为假); 别的主机都是成员.
	left map[int64]bool
}

func (f *fakeTopo) GetResource(_ context.Context, id int64) (ResourceMeta, error) {
	if c, ok := f.resources[id]; ok {
		return c, nil
	}
	return ResourceMeta{}, notFoundf("resource %d", id)
}

func (f *fakeTopo) GetResourceSecret(_ context.Context, id int64) (ResourceSecret, error) {
	c, err := f.GetResource(context.Background(), id)
	return ResourceSecret{ResourceMeta: c, Password: "secret"}, err
}

func (f *fakeTopo) GetHost(_ context.Context, id int64) (HostNode, error) {
	h, ok := f.hosts[id]
	if !ok {
		return HostNode{}, notFoundf("host %d", id)
	}
	return h, nil
}

func (f *fakeTopo) FindHostInNetwork(_ context.Context, netID int64, addr string) (*HostNode, error) {
	for _, h := range f.hosts {
		if h.NetworkID == netID && (h.IP == addr || h.Domain == addr) {
			cp := h
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeTopo) NetworkByKey(_ context.Context, key string) (*NetworkNode, error) {
	for _, n := range f.nets {
		if n.Key == key {
			cp := n
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeTopo) HostNetworks(_ context.Context, _, hostID int64) ([]HostNetworkEdge, error) {
	var out []HostNetworkEdge
	for _, e := range f.edges {
		if e.HostID == hostID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeTopo) ListNodes(_ context.Context) ([]OnlineNode, error) { return f.nodes, nil }

func (f *fakeTopo) IsMember(_ context.Context, _, hostID int64) (bool, error) {
	return !f.left[hostID], nil
}

func (f *fakeTopo) MatchExclusion(_ context.Context, _ int64, _, _ string) (*rule.Exclusion, error) {
	return nil, nil
}

// testHop 与 testBridge 是测试里的点与网桥 (点的 JSON 同网桥的点链).
type testHop struct {
	Kind       string `json:"kind"`
	NodeID     int64  `json:"node_id,omitempty"`
	ResourceID int64  `json:"resource_id,omitempty"`
	ProxyURL   string `json:"proxy_url,omitempty"`
}

type testBridge struct {
	ID, OrganizationID int64
	Name, Status       string
	IsDefault          bool
	Generation         int64
	Hops               []testHop
}

// fakeRoutes 是网桥领域选路的替身 (选路本身的规则由 internal/bridge 的测试守): scripted 里有的资源照给; 否则是显式网桥, 生效的默认
// 网桥 (组织设了就只认它, 再是全局的, 失败关闭), 都没有时直连. 首点是节点时由它执行 (吊销或离线时不可达), 否则交给编号最小的在线
// 公网节点 (Lifted).
type fakeRoutes struct {
	topo     *fakeTopo
	mu       sync.Mutex
	bridges  []testBridge
	scripted map[int64]RoutePlan
}

func (r *fakeRoutes) setBridge(id int64, fn func(*testBridge)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.bridges {
		if r.bridges[i].ID == id {
			fn(&r.bridges[i])
		}
	}
}

func (r *fakeRoutes) publicNode() (OnlineNode, bool) {
	var cands []OnlineNode
	for _, n := range r.topo.nodes {
		if n.Active && n.Online && max(n.NetworkID, publicNetID) == publicNetID {
			cands = append(cands, n)
		}
	}
	slices.SortFunc(cands, func(a, b OnlineNode) int { return cmp.Compare(a.ID, b.ID) })
	if len(cands) == 0 {
		return OnlineNode{}, false
	}
	return cands[0], true
}

func (r *fakeRoutes) PlanResource(_ context.Context, resourceID, requested int64) (RoutePlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.scripted[resourceID]; ok {
		return p, nil
	}
	res, ok := r.topo.resources[resourceID]
	if !ok {
		return RoutePlan{}, notFoundf("resource %d not found", resourceID)
	}
	unreachable := func(reason string) (RoutePlan, error) {
		return RoutePlan{Mode: "unreachable", Route: json.RawMessage("[]"), Reason: reason}, nil
	}
	var b *testBridge
	for i := range r.bridges {
		c := &r.bridges[i]
		switch {
		case requested > 0 && c.ID == requested:
			b = c
		case requested <= 0 && b == nil && c.IsDefault && c.OrganizationID == res.OrganizationID:
			b = c
		}
	}
	if requested <= 0 && b == nil {
		for i := range r.bridges {
			if r.bridges[i].IsDefault && r.bridges[i].OrganizationID == 0 {
				b = &r.bridges[i]
				break
			}
		}
	}
	if requested > 0 && b == nil {
		return unreachable(fmt.Sprintf("bridge %d not found", requested))
	}
	plan := RoutePlan{Reachable: true, Mode: "direct", TargetNetworkID: publicNetID, TargetNetwork: "public", Route: json.RawMessage("[]")}
	if b != nil {
		if b.Status != "" && b.Status != "active" {
			return unreachable(fmt.Sprintf("bridge %q is %s", b.Name, b.Status))
		}
		if b.Hops[0].Kind == "node" {
			idx := slices.IndexFunc(r.topo.nodes, func(n OnlineNode) bool { return n.ID == b.Hops[0].NodeID })
			switch {
			case idx < 0 || !r.topo.nodes[idx].Active:
				return unreachable(fmt.Sprintf("bridge %q requires node #%d, which is revoked", b.Name, b.Hops[0].NodeID))
			case !r.topo.nodes[idx].Online:
				return unreachable(fmt.Sprintf("bridge %q requires node #%d, which is offline", b.Name, b.Hops[0].NodeID))
			}
			id := b.Hops[0].NodeID
			plan.EntryNodeID = &id
		}
		raw, _ := json.Marshal(b.Hops)
		id, gen := b.ID, b.Generation
		plan.Mode, plan.BridgeID, plan.BridgeName, plan.BridgeGeneration, plan.Route, plan.Raw = "bridge", &id, b.Name, gen, raw, raw
	}
	if plan.EntryNodeID == nil {
		n, ok := r.publicNode()
		if !ok {
			return unreachable("no online public node to execute the probe")
		}
		id := n.ID
		plan.EntryNodeID, plan.Lifted = &id, true
	}
	return plan, nil
}

// Assemble 装配计划的原样路线: 首点是节点时跳过它, 代理照抄, 资源跳读出口令.
func (r *fakeRoutes) Assemble(ctx context.Context, _ int64, plan RoutePlan) ([]nodeapi.Hop, error) {
	var hops []testHop
	if len(plan.Raw) > 0 {
		if err := json.Unmarshal(plan.Raw, &hops); err != nil {
			return nil, err
		}
	}
	if len(hops) > 0 && hops[0].Kind == "node" {
		hops = hops[1:]
	}
	out := make([]nodeapi.Hop, 0, len(hops))
	for _, h := range hops {
		if h.Kind == "proxy" {
			out = append(out, nodeapi.Hop{Kind: "proxy", ProxyURL: h.ProxyURL})
			continue
		}
		sec, err := r.topo.GetResourceSecret(ctx, h.ResourceID)
		if err != nil {
			return nil, err
		}
		out = append(out, nodeapi.Hop{Kind: "ssh", Address: sec.Address, Candidates: []nodeapi.ProbeResource{{ID: sec.ID, Password: sec.Password}}})
	}
	return out, nil
}

func (r *fakeRoutes) BridgeState(_ context.Context, id int64) (int64, bool, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.bridges {
		if b.ID == id {
			return b.Generation, b.Status == "" || b.Status == "active", true, nil
		}
	}
	return 0, false, false, nil
}

// routePoints 是探针存的路线上的点.
func routePoints(t *testing.T, raw json.RawMessage) []testHop {
	t.Helper()
	var out []testHop
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("read the route %s: %v", raw, err)
	}
	return out
}

func TestAddrInPrefixesSeparatesDockerBridgeFromVPC(t *testing.T) {
	dockerBridge := []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16")}
	if !addrInPrefixes(netip.MustParseAddr("172.17.0.5"), dockerBridge) {
		t.Fatal("172.17.0.5 should match host docker0 CIDR")
	}
	if addrInPrefixes(netip.MustParseAddr("172.16.10.25"), dockerBridge) {
		t.Fatal("172.16.10.25 VPC address must NOT be classified as local Docker bridge")
	}
	if addrInPrefixes(netip.MustParseAddr("172.17.0.5"), nil) {
		t.Fatal("no reported local bridge CIDRs must not match any 172.* address")
	}
}
