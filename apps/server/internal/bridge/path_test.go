package bridge

import (
	"slices"
	"testing"
)

// pathFacts: 公网 (1), 内网 A (20) 与内网 B (30). 登录 sshA 的地址在公网, 它的主机 H7 接入了 A; 登录 sshB 的地址在 A, 它的主机 H8 在 A 并接入
// 了 B. 节点 5 在公网, 节点 6 站在 A 上. 目标 T 是 B 里的一个 postgres.
type pathFacts struct {
	*topoFacts
	org                 int64
	netA, netB          int64
	sshA, sshB, target  int64
	nodePublic, nodeInA int64
	hostPublic, hostInA int64
	hostTarget          int64
}

func newPathFacts() *pathFacts {
	pt := &pathFacts{org: 10, netA: 20, netB: 30, sshA: 301, sshB: 302, target: 303, nodePublic: 5, nodeInA: 6,
		hostPublic: 7, hostInA: 8, hostTarget: 9}
	org, a, b := pt.org, pt.netA, pt.netB
	pt.topoFacts = &topoFacts{
		nodeList: []NodeState{node(pt.nodePublic, "pub", 1), node(pt.nodeInA, "in-a", a)},
		nets:     []NetworkInfo{publicNet, orgNet(a, "private:a", "private", org), orgNet(b, "private:b", "private", org)},
		hosts: map[int64]HostInfo{
			pt.hostPublic: {ID: pt.hostPublic, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"},
			pt.hostInA:    {ID: pt.hostInA, NetworkID: a, NetworkKey: "private:a", Key: "private:a/10.0.0.5", IP: "10.0.0.5"},
			pt.hostTarget: {ID: pt.hostTarget, NetworkID: b, NetworkKey: "private:b", Key: "private:b/10.1.0.9", IP: "10.1.0.9"},
		},
		edges: [][2]int64{{pt.hostPublic, a}, {pt.hostInA, b}},
		resources: map[int64]ResourceInfo{
			pt.sshA:   {ID: pt.sshA, OrganizationID: org, HostID: pt.hostPublic, NetworkID: 1, Kind: "ssh", Address: "203.0.113.7:22", Status: "valid"},
			pt.sshB:   {ID: pt.sshB, OrganizationID: org, HostID: pt.hostInA, NetworkID: a, Kind: "ssh", Address: "10.0.0.5:22", Status: "valid"},
			pt.target: {ID: pt.target, OrganizationID: org, HostID: pt.hostTarget, NetworkID: b, Kind: "postgresql", Address: "10.1.0.9:5432", Status: "valid"},
		},
	}
	return pt
}

func (pt *pathFacts) plan(t *testing.T, id int64) Plan {
	t.Helper()
	plan, err := planRoute(pt, pt.resources[id])
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// resourceHops 是计划路线上的 SSH 登录 (节点点不算).
func resourceHops(plan Plan) []int64 {
	var out []int64
	for _, h := range plan.Route {
		if h.Kind == HopResource {
			out = append(out, h.ResourceID)
		}
	}
	return out
}

// TestRouteToAPlaneFollowsTheNodesAndLoginsStandingOnIt: 到达一个平面的路是现算的 (没有网桥行): 站在平面上的在线节点是驻场路线, 节点不在时
// 站在平面上的 SSH 登录 (地址在别的平面里) 是路线, 再往里一层的平面递归地先到立足点所在的平面.
func TestRouteToAPlaneFollowsTheNodesAndLoginsStandingOnIt(t *testing.T) {
	pt := newPathFacts()

	// 目标在 A 里的资源 (sshB 本身除外): 节点 6 驻场.
	inA := ResourceInfo{ID: 400, OrganizationID: pt.org, HostID: pt.hostInA, NetworkID: pt.netA, Kind: "redis", Address: "10.0.0.5:6379", Status: "valid"}
	pt.resources[inA.ID] = inA
	plan := pt.plan(t, inA.ID)
	if !plan.Reachable || plan.Mode != ModeComputed || plan.BridgeID != nil || plan.EntryNodeID == nil || *plan.EntryNodeID != pt.nodeInA ||
		len(plan.Route) != 1 || plan.Route[0].Kind != HopNode || plan.Route[0].NodeID != pt.nodeInA {
		t.Fatalf("a resident node is the route into its plane, got %+v", plan)
	}

	// 节点 6 下线: 经登录 sshA (它的主机接入了 A), 由公网节点 5 拨号.
	pt.setNode(pt.nodeInA, false)
	plan = pt.plan(t, inA.ID)
	if !plan.Reachable || plan.EntryNodeID == nil || *plan.EntryNodeID != pt.nodePublic || !slices.Equal(resourceHops(plan), []int64{pt.sshA}) {
		t.Fatalf("with the resident node offline the login standing on the plane is the route, got %+v", plan)
	}

	// 目标在 B 里: 要经 sshB (站在 B 上, 地址在 A), 到 A 先要有路: 节点 6 在线时是 [节点 6, sshB], 下线后是 [sshA, sshB].
	pt.setNode(pt.nodeInA, true)
	plan = pt.plan(t, pt.target)
	if !plan.Reachable || plan.EntryNodeID == nil || *plan.EntryNodeID != pt.nodeInA || !slices.Equal(resourceHops(plan), []int64{pt.sshB}) {
		t.Fatalf("a login on B reached through A's resident node, got %+v", plan)
	}
	pt.setNode(pt.nodeInA, false)
	plan = pt.plan(t, pt.target)
	if !plan.Reachable || plan.EntryNodeID == nil || *plan.EntryNodeID != pt.nodePublic || !slices.Equal(resourceHops(plan), []int64{pt.sshA, pt.sshB}) {
		t.Fatalf("a login on B reached through the login on A, got %+v", plan)
	}
}

// TestAnOperatorsBridgeBeatsAResidentNodeAndALogin: 到得了这个平面的网桥是操作员的意图, 排在驻场节点与立足点之前; 它不就绪时才往后找.
func TestAnOperatorsBridgeBeatsAResidentNodeAndALogin(t *testing.T) {
	pt := newPathFacts()
	pt.bridgeList = []Bridge{{ID: 77, OrganizationID: pt.org, Name: "via-a", Status: StatusActive, Hops: []Hop{{Kind: HopNode, NodeID: pt.nodeInA}}}}
	inA := ResourceInfo{ID: 400, OrganizationID: pt.org, HostID: pt.hostInA, NetworkID: pt.netA, Kind: "redis", Address: "10.0.0.5:6379", Status: "valid"}
	pt.resources[inA.ID] = inA
	plan := pt.plan(t, inA.ID)
	if !plan.Reachable || plan.Mode != ModeBridge || plan.BridgeID == nil || *plan.BridgeID != 77 {
		t.Fatalf("the operator's bridge is preferred, got %+v", plan)
	}
	pt.bridgeList[0].Status = StatusDisabled
	// 停用的网桥是不能用的候选: 回到驻场节点.
	plan = pt.plan(t, inA.ID)
	if !plan.Reachable || plan.BridgeID != nil || plan.EntryNodeID == nil || *plan.EntryNodeID != pt.nodeInA {
		t.Fatalf("without the bridge the resident node is the route, got %+v", plan)
	}
}

// TestALoginIsNeverItsOwnRoute: 探的目标本身是登录时不能经它自己到达, 也不会为了到它所在的平面去绕经自己; 循环依赖的两个登录互相要对方时
// 找不到路 (而不是死循环).
func TestALoginIsNeverItsOwnRoute(t *testing.T) {
	pt := newPathFacts()
	pt.setNode(pt.nodeInA, false)
	// 探 sshB 本身 (地址在 A): 可以经 sshA, 不能经 sshB 自己.
	plan := pt.plan(t, pt.sshB)
	if !plan.Reachable || !slices.Equal(resourceHops(plan), []int64{pt.sshA}) {
		t.Fatalf("a login on A is reached through the login on the public plane, got %+v", plan)
	}

	// 两个登录互为唯一的路: P 里的目标只能经 sshQ (站在 P, 地址在 Q), 到 Q 只能经 sshP (站在 Q, 地址在 P).
	org := pt.org
	p, q := int64(40), int64(50)
	pt.nets = append(pt.nets, orgNet(p, "private:p", "private", org), orgNet(q, "private:q", "private", org))
	hp, hq := int64(21), int64(22)
	pt.hosts[hp] = HostInfo{ID: hp, NetworkID: p, NetworkKey: "private:p", Key: "private:p/10.4.0.1", IP: "10.4.0.1"}
	pt.hosts[hq] = HostInfo{ID: hq, NetworkID: q, NetworkKey: "private:q", Key: "private:q/10.5.0.1", IP: "10.5.0.1"}
	pt.edges = append(pt.edges, [2]int64{hp, q}, [2]int64{hq, p})
	sshP := ResourceInfo{ID: 501, OrganizationID: org, HostID: hp, NetworkID: p, Kind: "ssh", Address: "10.4.0.1:22", Status: "valid"}
	sshQ := ResourceInfo{ID: 502, OrganizationID: org, HostID: hq, NetworkID: q, Kind: "ssh", Address: "10.5.0.1:22", Status: "valid"}
	inP := ResourceInfo{ID: 503, OrganizationID: org, HostID: hp, NetworkID: p, Kind: "redis", Address: "10.4.0.1:6379", Status: "valid"}
	pt.resources[sshP.ID], pt.resources[sshQ.ID], pt.resources[inP.ID] = sshP, sshQ, inP
	if plan = pt.plan(t, inP.ID); plan.Reachable {
		t.Fatalf("two logins that need each other have no way in, got %+v", plan)
	}
}

// TestAnInvalidLoginIsNotARoute: 失效的登录不当路, 不会因为它没法用就悄悄换成别的 (失效立即止步): 唯一的路失效时给出原因.
func TestAnInvalidLoginIsNotARoute(t *testing.T) {
	pt := newPathFacts()
	pt.setNode(pt.nodeInA, false)
	sshA := pt.resources[pt.sshA]
	sshA.Status = "invalid"
	pt.resources[pt.sshA] = sshA
	inA := ResourceInfo{ID: 400, OrganizationID: pt.org, HostID: pt.hostInA, NetworkID: pt.netA, Kind: "redis", Address: "10.0.0.5:6379", Status: "valid"}
	pt.resources[inA.ID] = inA
	if plan := pt.plan(t, inA.ID); plan.Reachable {
		t.Fatalf("the only login into the plane is invalid, got %+v", plan)
	}
}
