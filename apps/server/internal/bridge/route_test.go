package bridge

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// topoFacts 是选路读的假事实：资源，主机，平面（公网与各组织的），主机接入的平面（edges），节点与网桥都由测试给出。主机站的平面是它所在的，
// 接入的与它的局部平面（同资产领域的 HostPlanes）。
type topoFacts struct {
	resources  map[int64]ResourceInfo
	hosts      map[int64]HostInfo
	nets       []NetworkInfo
	edges      [][2]int64 // {主机, 平面}
	nodeList   []NodeState
	bridgeList []Bridge
}

func (f *topoFacts) preloadResources([]int64) error { return nil }

func (f *topoFacts) resource(id int64) (ResourceInfo, bool, error) {
	r, ok := f.resources[id]
	return r, ok, nil
}

func (f *topoFacts) host(id int64) (HostInfo, bool, error) {
	h, ok := f.hosts[id]
	return h, ok, nil
}

func (f *topoFacts) hostInNetwork(netID int64, addr string) (*HostInfo, error) {
	for _, h := range f.hosts {
		if h.NetworkID == netID && (h.IP == addr || h.Domain == addr) {
			cp := h
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *topoFacts) hostsByAddress(org int64, addr string) ([]HostInfo, error) {
	nets, _ := f.networks(org)
	ids := slices.Sorted(func(yield func(int64) bool) {
		for id := range nets {
			if !yield(id) {
				return
			}
		}
	})
	var out []HostInfo
	for _, id := range ids {
		if nets[id].Kind == "local" {
			continue
		}
		if h, _ := f.hostInNetwork(id, addr); h != nil {
			out = append(out, *h)
		}
	}
	return out, nil
}

func (f *topoFacts) networks(org int64) (map[int64]NetworkInfo, error) {
	out := map[int64]NetworkInfo{}
	for _, n := range f.nets {
		if n.Kind == "public" || (n.OrganizationID != nil && *n.OrganizationID == org) {
			out[n.ID] = n
		}
	}
	return out, nil
}

func (f *topoFacts) nodes() (map[int64]NodeState, error) {
	out := map[int64]NodeState{}
	for _, n := range f.nodeList {
		out[n.ID] = n
	}
	return out, nil
}

// logins 同生产：组织里有效的 SSH 登录，按编号。
func (f *topoFacts) logins(org int64) ([]ResourceInfo, error) {
	var out []ResourceInfo
	for _, r := range f.resources {
		if r.OrganizationID == org && r.Kind == "ssh" && r.Status == "valid" {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b ResourceInfo) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (f *topoFacts) hostPlanes(ids []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	for _, id := range ids {
		h, ok := f.hosts[id]
		if !ok {
			continue
		}
		planes := []int64{max(h.NetworkID, PublicNetworkID)}
		for _, e := range f.edges {
			if e[0] == id {
				planes = append(planes, e[1])
			}
		}
		for _, n := range f.nets {
			if n.Kind == "local" && n.OwnerHostID == id {
				planes = append(planes, n.ID)
			}
		}
		out[id] = planes
	}
	return out, nil
}

// bridges 同生产的 ListForOrg：本组织与全局的，不论状态，按 本组织默认 -> 全局默认 -> 本组织 -> 全局 -> 编号 排序。
func (f *topoFacts) bridges(org int64) ([]Bridge, error) {
	var out []Bridge
	for _, b := range f.bridgeList {
		if b.OrganizationID == org || b.OrganizationID == 0 {
			out = append(out, b)
		}
	}
	rank := func(b Bridge) int {
		switch {
		case b.OrganizationID == org && b.IsDefault:
			return 0
		case b.OrganizationID == 0 && b.IsDefault:
			return 1
		case b.OrganizationID == org:
			return 2
		}
		return 3
	}
	slices.SortStableFunc(out, func(a, b Bridge) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

func (f *topoFacts) bridge(id int64) (Bridge, bool, error) {
	for _, b := range f.bridgeList {
		if b.ID == id {
			return b, true, nil
		}
	}
	return Bridge{}, false, nil
}

func (f *topoFacts) setNode(id int64, online bool) {
	for i := range f.nodeList {
		if f.nodeList[i].ID == id {
			f.nodeList[i].Online = online
		}
	}
}

func node(id int64, name string, network int64) NodeState {
	return NodeState{ID: id, Name: name, NetworkID: network, Status: "active", Online: true}
}

func orgNet(id int64, key, kind string, org int64) NetworkInfo {
	return NetworkInfo{ID: id, Key: key, Kind: kind, Name: key, OrganizationID: &org}
}

var publicNet = NetworkInfo{ID: PublicNetworkID, Key: "public", Kind: "public", Name: "Public"}

// planRoute 是不指定显式网桥的选路。
func planRoute(f routeFacts, res ResourceInfo) (Plan, error) { return planResource(f, res, 0) }

func TestPlanRouteDefaultInheritanceAndPrivateBridgeMatching(t *testing.T) {
	orgA, orgB := int64(10), int64(20)
	host7, vpcID, rdsHostID := int64(7), int64(3), int64(31)
	f := &topoFacts{
		nodeList: []NodeState{node(1, "pub-scanner", 1)},
		hosts: map[int64]HostInfo{
			host7:     {ID: host7, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"},
			rdsHostID: {ID: rdsHostID, NetworkID: vpcID, NetworkKey: "vpc:aliyun:1:cn:vpc-1", Key: "vpc:aliyun:1:cn:vpc-1/10.0.1.25", IP: "10.0.1.25"},
		},
		nets: []NetworkInfo{publicNet, orgNet(vpcID, "vpc:aliyun:1:cn:vpc-1", "private", orgA)},
		resources: map[int64]ResourceInfo{
			101: {ID: 101, OrganizationID: orgA, HostID: host7, Kind: "ssh", Address: "203.0.113.7:2222", Status: "valid"},
		},
	}
	aws := ResourceInfo{ID: 1, OrganizationID: orgA, NetworkID: PublicNetworkID, Kind: "aws"}
	rds := ResourceInfo{ID: 3, OrganizationID: orgA, HostID: rdsHostID, NetworkID: vpcID, Kind: "postgresql", Address: "10.0.1.25:5432"}

	// 1. No default bridge configured -> public target is executed directly (0 hops) by an online public node.
	awsPlan, err := planRoute(f, aws)
	if err != nil || !awsPlan.Reachable || awsPlan.Mode != ModeDirect || awsPlan.EntryNodeID == nil || *awsPlan.EntryNodeID != 1 ||
		awsPlan.BridgeID != nil || len(awsPlan.Route) != 0 {
		t.Fatalf("expected a direct plan on the public node when no default bridge exists, got %+v (%v)", awsPlan, err)
	}

	// 2. Private network without a route into it -> unreachable.
	if rdsUnreach, err := planRoute(f, rds); err != nil || rdsUnreach.Reachable || rdsUnreach.Mode != ModeUnreachable {
		t.Fatalf("expected private target without a route to be unreachable, got %+v (%v)", rdsUnreach, err)
	}

	// 3. Adding a global default node bridge routes public resources through that node.
	f.bridgeList = append(f.bridgeList, Bridge{ID: 1, Name: "edge", Enabled: true, IsDefault: true, Hops: []Hop{{Kind: HopNode, NodeID: 1}}})
	awsViaDef, err := planRoute(f, aws)
	if err != nil || !awsViaDef.Reachable || awsViaDef.Mode != ModeBridge || awsViaDef.EntryNodeID == nil || awsViaDef.BridgeID == nil || *awsViaDef.BridgeID != 1 {
		t.Fatalf("expected public probe to use global default node bridge, got %+v (%v)", awsViaDef, err)
	}

	// 4. The jump host is attached to the VPC and an explicit [resource(101)] bridge of orgA reaches it: RDS is reachable through the
	// bridge (the operator's intent first); the public node forward-dials it.
	f.edges = append(f.edges, [2]int64{host7, vpcID})
	f.bridgeList = append(f.bridgeList, Bridge{ID: 2, OrganizationID: orgA, Name: "vpc-ssh", Enabled: true, Hops: []Hop{{Kind: HopResource, ResourceID: 101}}})
	rdsPlan, err := planRoute(f, rds)
	if err != nil || !rdsPlan.Reachable || rdsPlan.Mode != ModeBridge || rdsPlan.EntryNodeID == nil || *rdsPlan.EntryNodeID != 1 || rdsPlan.BridgeID == nil ||
		*rdsPlan.BridgeID != 2 || len(rdsPlan.Route) != 1 || rdsPlan.Route[0].Address != "203.0.113.7:2222" {
		t.Fatalf("expected private target to match explicit SSH bridge, got %+v (%v)", rdsPlan, err)
	}

	// 5. Cross-organization isolation: orgB cannot use orgA's bridge #2 even explicitly.
	vpcOrgB, rdsOrgBHost := int64(99), int64(990)
	f.nets = append(f.nets, orgNet(vpcOrgB, "lan:host:7:orgB", "private", orgB))
	f.hosts[rdsOrgBHost] = HostInfo{ID: rdsOrgBHost, NetworkID: vpcOrgB, NetworkKey: "lan:host:7:orgB", Key: "lan:host:7:orgB/10.0.1.25", IP: "10.0.1.25"}
	orgBPlan, err := planResource(f, ResourceInfo{ID: 4, OrganizationID: orgB, HostID: rdsOrgBHost, NetworkID: vpcOrgB, Kind: "mysql", Address: "10.0.1.25:3306"}, 2)
	if err != nil || orgBPlan.Reachable {
		t.Fatalf("orgB must NOT use orgA's bridge #2: got %+v (%v)", orgBPlan, err)
	}

	// 6. Marking SSH resource 101 invalid makes bridge #2 unavailable.
	invalid := f.resources[101]
	invalid.Status = "invalid"
	f.resources[101] = invalid
	if rdsInvalid, err := planRoute(f, rds); err != nil || rdsInvalid.Reachable || !strings.Contains(rdsInvalid.Reason, "invalid") {
		t.Fatalf("expected invalid SSH resource to block bridge route, got %+v (%v)", rdsInvalid, err)
	}

	// 7. A resource whose address space is unknown (network_id NULL: the private IP names hosts in two private networks) is never
	// guessed: it is unreachable and lists the hosts its address may name.
	vpc2ID := int64(4)
	f.nets = append(f.nets, orgNet(vpc2ID, "vpc:aws:1:us:vpc-2", "private", orgA))
	f.hosts[32] = HostInfo{ID: 32, NetworkID: vpc2ID, NetworkKey: "vpc:aws:1:us:vpc-2", Key: "vpc:aws:1:us:vpc-2/10.0.1.25", IP: "10.0.1.25"}
	for _, bridgeID := range []int64{0, 2} {
		unknown, err := planResource(f, ResourceInfo{ID: 6, OrganizationID: orgA, Kind: "postgresql", Address: "10.0.1.25:5432", Route: []Hop{{Kind: HopNode, NodeID: 1}}}, bridgeID)
		if err != nil || unknown.Reachable || !strings.Contains(unknown.Reason, "address space of 10.0.1.25 is unknown") || len(unknown.Candidates) != 2 {
			t.Fatalf("bridge %d: an unknown address space must be unreachable with the candidate hosts, got %+v (%v)", bridgeID, unknown, err)
		}
	}
}

func TestPlanRouteNodeAndProxyChains(t *testing.T) {
	org, hostBastion := int64(10), int64(50)
	f := &topoFacts{
		nodeList: []NodeState{node(7, "edge-node", 1)},
		nets:     []NetworkInfo{publicNet},
		hosts: map[int64]HostInfo{
			hostBastion: {ID: hostBastion, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.50", IP: "203.0.113.50"},
		},
		resources: map[int64]ResourceInfo{
			200: {ID: 200, OrganizationID: org, HostID: hostBastion, Kind: "ssh", Address: "203.0.113.50:22", Status: "valid"},
		},
		bridgeList: []Bridge{
			{ID: 11, OrganizationID: org, Name: "node-chain", Enabled: true, IsDefault: true,
				Hops: []Hop{{Kind: HopNode, NodeID: 7}, {Kind: HopResource, ResourceID: 200}, {Kind: HopProxy, ProxyURL: "socks5h://u:secret@10.9.0.2:1080"}}},
			{ID: 12, OrganizationID: org, Name: "direct-proxy", Enabled: true, Hops: []Hop{{Kind: HopProxy, ProxyURL: "http://u:secret@198.51.100.8:8080"}}},
		},
	}
	target := ResourceInfo{ID: 300, OrganizationID: org, NetworkID: PublicNetworkID, Kind: "redis", Address: "198.51.100.30:6379"}

	// 1. The default bridge [node(7) -> resource(200) -> proxy]: node(7) executes the route and dials [ssh(200), proxy] itself.
	plan, err := planRoute(f, target)
	if err != nil || !plan.Reachable || plan.EntryNodeID == nil || *plan.EntryNodeID != 7 {
		t.Fatalf("expected a node-7 plan, got %+v (%v)", plan, err)
	}
	if plan.Mode != ModeBridge || plan.BridgeName != "node-chain" || plan.BridgeID == nil || *plan.BridgeID != 11 || len(plan.Route) != 3 {
		t.Fatalf("expected bridge #11 as the 3-point route, got %+v", plan)
	}
	if plan.Route[0].Kind != HopNode || plan.Route[0].Label != "edge-node" || plan.Route[1].Kind != HopResource || plan.Route[1].ResourceID != 200 {
		t.Fatalf("expected the route to start at node 7 then ssh resource 200, got %+v", plan.Route)
	}
	if plan.Route[2].Kind != HopProxy || strings.Contains(plan.Route[2].ProxyURL, "secret") || !strings.Contains(plan.Raw[2].ProxyURL, "secret") {
		t.Fatalf("expected the shown proxy point redacted and the raw one kept for the claim, got %+v / %+v", plan.Route[2], plan.Raw[2])
	}

	// 2. Explicit proxy-only bridge #12: only nodes execute, so with no online public node it is unreachable; with one it is executed by
	// that node forward-dialing the proxy.
	f.nodeList = nil
	if unreached, err := planResource(f, target, 12); err != nil || unreached.Reachable {
		t.Fatalf("expected unreachable with no online public node, got %+v (%v)", unreached, err)
	}
	f.nodeList = []NodeState{node(1, "pub", 1)}
	nodePlan, err := planResource(f, target, 12)
	if err != nil || !nodePlan.Reachable || nodePlan.EntryNodeID == nil || *nodePlan.EntryNodeID != 1 || !nodePlan.Lifted ||
		len(nodePlan.Route) != 1 || nodePlan.Route[0].Kind != HopProxy {
		t.Fatalf("expected the proxy bridge executed by the public node, got %+v (%v)", nodePlan, err)
	}
}

func TestHostScopedResourcesRouteThroughTheBridgeIntoTheirHostsLocalPlane(t *testing.T) {
	org, h, localID := int64(10), int64(7), int64(70)
	local := orgNet(localID, "local:host:7", "local", org)
	local.OwnerHostID = h
	f := &topoFacts{
		nodeList: []NodeState{node(1, "jump", 1)},
		hosts:    map[int64]HostInfo{h: {ID: h, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"}},
		nets:     []NetworkInfo{publicNet, local},
		resources: map[int64]ResourceInfo{
			101: {ID: 101, OrganizationID: org, HostID: h, Kind: "ssh", Address: "203.0.113.7:22", Status: "valid"},
		},
		bridgeList: []Bridge{{ID: 5, OrganizationID: org, Name: "h7-local", Enabled: true,
			Hops: []Hop{{Kind: HopNode, NodeID: 1}, {Kind: HopResource, ResourceID: 101}}}},
	}
	for _, addr := range []string{"127.0.0.1:3306", "169.254.169.254:80", "localhost:6379", "unix:///run/mysqld/mysqld.sock"} {
		plan, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: org, HostID: h, NetworkID: localID, Kind: "mysql", Address: addr})
		if err != nil || !plan.Reachable || plan.TargetNetwork != "local:host:7" || plan.BridgeID == nil || *plan.BridgeID != 5 ||
			plan.EntryNodeID == nil || *plan.EntryNodeID != 1 || len(plan.Route) != 2 || plan.Route[1].ResourceID != 101 {
			t.Errorf("%s: want the h7-local bridge from node 1 over ssh into local:host:7, got %+v (%v)", addr, plan, err)
		}
	}
	plan, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: org, Kind: "mysql", Address: "169.254.169.254:80"})
	if err != nil || plan.Reachable || !strings.Contains(plan.Reason, "bind host_id") {
		t.Errorf("an unbound host-scoped address must ask for its host, got %+v (%v)", plan, err)
	}
}

func TestPinnedRoutesAndTopologyFootholdRouting(t *testing.T) {
	org, hBastion, hOuter, lanID, localID := int64(10), int64(7), int64(8), int64(71), int64(70)
	sshOuterID, sshInnerID, mysqlID, db2ID := int64(100), int64(101), int64(102), int64(104)
	local := orgNet(localID, "local:host:7", "local", org)
	local.OwnerHostID = hBastion
	baseFacts := func(innerStatus string, bridges []Bridge) *topoFacts {
		return &topoFacts{
			nodeList: []NodeState{node(1, "jump", 1)},
			hosts: map[int64]HostInfo{
				hBastion: {ID: hBastion, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"},
				hOuter:   {ID: hOuter, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.8", IP: "203.0.113.8"},
			},
			nets:  []NetworkInfo{publicNet, orgNet(lanID, "lan:host:7", "private", org), local},
			edges: [][2]int64{{hBastion, lanID}},
			resources: map[int64]ResourceInfo{
				sshOuterID: {ID: sshOuterID, OrganizationID: org, HostID: hOuter, NetworkID: 1, Kind: "ssh", Address: "203.0.113.8:22", Status: "valid"},
				sshInnerID: {ID: sshInnerID, OrganizationID: org, HostID: hBastion, NetworkID: 1, Kind: "ssh", Address: "203.0.113.7:2222", Status: innerStatus},
				mysqlID:    {ID: mysqlID, OrganizationID: org, HostID: hBastion, NetworkID: localID, Kind: "mysql", Address: "127.0.0.1:3306", Status: "valid"},
				db2ID:      {ID: db2ID, OrganizationID: org, NetworkID: lanID, Kind: "postgresql", Address: "10.20.0.9:5432", Status: "valid"},
			},
			bridgeList: bridges,
		}
	}

	// 1. A bridge ending at the inner login reaches every plane its host stands on (the LAN and its local plane).
	multiBridge := Bridge{ID: 55, OrganizationID: org, Name: "ssh-203-0-113-7", Enabled: true,
		Hops: []Hop{{Kind: HopNode, NodeID: 1}, {Kind: HopResource, ResourceID: sshInnerID}}}
	f := baseFacts("valid", []Bridge{multiBridge})
	planLocal, err := planRoute(f, ResourceInfo{ID: mysqlID, OrganizationID: org, HostID: hBastion, NetworkID: localID, Kind: "mysql", Address: "127.0.0.1:3306"})
	if err != nil || !planLocal.Reachable || planLocal.BridgeID == nil || *planLocal.BridgeID != 55 {
		t.Fatalf("the bridge must reach local:host:7, got %+v (%v)", planLocal, err)
	}
	surveyPlan, err := planNetwork(f, org, localID)
	if err != nil || !surveyPlan.Reachable || surveyPlan.BridgeID == nil || *surveyPlan.BridgeID != 55 {
		t.Fatalf("planNetwork must match the bridge reaching local:host:7, got %+v (%v)", surveyPlan, err)
	}

	// 2. A pinned route (a copy of a bridge's chain) routes a private 10.20.0.9:5432 without a host directly; an explicit bridge overrides it.
	otherBridge := Bridge{ID: 56, OrganizationID: org, Name: "override-br", Enabled: true,
		Hops: []Hop{{Kind: HopNode, NodeID: 1}, {Kind: HopResource, ResourceID: sshInnerID}}}
	f.bridgeList = append(f.bridgeList, otherBridge)
	bound := ResourceInfo{ID: db2ID, OrganizationID: org, NetworkID: lanID, Route: multiBridge.Hops, Kind: "postgresql", Address: "10.20.0.9:5432"}
	planBound, err := planRoute(f, bound)
	if err != nil || !planBound.Reachable || planBound.Mode != ModePinned || planBound.BridgeID != nil || planBound.BridgeName != "" ||
		planBound.EntryNodeID == nil || *planBound.EntryNodeID != 1 || len(planBound.Route) != 2 || planBound.Route[1].ResourceID != sshInnerID {
		t.Fatalf("a pinned route must route an unanchored private resource through its own chain, got %+v (%v)", planBound, err)
	}
	planOverride, err := planResource(f, bound, 56)
	if err != nil || !planOverride.Reachable || planOverride.BridgeID == nil || *planOverride.BridgeID != 56 {
		t.Fatalf("an explicit bridge must override the pinned route, got %+v (%v)", planOverride, err)
	}

	// 3. A pinned route through a login that is no longer valid MUST fail explicitly (never silently bypass to another route).
	fInvalid := baseFacts("invalid", []Bridge{otherBridge})
	planInvalid, err := planRoute(fInvalid, bound)
	if err != nil || planInvalid.Reachable || !strings.Contains(planInvalid.Reason, "invalid") {
		t.Fatalf("a pinned route through an invalid login must fail explicitly without bypassing, got %+v (%v)", planInvalid, err)
	}

	// 4. Without a covering bridge, db2 on lanID routes through SSH(101) standing on lanID via the default public node bridge.
	fFresh := baseFacts("valid", []Bridge{{ID: 10, Name: "node-jump", Enabled: true, IsDefault: true, Hops: []Hop{{Kind: HopNode, NodeID: 1}}}})
	planTopo, err := planRoute(fFresh, fFresh.resources[db2ID])
	if err != nil || !planTopo.Reachable || planTopo.Mode != ModeComputed || planTopo.BridgeID != nil || planTopo.BridgeName != "" ||
		planTopo.EntryNodeID == nil || *planTopo.EntryNodeID != 1 {
		t.Fatalf("db2 on lanID must route through SSH(101) from the default node without a bridge row, got %+v (%v)", planTopo, err)
	}
	if len(planTopo.Route) != 2 || planTopo.Route[0].Kind != HopNode || planTopo.Route[1].Kind != HopResource || planTopo.Route[1].ResourceID != sshInnerID {
		t.Fatalf("the computed route must be the default node + sshInner, got %+v", planTopo.Route)
	}

	// 5. When SSH(101) is invalid, lanID has no ready route (SSH(100) does not stand on lanID).
	fInvalidNearest := baseFacts("invalid", nil)
	planInv, err := planRoute(fInvalidNearest, fInvalidNearest.resources[db2ID])
	if err != nil || planInv.Reachable || !strings.Contains(planInv.Reason, "lan:host:7 has no route") || !strings.Contains(planInv.Reason, "no SSH foothold leads into it") {
		t.Fatalf("lanID with no valid foothold must be unreachable and say why, got %+v (%v)", planInv, err)
	}
}

// hostScopedFacts：一台公网主机 H（7）与它的局部平面 local:host:7（70），两个登录 H:22（201）与 H:2222（202），以它们为链尾的网桥
// 都到得了 local:host:7（61 先于 62）。
func hostScopedFacts() *topoFacts {
	org, h, localID := int64(10), int64(7), int64(70)
	ssh1, ssh2 := int64(201), int64(202)
	local := orgNet(localID, "local:host:7", "local", org)
	local.OwnerHostID = h
	local.Name = "Local (203.0.113.7)"
	return &topoFacts{
		nodeList: []NodeState{node(1, "pub", 1)},
		hosts:    map[int64]HostInfo{h: {ID: h, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"}},
		nets:     []NetworkInfo{publicNet, local},
		resources: map[int64]ResourceInfo{
			ssh1: {ID: ssh1, OrganizationID: org, HostID: h, NetworkID: 1, Kind: "ssh", Address: "203.0.113.7:22", Status: "valid"},
			ssh2: {ID: ssh2, OrganizationID: org, HostID: h, NetworkID: 1, Kind: "ssh", Address: "203.0.113.7:2222", Status: "valid"},
		},
		bridgeList: []Bridge{
			{ID: 61, OrganizationID: org, Name: "ssh-h7-22", Enabled: true, Hops: []Hop{{Kind: HopResource, ResourceID: ssh1}}},
			{ID: 62, OrganizationID: org, Name: "ssh-h7-2222", Enabled: true, Hops: []Hop{{Kind: HopResource, ResourceID: ssh2}}},
		},
	}
}

func TestHostScopedAddressWithoutHostIsUnreachable(t *testing.T) {
	f := hostScopedFacts()
	ssh2 := int64(202)
	pinned := []Hop{{Kind: HopResource, ResourceID: ssh2}}
	for name, res := range map[string]ResourceInfo{
		"bare":      {ID: 9, OrganizationID: 10, Kind: "postgresql", Address: "127.0.0.1:5432"},
		"pinned":    {ID: 9, OrganizationID: 10, Route: pinned, Kind: "postgresql", Address: "127.0.0.1:5432"},
		"localhost": {ID: 9, OrganizationID: 10, Route: pinned, Kind: "redis", Address: "localhost:6379"},
	} {
		plan, err := planRoute(f, res)
		if err != nil || plan.Reachable || plan.BridgeID != nil || !strings.HasSuffix(plan.Reason, "only means something on one host: bind host_id") {
			t.Errorf("%s: an unanchored host-scoped address must be unreachable whatever its route, got %+v (%v)", name, plan, err)
		}
	}
	explicit, err := planResource(f, ResourceInfo{ID: 9, OrganizationID: 10, Kind: "mysql", Address: "127.0.0.1:3306"}, 62)
	if err != nil || explicit.Reachable || !strings.Contains(explicit.Reason, "bind host_id") {
		t.Fatalf("an explicit bridge must not make an unanchored host-scoped address reachable, got %+v (%v)", explicit, err)
	}
}

func TestHostScopedAddressWithHostRoutesThroughPlaneTopology(t *testing.T) {
	f := hostScopedFacts()
	h, ssh1, ssh2 := int64(7), int64(201), int64(202)
	plan, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, HostID: h, NetworkID: 70, Route: []Hop{{Kind: HopResource, ResourceID: ssh2}}, Kind: "mysql", Address: "127.0.0.1:3306"})
	if err != nil || !plan.Reachable || plan.BridgeID != nil || len(plan.Route) != 1 || plan.Route[0].ResourceID != ssh2 || plan.TargetNetwork != "local:host:7" || plan.TargetHostID != h {
		t.Fatalf("host_id with a pinned route must route into local:host:7, got %+v (%v)", plan, err)
	}
	explicit, err := planResource(f, ResourceInfo{ID: 9, OrganizationID: 10, HostID: h, NetworkID: 70, Kind: "mysql", Address: "127.0.0.1:3306"}, 61)
	if err != nil || !explicit.Reachable || explicit.BridgeID == nil || *explicit.BridgeID != 61 {
		t.Fatalf("host_id with an explicit bridge must route through it, got %+v (%v)", explicit, err)
	}
	// 无钉选且有覆盖桥：选覆盖 local:host:7 的第一条网桥 61。
	viaBridge, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, HostID: h, NetworkID: 70, Kind: "mysql", Address: "127.0.0.1:3306"})
	if err != nil || !viaBridge.Reachable || viaBridge.BridgeID == nil || *viaBridge.BridgeID != 61 {
		t.Fatalf("loopback on local:host:7 takes covering bridge 61, got %+v (%v)", viaBridge, err)
	}
	// 无覆盖桥时，按平面找站在 local:host:7 上的有效 SSH 立足点（编号升序，201 失效则自动切到 202）。
	f.bridgeList = nil
	computed, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, HostID: h, NetworkID: 70, Kind: "mysql", Address: "127.0.0.1:3306"})
	if err != nil || !computed.Reachable || computed.Mode != ModeComputed || len(computed.Route) != 1 || computed.Route[0].ResourceID != ssh1 {
		t.Fatalf("without bridges loopback routes via first valid ssh on host 7 (201), got %+v (%v)", computed, err)
	}
	bad := f.resources[ssh1]
	bad.Status = "invalid"
	f.resources[ssh1] = bad
	failover, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, HostID: h, NetworkID: 70, Kind: "mysql", Address: "127.0.0.1:3306"})
	if err != nil || !failover.Reachable || failover.Mode != ModeComputed || len(failover.Route) != 1 || failover.Route[0].ResourceID != ssh2 {
		t.Fatalf("when 201 becomes invalid loopback fails over to 202 on the same host, got %+v (%v)", failover, err)
	}
}

func TestObjectStorageKeyEndpoints(t *testing.T) {
	f := hostScopedFacts()
	empty, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, NetworkID: PublicNetworkID, Kind: "s3"})
	if err != nil || !empty.Reachable || empty.Mode != ModeDirect || empty.TargetNetwork != "public" {
		t.Fatalf("an s3 key without an endpoint talks to the provider's default endpoint over the public network, got %+v (%v)", empty, err)
	}
	provider, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, NetworkID: PublicNetworkID, Kind: "s3", Address: "https://oss-cn-hangzhou.aliyuncs.com"})
	if err != nil || !provider.Reachable || provider.TargetNetwork != "public" {
		t.Fatalf("an s3 key on a provider endpoint routes over the public network, got %+v (%v)", provider, err)
	}
	minio, err := planRoute(f, ResourceInfo{ID: 9, OrganizationID: 10, Kind: "s3", Address: "127.0.0.1:9000"})
	if err != nil || minio.Reachable || !strings.Contains(minio.Reason, "bind host_id") {
		t.Fatalf("a self-hosted endpoint keeps host semantics, got %+v (%v)", minio, err)
	}
}

