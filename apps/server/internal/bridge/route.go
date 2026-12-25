package bridge

import (
	"cmp"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/internal/dialer"
)

// 选路按当前拓扑即时计算到达目标平面的点链（见 @docs/internals/probe.md#网桥选路与后缀切片）。

const (
	ModeDirect      = "direct"
	ModeBridge      = "bridge"
	ModePinned      = "pinned"
	ModeComputed    = "computed"
	ModeUnreachable = "unreachable"
)

// Plan 表示资源或网络平面的确定性选路结果（预览、入队与领取共用）。
// 仅 Mode 为 bridge 时填充 BridgeID/BridgeName；Route 中代理口令已脱敏。
type Plan struct {
	Reachable  bool   `json:"reachable"`
	Mode       string `json:"mode"`
	BridgeID   *int64 `json:"bridge_id,omitempty"`
	BridgeName string `json:"bridge_name,omitempty"`
	// BridgeGeneration 记录选路时的网桥代次，领取时比对以触发重算。
	BridgeGeneration int64  `json:"bridge_generation,omitempty"`
	TargetHostID     int64  `json:"target_host_id,omitempty"`
	TargetHost       string `json:"target_host,omitempty"`
	TargetAddress    string `json:"target_address,omitempty"`
	TargetNetworkID  int64  `json:"target_network_id"`
	TargetNetwork    string `json:"target_network"`
	EntryNodeID      *int64 `json:"entry_node_id,omitempty"`
	EntryNodeName    string `json:"entry_node_name,omitempty"`
	EntryNetworkID   int64  `json:"entry_network_id"`
	EntryNetwork     string `json:"entry_network"`
	Route            []Hop  `json:"route"`
	Summary          string `json:"summary"`
	Reason           string `json:"reason,omitempty"`
	// Candidates 列出未绑定 host_id 且不可达资源的同址主机，供绑定消歧。
	Candidates []RouteCandidate `json:"candidates,omitempty"`

	// Raw 保存未脱敏点链，仅限进程内领取装配跳板使用。
	Raw []Hop `json:"-"`
	// Lifted 为 true 表示点链首跳为非节点，由系统抬升至编号最小的在线公网节点执行。
	Lifted bool `json:"-"`
}

type RouteCandidate struct {
	HostID      int64  `json:"host_id"`
	HostKey     string `json:"host_key"`
	NetworkID   int64  `json:"network_id"`
	NetworkKey  string `json:"network_key"`
	NetworkName string `json:"network_name"`
	CIDR        string `json:"cidr,omitempty"`
}

func unreachable(reason string) Plan {
	return Plan{Mode: ModeUnreachable, Route: []Hop{}, Reason: reason}
}

type routeFacts interface {
	preloadResources(ids []int64) error
	resource(id int64) (ResourceInfo, bool, error)
	host(id int64) (HostInfo, bool, error)
	hostInNetwork(networkID int64, addr string) (*HostInfo, error)
	hostsByAddress(org int64, addr string) ([]HostInfo, error)
	networks(org int64) (map[int64]NetworkInfo, error)
	nodes() (map[int64]NodeState, error)
	logins(org int64) ([]ResourceInfo, error)
	hostPlanes(ids []int64) (map[int64][]int64, error)
	bridges(org int64) ([]Bridge, error)
	bridge(id int64) (Bridge, bool, error)
}

type candidate struct {
	Bridge
	reach []int64
}

func (c candidate) matches(netID int64) bool { return Covers(RoutingCoverage(c.reach), netID) }

