package bridge

import (
	"context"
	"slices"
	"testing"
)

// TestChainReachFollowsTheLastPoint: 网桥到得了的平面就是链尾的点站在的平面, 前面的跳只决定怎么到, 不决定到哪.
func TestChainReachFollowsTheLastPoint(t *testing.T) {
	node := Hop{Kind: HopNode, NodeID: 1}
	ssh := Hop{Kind: HopResource, ResourceID: 9}
	proxy := Hop{Kind: HopProxy, ProxyURL: "http://198.51.100.8:8080"}

	cases := []struct {
		name string
		hops []Hop
		last Footprint
		want []int64
	}{
		{"a node reaches the plane it stands on", []Hop{node}, Footprint{Known: true, Planes: []int64{7}}, []int64{7}},
		{"an ssh foothold reaches every plane its host is on", []Hop{node, ssh}, Footprint{Known: true, Planes: []int64{1, 12, 40, 12}}, []int64{1, 12, 40}},
		{"a proxy at the end exits on the public plane", []Hop{node, proxy}, Footprint{}, []int64{PublicNetworkID}},
		{"an unknown last point reaches nothing", []Hop{node, ssh}, Footprint{}, nil},
		{"an empty chain reaches nothing", nil, Footprint{Known: true, Planes: []int64{1}}, nil},
		{"non-positive planes are dropped", []Hop{ssh}, Footprint{Known: true, Planes: []int64{0, -3, 5}}, []int64{5}},
	}
	for _, c := range cases {
		if got := ChainReach(c.hops, c.last); !slices.Equal(got, c.want) {
			t.Errorf("%s: reach = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCovers(t *testing.T) {
	reach := []int64{1, 12}
	if !Covers(reach, 12) || Covers(reach, 40) || Covers(reach, 0) || Covers(nil, 1) {
		t.Fatalf("Covers over %v is wrong", reach)
	}
}

// TestServiceReachReadsTheLastPointsFacts: Service.Reach 按链尾点的事实读出能到的平面: 节点是它登记的平面, 立足点是它主机站的全部
// 平面, 代理是公网; 没有锚定主机时是资源的地址所在的平面; 节点已删, 资源的平面
// 定不下来或资源已不在时到不了任何平面.
func TestServiceReachReadsTheLastPointsFacts(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	base := h.org * 1000
	nodeID, deadNode, sshID, floating, goneSSH := base+1, base+2, base+3, base+4, base+5
	host, onNet, revoked := base+6, base+7, base+8

	h.dir.setNode(nodeID, NodeState{Name: "edge", NetworkID: 7, Status: "active", Online: true})
	h.dir.setNode(deadNode, NodeState{Name: "dead", NetworkID: 7, Status: "active", Deleted: true})
	h.dir.setNode(revoked, NodeState{Name: "revoked", NetworkID: 7, Status: "revoked"})
	h.dir.mu.Lock()
	h.dir.resources[sshID] = ResourceInfo{OrganizationID: h.org, Kind: "ssh", Status: "valid", HostID: host}
	h.dir.resources[floating] = ResourceInfo{OrganizationID: h.org, Kind: "ssh", Status: "valid"}
	h.dir.resources[onNet] = ResourceInfo{OrganizationID: h.org, Kind: "ssh", Status: "valid", NetworkID: 33}
	h.dir.hostPlane = map[int64][]int64{host: {1, 12, 40}}
	h.dir.mu.Unlock()

	bridges := []Bridge{
		{ID: 1, Hops: []Hop{{Kind: HopNode, NodeID: nodeID}}},
		{ID: 2, Hops: []Hop{{Kind: HopNode, NodeID: nodeID}, {Kind: HopResource, ResourceID: sshID}}},
		{ID: 3, Hops: []Hop{{Kind: HopNode, NodeID: nodeID}, {Kind: HopProxy, ProxyURL: "http://198.51.100.8:8080"}}},
		{ID: 4, Hops: []Hop{{Kind: HopNode, NodeID: deadNode}}},
		{ID: 5, Hops: []Hop{{Kind: HopResource, ResourceID: floating}}},
		{ID: 6, Hops: []Hop{{Kind: HopResource, ResourceID: goneSSH}}},
		{ID: 7},
		{ID: 8, Hops: []Hop{{Kind: HopResource, ResourceID: onNet}}},
		{ID: 9, Hops: []Hop{{Kind: HopNode, NodeID: revoked}}},
	}
	got, err := h.svc.Reach(ctx, bridges)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64][]int64{1: {7}, 2: {1, 12, 40}, 3: {PublicNetworkID}, 4: nil, 5: nil, 6: nil, 8: {33}, 9: nil}
	for id, w := range want {
		if !slices.Equal(got[id], w) {
			t.Errorf("bridge %d reach = %v, want %v", id, got[id], w)
		}
	}
	if _, ok := got[7]; ok {
		t.Errorf("a bridge without hops has no entry, got %v", got[7])
	}
}

// TestRebindHopsCutsTheLoopAMergeMakes: 归并之后同一个登录在链上出现两次时剪掉中间绕回同一台主机的那一圈, 链仍合 ValidateHops.
func TestRebindHopsCutsTheLoopAMergeMakes(t *testing.T) {
	hops := []Hop{{Kind: HopNode, NodeID: 1}, {Kind: HopResource, ResourceID: 8}, {Kind: HopProxy, ProxyURL: "http://198.51.100.1:8080"},
		{Kind: HopResource, ResourceID: 7}, {Kind: HopResource, ResourceID: 9}}
	got := rebindHops(hops, 7, 8)
	want := []Hop{{Kind: HopNode, NodeID: 1}, {Kind: HopResource, ResourceID: 8}, {Kind: HopResource, ResourceID: 9}}
	if !slices.Equal(got, want) {
		t.Fatalf("rebind = %+v, want %+v", got, want)
	}
	if _, err := ValidateHops(got); err != nil {
		t.Fatalf("the rebound chain must stay valid: %v", err)
	}
	if hops[3].ResourceID != 7 {
		t.Fatal("the input chain must not be modified")
	}
}