// TestADualHomedFootholdReachesBothItsPlanes：链尾是双栈主机（站在公网也接入了内网）上的登录时，钉的路线与显式指定的网桥对公网目标
// 照样到得了（只有按平面找路时能到私网的链才不算公网：公网目标走默认网桥或直连）。
func TestADualHomedFootholdReachesBothItsPlanes(t *testing.T) {
	org, host, lan := int64(10), int64(7), int64(20)
	f := &topoFacts{
		nodeList: []NodeState{node(1, "pub", 1)},
		nets:     []NetworkInfo{publicNet, orgNet(lan, "private:lan", "private", org)},
		hosts:    map[int64]HostInfo{host: {ID: host, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"}},
		edges:    [][2]int64{{host, lan}},
		resources: map[int64]ResourceInfo{
			101: {ID: 101, OrganizationID: org, HostID: host, NetworkID: 1, Kind: "ssh", Address: "203.0.113.7:22", Status: "valid"},
		},
		bridgeList: []Bridge{{ID: 5, OrganizationID: org, Name: "dual", Enabled: true, Hops: []Hop{{Kind: HopResource, ResourceID: 101}}}},
	}
	public := ResourceInfo{ID: 9, OrganizationID: org, NetworkID: PublicNetworkID, Kind: "redis", Address: "198.51.100.30:6379"}

	pinned := public
	pinned.Route = []Hop{{Kind: HopResource, ResourceID: 101}}
	if plan, err := planRoute(f, pinned); err != nil || !plan.Reachable || plan.Mode != ModePinned {
		t.Fatalf("a pinned chain ending on a dual-homed host reaches the public plane too, got %+v (%v)", plan, err)
	}
	if plan, err := planResource(f, public, 5); err != nil || !plan.Reachable || plan.BridgeID == nil || *plan.BridgeID != 5 {
		t.Fatalf("a chosen bridge ending on a dual-homed host reaches the public plane too, got %+v (%v)", plan, err)
	}
	if plan, err := planRoute(f, public); err != nil || !plan.Reachable || plan.Mode != ModeDirect {
		t.Fatalf("without a choice a public target goes direct, never matched to the bridge by plane, got %+v (%v)", plan, err)
	}
	inLAN := ResourceInfo{ID: 11, OrganizationID: org, NetworkID: lan, Kind: "redis", Address: "10.0.0.9:6379"}
	if plan, err := planRoute(f, inLAN); err != nil || !plan.Reachable || plan.BridgeID == nil || *plan.BridgeID != 5 {
		t.Fatalf("the bridge is matched for its private plane, got %+v (%v)", plan, err)
	}
}

// TestALoginsPinnedRouteIsHowTheSearchReachesIt：一个立足点钉了可达路由时，按平面找路只经那条路到它，
// 不另找；钉的路用不了时它不当路，原因说明是它钉的路。
func TestALoginsPinnedRouteIsHowTheSearchReachesIt(t *testing.T) {
	pt := newPathFacts()
	pt.setNode(pt.nodeInA, false)
	// sshB（地址在 A）钉的路：经节点 5 再登 sshA。不钉时到 A 也是经 sshA，改成钉一条只有节点 5 的路（节点 5 站在公网，到不了 A）。
	sshB := pt.resources[pt.sshB]
	sshB.Route = []Hop{{Kind: HopNode, NodeID: pt.nodePublic}, {Kind: HopResource, ResourceID: pt.sshA}}
	pt.resources[pt.sshB] = sshB
	plan := pt.plan(t, pt.target)
	if !plan.Reachable || plan.EntryNodeID == nil || *plan.EntryNodeID != pt.nodePublic || !slices.Equal(resourceHops(plan), []int64{pt.sshA, pt.sshB}) ||
		plan.Route[0].Kind != HopNode {
		t.Fatalf("tier 3 reaches sshB through its pinned route [node 5, sshA], got %+v", plan)
	}

	sshB.Route = []Hop{{Kind: HopNode, NodeID: pt.nodePublic}}
	pt.resources[pt.sshB] = sshB
	plan = pt.plan(t, pt.target)
	if plan.Reachable || !strings.Contains(plan.Reason, "pinned route of foothold SSH resource #302") {
		t.Fatalf("a pinned route that does not reach the login's network makes it no way in, got %+v", plan)
	}

	// 没有任何立足点站在平面 c 上时，平面 c 不可达（不按派生关系猜路）。
	c := int64(40)
	pt.nets = append(pt.nets, orgNet(c, "private:c", "private", pt.org))
	isolated := ResourceInfo{ID: 600, OrganizationID: pt.org, NetworkID: c, Kind: "redis", Address: "10.9.0.1:6379"}
	pt.resources[isolated.ID] = isolated
	if plan = pt.plan(t, isolated.ID); plan.Reachable {
		t.Fatalf("plane c with no bridge, node or foothold on it must be unreachable, got %+v", plan)
	}
}

// TestTheSearchReadsEachPlaneOnce：按平面找路时一个平面的结果在一次选路里只算一次，组织的登录与它们主机站的平面只读一次；一个在线
// 节点都没有时不找。
func TestTheSearchReadsEachPlaneOnce(t *testing.T) {
	org := int64(10)
	f := &countingFacts{topoFacts: &topoFacts{nodeList: []NodeState{node(1, "pub", 1)}, hosts: map[int64]HostInfo{}, resources: map[int64]ResourceInfo{},
		nets: []NetworkInfo{publicNet}}}
	// 一张稠密的图：平面 P1..P5，每两个平面之间都有登录（地址在一个，主机接入另一个），目标在 P6 里。
	id := int64(100)
	for a := int64(1); a <= 5; a++ {
		f.nets = append(f.nets, orgNet(1000+a, fmt.Sprintf("private:p%d", a), "private", org))
	}
	f.nets = append(f.nets, orgNet(1006, "private:p6", "private", org))
	for a := int64(1); a <= 5; a++ {
		for b := int64(1); b <= 5; b++ {
			if a == b {
				continue
			}
			id++
			f.hosts[id] = HostInfo{ID: id, NetworkID: 1000 + a, Key: fmt.Sprintf("h%d", id), IP: fmt.Sprintf("10.%d.%d.1", a, b)}
			f.edges = append(f.edges, [2]int64{id, 1000 + b})
			f.resources[id] = ResourceInfo{ID: id, OrganizationID: org, HostID: id, NetworkID: 1000 + a, Kind: "ssh", Address: fmt.Sprintf("10.%d.%d.1:22", a, b), Status: "valid"}
		}
	}
	// 每个平面都有登录进 P6；但还没有路进 P1..P5：找遍了也到不了 P6。
	for a := int64(1); a <= 5; a++ {
		id++
		f.hosts[id] = HostInfo{ID: id, NetworkID: 1000 + a, Key: fmt.Sprintf("h%d", id), IP: fmt.Sprintf("10.%d.6.1", a)}
		f.edges = append(f.edges, [2]int64{id, 1006})
		f.resources[id] = ResourceInfo{ID: id, OrganizationID: org, HostID: id, NetworkID: 1000 + a, Kind: "ssh", Address: fmt.Sprintf("10.%d.6.1:22", a), Status: "valid"}
	}
	target := ResourceInfo{ID: 9, OrganizationID: org, NetworkID: 1006, Kind: "redis", Address: "10.6.0.1:6379"}
	plan, err := planRoute(f, target)
	if err != nil || plan.Reachable {
		t.Fatalf("nothing reaches P1..P5, so nothing reaches P6, got %+v (%v)", plan, err)
	}
	if f.loginReads != 1 || f.planeReads != 1 {
		t.Fatalf("the logins and their hosts' planes are read once per plan, got %d and %d reads", f.loginReads, f.planeReads)
	}

	// P1 有一条进来的路（公网上的一个登录、它的主机接入了 P1）：P6 经 P1 到达。
	f.hosts[1] = HostInfo{ID: 1, NetworkID: 1, Key: "203.0.113.1", IP: "203.0.113.1"}
	f.edges = append(f.edges, [2]int64{1, 1001})
	f.resources[1] = ResourceInfo{ID: 1, OrganizationID: org, HostID: 1, NetworkID: 1, Kind: "ssh", Address: "203.0.113.1:22", Status: "valid"}
	if plan, err = planRoute(f, target); err != nil || !plan.Reachable || len(plan.Route) > MaxHops || plan.Route[0].ResourceID != 1 {
		t.Fatalf("P6 is reached through P1, got %+v (%v)", plan, err)
	}

	f.nodeList = nil
	if plan, err = planRoute(f, target); err != nil || plan.Reachable || !strings.Contains(plan.Reason, "no online node") {
		t.Fatalf("with no online node there is nothing to search, got %+v (%v)", plan, err)
	}
}

// countingFacts 数登录与主机平面读了几次。
type countingFacts struct {
	*topoFacts
	loginReads, planeReads int
}

func (f *countingFacts) logins(org int64) ([]ResourceInfo, error) {
	f.loginReads++
	return f.topoFacts.logins(org)
}

func (f *countingFacts) hostPlanes(ids []int64) (map[int64][]int64, error) {
	if len(ids) > 1 {
		f.planeReads++
	}
	return f.topoFacts.hostPlanes(ids)
}

// TestPlanSkipsUnliftableBridgeWithoutPublicNode：没有在线公网节点时，覆盖私网的非节点首跳网桥不会遮蔽后面可达的私网驻场节点（直达与经中间平面多跳都如此）。
func TestPlanSkipsUnliftableBridgeWithoutPublicNode(t *testing.T) {
	org, p1, p2 := int64(10), int64(21), int64(22)
	hPub, hMid := int64(100), int64(101)
	sshPub, sshMid := int64(200), int64(201)
	f := &topoFacts{
		nodeList: []NodeState{node(7, "p1-resident", p1)},
		nets:     []NetworkInfo{publicNet, orgNet(p1, "private:p1", "private", org), orgNet(p2, "private:p2", "private", org)},
		hosts: map[int64]HostInfo{
			hPub: {ID: hPub, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.100", IP: "203.0.113.100"},
			hMid: {ID: hMid, NetworkID: p1, NetworkKey: "private:p1", Key: "private:p1/10.1.0.2", IP: "10.1.0.2"},
		},
		edges: [][2]int64{{hPub, p1}, {hMid, p2}},
		resources: map[int64]ResourceInfo{
			sshPub: {ID: sshPub, OrganizationID: org, HostID: hPub, NetworkID: 1, Kind: "ssh", Address: "203.0.113.100:22", Status: "valid"},
			sshMid: {ID: sshMid, OrganizationID: org, HostID: hMid, NetworkID: p1, Kind: "ssh", Address: "10.1.0.2:22", Status: "valid"},
		},
		bridgeList: []Bridge{
			{ID: 1, OrganizationID: org, Name: "ssh-to-p1", Enabled: true, Hops: []Hop{{Kind: HopResource, ResourceID: sshPub}}},
		},
	}
	// 目标在 p1：网桥 #1 首跳是公网 SSH（需要在线公网节点），应跳过并选用 p1 驻场节点 #7。
	planP1, err := planRoute(f, ResourceInfo{ID: 301, OrganizationID: org, NetworkID: p1, Kind: "redis", Address: "10.1.0.9:6379"})
	if err != nil || !planP1.Reachable || planP1.EntryNodeID == nil || *planP1.EntryNodeID != 7 || planP1.Mode != ModeComputed {
		t.Fatalf("p1 target should fall through unliftable bridge to resident node 7, got %+v (%v)", planP1, err)
	}
	// 目标在 p2：经 sshMid（地址在 p1），prefix(p1) 同样应跳过需要公网节点的网桥 #1 而选驻场节点 #7。
	planP2, err := planRoute(f, ResourceInfo{ID: 302, OrganizationID: org, NetworkID: p2, Kind: "mysql", Address: "10.2.0.9:3306"})
	if err != nil || !planP2.Reachable || planP2.EntryNodeID == nil || *planP2.EntryNodeID != 7 ||
		len(planP2.Route) != 2 || planP2.Route[0].Kind != HopNode || planP2.Route[1].ResourceID != sshMid {
		t.Fatalf("p2 target should route via [node(7) -> sshMid], got %+v (%v)", planP2, err)
	}
}

// TestPublicPlanFollowsADefaultBridgeEndingOnAPrivatePlane：公网目标走生效的默认网桥，不看它的链尾到得了哪些平面（能到私网的链不算公网，
// 但默认网桥是操作员给的出网约束，与中心侧出网同一个口径）；默认网桥不可用时才不可达。
func TestPublicPlanFollowsADefaultBridgeEndingOnAPrivatePlane(t *testing.T) {
	org, priv := int64(10), int64(21)
	f := &topoFacts{
		nodeList: []NodeState{node(1, "pub", 1), node(2, "priv", priv)},
		nets:     []NetworkInfo{publicNet, orgNet(priv, "private:corp", "private", org)},
		bridgeList: []Bridge{
			{ID: 5, OrganizationID: org, Name: "priv-only", Enabled: true, IsDefault: true, Hops: []Hop{{Kind: HopNode, NodeID: 2}}},
		},
	}
	plan, err := planRoute(f, ResourceInfo{ID: 1, OrganizationID: org, NetworkID: PublicNetworkID, Kind: "aws"})
	if err != nil || !plan.Reachable || plan.BridgeID == nil || *plan.BridgeID != 5 || plan.EntryNodeID == nil || *plan.EntryNodeID != 2 {
		t.Fatalf("a public target must follow the default bridge #5 through node 2, got %+v (%v)", plan, err)
	}
	f.nodeList[1].Status = "revoked"
	plan, err = planRoute(f, ResourceInfo{ID: 1, OrganizationID: org, NetworkID: PublicNetworkID, Kind: "aws"})
	if err != nil || plan.Reachable || !strings.Contains(plan.Reason, `default bridge "priv-only" is unavailable`) {
		t.Fatalf("an unavailable default bridge fails closed with its own reason, got %+v (%v)", plan, err)
	}
}

// TestStrictDefaultIsTheOnlyPublicRoute：默认网桥严格隔离时，公网目标只走它：指定别的网桥与资源钉住的路由都不可达，立足点钉住的公网
// 路由同样不用；不严格时照旧。
func TestStrictDefaultIsTheOnlyPublicRoute(t *testing.T) {
	org := int64(10)
	proxy := func(u string) []Hop { return []Hop{{Kind: HopProxy, ProxyURL: u}} }
	for _, strict := range []bool{true, false} {
		f := &topoFacts{
			nodeList: []NodeState{node(1, "pub", 1)}, nets: []NetworkInfo{publicNet},
			bridgeList: []Bridge{
				{ID: 5, OrganizationID: org, Name: "tor", Enabled: true, IsDefault: true, Strict: strict, Hops: proxy("socks5h://198.51.100.9:9050")},
				{ID: 6, OrganizationID: org, Name: "other", Enabled: true, Hops: proxy("http://198.51.100.8:8080")},
			},
		}
		res := ResourceInfo{ID: 1, OrganizationID: org, NetworkID: PublicNetworkID, Kind: "redis", Address: "203.0.113.7:6379"}
		if p, err := planResource(f, res, 0); err != nil || !p.Reachable || *p.BridgeID != 5 {
			t.Fatalf("strict=%v: the default bridge is the route, got %+v (%v)", strict, p, err)
		}
		if p, err := planResource(f, res, 5); err != nil || !p.Reachable {
			t.Fatalf("strict=%v: naming the default itself, got %+v (%v)", strict, p, err)
		}
		if p, err := planResource(f, res, 6); err != nil || p.Reachable == strict {
			t.Fatalf("strict=%v: naming another public exit, got %+v (%v)", strict, p, err)
		}
		res.Route = proxy("http://198.51.100.7:8080")
		if p, err := planResource(f, res, 0); err != nil || p.Reachable == strict {
			t.Fatalf("strict=%v: a pinned public route, got %+v (%v)", strict, p, err)
		}
	}
}

// TestStrictRoutesOpenNoPublicConnectionOfTheirOwn：严格隔离下去私网的路线从私网进入，或以默认网桥的点链开头；会话把公网主机登记到私网
// 平面后建的网桥与覆盖路由不可用，现算路线经默认网桥到达公网上的立足点。
func TestStrictRoutesOpenNoPublicConnectionOfTheirOwn(t *testing.T) {
	org, lan := int64(10), int64(1001)
	tor := func(user string) Hop { return Hop{Kind: HopProxy, ProxyURL: "socks5h://" + user + ":x@127.0.0.1:9050"} }
	ssh := func(id int64) Hop { return Hop{Kind: HopResource, ResourceID: id} }
	for _, strict := range []bool{true, false} {
		f := &topoFacts{
			nodeList: []NodeState{node(1, "pub", 1), node(2, "lan", lan)},
			nets:     []NetworkInfo{publicNet, {ID: lan, Key: "lan", Kind: "private", OrganizationID: &org}},
			resources: map[int64]ResourceInfo{
				101: {ID: 101, OrganizationID: org, NetworkID: lan, Kind: "ssh", Address: "203.0.113.7:22", Status: "valid"},
				102: {ID: 102, OrganizationID: org, NetworkID: lan, Kind: "ssh", Address: "10.0.0.7:22", Status: "valid"},
				103: {ID: 103, OrganizationID: org, NetworkID: lan, Kind: "ssh", Address: "vps.example:22", Status: "valid"},
			},
			bridgeList: []Bridge{{ID: 5, OrganizationID: org, Name: "tor", Enabled: true, IsDefault: true, Strict: strict, Hops: []Hop{tor("a")}}},
		}
		res := ResourceInfo{ID: 1, OrganizationID: org, NetworkID: lan, Kind: "redis", Address: "10.0.0.9:6379"}
		for name, tc := range map[string]struct {
			hops []Hop
			open bool
		}{
			"a public address registered on the private plane": {[]Hop{ssh(101)}, true},
			"a domain name":                      {[]Hop{ssh(103)}, true},
			"a public node":                      {[]Hop{{Kind: HopNode, NodeID: 1}, ssh(102)}, true},
			"another proxy":                      {[]Hop{{Kind: HopProxy, ProxyURL: "http://198.51.100.8:8080"}, ssh(102)}, true},
			"a private address":                  {[]Hop{ssh(102)}, false},
			"a private node":                     {[]Hop{{Kind: HopNode, NodeID: 2}}, false},
			"through the default bridge's chain": {[]Hop{tor("b"), ssh(101)}, false},
		} {
			res.Route = tc.hops
			if p, err := planResource(f, res, 0); err != nil || p.Reachable == (strict && tc.open) {
				t.Errorf("strict=%v: a route entering over %s, got reachable %v %q (%v)", strict, name, p.Reachable, p.Reason, err)
			}
		}
	}
}

// TestDefaultExitIsTheOnlyRouteToAnOnion：.onion 只经生效默认网桥的代理出口：代理首跳交给在线公网节点拨号，节点首跳锁定该节点；没有以代理
// 收尾的默认网桥或它停用时不可达，不换用别的代理网桥。
func TestDefaultExitIsTheOnlyRouteToAnOnion(t *testing.T) {
	org := int64(10)
	tor := Hop{Kind: HopProxy, ProxyURL: "socks5h://org10:x@127.0.0.1:9050"}
	plan := func(b Bridge) Plan {
		t.Helper()
		b.ID, b.OrganizationID, b.Name = 5, org, "tor"
		f := &topoFacts{
			nodeList: []NodeState{node(1, "pub", 1), node(2, "pub-2", 1)}, nets: []NetworkInfo{publicNet},
			bridgeList: []Bridge{b, {ID: 6, OrganizationID: org, Name: "spare", Enabled: true, Hops: []Hop{tor}}},
		}
		p, err := planDefaultExit(f, org)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := plan(Bridge{Enabled: true, IsDefault: true, Hops: []Hop{tor}})
	if !p.Reachable || *p.EntryNodeID != 1 || *p.BridgeID != 5 || !slices.Equal(p.Raw, []Hop{tor}) {
		t.Fatalf("a proxy-first default is dialed by the public node, got %+v", p)
	}
	if p = plan(Bridge{Enabled: true, IsDefault: true, Hops: []Hop{{Kind: HopNode, NodeID: 2}, tor}}); !p.Reachable || *p.EntryNodeID != 2 {
		t.Fatalf("a node-first default pins its node, got %+v", p)
	}
	for why, b := range map[string]Bridge{
		"disabled":     {IsDefault: true, Hops: []Hop{tor}},
		"not default":  {Enabled: true, Hops: []Hop{tor}},
		"no proxy end": {Enabled: true, IsDefault: true, Hops: []Hop{{Kind: HopNode, NodeID: 2}}},
	} {
		if p := plan(b); p.Reachable || p.Reason == "" {
			t.Fatalf("%s: want an unreachable plan with its reason, got %+v", why, p)
		}
	}
}