// planResource 按三层确定性优先级为资源选路：
//  1. 显式 bridgeID（校验作用域，覆盖目标平面与就绪状态）；
//  2. 资源覆盖路由 res.Route（失败关闭）；
//  3. 按网络平面匹配：公网走生效默认网桥或直连；私网/局部平面依次匹配网桥，驻场节点，SSH 立足点。
//
// 目标平面仅取 res.NetworkID，缺失时返回不可达并附同址候选主机；所有可达计划最终落至在线执行节点。
func planResource(f routeFacts, res ResourceInfo, bridgeID int64) (plan Plan, err error) {
	tp := strings.ToLower(strings.TrimSpace(res.Kind))
	if tp == "" || tp == "other" {
		return unreachable(fmt.Sprintf("resource kind %q does not support automated probing", res.Kind)), nil
	}
	org := res.OrganizationID
	g, err := loadGraph(f, org)
	if err != nil {
		return Plan{}, err
	}

	var found []HostInfo
	defer func() {
		if err != nil || plan.Reachable || plan.TargetHostID > 0 || res.HostID > 0 {
			return
		}
		plan.Candidates = routeCandidates(found, g.nets)
	}()
	// 探针仅由节点执行：无节点首跳的计划抬升至编号最小的在线公网节点。
	defer func() {
		if err == nil && plan.Reachable && plan.EntryNodeID == nil && !g.lift(&plan) {
			plan = Plan{Mode: ModeUnreachable, Route: []Hop{}, TargetHostID: plan.TargetHostID, TargetHost: plan.TargetHost,
				TargetAddress: plan.TargetAddress, TargetNetworkID: plan.TargetNetworkID, TargetNetwork: plan.TargetNetwork,
				EntryNetworkID: PublicNetworkID, EntryNetwork: "public", Reason: "no online public node to execute the probe"}
		}
	}()

	var targetHost *HostInfo
	var fallbackAddr string
	if res.HostID > 0 {
		h, ok, err := f.host(res.HostID)
		if err != nil {
			return Plan{}, err
		}
		if !ok {
			return Plan{}, NotFoundError{Msg: fmt.Sprintf("host %d not found", res.HostID)}
		}
		targetHost = &h
		fallbackAddr = cmp.Or(h.IP, h.Domain)
	}
	addrHost, _, normAddr := dialer.ResourceAddress(tp, res.Address, fallbackAddr)
	hostScoped := dialer.HostScopedAddress(addrHost)

	if res.NetworkID <= 0 {
		switch {
		case targetHost == nil && addrHost == "":
			return unreachable(fmt.Sprintf("%s resource requires an address or an anchored host_id", tp)), nil
		case targetHost == nil && hostScoped:
			return unreachable(fmt.Sprintf("%s only means something on one host: bind host_id", addrHost)), nil
		case targetHost == nil:
			if found, err = f.hostsByAddress(org, addrHost); err != nil {
				return Plan{}, err
			}
		}
		return unreachable(fmt.Sprintf("the address space of %s is unknown: set the resource's network or bind host_id", cmp.Or(addrHost, tp+" resource"))), nil
	}
	targetNetID := res.NetworkID
	targetNet, ok := g.nets[targetNetID]
	if !ok {
		return unreachable(fmt.Sprintf("network %d of the resource is not a network of organization %d", targetNetID, org)), nil
	}
	if targetHost == nil && addrHost != "" && !hostScoped {
		if targetHost, err = f.hostInNetwork(targetNetID, addrHost); err != nil {
			return Plan{}, err
		}
	}
	plan = Plan{TargetNetworkID: targetNetID, TargetNetwork: targetNet.Key, TargetAddress: normAddr, Route: []Hop{}}
	if targetHost != nil {
		plan.TargetHostID = targetHost.ID
		plan.TargetHost = targetHost.Key
	}
	if !g.anyNodeOnline() {
		plan.Mode = ModeUnreachable
		plan.Reason = "no online node to execute the probe"
		return plan, nil
	}

	if d := g.strict; d != nil && targetNetID == PublicNetworkID && d.ID != bridgeID && (bridgeID > 0 || len(res.Route) > 0) {
		plan.Mode = ModeUnreachable
		plan.Reason = strictExitReason(d.Name)
		return plan, nil
	}
	if bridgeID > 0 {
		return planWithSpecificBridge(f, g, org, plan, bridgeID)
	}
	if len(res.Route) > 0 {
		return tryPinnedRoute(f, g, res, plan)
	}

	pf, err := newPathFinder(f, g, org, res.ID)
	if err != nil {
		return Plan{}, err
	}
	return planToNetworkWithBridges(f, g, org, plan, targetNetID, false, pf)
}

// strictDefault 返回锁定组织公网出口的严格默认网桥；list 按 ListForOrg 排序，生效的默认网桥在首位。
func strictDefault(list []Bridge) *Bridge {
	if len(list) == 0 || !list[0].IsDefault || !list[0].Strict {
		return nil
	}
	return &list[0]
}

