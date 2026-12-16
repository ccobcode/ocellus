package probe

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

// svcTopo 是 Service 测试的只读拓扑: fakeTopo 加排除规则与读不出口令的资源.
type svcTopo struct {
	*fakeTopo
	mu       sync.Mutex
	excluded map[string]bool
	noSecret map[int64]bool
}

func (t *svcTopo) MatchExclusion(_ context.Context, _ int64, _, target string) (*rule.Exclusion, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.excluded[target] {
		return &rule.Exclusion{Kind: "cidr", Pattern: target}, nil
	}
	return nil, nil
}

func (t *svcTopo) GetResourceSecret(ctx context.Context, id int64) (ResourceSecret, error) {
	t.mu.Lock()
	broken := t.noSecret[id]
	t.mu.Unlock()
	if broken {
		return ResourceSecret{}, errors.New("secret unavailable")
	}
	return t.fakeTopo.GetResourceSecret(ctx, id)
}

type fakeResources struct {
	mu        sync.Mutex
	fp        map[int64]string
	outcomes  []ProbeOutcome
	created   []Attribution
	extracted []ExtractedInput
	// outcomeErr 与 createErr 是下一次结论与次生资源写入的错误 (用过即清).
	outcomeErr, createErr error
}

func (f *fakeResources) LockLiveTx(ctx context.Context, tx *journal.Tx, id int64) (ResourceMeta, error) {
	var org int64
	var kind string
	err := tx.QueryRowContext(ctx, `SELECT organization_id, kind FROM resources WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, id).Scan(&org, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return ResourceMeta{}, notFoundf("resource %d not found", id)
	}
	return ResourceMeta{ID: id, OrganizationID: org, Kind: kind}, err
}

func (f *fakeResources) AnchoredTx(context.Context, *journal.Tx, int64, []int64) ([]int64, error) {
	return nil, nil
}

func (f *fakeResources) Fingerprint(_ context.Context, id int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.fp[id]; ok {
		return v, nil
	}
	return "fp-1", nil
}

func (f *fakeResources) RecordProbeOutcome(_ context.Context, _ Attribution, id int64, o ProbeOutcome) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.outcomeErr; err != nil {
		f.outcomeErr = nil
		return false, err
	}
	f.outcomes = append(f.outcomes, o)
	cur := "fp-1"
	if v, ok := f.fp[id]; ok {
		cur = v
	}
	return cur == o.ExpectFingerprint, nil
}

func (f *fakeResources) Upsert(_ context.Context, by Attribution, _ int64, in ExtractedInput) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.createErr; err != nil {
		f.createErr = nil
		return 0, false, err
	}
	f.created = append(f.created, by)
	f.extracted = append(f.extracted, in)
	return 1, true, nil
}

type fakeAssets struct {
	mu        sync.Mutex
	skipLAN   string
	planes    map[string]int64 // 私网键 -> 编号 (没有时回答 1)
	hostNets  []int64
	admitted  []AdmitInput
	refuse    map[string]string // 观测地址 -> 闸门略过的原因
	observed  []observeCall
	skipMerge string
	merges    [][3]int64 // 组织, 源, 目的
	// onAdmit 在每次入组织时调用 (测试在回填中途取消探针).
	onAdmit func()
}

type observeCall struct {
	org, network, source int64
	addr                 string
}

func (f *fakeAssets) Admit(_ context.Context, _ Attribution, _ int64, in AdmitInput) (Admission, error) {
	f.mu.Lock()
	f.admitted = append(f.admitted, in)
	hook := f.onAdmit
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return Admission{Host: &HostNode{ID: 0, NetworkID: in.NetworkID, Key: in.Target, IP: in.Target}}, nil
}

func (f *fakeAssets) EnsureLocalPlane(_ context.Context, _ Attribution, _, hostID int64) (NetworkNode, error) {
	return NetworkNode{ID: 70, Key: fmt.Sprintf("local:host:%d", hostID)}, nil
}

func (f *fakeAssets) EnsurePrivatePlane(_ context.Context, _ Attribution, _ int64, key, _, _ string) (NetworkNode, string, error) {
	if f.skipLAN != "" {
		return NetworkNode{}, f.skipLAN, nil
	}
	if id := f.planes[key]; id > 0 {
		return NetworkNode{ID: id, Key: key}, "", nil
	}
	return NetworkNode{ID: 71, Key: key}, "", nil
}

func (f *fakeAssets) UpsertHostNetwork(_ context.Context, _ Attribution, _, _, networkID int64, _ string) error {
	f.mu.Lock()
	f.hostNets = append(f.hostNets, networkID)
	f.mu.Unlock()
	return nil
}

func (f *fakeAssets) RecordObservation(_ context.Context, _ Attribution, org, networkID, sourceHostID int64, ep nodeapi.DiscoveredEndpoint) (Observed, string, error) {
	addr := cmp.Or(ep.IP, ep.Hostname)
	f.mu.Lock()
	f.observed = append(f.observed, observeCall{org: org, network: networkID, source: sourceHostID, addr: addr})
	f.mu.Unlock()
	if why := f.refuse[addr]; why != "" {
		return Observed{}, why, nil
	}
	return Observed{Label: fmt.Sprintf("%s:%d", addr, ep.Port), Created: true, Changed: true}, "", nil
}

func (f *fakeAssets) MergeNetworks(_ context.Context, _ Attribution, org, src, dst int64) (string, error) {
	f.mu.Lock()
	f.merges = append(f.merges, [3]int64{org, src, dst})
	f.mu.Unlock()
	return f.skipMerge, nil
}

type fakeSurveys struct{}

func (fakeSurveys) Register(_ context.Context, _ Attribution, _, networkID int64, h nodeapi.DiscoveredHost, _ int64) (Admission, error) {
	return Admission{Host: &HostNode{NetworkID: networkID, Key: h.Target}}, nil
}

type orgsExist struct{}

func (orgsExist) Exists(context.Context, int64) (bool, error) { return true, nil }

type probeHarness struct {
	db        *sql.DB
	w         *journal.Writer
	topo      *svcTopo
	resources *fakeResources
	assets    *fakeAssets
	routes    *fakeRoutes
	svc       *Service
	org       int64
	execID    int64
}

func newProbeHarness(t *testing.T) *probeHarness {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	ctx := context.Background()
	db, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	h := &probeHarness{db: db, w: journal.NewWriter(db, nil, nil), resources: &fakeResources{fp: map[int64]string{}}, assets: &fakeAssets{}}
	key := fmt.Sprintf("probe-svc-%d", time.Now().UnixNano())
	if err := db.QueryRowContext(ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, key).Scan(&h.org); err != nil {
		t.Fatal(err)
	}
	h.topo = &svcTopo{fakeTopo: &fakeTopo{resources: map[int64]ResourceMeta{}, hosts: map[int64]HostNode{},
		nets: []NetworkNode{{ID: 1, Key: "public", Kind: "public", Name: "Public"}}}, excluded: map[string]bool{}, noSecret: map[int64]bool{}}
	h.routes = &fakeRoutes{topo: h.topo.fakeTopo, scripted: map[int64]RoutePlan{}}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = db.ExecContext(c, `DELETE FROM probes WHERE organization_id = $1`, h.org)
		_, _ = db.ExecContext(c, `DELETE FROM resources WHERE organization_id = $1`, h.org)
		_, _ = db.ExecContext(c, `DELETE FROM bridges WHERE organization_id = $1`, h.org)
		_, _ = db.ExecContext(c, `DELETE FROM nodes WHERE name LIKE $1`, key+"%")
		_, _ = db.ExecContext(c, `DELETE FROM organizations WHERE id = $1`, h.org)
		_ = db.Close()
	})
	h.svc = NewService(db, h.topo, h.w, Ports{Resources: h.resources, Assets: h.assets, Surveys: fakeSurveys{}, Routes: h.routes, Organizations: orgsExist{}})
	return h
}

// resource 建一条库里的资源并登记到拓扑.
func (h *probeHarness) resource(t *testing.T, meta ResourceMeta) ResourceMeta {
	t.Helper()
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	if err := h.db.QueryRowContext(context.Background(), `INSERT INTO resources (organization_id, kind, address, password, secret_sha256) VALUES ($1, $2, $3, 'pw', $4) RETURNING id`,
		h.org, meta.Kind, meta.Address, hex.EncodeToString(buf)).Scan(&meta.ID); err != nil {
		t.Fatal(err)
	}
	meta.OrganizationID = h.org
	if meta.Status == "" {
		meta.Status = "valid"
	}
	h.topo.resources[meta.ID] = meta
	return meta
}

// node 建一个库里的在线公网节点并登记到拓扑.
func (h *probeHarness) node(t *testing.T) OnlineNode {
	t.Helper()
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	var id int64
	name := fmt.Sprintf("probe-svc-%d-%s", time.Now().UnixNano(), hex.EncodeToString(buf[:4]))
	if err := h.db.QueryRowContext(context.Background(), `INSERT INTO nodes (name, token_hash) VALUES ($1, $2) RETURNING id`, name, hex.EncodeToString(buf)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	n := OnlineNode{ID: id, Name: name, NetworkID: 1, Online: true, Active: true}
	h.topo.nodes = append(h.topo.nodes, n)
	return n
}

// nodeBridge 建一条库里的组织网桥 (首跳节点 n) 并交给选路的替身.
func (h *probeHarness) nodeBridge(t *testing.T, n OnlineNode, isDefault bool) testBridge {
	t.Helper()
	var id int64
	if err := h.db.QueryRowContext(context.Background(), `INSERT INTO bridges (organization_id, name, hops) VALUES ($1, $2, '[]') RETURNING id`,
		h.org, fmt.Sprintf("br-%d", time.Now().UnixNano())).Scan(&id); err != nil {
		t.Fatal(err)
	}
	bc := testBridge{ID: id, OrganizationID: h.org, Name: fmt.Sprintf("node-%d", n.ID), Status: "active", IsDefault: isDefault, Generation: 1,
		Hops: []testHop{{Kind: "node", NodeID: n.ID}}}
	h.routes.bridges = append(h.routes.bridges, bc)
	return bc
}

func (h *probeHarness) setBridge(id int64, fn func(*testBridge)) { h.routes.setBridge(id, fn) }

func (h *probeHarness) probe(t *testing.T, id int64) Probe {
	t.Helper()
	p, err := h.svc.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (h *probeHarness) ops(t *testing.T, id int64) []journal.Op {
	t.Helper()
	got, err := h.w.Entries(context.Background(), journal.Query{Kind: journal.KindProbe, EntityID: journal.ID(id)})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]journal.Op, len(got))
	for i, c := range got {
		out[i] = c.Entry.Op
	}
	return out
}

func (h *probeHarness) last(t *testing.T, id int64) journal.Entry {
	t.Helper()
	got, err := h.w.Entries(context.Background(), journal.Query{Kind: journal.KindProbe, EntityID: journal.ID(id)})
	if err != nil || len(got) == 0 {
		t.Fatalf("probe %d entries: %v (%v)", id, got, err)
	}
	return got[len(got)-1].Entry
}

var session = journal.Session(42, 7, "task:9:1")

// insertRunning 直接写一条节点执行中的探针 (不经领取, 免得领到并行测试排队的探针).
func (h *probeHarness) insertRunning(t *testing.T, resource ResourceMeta, attempts int, bridgeID *int64, gen int64) Probe {
	t.Helper()
	public := int64(1)
	return h.insertRunningTo(t, resource, attempts, bridgeID, gen, &public)
}

// exec 是执行中探针的执行节点 (懒建一个); 只有节点执行探针.
func (h *probeHarness) exec(t *testing.T) int64 {
	if h.execID == 0 {
		h.execID = h.node(t).ID
	}
	return h.execID
}

// insertRunningTo 是节点执行中的探针, 计划的目标平面是 target (nil 为没定位到).
func (h *probeHarness) insertRunningTo(t *testing.T, resource ResourceMeta, attempts int, bridgeID *int64, gen int64, target *int64) Probe {
	t.Helper()
	exec := h.exec(t)
	var id int64
	var g any
	if bridgeID != nil {
		g = gen
	}
	if err := h.db.QueryRowContext(context.Background(), `
		INSERT INTO probes (organization_id, resource_id, resource_kind, created_by_kind, created_by_id, status, attempts,
			lease_expires_at, started_at, claimed_at, bridge_id, bridge_generation, target_network_id, assigned_node_id, node_id, resource_fingerprint)
		VALUES ($1, $2, $3, 'session', '42', 'running', $4, now() + interval '60 seconds', now(), now(), $5, $6, $7, $8, $8, 'fp-1') RETURNING id`,
		h.org, resource.ID, resource.Kind, attempts, bridgeID, g, target, exec).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return h.probe(t, id)
}

func TestServiceTriggerIsAtomicWithItsMaterialization(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	base := h.org * 10
	bastion, sshOuter, sshInner, mysql, oss := base+1, base+2, base+3, base+4, base+5
	h.topo.hosts[bastion] = HostNode{ID: bastion, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"}
	h.topo.resources[sshOuter] = ResourceMeta{ID: sshOuter, OrganizationID: h.org, HostID: &bastion, Kind: "ssh", Address: "203.0.113.7:22", Status: "valid"}
	h.topo.resources[sshInner] = ResourceMeta{ID: sshInner, OrganizationID: h.org, HostID: &bastion, SourceResourceID: &sshOuter, Kind: "ssh", Address: "203.0.113.7:2222", Status: "valid"}
	h.topo.resources[mysql] = ResourceMeta{ID: mysql, OrganizationID: h.org, HostID: &bastion, SourceResourceID: &sshInner, Kind: "mysql", Address: "127.0.0.1:3306", Status: "valid"}
	h.topo.resources[oss] = ResourceMeta{ID: oss, OrganizationID: h.org, SourceResourceID: &mysql, Kind: "alibaba-cloud", Status: "valid"}
	h.routes.bridges = append(h.routes.bridges, testBridge{ID: base + 9, Name: "node-jump", Status: "active", IsDefault: true, Generation: 1,
		Hops: []testHop{{Kind: "node", NodeID: n.ID}}})
	busy := h.resource(t, ResourceMeta{Kind: "postgresql", Address: "10.20.0.9:5432", SourceResourceID: &oss})
	target := h.resource(t, ResourceMeta{Kind: "postgresql", Address: "127.0.0.1:5432", HostID: &bastion, SourceResourceID: &sshInner})
	if _, err := h.db.ExecContext(ctx, `INSERT INTO probes (organization_id, resource_id, resource_kind, assigned_node_id) VALUES ($1, $2, 'postgresql', $3)`,
		h.org, busy.ID, n.ID); err != nil {
		t.Fatal(err)
	}

	if _, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: busy.ID}); !errors.As(err, new(ConflictError)) {
		t.Fatalf("a resource with a probe in flight must be 409, got %v", err)
	}
	var routeCount int
	if err := h.db.QueryRowContext(ctx, `SELECT count(*) FROM resource_routes WHERE resource_id = $1`, busy.ID).Scan(&routeCount); err != nil || routeCount != 0 {
		t.Fatalf("a refused trigger must leave no binding, got %d (%v)", routeCount, err)
	}

	// 网桥领域现算的路线: 经站在主机局部平面上的 SSH 登录进去.
	computed := json.RawMessage(fmt.Sprintf(`[{"kind":"node","node_id":%d},{"kind":"resource","resource_id":%d}]`, n.ID, sshInner))
	h.routes.scripted[target.ID] = RoutePlan{Reachable: true, Mode: "computed", TargetHostID: bastion, TargetNetworkID: 70,
		TargetNetwork: fmt.Sprintf("local:host:%d", bastion), EntryNodeID: &n.ID, Route: computed, Raw: computed}
	p, plan, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: target.ID})
	if err != nil {
		t.Fatal(err)
	}
	if points := routePoints(t, p.Route); plan.BridgeID != nil || p.BridgeID != nil || p.BridgeGeneration != nil || len(points) == 0 ||
		points[len(points)-1].ResourceID != sshInner {
		t.Fatalf("the probe stores the route computed through the foothold and no bridge, got %+v", p)
	}
	if p.CreatedByKind != "session" || p.CreatedByID != "42" || p.CreatedByTeamID != 7 || p.CreatedByLabel != "task:9:1" {
		t.Fatalf("the probe must keep its originator, got %+v", p)
	}
	if p.AssignedNodeID == nil || *p.AssignedNodeID != n.ID {
		t.Fatalf("a node-anchored foothold locks the probe to its node, got %+v", p.AssignedNodeID)
	}
	if err := h.db.QueryRowContext(ctx, `SELECT count(*) FROM resource_routes WHERE resource_id = $1`, target.ID).Scan(&routeCount); err != nil || routeCount != 0 {
		t.Fatalf("a computed route is never pinned onto the resource, got %d (%v)", routeCount, err)
	}
	e := h.last(t, p.ID)
	if e.Op != journal.OpCreated || e.Actor != session || e.OrganizationID != h.org || e.Detail["resource_id"] != float64(target.ID) {
		t.Fatalf("created entry = %+v", e)
	}

	h.topo.excluded["127.0.0.1:5432"] = true
	other := h.resource(t, ResourceMeta{Kind: "postgresql", Address: "127.0.0.1:5432", HostID: &bastion, SourceResourceID: &sshInner})
	if _, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: other.ID}); !errors.As(err, new(organization.ExcludedError)) {
		t.Fatalf("an excluded target must be refused, got %v", err)
	}
}

func TestServiceClaimRevalidatesTheRoute(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	br := h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	if p.AssignedNodeID == nil || *p.AssignedNodeID != n.ID || p.BridgeGeneration == nil || *p.BridgeGeneration != 1 {
		t.Fatalf("the public probe must go through the default node bridge, got %+v", p)
	}

	// 网桥代次变了 (改了跳板): 领取时重算, 新入口仍是这个节点, 换上新路线照常下发, 不计这次之外的尝试.
	h.setBridge(br.ID, func(b *testBridge) { b.Generation = 2 })
	tasks, err := h.svc.Claim(ctx, n.ID, 5)
	if err != nil || len(tasks) != 1 || tasks[0].ID != p.ID {
		t.Fatalf("claim = %+v (%v)", tasks, err)
	}
	got := h.probe(t, p.ID)
	if got.Status != StatusRunning || got.BridgeGeneration == nil || *got.BridgeGeneration != 2 || got.Attempts != 1 || got.ClaimedAt == nil {
		t.Fatalf("the rerouted probe must run with the new generation, got %+v", got)
	}
	if ops := h.ops(t, p.ID); len(ops) != 3 || ops[1] != journal.OpClaimed || ops[2] != journal.OpRerouted {
		t.Fatalf("claim must record claimed then rerouted, got %v", ops)
	}

	// 装配失败 (读不出密钥): 计这次尝试, 退回队列.
	broken := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	h.topo.noSecret[broken.ID] = true
	nodeProbe, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: broken.ID})
	if err != nil {
		t.Fatal(err)
	}
	if tasks, err := h.svc.Claim(ctx, n.ID, 5); err != nil || len(tasks) != 0 {
		t.Fatalf("an unassembled probe must not be handed out, got %+v (%v)", tasks, err)
	}
	afterNode := h.probe(t, nodeProbe.ID)
	if afterNode.Status != StatusQueued || afterNode.Attempts != 1 {
		t.Fatalf("an unassembled probe counts the attempt and requeues, got %+v", afterNode)
	}
	if e := h.last(t, nodeProbe.ID); e.Op != journal.OpRequeued || e.Detail["refund"] != false {
		t.Fatalf("the node's assembly failure entry = %+v", e)
	}

	// 目标在入队之后被排除: 领取时失败.
	excl := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://blocked.example.com"})
	ep, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: excl.ID})
	if err != nil {
		t.Fatal(err)
	}
	h.topo.excluded["https://blocked.example.com"] = true
	if tasks, _ := h.svc.Claim(ctx, n.ID, 5); len(tasks) != 0 {
		t.Fatalf("an excluded target must not be handed out, got %+v", tasks)
	}
	if got := h.probe(t, ep.ID); got.Status != StatusFailed || !strings.Contains(got.Error, "excluded") {
		t.Fatalf("an excluded target fails at claim, got %+v", got)
	}
}

func TestServiceClaimReplansADirectPlanOnceADefaultIsSet(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	local := h.insertRunning(t, resource, 1, nil, 0)
	var proxyID int64
	if err := h.db.QueryRowContext(ctx, `INSERT INTO bridges (organization_id, name, hops) VALUES ($1, $2, '[]') RETURNING id`,
		h.org, fmt.Sprintf("px-%d", time.Now().UnixNano())).Scan(&proxyID); err != nil {
		t.Fatal(err)
	}
	h.routes.bridges = append(h.routes.bridges, testBridge{ID: proxyID, OrganizationID: h.org, Name: "egress", Status: "active", IsDefault: true,
		Generation: 3, Hops: []testHop{{Kind: "proxy", ProxyURL: "http://198.51.100.9:8080"}}})
	task, ok := h.svc.prepare(ctx, local, h.exec(t))
	if !ok || len(task.Hops) != 1 || task.Hops[0].Kind != "proxy" {
		t.Fatalf("a direct plan must be rerouted through the new default bridge, got %+v (%v)", task, ok)
	}
	got := h.probe(t, local.ID)
	if got.BridgeID == nil || *got.BridgeID != proxyID || got.Status != StatusRunning {
		t.Fatalf("the rerouted plan must be stored and keep running, got %+v", got)
	}
	if e := h.last(t, local.ID); e.Op != journal.OpRerouted {
		t.Fatalf("rerouted entry = %+v", e)
	}
}

func TestServiceCompleteWritesAsTheProbeAndFinishesAsTheOriginator(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.50:22"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	if tasks, err := h.svc.Claim(ctx, n.ID, 5); err != nil || len(tasks) != 1 {
		t.Fatalf("claim = %+v (%v)", tasks, err)
	}
	h.assets.skipLAN = "network lan:host:0 belongs to another organization"
	res := nodeapi.ProbeResult{Valid: true, Summary: "root shell",
		Networks:  []nodeapi.DiscoveredNetwork{{Key: "lan", CIDR: "10.0.0.0/24", LocalIP: "10.0.0.5"}},
		Resources: []rule.ExtractedResource{{Kind: "mysql", Address: "203.0.113.60:3306", Username: "app", Password: "x"}}}
	if err := h.svc.Complete(ctx, n.ID, p.ID, res); err != nil {
		t.Fatal(err)
	}
	got := h.probe(t, p.ID)
	var result map[string]any
	_ = json.Unmarshal(got.Result, &result)
	if got.Status != StatusSucceeded || result["skipped_networks"] == nil {
		t.Fatalf("a foreign plane must be skipped while backfill proceeds, got %s %s", got.Status, got.Result)
	}
	wantActor := BackfillActor(p.ID)
	if len(h.resources.created) != 1 || h.resources.created[0].Actor != wantActor || h.resources.created[0].Executor != journal.ID(n.ID) {
		t.Fatalf("the extracted resource must be written as system:probe:<id>, got %+v", h.resources.created)
	}
	if len(h.resources.outcomes) != 1 || h.resources.outcomes[0].ExpectFingerprint != "fp-1" {
		t.Fatalf("the outcome must carry the claim-time fingerprint, got %+v", h.resources.outcomes)
	}
	if len(h.assets.hostNets) != 0 {
		t.Fatalf("a skipped plane must not receive the host, got %v", h.assets.hostNets)
	}
	e := h.last(t, p.ID)
	if e.Op != journal.OpFinished || e.Actor != session || e.Detail["status"] != StatusSucceeded || e.Detail["executor"] != journal.ID(n.ID) {
		t.Fatalf("finished entry = %+v", e)
	}
	if err := h.svc.Complete(ctx, n.ID, p.ID, res); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("a second completion must lose the lease, got %v", err)
	}
}

// TestServiceCompleteObservationsAndMergesGoThroughTheAssetsRule: 观测带着被探测主机作来源交给资产 (以 derived 入组织), 闸门略过的
// 观测记进 skipped 且不计数; 孤立 lan 并进 VPC 由资产按探针的组织判定, 被拒时记进 skipped_networks, 不算回填失败.
func TestServiceCompleteObservationsAndMergesGoThroughTheAssetsRule(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	hostH := h.org*10 + 2
	h.topo.hosts[hostH] = HostNode{ID: hostH, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.8", IP: "203.0.113.8"}
	resource := h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.8:22", HostID: &hostH})
	h.topo.nets = append(h.topo.nets, NetworkNode{ID: 77, Key: "lan:host:0", Kind: "private", OrganizationID: &hostH})
	h.assets.planes = map[string]int64{"vpc:prod": 78}
	h.assets.refuse = map[string]string{"203.0.113.9": "excluded"}
	h.assets.skipMerge = "network.foreign"
	p := h.insertRunning(t, resource, 1, nil, 0)
	res := nodeapi.ProbeResult{Valid: true,
		Hosts:        []nodeapi.DiscoveredHost{{Target: "203.0.113.20", Method: "cloud", BridgeVPC: "vpc:prod", BridgeIP: "172.31.0.5"}},
		Observations: []nodeapi.DiscoveredEndpoint{{IP: "203.0.113.9", Port: 3306}, {Port: 22}},
	}
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, res); err != nil {
		t.Fatal(err)
	}
	if len(h.assets.observed) != 2 {
		t.Fatalf("observations handed to assets = %+v, want both", h.assets.observed)
	}
	for _, o := range h.assets.observed {
		if o.org != h.org || o.source != hostH {
			t.Fatalf("observation %+v, want organization %d and source host %d", o, h.org, hostH)
		}
	}
	if h.assets.observed[1].addr != "203.0.113.8" {
		t.Fatalf("an observation without an address = %+v, want the anchor's", h.assets.observed[1])
	}
	if len(h.assets.merges) != 1 || h.assets.merges[0] != [3]int64{h.org, 77, 78} {
		t.Fatalf("merges = %v, want the lan into the VPC under organization %d", h.assets.merges, h.org)
	}
	got := h.probe(t, p.ID)
	var result struct {
		Assets          int                 `json:"assets_upserted"`
		Errors          int                 `json:"backfill_errors"`
		Skipped         []map[string]string `json:"skipped"`
		SkippedNetworks []map[string]string `json:"skipped_networks"`
	}
	_ = json.Unmarshal(got.Result, &result)
	if result.Assets != 1 || result.Errors != 0 ||
		!slices.ContainsFunc(result.Skipped, func(m map[string]string) bool { return m["target"] == "203.0.113.9" && m["reason"] == "excluded" }) ||
		!slices.ContainsFunc(result.SkippedNetworks, func(m map[string]string) bool { return m["key"] == "lan:host:0" && m["reason"] == "network.foreign" }) {
		t.Fatalf("result = %s, want one asset, the excluded endpoint skipped and the refused merge under skipped_networks", got.Result)
	}
}

func TestServiceCompleteAnchorsHostScopedExtractsReadInsideTheTarget(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	hostH := h.org*10 + 1
	h.topo.hosts[hostH] = HostNode{ID: hostH, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.7", IP: "203.0.113.7"}
	ssh := h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.7:22", HostID: &hostH})
	unanchoredSSH := h.resource(t, ResourceMeta{Kind: "ssh", Address: "127.0.0.1:2222", SourceResourceID: &ssh.ID})
	cloud := h.resource(t, ResourceMeta{Kind: "alibaba-cloud", SourceResourceID: &ssh.ID})
	// 一个非 ssh 的被探测资源, 同样绑在 hostH 上: 它读到的本机地址一样锚到 hostH (锚定看在哪读到, 与父资源种类无关).
	dbParent := h.resource(t, ResourceMeta{Kind: "mysql", Address: "203.0.113.7:3306", HostID: &hostH})

	// 产出方报告在探测目标的环境里读到 (source_path 非空, 如读目标上的文件); 据此锚定, 不看父资源种类.
	res := nodeapi.ProbeResult{Valid: true, Resources: []rule.ExtractedResource{
		{Kind: "mysql", Address: "127.0.0.1:3306", Username: "root", Password: "x", SourcePath: "/app/.env", SourceMethod: rule.SourceMethodConfigFile},
		{Kind: "postgresql", Address: "10.20.0.9:5432", Username: "app", Password: "y", SourcePath: "/app/.env", SourceMethod: rule.SourceMethodConfigFile},
	}}
	complete := func(resource ResourceMeta) (loopback, private ExtractedInput) {
		t.Helper()
		h.resources.mu.Lock()
		h.resources.extracted = nil
		h.resources.mu.Unlock()
		p := h.insertRunning(t, resource, 1, nil, 0)
		if err := h.svc.Complete(ctx, h.exec(t), p.ID, res); err != nil {
			t.Fatal(err)
		}
		if len(h.resources.extracted) != 2 {
			t.Fatalf("both extracted resources must be written, got %+v", h.resources.extracted)
		}
		return h.resources.extracted[0], h.resources.extracted[1]
	}

	loop, priv := complete(ssh)
	if loop.HostID == nil || *loop.HostID != hostH || loop.NetworkID == nil || *loop.NetworkID <= publicNetID {
		t.Fatalf("a loopback read inside H by its ssh login anchors to H and sets its local plane, got %+v", loop)
	}
	if priv.SourceResourceID != ssh.ID || priv.NetworkID == nil || *priv.NetworkID <= publicNetID {
		t.Fatalf("a private address read by the login keeps its source and explicit private plane, got %+v", priv)
	}

	loop, _ = complete(dbParent)
	if loop.HostID == nil || *loop.HostID != hostH {
		t.Fatalf("a loopback read inside H anchors to H whatever the probed resource's kind, got %+v", loop)
	}

	loop, priv = complete(unanchoredSSH)
	if loop.HostID != nil || loop.NetworkID != nil {
		t.Fatalf("a loopback read by a login with no host stays unanchored with no plane, got %+v", loop)
	}
	if priv.SourceResourceID != unanchoredSSH.ID || priv.NetworkID != nil {
		t.Fatalf("a private address with no anchor plane keeps its source and leaves network nil, got %+v", priv)
	}

	loop, priv = complete(cloud)
	if loop.HostID != nil || loop.NetworkID != nil {
		t.Fatalf("a loopback read by a probe with no anchor host gets no host or plane, got %+v", loop)
	}
	if priv.SourceResourceID != cloud.ID || priv.NetworkID != nil {
		t.Fatalf("a private address from a cloud probe keeps the probed resource as source and leaves network nil, got %+v", priv)
	}

	// 没在任何环境里读到的本机地址 (source_path 为空, 如将来读桶对象内容) 即便有锚定主机也不锚定.
	external := nodeapi.ProbeResult{Valid: true, Resources: []rule.ExtractedResource{
		{Kind: "mysql", Address: "127.0.0.1:3306", Username: "root", Password: "x"},
	}}
	h.resources.mu.Lock()
	h.resources.extracted = nil
	h.resources.mu.Unlock()
	p := h.insertRunning(t, ssh, 1, nil, 0)
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, external); err != nil {
		t.Fatal(err)
	}
	if len(h.resources.extracted) != 1 || h.resources.extracted[0].HostID != nil || h.resources.extracted[0].NetworkID != nil {
		t.Fatalf("a loopback not read inside any environment stays unanchored with no network even with an anchor host, got %+v", h.resources.extracted)
	}

	// 没在目标环境里读到的私网地址同样不猜平面也不准入主机; 公网地址本身就在公网.
	outside := nodeapi.ProbeResult{Valid: true, Resources: []rule.ExtractedResource{
		{Kind: "postgresql", Address: "10.20.0.9:5432", Username: "app", Password: "y"},
		{Kind: "mysql", Address: "198.51.100.30:3306", Username: "root", Password: "z"},
	}}
	h.resources.mu.Lock()
	h.resources.extracted = nil
	h.resources.mu.Unlock()
	h.assets.admitted = nil
	p = h.insertRunning(t, ssh, 1, nil, 0)
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, outside); err != nil {
		t.Fatal(err)
	}
	if len(h.resources.extracted) != 2 {
		t.Fatalf("both resources are recorded, got %+v", h.resources.extracted)
	}
	if priv := h.resources.extracted[0]; priv.HostID != nil || priv.NetworkID != nil {
		t.Fatalf("a private address read outside the target gets no host or plane, got %+v", priv)
	}
	if pub := h.resources.extracted[1]; pub.NetworkID == nil || *pub.NetworkID != 1 || pub.HostID == nil {
		t.Fatalf("a public address read outside the target is on the public plane with its host, got %+v", pub)
	}
	for _, a := range h.assets.admitted {
		if a.Target == "10.20.0.9" {
			t.Fatalf("a private address read outside the target admits no host, got %+v", h.assets.admitted)
		}
	}
}

func TestServiceCompleteSkipsBackfillWhenOutcomeStale(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	hostH := h.org*10 + 2
	h.topo.hosts[hostH] = HostNode{ID: hostH, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.8", IP: "203.0.113.8"}
	ssh := h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.8:22", HostID: &hostH})
	p := h.insertRunning(t, ssh, 1, nil, 0)
	// 领取后待测资源已变: 指纹不匹配, RecordProbeOutcome 返回 applied=false.
	h.resources.mu.Lock()
	h.resources.fp[ssh.ID] = "changed-fingerprint"
	h.resources.mu.Unlock()
	res := nodeapi.ProbeResult{
		Valid:    true,
		Networks: []nodeapi.DiscoveredNetwork{{Key: "lan", CIDR: "10.30.0.0/24"}},
		Resources: []rule.ExtractedResource{
			{Kind: "mysql", Address: "127.0.0.1:3306", Username: "root", Password: "x", SourcePath: "/app/.env"},
		},
	}
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, res); err != nil {
		t.Fatal(err)
	}
	got := h.probe(t, p.ID)
	var result map[string]any
	_ = json.Unmarshal(got.Result, &result)
	if got.Status != StatusSucceeded || result["outcome_stale"] != true {
		t.Fatalf("a changed resource must record outcome_stale=true, got %s %s", got.Status, got.Result)
	}
	if len(h.resources.extracted) != 0 || len(h.assets.hostNets) != 0 {
		t.Fatalf("stale probe must not write planes or extracted secondary resources, got extracted=%+v hostNets=%+v", h.resources.extracted, h.assets.hostNets)
	}
}

// TestServiceCompleteStaleOutcomeAdmitsNoAnchorHost: 没有锚定主机的待测资源在领取之后被改了地址, 作废的结论不为旧地址准入主机.
func TestServiceCompleteStaleOutcomeAdmitsNoAnchorHost(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	pg := h.resource(t, ResourceMeta{Kind: "postgresql", Address: "203.0.113.9:5432"})
	p := h.insertRunning(t, pg, 1, nil, 0)
	h.resources.mu.Lock()
	h.resources.fp[pg.ID] = "changed-fingerprint"
	h.resources.mu.Unlock()
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, nodeapi.ProbeResult{Valid: true}); err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	_ = json.Unmarshal(h.probe(t, p.ID).Result, &result)
	if result["outcome_stale"] != true || len(h.assets.admitted) != 0 {
		t.Fatalf("a stale outcome must admit nothing, got result=%v admitted=%+v", result, h.assets.admitted)
	}
	h.resources.mu.Lock()
	delete(h.resources.fp, pg.ID)
	h.resources.mu.Unlock()
	p = h.insertRunning(t, pg, 1, nil, 0)
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, nodeapi.ProbeResult{Valid: true}); err != nil {
		t.Fatal(err)
	}
	if len(h.assets.admitted) != 1 || h.assets.admitted[0].Target != "203.0.113.9" {
		t.Fatalf("a current outcome anchors the resource on its host, got %+v", h.assets.admitted)
	}
}

func TestServiceCompleteObjectStorageEndpoints(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	admitted := func(resource ResourceMeta) []string {
		t.Helper()
		h.assets.mu.Lock()
		h.assets.admitted = nil
		h.assets.mu.Unlock()
		p := h.insertRunning(t, resource, 1, nil, 0)
		if err := h.svc.Complete(ctx, h.exec(t), p.ID, nodeapi.ProbeResult{Valid: true}); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, in := range h.assets.admitted {
			out = append(out, in.Target)
		}
		return out
	}
	if got := admitted(h.resource(t, ResourceMeta{Kind: "s3"})); len(got) != 0 {
		t.Fatalf("an s3 key without an endpoint anchors no host, got %v", got)
	}
	// 服务商的共享接入点还没有可复用的识别: 现状与自建的一样登记为组织的主机.
	if got := admitted(h.resource(t, ResourceMeta{Kind: "s3", Address: "https://oss-cn-hangzhou.aliyuncs.com"})); len(got) != 1 || got[0] != "oss-cn-hangzhou.aliyuncs.com" {
		t.Fatalf("today a provider endpoint is admitted like a self-hosted one, got %v", got)
	}
	if got := admitted(h.resource(t, ResourceMeta{Kind: "s3", Address: "https://minio.example.com:9000"})); len(got) != 1 || got[0] != "minio.example.com" {
		t.Fatalf("a self-hosted endpoint keeps host semantics, got %v", got)
	}
}

func TestServiceFailAndReleaseBothRecordRequeues(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Claim(ctx, n.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Fail(ctx, n.ID, p.ID, "timeout"); err != nil {
		t.Fatal(err)
	}
	if got, e := h.probe(t, p.ID), h.last(t, p.ID); got.Status != StatusQueued || got.Attempts != 1 || e.Op != journal.OpRequeued || e.Detail["refund"] != false {
		t.Fatalf("fail = %+v, entry %+v", got, e)
	}
	if _, err := h.svc.Claim(ctx, n.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Release(ctx, n.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if got, e := h.probe(t, p.ID), h.last(t, p.ID); got.Status != StatusQueued || got.Attempts != 1 || e.Op != journal.OpRequeued || e.Detail["refund"] != true {
		t.Fatalf("release = %+v, entry %+v", got, e)
	}
}

func TestServiceReplanFailsWithoutARouteAndIsSilentWhenUnchanged(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ReplanNode(ctx, session, n.ID, "11"); err != nil {
		t.Fatal(err)
	}
	if ops := h.ops(t, p.ID); len(ops) != 1 {
		t.Fatalf("an unchanged route must not be rewritten, got %v", ops)
	}
	h.topo.nodes[0].Online, h.topo.nodes[0].Active = false, false
	if err := h.svc.ReplanNode(ctx, session, n.ID, "12"); err != nil {
		t.Fatal(err)
	}
	got := h.probe(t, p.ID)
	if e := h.last(t, p.ID); got.Status != StatusFailed || e.Op != journal.OpFinished || e.Detail["cause"] != "12" {
		t.Fatalf("a probe whose only entry node is gone must fail, got %+v / %+v", got, e)
	}
	if _, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID}); err == nil || errors.As(err, new(ConflictError)) {
		t.Fatalf("the single-flight lock must be released (the new trigger is refused only as unreachable), got %v", err)
	}
}

// TestServiceReplanStrandedMovesCenterQueuedProbesToANode: 升级前由中心排队的探针 (没有入口节点) 由维护循环改派给在线公网节点; 没有
// 在线公网节点时失败并放开单飞, 不留在队列里没人领.
func TestServiceReplanStrandedMovesCenterQueuedProbesToANode(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	var id int64
	if err := h.db.QueryRowContext(ctx, `INSERT INTO probes (organization_id, resource_id, resource_kind, created_by_kind, created_by_id)
		VALUES ($1, $2, 'anthropic', 'session', '42') RETURNING id`, h.org, resource.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if got := h.probe(t, id); got.Status != StatusQueued || got.AssignedNodeID != nil {
		t.Fatalf("a probe queued by the center has no entry node, got %+v", got)
	}
	if err := h.svc.replanStranded(ctx); err != nil {
		t.Fatal(err)
	}
	got := h.probe(t, id)
	if got.Status != StatusQueued || got.AssignedNodeID == nil || *got.AssignedNodeID != n.ID {
		t.Fatalf("the stranded probe must move to the online public node %d, got %+v", n.ID, got)
	}
	if err := h.svc.replanStranded(ctx); err != nil {
		t.Fatal(err)
	}
	if again := h.probe(t, id); again.UpdatedAt != got.UpdatedAt {
		t.Fatalf("a probe already on a live node must not be rewritten, got %+v", again)
	}

	// 没有在线公网节点: 失败, 单飞放开.
	var orphan int64
	other := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api2.example.com"})
	if err := h.db.QueryRowContext(ctx, `INSERT INTO probes (organization_id, resource_id, resource_kind, created_by_kind, created_by_id)
		VALUES ($1, $2, 'anthropic', 'session', '42') RETURNING id`, h.org, other.ID).Scan(&orphan); err != nil {
		t.Fatal(err)
	}
	h.topo.nodes[0].Online, h.topo.nodes[0].Active = false, false
	if err := h.svc.replanStranded(ctx); err != nil {
		t.Fatal(err)
	}
	if failed := h.probe(t, orphan); failed.Status != StatusFailed {
		t.Fatalf("with no online public node the stranded probe must fail, got %+v", failed)
	}
}

func TestServiceFailForResourceEndsQueuedAndRunningProbes(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	running, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Claim(ctx, n.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.FailForResource(ctx, journal.User("admin"), resource.ID); err != nil {
		t.Fatalf("FailForResource = %v", err)
	}
	if got, e := h.probe(t, running.ID), h.last(t, running.ID); got.Status != StatusFailed || e.Op != journal.OpFinished || e.Actor != journal.User("admin") {
		t.Fatalf("the running probe must fail with the deleter as actor, got %+v / %+v", got, e)
	}
	if err := h.svc.Complete(ctx, n.ID, running.ID, nodeapi.ProbeResult{Valid: true}); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("the node's completion must be 409 lease lost, got %v", err)
	}
	// 再来一次什么也不结束, 不记流水.
	entries := func() int {
		got, err := h.w.Entries(ctx, journal.Query{Kind: journal.KindProbe, EntityID: journal.ID(running.ID)})
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	before := entries()
	if err := h.svc.FailForResource(ctx, journal.User("admin"), resource.ID); err != nil || entries() != before {
		t.Fatalf("a second FailForResource = %v and wrote %d entries, want nothing", err, entries()-before)
	}
	var failed int
	if err := h.db.QueryRowContext(ctx, `SELECT count(*) FROM probes WHERE resource_id = $1 AND status = 'failed'`, resource.ID).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("failed probes of the resource = %d (%v), want 1", failed, err)
	}
}

// TestServiceClaimAndCompleteOnADeletedResource: 领取时与结算时资源已删, 探针结束 (the resource was deleted), 结算回 409 租约丢失,
// 什么也不回填.
func TestServiceClaimAndCompleteOnADeletedResource(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	gone := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	queued, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: gone.ID})
	if err != nil {
		t.Fatal(err)
	}
	h.topo.mu.Lock()
	delete(h.topo.resources, gone.ID)
	h.topo.mu.Unlock()
	if tasks, err := h.svc.Claim(ctx, n.ID, 5); err != nil || slices.ContainsFunc(tasks, func(task nodeapi.ProbeTask) bool { return task.ID == queued.ID }) {
		t.Fatalf("claim = %+v (%v), want no task for a deleted resource", tasks, err)
	}
	if got, e := h.probe(t, queued.ID), h.last(t, queued.ID); got.Status != StatusFailed || e.Op != journal.OpFinished || e.Detail["reason"] != "the resource was deleted" {
		t.Fatalf("a probe whose resource was deleted before the claim = %+v / %+v", got, e)
	}

	running := h.insertRunning(t, h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.70:22"}), 1, nil, 0)
	h.topo.mu.Lock()
	delete(h.topo.resources, running.ResourceID)
	h.topo.mu.Unlock()
	if err := h.svc.Complete(ctx, h.exec(t), running.ID, nodeapi.ProbeResult{Valid: true}); !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("completing a probe whose resource was deleted = %v, want lease lost", err)
	}
	if got := h.probe(t, running.ID); got.Status != StatusFailed || len(h.resources.outcomes) != 0 || len(h.assets.admitted) != 0 {
		t.Fatalf("a probe whose resource was deleted during the run = %+v, outcomes %+v, admitted %+v", got, h.resources.outcomes, h.assets.admitted)
	}
}

// 资源被并进另一条: 它在途的探针失败 (原因是归并), 全部探针改指留下的资源, 留下的资源随后可以再触发.
func TestServiceMergeResourceHandsItsProbesToTheSurvivor(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	keep := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	drop := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	queued, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: drop.ID})
	if err != nil {
		t.Fatal(err)
	}
	var failed int
	if err := h.w.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		failed, err = h.svc.MergeResourceTx(ctx, tx, journal.User("admin"), drop.ID, keep.ID)
		return err
	}); err != nil || failed != 1 {
		t.Fatalf("merge resource = %d (%v)", failed, err)
	}
	got, e := h.probe(t, queued.ID), h.last(t, queued.ID)
	if got.Status != StatusFailed || got.ResourceID != keep.ID || e.Op != journal.OpFinished || e.Detail["cause"] != "resource.merged" {
		t.Fatalf("the merged resource's probe = %+v / %+v, want failed (resource.merged) and on %d", got, e, keep.ID)
	}
	if _, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: keep.ID}); err != nil {
		t.Fatalf("the survivor must be probeable afterwards: %v", err)
	}
}

func TestServiceCancelAndAutoTrigger(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	if _, err := h.svc.SaveSettings(ctx, journal.User("admin"), h.org, SettingsInput{AutoProbe: true}); err != nil {
		t.Fatal(err)
	}
	cause := h.org*1000 + 1
	if err := h.svc.AutoTrigger(ctx, session, resource.ID, cause, false); err != nil {
		t.Fatal(err)
	}
	page, err := h.svc.List(ctx, Filter{ResourceID: resource.ID})
	if err != nil || len(page.Items) != 1 || page.Items[0].CauseJournalID == nil || *page.Items[0].CauseJournalID != cause {
		t.Fatalf("auto trigger must enqueue one probe carrying its cause, got %+v (%v)", page.Items, err)
	}
	p := page.Items[0]
	if _, err := h.svc.Cancel(ctx, journal.User("admin"), p.ID); err != nil {
		t.Fatal(err)
	}
	if got, e := h.probe(t, p.ID), h.last(t, p.ID); got.Status != StatusFailed || e.Detail["cancelled"] != true {
		t.Fatalf("cancel = %+v / %+v", got, e)
	}
	if _, err := h.svc.Cancel(ctx, journal.User("admin"), p.ID); !errors.As(err, new(ConflictError)) {
		t.Fatalf("cancelling a finished probe must be 409, got %v", err)
	}
	if err := h.svc.AutoTrigger(ctx, session, resource.ID, cause, false); err != nil {
		t.Fatal(err)
	}
	if page, _ := h.svc.List(ctx, Filter{ResourceID: resource.ID}); len(page.Items) != 1 {
		t.Fatalf("a redelivered auto trigger must not enqueue again, got %d probes", len(page.Items))
	}

	// onlyUnverified: still triggers when previous probe only failed (cancelled), then stops after a succeeded probe;
	// secret change (onlyUnverified=false) still triggers again.
	if err := h.svc.AutoTrigger(ctx, session, resource.ID, cause+1, true); err != nil {
		t.Fatal(err)
	}
	page, _ = h.svc.List(ctx, Filter{ResourceID: resource.ID})
	if len(page.Items) != 2 {
		t.Fatalf("onlyUnverified must enqueue when no succeeded probe exists, got %d probes", len(page.Items))
	}
	if _, err := h.db.ExecContext(ctx, `UPDATE probes SET status = 'succeeded', finished_at = now() WHERE id = $1`, page.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.AutoTrigger(ctx, session, resource.ID, cause+2, true); err != nil {
		t.Fatal(err)
	}
	if page, _ := h.svc.List(ctx, Filter{ResourceID: resource.ID}); len(page.Items) != 2 {
		t.Fatalf("onlyUnverified must skip after a succeeded probe, got %d probes", len(page.Items))
	}
	if err := h.svc.AutoTrigger(ctx, session, resource.ID, cause+3, false); err != nil {
		t.Fatal(err)
	}
	if page, _ := h.svc.List(ctx, Filter{ResourceID: resource.ID}); len(page.Items) != 3 {
		t.Fatalf("secret update (onlyUnverified=false) must still enqueue after a succeeded probe, got %d probes", len(page.Items))
	}

	// An excluded target is a conclusion, not a failure: nothing is enqueued and the reaction is not retried.
	h.topo.excluded["https://excluded.example.com"] = true
	excluded := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://excluded.example.com"})
	if err := h.svc.AutoTrigger(ctx, session, excluded.ID, cause+4, false); err != nil {
		t.Fatalf("an excluded target must be skipped, not retried: %v", err)
	}
	if page, _ := h.svc.List(ctx, Filter{ResourceID: excluded.ID}); len(page.Items) != 0 {
		t.Fatalf("an excluded target must not be probed, got %d probes", len(page.Items))
	}
}

// TestServiceAutoTriggerFromABackfillRunsAsTheParentsOriginator: 探针回填抽出的资源触发的自动探针记在父探针的发起人名下;
// 父探针已不在时署名原样.
func TestServiceAutoTriggerFromABackfillRunsAsTheParentsOriginator(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	if _, err := h.svc.SaveSettings(ctx, journal.User("admin"), h.org, SettingsInput{AutoProbe: true}); err != nil {
		t.Fatal(err)
	}
	parentRes := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	parent, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: parentRes.ID})
	if err != nil {
		t.Fatal(err)
	}
	child := h.resource(t, ResourceMeta{Kind: "openai", Address: "https://api.example.org"})
	if err := h.svc.AutoTrigger(ctx, BackfillActor(parent.ID), child.ID, h.org*1000+7, false); err != nil {
		t.Fatal(err)
	}
	page, err := h.svc.List(ctx, Filter{ResourceID: child.ID})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("the extracted resource must get one auto probe, got %+v (%v)", page.Items, err)
	}
	if got := page.Items[0]; got.CreatedByKind != string(session.Kind) || got.CreatedByID != session.ID {
		t.Fatalf("the chained probe must be started by the parent's originator %+v, got %s:%s", session, got.CreatedByKind, got.CreatedByID)
	}
	gone := BackfillActor(1 << 50)
	if got, err := h.svc.Originator(ctx, gone); err != nil || got != gone {
		t.Fatalf("a missing probe keeps the backfill actor, got %+v (%v)", got, err)
	}
	if got, err := h.svc.Originator(ctx, session); err != nil || got != session {
		t.Fatalf("a non-probe actor is kept, got %+v (%v)", got, err)
	}
}

func TestServiceBridgeAndNodeChangesReleaseRunningWork(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	br := h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Claim(ctx, n.ID, 1); err != nil {
		t.Fatal(err)
	}
	// 节点换平面: 它持有的全部退回 (不按时刻切分), 不计尝试.
	if err := h.svc.ReleaseNode(ctx, session, n.ID, "21"); err != nil {
		t.Fatal(err)
	}
	if got := h.probe(t, p.ID); got.Status != StatusQueued || got.Attempts != 0 {
		t.Fatalf("a node change must release everything it holds without counting it, got %+v", got)
	}
	if _, err := h.svc.Claim(ctx, n.ID, 1); err != nil {
		t.Fatal(err)
	}
	// 网桥的变化按状态退回: 领取时存下的代次就是网桥此刻的代次 (变化之后才领走的) 时留着.
	if err := h.svc.BridgeChanged(ctx, session, BridgeChange{BridgeID: br.ID, OrganizationID: h.org, RouteChanged: true, Cause: "22"}); err != nil {
		t.Fatal(err)
	}
	if got := h.probe(t, p.ID); got.Status != StatusRunning {
		t.Fatalf("work claimed with the bridge's current generation stays, got %+v", got)
	}
	h.setBridge(br.ID, func(b *testBridge) { b.Generation = 5 })
	if err := h.svc.BridgeChanged(ctx, session, BridgeChange{BridgeID: br.ID, OrganizationID: h.org, RouteChanged: true, Cause: "22"}); err != nil {
		t.Fatal(err)
	}
	got := h.probe(t, p.ID)
	if got.Status != StatusQueued || got.Attempts != 0 || got.BridgeGeneration == nil || *got.BridgeGeneration != 5 {
		t.Fatalf("a route change must release the probe claimed with the old generation without counting it and replan it, got %+v", got)
	}
	ops := h.ops(t, p.ID)
	if ops[len(ops)-2] != journal.OpRequeued || ops[len(ops)-1] != journal.OpRerouted {
		t.Fatalf("expected requeued then rerouted, got %v", ops)
	}
}

func TestServiceRulesAndSettingsRecordOnlyChanges(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	admin := journal.User("admin")
	name := fmt.Sprintf("svc-rule-%d", time.Now().UnixNano())
	r, err := h.svc.CreateRule(ctx, admin, Rule{Name: name, Kind: "file_harvest", Spec: []byte(`{"globs":["**/id_rsa"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	ruleOps := func() []journal.Op {
		got, err := h.w.Entries(ctx, journal.Query{Kind: journal.KindProbeRule, EntityID: journal.ID(r.ID)})
		if err != nil {
			t.Fatal(err)
		}
		var out []journal.Op
		for _, c := range got {
			out = append(out, c.Entry.Op)
		}
		return out
	}
	same := r.Description
	if _, err := h.svc.UpdateRule(ctx, admin, r.ID, RuleUpdate{Description: &same}); err != nil {
		t.Fatal(err)
	}
	desc := "ssh keys"
	if _, err := h.svc.UpdateRule(ctx, admin, r.ID, RuleUpdate{Description: &desc}); err != nil {
		t.Fatal(err)
	}
	if h.svc.store.rulesSet != nil {
		t.Fatal("an update must invalidate the compiled rule cache")
	}
	if err := h.svc.DeleteRule(ctx, admin, r.ID); err != nil {
		t.Fatal(err)
	}
	if ops := ruleOps(); len(ops) != 3 || ops[0] != journal.OpCreated || ops[1] != journal.OpUpdated || ops[2] != journal.OpDeleted {
		t.Fatalf("rule entries = %v", ops)
	}

	settingsOps := func() []journal.Op {
		got, err := h.w.Entries(ctx, journal.Query{OrganizationID: h.org, Kind: journal.KindProbeSettings})
		if err != nil {
			t.Fatal(err)
		}
		var out []journal.Op
		for _, c := range got {
			out = append(out, c.Entry.Op)
		}
		return out
	}
	in := SettingsInput{AutoProbe: true, AutoKinds: []string{"ssh"}, AutoSurveyScope: "public"}
	for range 2 {
		if _, err := h.svc.SaveSettings(ctx, admin, h.org, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.svc.ResetSettings(ctx, admin, h.org); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ResetSettings(ctx, admin, h.org); err != nil {
		t.Fatal(err)
	}
	if ops := settingsOps(); len(ops) != 2 || ops[0] != journal.OpUpdated || ops[1] != journal.OpDeleted {
		t.Fatalf("saving the same value twice and resetting twice must record one update and one delete, got %v", ops)
	}
	if _, err := h.svc.SaveSettings(ctx, admin, h.org, in); err != nil {
		t.Fatal(err)
	}
	preview, _, err := h.svc.OrganizationDeletionPreview(ctx, h.org)
	if err != nil || preview["probe_settings"] != 1 {
		t.Fatalf("deletion preview = %v, %v; want the override", preview, err)
	}
	if err := h.w.InTx(ctx, func(tx *journal.Tx) error {
		counts, err := h.svc.OrganizationDeletingTx(ctx, tx, h.org, admin)
		if err == nil && counts["probe_settings"] != preview["probe_settings"] {
			err = fmt.Errorf("deletion counts %v, preview %v", counts, preview)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if view, err := h.svc.GetOrganizationSettings(ctx, h.org); err != nil || !view.Inherited {
		t.Fatalf("the organization's override must be gone, got %+v (%v)", view, err)
	}
}

// TestSettingsMaxKeysIsSavedJournaledAndSentAsTheBudget: 采集预算 (max_keys) 随设置保存并记进流水, 领取时随任务下发给执行方.
func TestSettingsMaxKeysIsSavedJournaledAndSentAsTheBudget(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	admin := journal.User("admin")
	if _, err := h.svc.SaveSettings(ctx, admin, h.org, SettingsInput{MaxKeys: 250}); err != nil {
		t.Fatal(err)
	}
	if view, err := h.svc.GetOrganizationSettings(ctx, h.org); err != nil || view.Effective.MaxKeys != 250 {
		t.Fatalf("effective settings = %+v (%v), want max_keys 250", view.Effective, err)
	}
	got, err := h.w.Entries(ctx, journal.Query{OrganizationID: h.org, Kind: journal.KindProbeSettings})
	if err != nil || len(got) != 1 {
		t.Fatalf("settings entries = %+v (%v), want one", got, err)
	}
	fields, _ := got[0].Entry.Detail["fields"].(map[string]any)
	if change, _ := fields["max_keys"].(map[string]any); got[0].Entry.Op != journal.OpUpdated || change["from"] != float64(0) || change["to"] != float64(250) {
		t.Fatalf("the settings entry = %+v, want max_keys from 0 to 250", got[0].Entry)
	}

	n := h.node(t)
	h.nodeBridge(t, n, true)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := h.svc.Claim(ctx, n.ID, 5)
	if err != nil || len(tasks) != 1 || tasks[0].ID != p.ID || tasks[0].Budget.MaxKeys != 250 {
		t.Fatalf("claim = %+v (%v), want the probe with a budget of 250", tasks, err)
	}
}

func TestStrandedSelectsProbesOfLongOfflineNodes(t *testing.T) {
	now := time.Now()
	id := func(v int64) *int64 { return &v }
	nodes := []OnlineNode{
		{ID: 1, Active: true, Online: true},
		{ID: 2, Active: true, LastSeenAt: now.Add(-strandedGrace / 2)},
		{ID: 3, Active: true, LastSeenAt: now.Add(-strandedGrace - time.Second)},
		{ID: 4, Active: false, Online: true},
	}
	queued := []Probe{{ID: 11, AssignedNodeID: id(1)}, {ID: 12, AssignedNodeID: id(2)}, {ID: 13, AssignedNodeID: id(3)}, {ID: 14, AssignedNodeID: id(4)},
		{ID: 15, AssignedNodeID: id(5)}, {ID: 16}}
	var got []int64
	for _, p := range stranded(queued, nodes, now) {
		got = append(got, p.ID)
	}
	if fmt.Sprint(got) != "[13 14 15 16]" {
		t.Fatalf("stranded = %v, want the probes of the long-offline, revoked and missing nodes and the one without an entry node", got)
	}
}

// TestServiceCompleteAnchorsOnlyOnTheReachedPlane: 未绑定主机的资源只在计划到达的平面里锚定: 私网平面上的地址入那个平面, 私网地址
// 不落公网, 计划不知道平面时不锚定.
func TestServiceCompleteAnchorsOnlyOnTheReachedPlane(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	anchoredOn := func(target *int64) []int64 {
		t.Helper()
		h.assets.mu.Lock()
		h.assets.admitted = nil
		h.assets.mu.Unlock()
		resource := h.resource(t, ResourceMeta{Kind: "mysql", Address: "10.0.0.5:3306"})
		p := h.insertRunningTo(t, resource, 1, nil, 0, target)
		if err := h.svc.Complete(ctx, h.exec(t), p.ID, nodeapi.ProbeResult{Valid: true}); err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, in := range h.assets.admitted {
			out = append(out, in.NetworkID)
		}
		return out
	}
	lan, public := int64(77), int64(1)
	if got := anchoredOn(&lan); len(got) != 1 || got[0] != lan {
		t.Fatalf("a private address the probe reached on a LAN anchors on that LAN, got %v", got)
	}
	if got := anchoredOn(&public); len(got) != 0 {
		t.Fatalf("a private address never anchors on the public plane, got %v", got)
	}
	if got := anchoredOn(nil); len(got) != 0 {
		t.Fatalf("an unknown plane anchors nothing, got %v", got)
	}
}

// TestServiceGateRefusesAnchorsThatLeftTheOrganization: 锚定的主机移出组织后, 动作闸门在触发与领取时都拒绝 (probe.hostNotMember).
func TestServiceGateRefusesAnchorsThatLeftTheOrganization(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n := h.node(t)
	h.nodeBridge(t, n, true)
	hostID := h.org*10 + 1
	h.topo.hosts[hostID] = HostNode{ID: hostID, NetworkID: 1, NetworkKey: "public", Key: "203.0.113.8", IP: "203.0.113.8"}
	resource := h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.8:22", HostID: &hostID})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil {
		t.Fatal(err)
	}
	h.topo.left = map[int64]bool{hostID: true}
	if tasks, err := h.svc.Claim(ctx, n.ID, 1); err != nil || len(tasks) != 0 {
		t.Fatalf("a probe whose anchor left must not be handed out, got %d tasks (%v)", len(tasks), err)
	}
	if got := h.probe(t, p.ID); got.Status != StatusFailed || !strings.Contains(got.Error, "not in the organization") {
		t.Fatalf("the claim must fail the probe, got %+v", got)
	}
	if e := h.last(t, p.ID); e.Op != journal.OpFinished || e.Detail["status"] != StatusFailed {
		t.Fatalf("finished entry = %+v", e)
	}
	if _, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID}); !isInvalidKey(err, "probe.hostNotMember") {
		t.Fatalf("triggering on an anchor that left must be 400 probe.hostNotMember, got %v", err)
	}
}

func isInvalidKey(err error, key string) bool {
	var inv InvalidError
	return errors.As(err, &inv) && inv.Key == key
}

// TestServiceClaimRechecksTheEffectiveDefaultAndTheEntryNode: 领取时经默认网桥的计划要与组织此刻生效的默认一致 (换默认不动旧默认的
// 代次时也认得出); 首跳节点不在用时路线失效.
func TestServiceClaimRechecksTheEffectiveDefaultAndTheEntryNode(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	n1, n2 := h.node(t), h.node(t)
	b1 := h.nodeBridge(t, n1, true)
	b2 := h.nodeBridge(t, n2, false)
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p, _, err := h.svc.Trigger(ctx, session, TriggerInput{ResourceID: resource.ID})
	if err != nil || p.BridgeID == nil || *p.BridgeID != b1.ID {
		t.Fatalf("the probe goes through the default b1, got %+v (%v)", p, err)
	}
	h.setBridge(b1.ID, func(b *testBridge) { b.IsDefault = false })
	h.setBridge(b2.ID, func(b *testBridge) { b.IsDefault = true })
	if tasks, err := h.svc.Claim(ctx, n1.ID, 1); err != nil || len(tasks) != 0 {
		t.Fatalf("a claim through the old default must not be handed out, got %d tasks (%v)", len(tasks), err)
	}
	if got := h.probe(t, p.ID); got.Status != StatusQueued || got.BridgeID == nil || *got.BridgeID != b2.ID || got.Attempts != 0 {
		t.Fatalf("the probe must be rerouted to the new default and requeued without counting, got %+v", got)
	}

	for i := range h.topo.nodes {
		if h.topo.nodes[i].ID == n2.ID {
			h.topo.nodes[i].Active = false
		}
	}
	if tasks, err := h.svc.Claim(ctx, n2.ID, 1); err != nil || len(tasks) != 0 {
		t.Fatalf("a claim through a revoked entry node must not be handed out, got %d tasks (%v)", len(tasks), err)
	}
	if got := h.probe(t, p.ID); got.Status != StatusFailed || !strings.Contains(got.Error, "revoked") {
		t.Fatalf("with the default's node revoked there is no route, got %+v", got)
	}
}

// TestServiceCompleteStopsWritingOnceTheLeaseIsLost: 回填中途取消提交之后, 后面的步骤不再写, 结算回租约丢失.
func TestServiceCompleteStopsWritingOnceTheLeaseIsLost(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	resource := h.resource(t, ResourceMeta{Kind: "ssh", Address: "203.0.113.9:22"})
	p := h.insertRunning(t, resource, 1, nil, 0)
	h.assets.onAdmit = func() {
		if _, err := h.svc.Cancel(ctx, journal.User("admin"), p.ID); err != nil {
			t.Error(err)
		}
	}
	err := h.svc.Complete(ctx, h.exec(t), p.ID, nodeapi.ProbeResult{Valid: true, Hosts: []nodeapi.DiscoveredHost{{Target: "203.0.113.10"}}})
	if !errors.As(err, new(LeaseLostError)) {
		t.Fatalf("a completion after the cancellation must be a lost lease, got %v", err)
	}
	h.assets.mu.Lock()
	admitted := len(h.assets.admitted)
	h.assets.mu.Unlock()
	h.resources.mu.Lock()
	outcomes := len(h.resources.outcomes)
	h.resources.mu.Unlock()
	if admitted != 1 || outcomes != 0 {
		t.Fatalf("nothing is written after the cancellation commits, got %d admissions and %d outcomes", admitted, outcomes)
	}
}

// TestServiceCompleteRetriesOnNonDomainErrors: 回填里非领域的错误让结算回错误, 探针不结束 (执行方重试, 各步幂等); 领域上的拒绝记为
// 略过, 照样结束.
func TestServiceCompleteRetriesOnNonDomainErrors(t *testing.T) {
	h := newProbeHarness(t)
	ctx := context.Background()
	resource := h.resource(t, ResourceMeta{Kind: "anthropic", Address: "https://api.example.com"})
	p := h.insertRunning(t, resource, 1, nil, 0)
	res := nodeapi.ProbeResult{Valid: true, Resources: []rule.ExtractedResource{{Kind: "other", Title: "token", Password: "x"}}}
	h.resources.outcomeErr = errors.New("connection reset")
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, res); err == nil || errors.As(err, new(LeaseLostError)) {
		t.Fatalf("a database error in the backfill must fail the completion, got %v", err)
	}
	if got := h.probe(t, p.ID); got.Status != StatusRunning {
		t.Fatalf("the probe stays running for the retry, got %+v", got)
	}
	h.resources.createErr = InvalidError{Msg: "kind other needs a title"}
	if err := h.svc.Complete(ctx, h.exec(t), p.ID, res); err != nil {
		t.Fatalf("a domain refusal does not fail the completion, got %v", err)
	}
	got := h.probe(t, p.ID)
	if got.Status != StatusSucceeded || !strings.Contains(string(got.Result), "kind other needs a title") || strings.Contains(string(got.Result), "backfill_errors") {
		t.Fatalf("the refusal is recorded as skipped, got %+v %s", got, got.Result)
	}
}
