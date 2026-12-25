package bridge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

// fakeDir 是 Service 的批量元数据端口：平面从库里读（主人与键），节点与资源由测试给出。
type fakeDir struct {
	db        *sql.DB
	mu        sync.Mutex
	nodes     map[int64]NodeState
	resources map[int64]ResourceInfo
	hostPlane map[int64][]int64
}

func (d *fakeDir) Networks(ctx context.Context, ids []int64) (map[int64]NetworkInfo, error) {
	out := map[int64]NetworkInfo{}
	rows, err := d.db.QueryContext(ctx, `SELECT id, key, kind, organization_id FROM networks WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n NetworkInfo
		if err := rows.Scan(&id, &n.Key, &n.Kind, &n.OrganizationID); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// UsableNetworks 照资产领域的谓词：公网，组织自己的平面，组织成员宿主机的 local 平面。
func (d *fakeDir) UsableNetworks(ctx context.Context, orgID int64, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	rows, err := d.db.QueryContext(ctx, `SELECT n.id FROM networks n WHERE n.id = ANY($2) AND (n.kind = 'public' OR n.organization_id = $1
		OR (n.kind = 'local' AND EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $1 AND oh.host_id = n.owner_host_id)))`, orgID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (d *fakeDir) Nodes(_ context.Context, ids []int64) (map[int64]NodeState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[int64]NodeState{}
	for _, id := range ids {
		if n, ok := d.nodes[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func (d *fakeDir) Resources(_ context.Context, ids []int64) (map[int64]ResourceInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[int64]ResourceInfo{}
	for _, id := range ids {
		if c, ok := d.resources[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

func (d *fakeDir) HostPlanes(_ context.Context, ids []int64) (map[int64][]int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[int64][]int64{}
	for _, id := range ids {
		if p, ok := d.hostPlane[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

func (d *fakeDir) setNode(id int64, n NodeState) {
	d.mu.Lock()
	d.nodes[id] = n
	d.mu.Unlock()
}

// emptyTopo 是选路的拓扑端口：Service 的这些测试不选路（选路的规则见 route_test.go），一律为空。
type emptyTopo struct{}

func (emptyTopo) Hosts(context.Context, []int64) (map[int64]HostInfo, error) {
	return map[int64]HostInfo{}, nil
}
func (emptyTopo) HostInNetwork(context.Context, int64, string) (*HostInfo, error) {
	return nil, nil
}
func (emptyTopo) HostsByAddress(context.Context, int64, string) ([]HostInfo, error) { return nil, nil }
func (emptyTopo) VisibleNetworks(context.Context, int64) ([]NetworkInfo, error)     { return nil, nil }
func (emptyTopo) AllNodes(context.Context) (map[int64]NodeState, error) {
	return map[int64]NodeState{}, nil
}
func (emptyTopo) SSHLogins(context.Context, int64) ([]ResourceInfo, error) { return nil, nil }

type fakeExclusions struct{ blocked string }

func (f fakeExclusions) MatchExclusion(_ context.Context, _ int64, _, target string) (*rule.Exclusion, error) {
	if f.blocked != "" && target == f.blocked {
		return &rule.Exclusion{Kind: "domain", Pattern: f.blocked, Reason: "out of scope"}, nil
	}
	return nil, nil
}

type fakeFacts struct {
	mu   sync.Mutex
	orgs []int64
}

func (f *fakeFacts) BridgesChanged(org int64) {
	f.mu.Lock()
	f.orgs = append(f.orgs, org)
	f.mu.Unlock()
}

type harness struct {
	db    *sql.DB
	w     *journal.Writer
	dir   *fakeDir
	facts *fakeFacts
	ex    fakeExclusions
	svc   *Service
	org   int64
}

func newHarness(t *testing.T, ex fakeExclusions) *harness {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{db: db, w: journal.NewWriter(db, nil, nil), facts: &fakeFacts{},
		dir: &fakeDir{db: db, nodes: map[int64]NodeState{}, resources: map[int64]ResourceInfo{}}}
	key := fmt.Sprintf("bridge-svc-%d", time.Now().UnixNano())
	if err := db.QueryRowContext(ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, key).Scan(&h.org); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = db.ExecContext(c, `DELETE FROM bridges WHERE organization_id = $1`, h.org)
		_, _ = db.ExecContext(c, `DELETE FROM organizations WHERE id = $1`, h.org)
		_ = db.Close()
	})
	h.ex = ex
	h.svc = h.withGateway("")
	return h
}

// withGateway 建一个外部网关监听 addr 的 Service（端口同 harness）。
func (h *harness) withGateway(addr string) *Service {
	return NewService(h.db, h.w, stubResolver{}, addr, Ports{Directory: h.dir, Topology: emptyTopo{}, Exclusions: h.ex, Facts: h.facts})
}

func (h *harness) entries(t *testing.T, id int64) []journal.Committed {
	t.Helper()
	got, err := h.w.Entries(context.Background(), journal.Query{Kind: journal.KindBridge, EntityID: journal.ID(id)})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (h *harness) last(t *testing.T, id int64) journal.Committed {
	t.Helper()
	got := h.entries(t, id)
	if len(got) == 0 {
		t.Fatalf("bridge %d has no journal entries", id)
	}
	return got[len(got)-1]
}

func (h *harness) privateNetwork(t *testing.T, org int64) int64 {
	t.Helper()
	var id int64
	key := fmt.Sprintf("lan:test:%d:%d", org, time.Now().UnixNano())
	if err := h.db.QueryRowContext(context.Background(), `INSERT INTO networks (key, kind, name, organization_id) VALUES ($1, 'private', $1, $2) RETURNING id`,
		key, org).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

var (
	operatorActor = journal.User("admin")
	sessionActor  = journal.Session(42, 7, "task:9:1")
)

func proxyHops(url string) []Hop { return []Hop{{Kind: HopProxy, ProxyURL: url}} }

func TestServiceCreateGuardsSessionsAndSwapsTheDefault(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()

	if _, err := h.svc.Create(ctx, sessionActor, CreateInput{OrganizationID: h.org, Name: "loop", Hops: proxyHops("socks5h://127.0.0.1:1080")}); err == nil ||
		!strings.Contains(err.Error(), "blocked") {
		t.Fatalf("a session's first-hop proxy to the center loopback must be refused, got %v", err)
	}
	if _, err := h.svc.Create(ctx, sessionActor, CreateInput{OrganizationID: h.org, Name: "dflt", IsDefault: true, Hops: proxyHops("http://198.51.100.9:8080")}); err == nil {
		t.Fatal("a session must not set a bridge as the default")
	}
	if _, err := h.svc.Create(ctx, journal.System("startup"), CreateInput{OrganizationID: h.org, Name: "sys", IsDefault: true, Hops: proxyHops("http://198.51.100.9:8080")}); !isInvalid(err, "bridge.operatorOnly") {
		t.Fatalf("only a user is an operator: a system actor setting the default got %v", err)
	}
	sess, err := h.svc.Create(ctx, sessionActor, CreateInput{OrganizationID: h.org, Name: "sess", Expose: true, Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	if sess.Expose {
		t.Fatal("a session's expose must be ignored as false")
	}
	if e := h.last(t, sess.ID); e.Entry.Op != journal.OpCreated || e.Entry.Actor.Kind != journal.ActorSession || e.Entry.OrganizationID != h.org ||
		e.Entry.Detail["name"] != "sess" {
		t.Fatalf("created entry = %+v", e.Entry)
	}

	first, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "one", IsDefault: true, Hops: proxyHops("socks5h://127.0.0.1:1080")})
	if err != nil {
		t.Fatalf("an operator may point a first hop at the loopback: %v", err)
	}
	second, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "two", IsDefault: true, Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	old, err := h.svc.GetRaw(ctx, first.ID)
	if err != nil || old.IsDefault || old.Generation != first.Generation+1 {
		t.Fatalf("the old default must be cleared with its generation bumped, got %+v (%v)", old, err)
	}
	e := h.last(t, first.ID)
	if e.Entry.Op != journal.OpUpdated || e.Entry.Detail["default_changed"] != true || e.Entry.Detail["cause"] != journal.ID(second.ID) {
		t.Fatalf("the cleared default must record bridge.updated with default_changed and cause, got %+v", e.Entry)
	}
}

func TestServiceUpdateWritesTheGivenFieldsAndBumpsTheGeneration(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "edit", Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	name := "edited"
	same := "edit"
	if got, err := h.svc.Update(ctx, operatorActor, b.ID, UpdateInput{Name: &same}); err != nil || got.Generation != b.Generation {
		t.Fatalf("an unchanged update is a no-op, got %+v (%v)", got, err)
	}
	if n := len(h.entries(t, b.ID)); n != 1 {
		t.Fatalf("a no-op update must record nothing, have %d entries", n)
	}

	h.svc.pool[b.ID] = &pooledChain{chain: emptyChain(t)}
	renamed, err := h.svc.Update(ctx, operatorActor, b.ID, UpdateInput{Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	if e := h.last(t, b.ID); e.Entry.Detail["route_changed"] != false || e.Entry.Detail["fields"].(map[string]any)["name"] == nil {
		t.Fatalf("a rename is not a route change, got %+v", e.Entry)
	}
	if h.svc.pool[b.ID] == nil {
		t.Fatal("a rename must not evict the pooled chain")
	}
	hops := proxyHops("http://198.51.100.10:8080")
	rerouted, err := h.svc.Update(ctx, operatorActor, b.ID, UpdateInput{Hops: &hops})
	if err != nil {
		t.Fatal(err)
	}
	if rerouted.Generation <= renamed.Generation {
		t.Fatalf("a route change bumps the generation: %d -> %d", renamed.Generation, rerouted.Generation)
	}
	if e := h.last(t, b.ID); e.Entry.Detail["route_changed"] != true {
		t.Fatalf("new hops are a route change, got %+v", e.Entry)
	}
	if h.svc.pool[b.ID] != nil {
		t.Fatal("new hops must evict the pooled chain")
	}
}

func TestServiceEnabledSwitchStartsOnAndIsRecordedAsAFieldDiff(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	on, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "on", Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil || !on.Enabled {
		t.Fatalf("a bridge created without the switch starts enabled, got %+v (%v)", on, err)
	}
	off := false
	idle, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "idle", Enabled: &off, Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil || idle.Enabled || idle.Ready {
		t.Fatalf("a bridge created off stays disabled and not ready, got %+v (%v)", idle, err)
	}
	enable := true
	got, err := h.svc.Update(ctx, operatorActor, idle.ID, UpdateInput{Enabled: &enable})
	if err != nil || !got.Enabled || got.Generation != idle.Generation+1 {
		t.Fatalf("enabling bumps the generation, got %+v (%v)", got, err)
	}
	e := h.last(t, idle.ID)
	diff, _ := e.Entry.Detail["fields"].(map[string]any)["enabled"].(map[string]any)
	if e.Entry.Detail["route_changed"] != true || diff["from"] != false || diff["to"] != true {
		t.Fatalf("the switch is a route change recorded as enabled {from, to}, got %+v", e.Entry.Detail)
	}
	if gen, enabled, found, err := h.svc.BridgeState(ctx, idle.ID); err != nil || !found || !enabled || gen != got.Generation {
		t.Fatalf("BridgeState reports the switch, got gen=%d enabled=%v found=%v (%v)", gen, enabled, found, err)
	}
}

func isConflict(err error, key string) bool {
	var c ConflictError
	return errors.As(err, &c) && c.Key == key
}

func isInvalid(err error, key string) bool {
	var c InvalidError
	return errors.As(err, &c) && c.Key == key
}

func TestServiceDeleteLeavesResourceRoutesAlone(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "gone", Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Delete(ctx, sessionActor, h.org+1, b.ID); err == nil {
		t.Fatal("a session must not delete another organization's bridge")
	}
	if err := h.svc.Delete(ctx, operatorActor, 0, b.ID); err != nil {
		t.Fatal(err)
	}
	if e := h.last(t, b.ID); e.Entry.Op != journal.OpDeleted || len(e.Entry.Detail) != 0 {
		t.Fatalf("deleted entry = %+v", e.Entry)
	}
}

func TestServiceRotateTokenClosesGatewayConnections(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "gw", Expose: true, Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	a, peer := net.Pipe()
	defer peer.Close()
	h.svc.trackGateway(b.ID, a)
	before, err := h.svc.GetToken(ctx, operatorActor, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if e := h.last(t, b.ID); e.Entry.Op != journal.OpTokenRead || e.Entry.Actor != operatorActor {
		t.Fatalf("reading the token must record bridge.token_read, got %+v", e.Entry)
	}
	after, err := h.svc.RotateToken(ctx, operatorActor, b.ID)
	if err != nil || after.AuthToken == before.AuthToken {
		t.Fatalf("rotate = %+v (%v)", after, err)
	}
	if e := h.last(t, b.ID); e.Entry.Op != journal.OpTokenRotated {
		t.Fatalf("rotation entry = %+v", e.Entry)
	}
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := peer.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the gateway connection through the old token must be closed, read err %v", err)
	}
}

func TestServiceTestRefusesExcludedTargets(t *testing.T) {
	h := newHarness(t, fakeExclusions{blocked: "forbidden.example"})
	ctx := context.Background()
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "probe", Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Test(ctx, sessionActor, h.org, b.ID, "forbidden.example:443", false); !errors.As(err, new(organization.ExcludedError)) {
		t.Fatalf("an excluded target must be refused, got %v", err)
	}
	e := h.last(t, b.ID)
	if e.Entry.Op != journal.OpTested || e.Entry.Detail["ok"] != false || !strings.Contains(e.Entry.Detail["error"].(string), "excluded") {
		t.Fatalf("the refused test must still be audited, got %+v", e.Entry)
	}
}

func TestServiceOrganizationDeletionAndFailClosedDefault(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	h.svc.AllowLoopbackExit = true
	d, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "dflt", IsDefault: true, Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := h.svc.Update(ctx, operatorActor, d.ID, UpdateInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	view, err := h.svc.Effective(ctx, h.org)
	if err != nil || view.Inherited || view.Effective == nil || view.Effective.ID != d.ID {
		t.Fatalf("a disabled default stays the effective default, got %+v (%v)", view, err)
	}
	if _, err := h.svc.DialForOrg(ctx, h.org, "", "tcp", "127.0.0.1:1"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("a disabled default must fail closed, got %v", err)
	}
	if pol, err := h.svc.OrgPolicy(ctx, h.org); err != nil || !pol.HasDefault {
		t.Fatalf("the container policy keeps the disabled default, got %+v (%v)", pol, err)
	}

	// 借用组织的资源作跳的全局网桥留着，预览点名它
	h.dir.mu.Lock()
	h.dir.resources[h.org*1000+7] = ResourceInfo{OrganizationID: h.org, Kind: "ssh", Status: "valid", Address: "198.51.100.30:22"}
	h.dir.mu.Unlock()
	global, err := h.svc.Create(ctx, operatorActor, CreateInput{Name: fmt.Sprintf("borrow-%d", h.org),
		Hops: []Hop{{Kind: HopResource, ResourceID: h.org*1000 + 7}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = h.db.ExecContext(context.Background(), `DELETE FROM bridges WHERE id = $1`, global.ID) })
	counts, items, err := h.svc.OrganizationDeletionPreview(ctx, h.org)
	if borrowing, _ := items["unavailable_global_bridges"].([]BorrowingBridge); err != nil || counts["bridges"] != 1 ||
		len(borrowing) != 1 || borrowing[0].ID != global.ID {
		t.Fatalf("deletion preview = %v %v (%v); want the organization's bridge and the borrowing global one", counts, items, err)
	}
	var deleted map[string]int64
	if err := h.w.InTx(ctx, func(tx *journal.Tx) (err error) {
		deleted, err = h.svc.OrganizationDeletingTx(ctx, tx, h.org, operatorActor)
		return err
	}); err != nil || fmt.Sprint(deleted) != fmt.Sprint(counts) {
		t.Fatalf("delete for organization = %v (%v), want what the preview gave (%v)", deleted, err, counts)
	}
	if _, err := h.svc.GetRaw(ctx, global.ID); err != nil {
		t.Fatalf("the borrowing global bridge stays: %v", err)
	}
	if e := h.last(t, d.ID); e.Entry.Op != journal.OpDeleted || e.Entry.Detail["cause"] != "organization" {
		t.Fatalf("deleted entry = %+v", e.Entry)
	}
	var left int
	if err := h.db.QueryRowContext(ctx, `SELECT count(*) FROM bridges WHERE organization_id = $1`, h.org).Scan(&left); err != nil || left != 0 {
		t.Fatalf("an organization's bridges are removed with it, %d left (%v)", left, err)
	}
}

func TestServicePresentReadinessAndTunnelFacts(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	nodeID := h.org*1000 + 3
	h.dir.setNode(nodeID, NodeState{Name: "edge-3", NetworkID: 1, Status: "active", Online: true})
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "via-node", Hops: []Hop{{Kind: HopNode, NodeID: nodeID}}})
	if err != nil {
		t.Fatal(err)
	}
	// 就绪只判断一次（选路与钉的路线同一个判断）：节点按节点领域的在线算，不另看反向隧道；节点的名字是别的领域的，由
	// wiring.BridgeViews 配，领域的读结果不带
	if !b.Ready || b.Hops[0].Label != "" {
		t.Fatalf("a node online by its heartbeat is ready, and the hop carries no node name, got %+v", b)
	}
	h.dir.setNode(nodeID, NodeState{Name: "edge-3", NetworkID: 1, Status: "active"})
	if b, err = h.svc.Get(ctx, 0, b.ID); err != nil || b.Ready {
		t.Fatalf("an offline node is not ready, got %+v (%v)", b, err)
	}
	if why, err := h.svc.ChainProblem(ctx, h.org, "the route", b.Hops); err != nil || !strings.Contains(why, "offline") {
		t.Fatalf("the same judgment answers the route with the reason, got %q (%v)", why, err)
	}
	h.svc.tunnelChanged(nodeID)
	h.facts.mu.Lock()
	defer h.facts.mu.Unlock()
	if len(h.facts.orgs) != 1 || h.facts.orgs[0] != h.org {
		t.Fatalf("a tunnel change must publish a fact for the bridge's organization, got %v", h.facts.orgs)
	}
}

// TestServiceCreateAcceptsHopResourceKindsFromTheTable：网桥资源跳的种类校验读 dialer 的跳种类表，只有 ssh 资源能当资源跳。
func TestServiceCreateAcceptsHopResourceKindsFromTheTable(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	h.dir.resources[1] = ResourceInfo{OrganizationID: h.org, Kind: "ssh", Status: "valid", Address: "10.0.0.9:22"}
	h.dir.resources[2] = ResourceInfo{OrganizationID: h.org, Kind: "mysql", Status: "valid", Address: "10.0.0.9:3306"}
	if _, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "bad", Hops: []Hop{{Kind: HopResource, ResourceID: 2}}}); err == nil ||
		!strings.Contains(err.Error(), "only ssh") {
		t.Fatalf("a non-ssh resource must be rejected as a bridge hop, got %v", err)
	}
	if _, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "good", Hops: []Hop{{Kind: HopResource, ResourceID: 1}}}); err != nil {
		t.Fatalf("an ssh resource is accepted as a bridge hop, got %v", err)
	}
}

// otherOrg 建另一个组织，测试结束时连同它的网桥删掉。
func (h *harness) otherOrg(t *testing.T) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	key := fmt.Sprintf("bridge-svc-other-%d", time.Now().UnixNano())
	if err := h.db.QueryRowContext(ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = h.db.ExecContext(c, `DELETE FROM bridges WHERE organization_id = $1`, id)
		_, _ = h.db.ExecContext(c, `DELETE FROM organizations WHERE id = $1`, id)
	})
	return id
}

// TestServiceSessionCannotDeleteTheDefault：会话删不了默认网桥（删掉它会让出网回落到全局默认或直连），操作员可以。
func TestServiceSessionCannotDeleteTheDefault(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	d, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "egress", IsDefault: true, Strict: true, Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Delete(ctx, sessionActor, h.org, d.ID); !isInvalid(err, "bridge.operatorOnly") {
		t.Fatalf("a session deleting the default bridge must be 400 bridge.operatorOnly, got %v", err)
	}
	if got, err := h.svc.GetRaw(ctx, d.ID); err != nil || !got.IsDefault {
		t.Fatalf("the default bridge must stay, got %+v (%v)", got, err)
	}
	if e := h.last(t, d.ID); e.Entry.Op != journal.OpCreated {
		t.Fatalf("a refused delete records nothing, got %+v", e.Entry)
	}
	if err := h.svc.Delete(ctx, operatorActor, 0, d.ID); err != nil {
		t.Fatalf("an operator deletes the default bridge, got %v", err)
	}
}

// TestServiceNodeLeavingTheScopeFailsTheDefaultClosed：以节点为链尾的网桥到得了的平面跟着节点走，且只算作用域能用的；节点站到别的组织的平面
// 之后它到不了任何平面，不就绪，是默认网桥时出网失败关闭（不回落直连），容器策略仍是严格；站回来之后到得了原来的平面。
func TestServiceNodeLeavingTheScopeFailsTheDefaultClosed(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	other := h.otherOrg(t)
	lanA, lanB := h.privateNetwork(t, h.org), h.privateNetwork(t, other)
	nodeID := h.org*1000 + 5
	h.dir.setNode(nodeID, NodeState{Name: "edge-5", NetworkID: lanA, Status: "active", Online: true})
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "via-edge", IsDefault: true, Strict: true,
		Hops: []Hop{{Kind: HopNode, NodeID: nodeID}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Reach, []int64{lanA}) {
		t.Fatalf("the bridge reaches the plane its node stands on, got %v want [%d]", b.Reach, lanA)
	}

	h.dir.setNode(nodeID, NodeState{Name: "edge-5", NetworkID: lanB, Status: "active", Online: true})
	if err := h.svc.NodeMoved(ctx, nodeID); err != nil {
		t.Fatal(err)
	}
	v, err := h.svc.Get(ctx, 0, b.ID)
	if err != nil || v.Ready || len(v.Reach) != 0 || !v.IsDefault || !v.Strict {
		t.Fatalf("a node on another organization's plane reaches nothing and the bridge is not ready, got %+v (%v)", v, err)
	}
	if _, err := h.svc.DialForOrg(ctx, h.org, "", "tcp", "198.51.100.1:80"); err == nil || !strings.Contains(err.Error(), "cannot use") {
		t.Fatalf("the default must fail closed, got %v", err)
	}
	if pol, err := h.svc.OrgPolicy(ctx, h.org); err != nil || !pol.Strict {
		t.Fatalf("the container policy keeps the strict default, got %+v (%v)", pol, err)
	}

	h.dir.setNode(nodeID, NodeState{Name: "edge-5", NetworkID: lanA, Status: "active", Online: true})
	if err := h.svc.NodeMoved(ctx, nodeID); err != nil {
		t.Fatal(err)
	}
	if back, err := h.svc.Get(ctx, 0, b.ID); err != nil || !slices.Equal(back.Reach, []int64{lanA}) {
		t.Fatalf("moving back restores the reach, got %+v (%v)", back, err)
	}

	// 节点吊销：默认网桥照样失败关闭，原因说的是节点不在用，不是平面。
	h.dir.setNode(nodeID, NodeState{Name: "edge-5", NetworkID: lanA, Status: "revoked"})
	if err := h.svc.NodeMoved(ctx, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DialForOrg(ctx, h.org, "", "tcp", "198.51.100.1:80"); err == nil || !strings.Contains(err.Error(), "which is revoked") {
		t.Fatalf("a revoked entry node must fail closed and say so, got %v", err)
	}
}

// TestServiceRefsNeedPlanesTheOrganizationCanUse：网桥不从别的组织的平面出发（节点跳）；它到得了的平面只算用它的组织能用的：别的组织的私网
// 与不是成员的宿主机的局部平面不算，宿主机成了成员之后局部平面算。
func TestServiceRefsNeedPlanesTheOrganizationCanUse(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	other := h.otherOrg(t)
	lanB := h.privateNetwork(t, other)
	nodeID := h.org*1000 + 6
	h.dir.setNode(nodeID, NodeState{Name: "edge-6", NetworkID: lanB, Status: "active", Online: true})
	if _, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "tunnel", Hops: []Hop{{Kind: HopNode, NodeID: nodeID}}}); err == nil ||
		!strings.Contains(err.Error(), "cannot use") {
		t.Fatalf("a bridge must not start at a node on another organization's plane, got %v", err)
	}

	var hostID, local int64
	ip := fmt.Sprintf("198.18.%d.%d", h.org%200, 1+time.Now().UnixNano()%250)
	if err := h.db.QueryRowContext(ctx, `INSERT INTO hosts (key, ip) VALUES ('', $1::inet) RETURNING id`, ip).Scan(&hostID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRowContext(ctx, `INSERT INTO networks (key, kind, name, owner_host_id) VALUES ($1, 'local', $1, $2) RETURNING id`,
		fmt.Sprintf("local:host:%d", hostID), hostID).Scan(&local); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = h.db.ExecContext(c, `DELETE FROM organization_hosts WHERE host_id = $1`, hostID)
		_, _ = h.db.ExecContext(c, `DELETE FROM networks WHERE id = $1`, local)
		_, _ = h.db.ExecContext(c, `DELETE FROM hosts WHERE id = $1`, hostID)
	})
	reach := map[int64][]int64{1: {PublicNetworkID, lanB, local}}
	cut := func(org int64) []int64 {
		got, err := h.svc.ReachWithin(ctx, org, reach)
		if err != nil {
			t.Fatal(err)
		}
		return got[1]
	}
	if got := cut(h.org); !slices.Equal(got, []int64{PublicNetworkID}) {
		t.Fatalf("another organization's plane and a non-member host's local plane are cut, got %v", got)
	}
	if got := cut(other); !slices.Equal(got, []int64{PublicNetworkID, lanB}) {
		t.Fatalf("the owner keeps its own plane, got %v", got)
	}
	if got := cut(0); !slices.Equal(got, []int64{PublicNetworkID}) {
		t.Fatalf("the global scope only reaches the public plane, got %v", got)
	}
	if _, err := h.db.ExecContext(ctx, `INSERT INTO organization_hosts (organization_id, host_id, source, created_by_kind, created_by_id)
		VALUES ($1, $2, 'registered', 'user', 'test')`, h.org, hostID); err != nil {
		t.Fatal(err)
	}
	if got := cut(h.org); !slices.Equal(got, []int64{PublicNetworkID, local}) {
		t.Fatalf("a member host's local plane counts, got %v", got)
	}
}

// insertTestResource 在库里建一条资源行并登记到 h.dir（resource_routes 有 resources(id) 外键）。
func (h *harness) insertTestResource(t *testing.T, org int64, info ResourceInfo) int64 {
	t.Helper()
	if info.Kind == "" {
		info.Kind = "ssh"
	}
	if info.Status == "" {
		info.Status = "valid"
	}
	var id int64
	if err := h.db.QueryRowContext(context.Background(), `INSERT INTO resources (organization_id, kind, address, password, secret_sha256) VALUES ($1, $2, $3, 'pw', $4) RETURNING id`,
		org, info.Kind, info.Address, fmt.Sprintf("br-%d-%s", time.Now().UnixNano(), info.Address)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	info.ID = id
	info.OrganizationID = org
	h.dir.resources[id] = info
	return id
}

// TestServiceCopyBridgeToResourceCopiesALiveBridgesChain：给资源钉路由时复制的是网桥此刻的点链（库里存原始口令，返回脱敏），
// 本组织的与全局的网桥都行，别的组织的，已删除的与不存在的是 NotFoundError；复制的链按资源的组织校验引用。
func TestServiceCopyBridgeToResourceCopiesALiveBridgesChain(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	mine, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "mine", Hops: proxyHops("http://u:pw@198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	global, err := h.svc.Create(ctx, operatorActor, CreateInput{Name: "everyone", Hops: proxyHops("http://198.51.100.10:8080")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = h.db.ExecContext(context.Background(), `DELETE FROM bridges WHERE id = $1`, global.ID) })
	var other int64
	if err := h.db.QueryRowContext(ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, fmt.Sprintf("bridge-other-%d", time.Now().UnixNano())).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = h.db.ExecContext(context.Background(), `DELETE FROM organizations WHERE id = $1`, other)
	})
	myRes := h.insertTestResource(t, h.org, ResourceInfo{Kind: "mysql", Address: "10.0.0.5:3306"})
	otherRes := h.insertTestResource(t, other, ResourceInfo{Kind: "mysql", Address: "10.0.0.6:3306"})

	if hops, err := h.svc.CopyBridgeToResource(ctx, operatorActor, 0, myRes, mine.ID); err != nil || len(hops) != 1 || strings.Contains(hops[0].ProxyURL, "pw") {
		t.Fatalf("own bridge = %+v (%v), want redacted proxy hop", hops, err)
	}
	if raw, err := h.svc.store.resourceRoutesRaw(ctx, []int64{myRes}); err != nil || len(raw[myRes]) != 1 || raw[myRes][0].ProxyURL != "http://u:pw@198.51.100.9:8080" {
		t.Fatalf("stored raw route = %+v (%v), want unredacted proxy password in DB", raw, err)
	}
	if hops, err := h.svc.CopyBridgeToResource(ctx, operatorActor, 0, otherRes, global.ID); err != nil || len(hops) != 1 {
		t.Fatalf("a global bridge is usable by any organization, got %+v (%v)", hops, err)
	}
	var nf NotFoundError
	if _, err := h.svc.CopyBridgeToResource(ctx, operatorActor, 0, otherRes, mine.ID); !errors.As(err, &nf) {
		t.Fatalf("another organization's bridge = %v, want NotFoundError", err)
	}
	// 一条全局网桥经过本组织的登录：本组织能复制，别的组织不能（复制的链按资源的组织校验引用）。
	login := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.40:22"})
	borrowed, err := h.svc.Create(ctx, operatorActor, CreateInput{Name: fmt.Sprintf("borrowed-%d", h.org), Hops: []Hop{{Kind: HopResource, ResourceID: login}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = h.db.ExecContext(context.Background(), `DELETE FROM bridges WHERE id = $1`, borrowed.ID)
	})
	if _, err := h.svc.CopyBridgeToResource(ctx, operatorActor, 0, myRes, borrowed.ID); err != nil {
		t.Fatalf("the login's organization copies the global bridge, got %v", err)
	}
	var invalid InvalidError
	if _, err := h.svc.CopyBridgeToResource(ctx, operatorActor, 0, otherRes, borrowed.ID); !errors.As(err, &invalid) {
		t.Fatalf("another organization must not copy a chain through this organization's login, got %v", err)
	}
	if err := h.svc.Delete(ctx, operatorActor, 0, mine.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.CopyBridgeToResource(ctx, operatorActor, 0, myRes, mine.ID); !errors.As(err, &nf) {
		t.Fatalf("a deleted bridge = %v, want NotFoundError", err)
	}
}

// TestServicePinAndClearResourceRouteAndRebindOnMerge：钉在资源上的点链与网桥同一套规则（含不能经由自身），清空幂等，
// 资源归并时同时改写 resource_routes（继承，剪圈，经由自身清空）。
func TestServicePinAndClearResourceRouteAndRebindOnMerge(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	target := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.32:22"})
	login := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.30:22"})
	foreign := h.org*1000 + 9
	h.dir.resources[foreign] = ResourceInfo{ID: foreign, OrganizationID: h.org + 1, Kind: "ssh", Status: "valid", Address: "198.51.100.31:22"}

	if out, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, target, []Hop{{Kind: "telnet"}}); err == nil {
		t.Fatalf("an unknown kind must be refused, got %+v", out)
	}
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, target, nil); err == nil {
		t.Fatal("an empty chain must be refused")
	}
	if out, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, target, []Hop{{Kind: HopResource, ResourceID: login, Address: "198.51.100.30"}}); err != nil || len(out) != 1 || out[0].Address != "198.51.100.30:22" {
		t.Fatalf("a login of the organization = %+v (%v), want the normalized address", out, err)
	}
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, target, []Hop{{Kind: HopResource, ResourceID: foreign}}); err == nil {
		t.Fatal("another organization's login must be refused")
	}
	var invalid InvalidError
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, target, []Hop{{Kind: HopResource, ResourceID: target}}); !errors.As(err, &invalid) || invalid.Key != "bridge.routeThroughItself" {
		t.Fatalf("a route through the resource it is pinned on must be refused, got %v", err)
	}
	if err := h.svc.ClearResourceRoute(ctx, operatorActor, 0, target); err != nil {
		t.Fatal(err)
	}
	if routes, err := h.svc.ResourceRoutes(ctx, []int64{target}); err != nil || len(routes) != 0 {
		t.Fatalf("cleared route = %+v (%v), want empty", routes, err)
	}

	// 资源归并：drop 合并进 keep -> keep 继承 drop 的覆盖路由，via 引用 drop 改到 keep 并剪圈，keep 自身若经由 drop 则清空。
	keep := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.51:22"})
	drop := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.52:22"})
	via := h.insertTestResource(t, h.org, ResourceInfo{Kind: "mysql", Status: "valid", Address: "10.0.0.9:3306"})
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, drop, []Hop{{Kind: HopProxy, ProxyURL: "http://198.51.100.9:8080"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, via, []Hop{
		{Kind: HopResource, ResourceID: keep}, {Kind: HopResource, ResourceID: login}, {Kind: HopResource, ResourceID: drop},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.w.InTx(ctx, func(tx *journal.Tx) error {
		return h.svc.RebindResourceTx(ctx, tx, operatorActor, drop, keep)
	}); err != nil {
		t.Fatal(err)
	}
	routes, err := h.svc.ResourceRoutes(ctx, []int64{keep, drop, via})
	if err != nil {
		t.Fatal(err)
	}
	if len(routes[drop]) != 0 || len(routes[keep]) != 1 || routes[keep][0].Kind != HopProxy {
		t.Fatalf("keep must inherit drop's route and drop's must be gone, got keep=%+v drop=%+v", routes[keep], routes[drop])
	}
	if len(routes[via]) != 1 || routes[via][0].ResourceID != keep {
		t.Fatalf("via route loop must be cut to [keep], got %+v", routes[via])
	}

	// 留下的一条自己的路由经由被并掉的那条：改写后会经由自身，清空（不继承被并掉那条的路由）。
	keep2 := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.53:22"})
	drop2 := h.insertTestResource(t, h.org, ResourceInfo{Kind: "ssh", Status: "valid", Address: "198.51.100.54:22"})
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, drop2, []Hop{{Kind: HopProxy, ProxyURL: "http://198.51.100.9:8080"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.PinResourceRoute(ctx, operatorActor, 0, keep2, []Hop{{Kind: HopResource, ResourceID: login}, {Kind: HopResource, ResourceID: drop2}}); err != nil {
		t.Fatal(err)
	}
	if err := h.w.InTx(ctx, func(tx *journal.Tx) error {
		return h.svc.RebindResourceTx(ctx, tx, operatorActor, drop2, keep2)
	}); err != nil {
		t.Fatal(err)
	}
	if routes, err := h.svc.ResourceRoutes(ctx, []int64{keep2, drop2}); err != nil || len(routes[keep2]) != 0 || len(routes[drop2]) != 0 {
		t.Fatalf("a survivor whose route ran through the merged resource must have no route, got %+v (%v)", routes, err)
	}
}

// TestStrictDefaultLocksThePublicExit：默认网桥严格隔离时，组织内只能点名它自己与通向私网平面的网桥；只到公网（含只带宿主机 local 平面）
// 的点名被拒，会话也不能借测试从那里拨号。读不出网桥时不按同名全局网桥出网。
func TestStrictDefaultLocksThePublicExit(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	lan := h.privateNetwork(t, h.org)
	nodeID := h.org*1000 + 6
	h.dir.setNode(nodeID, NodeState{Name: "lan-6", NetworkID: lan, Status: "active", Online: true})
	add := func(name string, def bool, hops []Hop) Bridge {
		t.Helper()
		b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: name, IsDefault: def, Strict: def, Hops: hops})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	named := func(b Bridge) error {
		_, err := h.svc.FindNamed(ctx, h.org, b.Name)
		return err
	}
	other := add("other-exit", false, proxyHops("http://198.51.100.8:8080"))
	into := add("into-lan", false, []Hop{{Kind: HopNode, NodeID: nodeID}})
	if err := named(other); err != nil {
		t.Fatalf("without a strict default any bridge can be named, got %v", err)
	}
	// 会话把公网主机登记到私网平面，再据此建网桥：平面是私网，连接却走公网。
	vps := h.insertTestResource(t, h.org, ResourceInfo{Address: "203.0.113.7:22", NetworkID: lan})
	forged := add("forged", false, []Hop{{Kind: HopResource, ResourceID: vps}})
	behind := add("behind-tor", false, append(proxyHops("socks5h://org1:x@127.0.0.1:2"), Hop{Kind: HopResource, ResourceID: vps}))
	dead := add("dead-proxy", false, proxyHops("http://127.0.0.1:1"))
	h.svc.noteProxy(dead, errors.New("refused"))
	def := add("tor", true, proxyHops("socks5h://127.0.0.1:2"))
	for _, b := range []Bridge{def, into, behind} {
		if err := named(b); err != nil {
			t.Fatalf("naming %s: %v", b.Name, err)
		}
	}
	for _, b := range []Bridge{other, forged} {
		if err := named(b); !isInvalid(err, "bridge.strictExit") {
			t.Fatalf("%s opens another public exit and must be 400 bridge.strictExit, got %v", b.Name, err)
		}
	}
	h.dir.mu.Lock()
	h.dir.resources[vps] = ResourceInfo{ID: vps, OrganizationID: h.org, Kind: "ssh", Status: "valid", Address: "10.0.0.7:22", NetworkID: lan}
	h.dir.mu.Unlock()
	h.svc.EvictResource(vps)
	if err := named(forged); err != nil {
		t.Fatalf("a changed resource must be judged anew, got %v", err)
	}
	if _, err := h.svc.DialForOrg(ctx, h.org, "other-exit", "tcp", "198.51.100.1:80"); !isInvalid(err, "bridge.strictExit") {
		t.Fatalf("a container dialing over another public exit, got %v", err)
	}
	if _, err := h.svc.Test(ctx, sessionActor, h.org, other.ID, "198.51.100.1:80", false); !isInvalid(err, "bridge.strictExit") {
		t.Fatalf("a session testing a target over another public exit, got %v", err)
	}
	for _, tor := range []bool{true, false} {
		if _, err := h.svc.Test(ctx, sessionActor, h.org, other.ID, "", tor); !isInvalid(err, "bridge.strictExit") {
			t.Fatalf("a session testing another public exit without a target (tor %v), got %v", tor, err)
		}
	}
	// 中心不为不可点名的网桥检测代理：已有的检测结果随之清除。
	h.svc.checkProxies(ctx)
	if why := h.svc.proxyProblem(dead); why != "" {
		t.Fatalf("the proxy of a bridge no session may name was checked: %s", why)
	}

	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.svc.lookup(gone, h.org, "tor"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a failed read must stay an error, got %v", err)
	}
	h.svc.routes.invalidate()
	if pol, err := h.svc.OrgPolicy(gone, h.org); err == nil {
		t.Fatalf("an unreadable policy must be an error, got %+v", pol)
	}
}

// TestDeadEntryProxyMakesTheBridgeNotReady：入口代理不应答的网桥展示为未就绪并给出原因，不带目标的测试同样失败；代理恢复后测试通过即
// 恢复就绪。要求验证 Tor 时，出口不是 Tor 按失败返回。
func TestDeadEntryProxyMakesTheBridgeNotReady(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := t.Context()
	h.svc.AllowLoopbackExit = true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	b, err := h.svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "tor", Hops: proxyHops("socks5h://org1:x@" + addr)})
	if err != nil {
		t.Fatal(err)
	}
	h.svc.noteProxy(b, h.svc.checkProxy(ctx, b))
	if v, err := h.svc.Get(ctx, 0, b.ID); err != nil || v.Ready || !strings.Contains(v.Problem, addr) {
		t.Fatalf("a dead proxy: ready %v problem %q (%v)", v.Ready, v.Problem, err)
	}
	if res, err := h.svc.Test(ctx, operatorActor, 0, b.ID, "", false); err != nil || res.OK {
		t.Fatalf("a test without a target passed over a dead proxy: %+v (%v)", res, err)
	}

	if ln, err = net.Listen("tcp", addr); err != nil {
		t.Skipf("port %s was taken meanwhile: %v", addr, err)
	}
	defer ln.Close()
	proxy := &dialer.ProxyServer{Route: func(context.Context, string, string) (dialer.DialFunc, error) {
		return (&net.Dialer{}).DialContext, nil
	}}
	go func() { _ = proxy.Serve(ctx, ln) }()
	isTor := "false"
	tor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"IsTor":`+isTor+`,"IP":"192.0.2.1"}`)
	}))
	defer tor.Close()
	was := torCheckURL
	torCheckURL = tor.URL
	defer func() { torCheckURL = was }()
	if res, err := h.svc.Test(ctx, operatorActor, 0, b.ID, "", true); err != nil || res.OK || res.Tor == nil || !strings.Contains(res.Error, "192.0.2.1") {
		t.Fatalf("an exit that is not Tor: %+v (%v)", res, err)
	}
	if v, err := h.svc.Get(ctx, 0, b.ID); err != nil || !v.Ready || v.Problem != "" {
		t.Fatalf("an answering proxy: ready %v problem %q (%v)", v.Ready, v.Problem, err)
	}
	isTor = "true"
	if res, err := h.svc.Test(ctx, operatorActor, 0, b.ID, "", true); err != nil || !res.OK || !res.Tor.IsTor {
		t.Fatalf("a Tor exit: %+v (%v)", res, err)
	}
}