func strictExitReason(name string) string {
	return fmt.Sprintf("default bridge %q is strict: the public network is reached only through it, not over another bridge or a pinned route", name)
}

type graph struct {
	nodes  map[int64]NodeState
	nets   map[int64]NetworkInfo
	strict *Bridge // 锁定公网出口的严格默认网桥，未启用严格隔离时为 nil
}

func loadGraph(f routeFacts, org int64) (*graph, error) {
	nodes, err := f.nodes()
	if err != nil {
		return nil, err
	}
	nets, err := f.networks(org)
	if err != nil {
		return nil, err
	}
	list, err := f.bridges(org)
	if err != nil {
		return nil, err
	}
	g := &graph{nodes: nodes, strict: strictDefault(list), nets: map[int64]NetworkInfo{
		PublicNetworkID: {ID: PublicNetworkID, Key: "public", Kind: "public", Name: "Public"},
	}}
	maps.Copy(g.nets, nets)
	return g, nil
}

func (g *graph) usable(scope int64) map[int64]bool {
	out := map[int64]bool{PublicNetworkID: true}
	if scope > 0 {
		for id := range g.nets {
			out[id] = true
		}
	}
	return out
}

func (g *graph) onlineNodes(plane int64) []NodeState {
	var out []NodeState
	for _, n := range g.nodes {
		if n.Status == "active" && !n.Deleted && n.Online && (plane == 0 || max(n.NetworkID, PublicNetworkID) == plane) {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b NodeState) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (g *graph) anyNodeOnline() bool { return len(g.onlineNodes(0)) > 0 }

func (g *graph) hasOnlinePublic() bool { return len(g.onlineNodes(PublicNetworkID)) > 0 }

// lift 将无节点首跳的可达计划分配给编号最小的在线公网节点。
func (g *graph) lift(plan *Plan) bool {
	pub := g.onlineNodes(PublicNetworkID)
	if len(pub) == 0 {
		return false
	}
	id := pub[0].ID
	plan.Lifted = true
	plan.EntryNodeID = &id
	plan.EntryNodeName = pub[0].Name
	plan.EntryNetworkID = PublicNetworkID
	plan.EntryNetwork = "public"
	return true
}

func routeCandidates(hosts []HostInfo, nets map[int64]NetworkInfo) []RouteCandidate {
	var out []RouteCandidate
	for _, h := range hosts {
		netID := max(h.NetworkID, PublicNetworkID)
		n := nets[netID]
		out = append(out, RouteCandidate{
			HostID:      h.ID,
			HostKey:     h.Key,
			NetworkID:   netID,
			NetworkKey:  h.NetworkKey,
			NetworkName: cmp.Or(n.Name, h.NetworkKey),
			CIDR:        n.CIDR,
		})
	}
	return out
}

// planNetwork 为测绘任务选择到达目标平面的路线：优先以节点为首跳，其次抬升至编号最小的在线公网节点。
func planNetwork(f routeFacts, org, networkID int64) (Plan, error) {
	g, err := loadGraph(f, org)
	if err != nil {
		return Plan{}, err
	}
	targetNet, ok := g.nets[networkID]
	if !ok {
		return unreachable(fmt.Sprintf("network %d is not a network of organization %d", networkID, org)), nil
	}
	plan := Plan{TargetNetworkID: networkID, TargetNetwork: targetNet.Key, Route: []Hop{}}
	if !g.anyNodeOnline() {
		plan.Mode = ModeUnreachable
		plan.Reason = "no online node to execute the survey task"
		return plan, nil
	}
	pf, err := newPathFinder(f, g, org, 0)
	if err != nil {
		return Plan{}, err
	}
	pf.preferNode = true
	return planToNetworkWithBridges(f, g, org, plan, networkID, true, pf)
}

// planDefaultExit 计算经组织生效默认网桥的代理出口到公网的路线（.onion 测绘），不回落到其他网桥或直连。
func planDefaultExit(f routeFacts, org int64) (Plan, error) {
	g, err := loadGraph(f, org)
	if err != nil {
		return Plan{}, err
	}
	list, err := f.bridges(org)
	if err != nil {
		return Plan{}, err
	}
	if len(list) == 0 || !list[0].IsDefault || list[0].ExitKind() != HopProxy {
		return unreachable("the organization has no default bridge that exits through a proxy such as Tor"), nil
	}
	d := candidate{Bridge: list[0], reach: []int64{PublicNetworkID}}
	base := Plan{TargetNetworkID: PublicNetworkID, TargetNetwork: "public", Route: []Hop{}}
	plan, err := planOrReason(f, g, base, bridgeChain(d), fmt.Sprintf("default bridge %q is unavailable: ", d.Name))
	if err != nil || !plan.Reachable || plan.EntryNodeID != nil || g.lift(&plan) {
		return plan, err
	}
	return unreachable("no online public node to execute the survey task"), nil
}

func routeReach(f routeFacts, g *graph, hops []Hop) ([]int64, error) {
	reach, err := tailReach(hops, g.nodes, func(id int64) (ResourceInfo, map[int64][]int64, bool, error) {
		c, ok, err := f.resource(id)
		if err != nil || !ok {
			return c, nil, false, err
		}
		planes, err := f.hostPlanes([]int64{c.HostID})
		return c, planes, err == nil, err
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(reach, func(p int64) bool { _, ok := g.nets[p]; return !ok }), nil
}

// bridgeCandidates 加载组织及全局存活网桥并计算可达平面。
// 若组织配置了默认网桥，清除全局网桥的 IsDefault 标记以保证默认网桥失败关闭。
func bridgeCandidates(f routeFacts, g *graph, org int64) ([]candidate, error) {
	list, err := f.bridges(org)
	if err != nil {
		return nil, err
	}
	var tailResources []int64
	for _, b := range list {
		if len(b.Hops) > 0 && b.Hops[len(b.Hops)-1].Kind == HopResource {
			tailResources = append(tailResources, b.Hops[len(b.Hops)-1].ResourceID)
		}
	}
	if err := f.preloadResources(tailResources); err != nil {
		return nil, err
	}
	var tailHosts []int64
	for _, id := range tailResources {
		if r, ok, err := f.resource(id); err != nil {
			return nil, err
		} else if ok && r.HostID > 0 {
			tailHosts = append(tailHosts, r.HostID)
		}
	}
	if _, err := f.hostPlanes(tailHosts); err != nil {
		return nil, err
	}
	out := make([]candidate, len(list))
	for i, b := range list {
		reach, err := routeReach(f, g, b.Hops)
		if err != nil {
			return nil, err
		}
		out[i] = candidate{Bridge: b, reach: reach}
	}
	if len(out) > 0 && out[0].IsDefault && out[0].OrganizationID == org && org > 0 {
		for i := range out {
			if out[i].OrganizationID == 0 {
				out[i].IsDefault = false
			}
		}
	}
	return out, nil
}

func planWithSpecificBridge(f routeFacts, g *graph, org int64, plan Plan, bridgeID int64) (Plan, error) {
	b, ok, err := f.bridge(bridgeID)
	if err != nil {
		return Plan{}, err
	}
	if !ok {
		plan.Mode = ModeUnreachable
		plan.Reason = fmt.Sprintf("bridge %d not found", bridgeID)
		return plan, nil
	}
	if b.OrganizationID > 0 && b.OrganizationID != org {
		plan.Mode = ModeUnreachable
		plan.Reason = fmt.Sprintf("bridge %d does not belong to organization %d", bridgeID, org)
		return plan, nil
	}
	reach, err := routeReach(f, g, b.Hops)
	if err != nil {
		return Plan{}, err
	}
	if !Covers(reach, plan.TargetNetworkID) {
		plan.Mode = ModeUnreachable
		plan.Reason = fmt.Sprintf("bridge %q does not cover the target network %s", b.Name, plan.TargetNetwork)
		return plan, nil
	}
	return planOrReason(f, g, plan, bridgeChain(candidate{Bridge: b, reach: reach}), "")
}

func tryPinnedRoute(f routeFacts, g *graph, res ResourceInfo, plan Plan) (Plan, error) {
	reach, err := routeReach(f, g, res.Route)
	if err != nil {
		return Plan{}, err
	}
	if !Covers(reach, plan.TargetNetworkID) {
		plan.Mode = ModeUnreachable
		plan.Reason = fmt.Sprintf("the pinned route does not reach the target network %s", plan.TargetNetwork)
		return plan, nil
	}
	return planOrReason(f, g, plan, chain{mode: ModePinned, scope: res.OrganizationID, hops: res.Route}, "")
}

func planOrReason(f routeFacts, g *graph, plan Plan, c chain, prefix string) (Plan, error) {
	bp, reason, err := planFromChain(f, g, plan, c)
	if err != nil {
		return Plan{}, err
	}
	if reason != "" {
		plan.Mode = ModeUnreachable
		plan.Reason = prefix + reason
		return plan, nil
	}
	return bp, nil
}

func planToNetworkWithBridges(f routeFacts, g *graph, org int64, plan Plan, targetNetID int64, nodeOnly bool, pf *pathFinder) (Plan, error) {
	if targetNetID == PublicNetworkID && !nodeOnly {
		for i := range pf.bridges {
			if b := pf.bridges[i]; b.IsDefault {
				return planOrReason(f, g, plan, bridgeChain(b), fmt.Sprintf("default bridge %q is unavailable: ", b.Name))
			}
		}
		plan.Reachable = true
		plan.Mode = ModeDirect
		plan.EntryNetworkID = PublicNetworkID
		plan.EntryNetwork = "public"
		plan.Summary = "Direct"
		return plan, nil
	}

	var liftable *Plan
	for r := range pf.routesTo(targetNetID) {
		bp, reason, err := planFromChain(f, g, plan, r.chain(org))
		if err != nil {
			return Plan{}, err
		}
		if reason != "" {
			pf.note(reason)
			continue
		}
		if bp.EntryNodeID == nil && !g.hasOnlinePublic() {
			pf.note("the route needs an online public node to execute it")
			continue
		}
		if !nodeOnly || bp.EntryNodeID != nil {
			return bp, nil
		}
		if liftable == nil {
			liftable = &bp
		}
	}
	if pf.err != nil {
		return Plan{}, pf.err
	}
	if liftable != nil && g.lift(liftable) {
		return *liftable, nil
	}
	plan.Mode = ModeUnreachable
	if why := pf.reason(); why != "" {
		plan.Reason = fmt.Sprintf("no ready route reaches network %s (%s)", plan.TargetNetwork, why)
		return plan, nil
	}
	plan.Reason = fmt.Sprintf("network %s has no route: no bridge reaches it, no node stands on it and no SSH foothold leads into it", plan.TargetNetwork)
	return plan, nil
}

// maxFootholdDepth 限制 SSH 立足点递归搜索的最大平面深度。
const maxFootholdDepth = 6

type chain struct {
	mode   string
	bridge *candidate
	scope  int64
	hops   []Hop
	label  string
}

func bridgeChain(bc candidate) chain {
	return chain{mode: ModeBridge, bridge: &bc, scope: bc.OrganizationID, hops: bc.Hops}
}

func (c chain) what() string {
	switch c.mode {
	case ModeBridge:
		return fmt.Sprintf("bridge %q", c.bridge.Name)
	case ModePinned:
		return "the pinned route"
	}
	return "the computed route " + c.label
}

func (c chain) title() string {
	switch c.mode {
	case ModeBridge:
		return "Bridge " + c.bridge.Name
	case ModePinned:
		return "Pinned route"
	}
	return "Computed route"
}

type route struct {
	bridge *candidate
	label  string
	hops   []Hop
	planes []int64
}

func (r route) chain(org int64) chain {
	if r.bridge != nil {
		return bridgeChain(*r.bridge)
	}
	return chain{mode: ModeComputed, scope: org, hops: r.hops, label: r.label}
}

func problem(f routeFacts, g *graph, c chain) (string, error) {
	if c.bridge != nil && !c.bridge.Enabled {
		return fmt.Sprintf("%s is disabled", c.what()), nil
	}
	resources := map[int64]ResourceInfo{}
	for _, h := range c.hops {
		if h.Kind != HopResource {
			continue
		}
		r, ok, err := f.resource(h.ResourceID)
		if err != nil {
			return "", err
		}
		if ok {
			resources[h.ResourceID] = r
		}
	}
	if why := chainProblem(c.what(), c.hops, g.nodes, resources, g.usable(c.scope)); why != "" || g.strict == nil {
		return why, nil
	}
	if !withinStrict(c.hops, g.strict.Hops, g.nodes, resources) {
		return fmt.Sprintf("%s: %s", c.what(), strictExitReason(g.strict.Name)), nil
	}
	return "", nil
}

// pathFinder 按平面优先序（匹配网桥 -> 驻场节点 -> SSH 立足点）递归搜索可达点链，并以 path 防环与 memo 缓存中间平面结果。
type pathFinder struct {
	f          routeFacts
	g          *graph
	org        int64
	bridges    []candidate
	exclude    int64 // 排除的资源 ID（探测目标本身）
	preferNode bool  // 优先以节点为首跳（测绘任务）
	why        string
	err        error

	onPlane  map[int64][]ResourceInfo
	path     []int64
	memo     map[int64]route
	none     map[int64]bool
	detoured int // 因防环/深度限制跳过搜索的计数，变动时不将平面记入 none
}

func newPathFinder(f routeFacts, g *graph, org, exclude int64) (*pathFinder, error) {
	bridges, err := bridgeCandidates(f, g, org)
	if err != nil {
		return nil, err
	}
	return &pathFinder{f: f, g: g, org: org, bridges: bridges, exclude: exclude, memo: map[int64]route{}, none: map[int64]bool{}}, nil
}

func (pf *pathFinder) reason() string { return pf.why }

func (pf *pathFinder) note(reason string) {
	if pf.why == "" {
		pf.why = reason
	}
}

func (pf *pathFinder) problem(c chain) string {
	why, err := problem(pf.f, pf.g, c)
	if err != nil {
		if pf.err == nil {
			pf.err = err
		}
		return err.Error()
	}
	return why
}

// footholds 懒加载组织内锚定主机接入 plane 且自身地址位于另一平面的有效 SSH 资源。
func (pf *pathFinder) footholds(plane int64) []ResourceInfo {
	if pf.onPlane == nil {
		pf.onPlane = map[int64][]ResourceInfo{}
		logins, err := pf.f.logins(pf.org)
		if err != nil {
			pf.err = cmp.Or(pf.err, err)
			return nil
		}
		var hostIDs []int64
		for _, c := range logins {
			if c.HostID > 0 {
				hostIDs = append(hostIDs, c.HostID)
			}
		}
		planes, err := pf.f.hostPlanes(hostIDs)
		if err != nil {
			pf.err = cmp.Or(pf.err, err)
			return nil
		}
		for _, c := range logins {
			if c.HostID <= 0 || c.NetworkID <= 0 || c.ID == pf.exclude {
				continue
			}
			for _, p := range planes[c.HostID] {
				if p != c.NetworkID && !slices.ContainsFunc(pf.onPlane[p], func(o ResourceInfo) bool { return o.ID == c.ID }) {
					pf.onPlane[p] = append(pf.onPlane[p], c)
				}
			}
		}
		for _, list := range pf.onPlane {
			slices.SortFunc(list, func(a, b ResourceInfo) int {
				return cmp.Compare(a.ID, b.ID)
			})
		}
	}
	return pf.onPlane[plane]
}

func (pf *pathFinder) entered(plane int64) bool { return slices.Contains(pf.path, plane) }

// routesTo 按网桥，驻场节点，立足点的顺序惰性产出到达 plane 的候选路径（未做就绪校验）。
func (pf *pathFinder) routesTo(plane int64) iter.Seq[route] {
	return func(yield func(route) bool) {
		pf.path = append(pf.path, plane)
		defer func() { pf.path = pf.path[:len(pf.path)-1] }()
		for i := range pf.bridges {
			if pf.bridges[i].matches(plane) {
				if !yield(route{bridge: &pf.bridges[i], hops: pf.bridges[i].Hops, planes: []int64{plane}}) {
					return
				}
			}
		}
		for _, n := range pf.g.onlineNodes(plane) {
			if !yield(route{label: "via node " + n.Name, hops: []Hop{{Kind: HopNode, NodeID: n.ID}}, planes: []int64{plane}}) {
				return
			}
		}
		for _, f := range pf.footholds(plane) {
			r, ok := pf.throughFoothold(f)
			if !ok {
				continue
			}
			r.planes = append(r.planes, plane)
			if !yield(r) {
				return
			}
		}
	}
}

func (pf *pathFinder) throughFoothold(f ResourceInfo) (route, bool) {
	hop, why := pf.footholdHop(f)
	if why != "" {
		pf.note(why)
		return route{}, false
	}
	pre, ok := pf.reachFoothold(f)
	if !ok {
		return route{}, false
	}
	if slices.ContainsFunc(pre.hops, func(h Hop) bool { return h.Kind == HopResource && h.ResourceID == f.ID }) {
		pf.note(fmt.Sprintf("cyclic SSH foothold resource #%d", f.ID))
		return route{}, false
	}
	hops := append(slices.Clone(pre.hops), hop)
	if len(hops) > MaxHops {
		pf.note(fmt.Sprintf("the route through SSH foothold resource #%d exceeds %d hops", f.ID, MaxHops))
		return route{}, false
	}
	return route{label: sshRouteName(f, hop), hops: hops, planes: slices.Clone(pre.planes)}, true
}

// reachFoothold 解析到达立足点 f 自身地址的前缀路线；配置了固定覆盖路由时仅校验该路由（失败关闭）。
func (pf *pathFinder) reachFoothold(f ResourceInfo) (route, bool) {
	if f.NetworkID <= 0 {
		pf.note(fmt.Sprintf("the address space of foothold SSH resource #%d is unknown", f.ID))
		return route{}, false
	}
	if len(f.Route) == 0 {
		return pf.prefix(f.NetworkID)
	}
	if f.NetworkID == PublicNetworkID && pf.g.strict != nil {
		pf.note(fmt.Sprintf("foothold SSH resource #%d: %s", f.ID, strictExitReason(pf.g.strict.Name)))
		return route{}, false
	}
	pinned := chain{mode: ModePinned, scope: f.OrganizationID, hops: f.Route}
	if why := pf.problem(pinned); why != "" {
		pf.note(fmt.Sprintf("foothold SSH resource #%d: %s", f.ID, why))
		return route{}, false
	}
	reach, err := routeReach(pf.f, pf.g, f.Route)
	if err != nil {
		pf.err = cmp.Or(pf.err, err)
		return route{}, false
	}
	if !Covers(reach, f.NetworkID) {
		pf.note(fmt.Sprintf("the pinned route of foothold SSH resource #%d does not reach its network %s", f.ID, pf.g.nets[f.NetworkID].Key))
		return route{}, false
	}
	return route{hops: f.Route, planes: []int64{f.NetworkID}}, true
}

// prefix 计算到达 plane 的前缀路径（公网遵循默认网桥失败关闭，私网按 memo 复用并做防环与深度检查）。
func (pf *pathFinder) prefix(plane int64) (route, bool) {
	if plane == PublicNetworkID {
		for i := range pf.bridges {
			if b := pf.bridges[i]; b.IsDefault {
				if why := pf.problem(bridgeChain(b)); why != "" {
					pf.note(fmt.Sprintf("default bridge %q is unavailable: %s", b.Name, why))
					return route{}, false
				}
				if b.Hops[0].Kind != HopNode && !pf.g.hasOnlinePublic() {
					pf.note("the route needs an online public node to execute it")
					return route{}, false
				}
				return route{bridge: &pf.bridges[i], hops: b.Hops, planes: []int64{plane}}, true
			}
		}
		if !pf.g.hasOnlinePublic() {
			pf.note("the route needs an online public node to execute it")
			return route{}, false
		}
		return route{planes: []int64{plane}}, true
	}
	if r, ok := pf.memo[plane]; ok {
		if slices.ContainsFunc(r.planes, pf.entered) {
			pf.detoured++
			return route{}, false
		}
		return r, true
	}
	if pf.none[plane] {
		return route{}, false
	}
	if pf.entered(plane) {
		pf.detoured++
		return route{}, false
	}
	if len(pf.path) >= maxFootholdDepth {
		pf.note("the SSH foothold chain is too deep")
		pf.detoured++
		return route{}, false
	}
	detoured := pf.detoured
	var liftable *route
	for r := range pf.routesTo(plane) {
		if why := pf.problem(r.chain(pf.org)); why != "" {
			pf.note(why)
			continue
		}
		startsAtNode := len(r.hops) > 0 && r.hops[0].Kind == HopNode
		if !startsAtNode && !pf.g.hasOnlinePublic() {
			pf.note("the route needs an online public node to execute it")
			continue
		}
		if !pf.preferNode || startsAtNode {
			pf.memo[plane] = r
			return r, true
		}
		if liftable == nil {
			cp := r
			liftable = &cp
		}
	}
	if liftable != nil {
		pf.memo[plane] = *liftable
		return *liftable, true
	}
	if pf.detoured == detoured && pf.err == nil {
		pf.none[plane] = true
	}
	return route{}, false
}

func (pf *pathFinder) footholdHop(f ResourceInfo) (Hop, string) {
	if f.Status != "" && f.Status != "valid" {
		return Hop{}, fmt.Sprintf("foothold SSH resource #%d is %s", f.ID, f.Status)
	}
	var fallback string
	if f.HostID > 0 {
		if h, ok, err := pf.f.host(f.HostID); err == nil && ok {
			fallback = cmp.Or(h.IP, h.Domain)
		}
	}
	_, _, addr := dialer.ResourceAddress("ssh", f.Address, fallback)
	if addr == "" {
		return Hop{}, fmt.Sprintf("foothold SSH resource #%d has no address", f.ID)
	}
	return Hop{Kind: HopResource, ResourceID: f.ID, Address: addr, Label: f.Label}, ""
}

func sshRouteName(f ResourceInfo, hop Hop) string {
	host, _, _ := dialer.ResourceAddress("ssh", hop.Address, "")
	if host == "" {
		return fmt.Sprintf("via SSH resource #%d", f.ID)
	}
	return "via SSH " + host
}

// planFromChain 校验点链并构造执行计划：节点首跳指定该节点执行，其余入口留待 graph.lift 分配公网节点。
func planFromChain(f routeFacts, g *graph, base Plan, c chain) (Plan, string, error) {
	why, err := problem(f, g, c)
	if err != nil || why != "" {
		return Plan{}, why, err
	}

	plan := base
	plan.Mode = c.mode
	plan.BridgeID, plan.BridgeGeneration, plan.BridgeName = nil, 0, ""
	if c.bridge != nil {
		bid := c.bridge.ID
		plan.BridgeID = &bid
		plan.BridgeGeneration = c.bridge.Generation
		plan.BridgeName = c.bridge.Name
	}
	plan.EntryNodeID, plan.EntryNodeName = nil, ""
	plan.EntryNetworkID, plan.EntryNetwork = PublicNetworkID, "public"

	shown := make([]Hop, len(c.hops))
	via := make([]string, 0, len(c.hops))
	for i, h := range c.hops {
		p := h
		switch h.Kind {
		case HopNode:
			n := g.nodes[h.NodeID]
			id := n.ID
			plan.EntryNodeID = &id
			plan.EntryNodeName = n.Name
			plan.EntryNetworkID = max(n.NetworkID, PublicNetworkID)
			plan.EntryNetwork = g.nets[plan.EntryNetworkID].Key
			p.Label = n.Name
		case HopResource:
			addr, label, err := resourceHopTarget(f, h)
			if err != nil {
				return Plan{}, "", err
			}
			p.Address = addr
			p.Label = cmp.Or(p.Label, label)
		case HopProxy:
			p.ProxyURL = dialer.RedactProxyURL(h.ProxyURL)
			p.Label = p.ProxyURL
		}
		shown[i] = p
		via = append(via, cmp.Or(p.Label, p.Address))
	}

	plan.Reachable = true
	plan.Route = shown
	plan.Raw = slices.Clone(c.hops)
	plan.Summary = fmt.Sprintf("%s (%s)", c.title(), strings.Join(via, " -> "))
	return plan, "", nil
}

func resourceHopTarget(f routeFacts, h Hop) (string, string, error) {
	c, ok, err := f.resource(h.ResourceID)
	if err != nil || !ok {
		return "", "", err
	}
	raw := cmp.Or(h.Address, c.Address)
	var fallback string
	if raw == "" && c.HostID > 0 {
		hn, ok, err := f.host(c.HostID)
		if err != nil {
			return "", "", err
		}
		if ok {
			fallback = cmp.Or(hn.IP, hn.Domain)
		}
	}
	_, _, addr := dialer.ResourceAddress("ssh", raw, fallback)
	return addr, c.Label, nil
}
