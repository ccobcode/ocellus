package resource

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

// ---- 端口的替身 ----

type orgStub struct{ db *sql.DB }

func (o orgStub) Exists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := o.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// hostStub 记成员关系与地址到主机的映射; admit 决定闸门的结论, 默认按 members 放行 (引用是主机编号的十进制).
type hostStub struct {
	mu      sync.Mutex
	members map[[2]int64]bool
	byAddr  map[string]int64
	admit   func(ctx context.Context, tx *journal.Tx, org int64, ref string) (int64, string, error)
}

func (h *hostStub) IsMember(_ context.Context, org, hostID int64) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.members[[2]int64{org, hostID}], nil
}

func (h *hostStub) MemberByAddressTx(_ context.Context, _ *journal.Tx, org, _ int64, address string) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id := h.byAddr[address]; h.members[[2]int64{org, id}] {
		return id, nil
	}
	return 0, nil
}

func (h *hostStub) AdmitTx(ctx context.Context, tx *journal.Tx, _ journal.Actor, org, _ int64, ref, _ string) (int64, string, error) {
	return h.admit(ctx, tx, org, ref)
}

type mergeStub struct {
	merge func(from, to int64) error
}

func (m *mergeStub) MergingTx(_ context.Context, _ *journal.Tx, _ journal.Actor, from, to int64) error {
	if m.merge != nil {
		return m.merge(from, to)
	}
	return nil
}

// networkStub 记下推导平面的请求, 按 resolve 回答 (没设时: 明确给出的照用, 服务商接口为公网, 其余定不下来).
type networkStub struct {
	mu      sync.Mutex
	queries []NetworkQuery
	resolve func(NetworkQuery) int64
}

func (n *networkStub) ResolveTx(_ context.Context, _ *journal.Tx, _ journal.Actor, q NetworkQuery) (int64, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.queries = append(n.queries, q)
	switch {
	case n.resolve != nil:
		return n.resolve(q), nil
	case q.NetworkID > 0:
		return q.NetworkID, nil
	case q.Public:
		return 1, nil
	}
	return 0, nil
}

func (n *networkStub) take() []NetworkQuery {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.queries
	n.queries = nil
	return out
}

// ---- 夹具 ----

type fixture struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	w      *journal.Writer
	hosts  *hostStub
	nets   *networkStub
	merges *mergeStub
	svc    *Service
	org    int64
}

var operatorActor = journal.User("admin")

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL resource service test")
	}
	ctx := context.Background()
	db, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{t: t, ctx: ctx, db: db, w: journal.NewWriter(db, nil, nil), merges: &mergeStub{},
		nets: &networkStub{}}
	f.hosts = &hostStub{members: map[[2]int64]bool{}, byAddr: map[string]int64{}}
	f.hosts.admit = func(_ context.Context, _ *journal.Tx, org int64, ref string) (int64, string, error) {
		var id int64
		if _, err := fmt.Sscan(ref, &id); err != nil {
			return 0, "", err
		}
		if ok, _ := f.hosts.IsMember(ctx, org, id); !ok {
			return 0, "network.foreign", nil
		}
		return id, "", nil
	}
	f.svc = NewService(db, f.w, Deps{Organizations: orgStub{db}, Hosts: f.hosts, Networks: f.nets,
		MergeParticipants: []MergeParticipant{f.merges}})
	f.org = f.newOrg()
	return f
}

func (f *fixture) newOrg() int64 {
	f.t.Helper()
	var id int64
	name := fmt.Sprintf("resource-svc-%d", rand.Int64())
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, name).Scan(&id); err != nil {
		f.t.Fatalf("insert organization: %v", err)
	}
	f.t.Cleanup(func() { _, _ = f.db.ExecContext(context.Background(), `DELETE FROM organizations WHERE id = $1`, id) })
	return id
}

// newHost 建一台公网主机, member 为真时登记为 org 的成员 (只在替身里).
func (f *fixture) newHost(org int64, member bool) (int64, string) {
	f.t.Helper()
	ip := fmt.Sprintf("198.18.%d.%d", rand.IntN(256), 1+rand.IntN(254))
	var id int64
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO hosts (key, ip) VALUES ('', $1::inet)
		ON CONFLICT DO NOTHING RETURNING id`, ip).Scan(&id); err != nil {
		return f.newHost(org, member)
	}
	f.t.Cleanup(func() { _, _ = f.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id) })
	f.hosts.mu.Lock()
	f.hosts.byAddr[ip] = id
	if member {
		f.hosts.members[[2]int64{org, id}] = true
	}
	f.hosts.mu.Unlock()
	return id, ip
}

func (f *fixture) create(in NewInput) Result {
	f.t.Helper()
	if in.OrganizationID == 0 {
		in.OrganizationID = f.org
	}
	if in.Kind == "" {
		in.Kind = "ssh"
	}
	res, err := f.svc.Upsert(f.ctx, operatorActor, in)
	if err != nil {
		f.t.Fatalf("Upsert(%+v): %v", in, err)
	}
	return res
}

func (f *fixture) entries(id int64) []journal.Committed {
	f.t.Helper()
	got, err := f.w.Entries(f.ctx, journal.Query{Kind: journal.KindResource, EntityID: journal.ID(id)})
	if err != nil {
		f.t.Fatalf("journal entries: %v", err)
	}
	return got
}

// ops 是这条资源的流水操作词, 按编号排序.
func (f *fixture) ops(id int64) []journal.Op {
	var out []journal.Op
	for _, c := range f.entries(id) {
		out = append(out, c.Entry.Op)
	}
	return out
}

func (f *fixture) last(id int64) journal.Entry {
	f.t.Helper()
	got := f.entries(id)
	if len(got) == 0 {
		f.t.Fatalf("resource %d has no journal entry", id)
	}
	return got[len(got)-1].Entry
}

func fieldsOf(e journal.Entry) []string {
	var out []string
	list, _ := e.Detail["fields"].([]any)
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

func keyOf(err error) (int, string) {
	var e Error
	if !errors.As(err, &e) {
		return 0, ""
	}
	return e.Status, e.Key
}

func ptr[T any](v T) *T { return &v }

// ---- 创建 ----

func TestUpsertDedupsAcrossAllEntries(t *testing.T) {
	f := newFixture(t)
	hostID, ip := f.newHost(f.org, true)
	in := NewInput{Kind: "ssh", Address: ip + ":22", Username: "root", Password: "s3cret"}

	first := f.create(in) // 操作员: 主机由地址推出
	if !first.Created || idOf(first.Resource.HostID) != hostID {
		t.Fatalf("first create = %+v, want created and anchored to host %d", first, hostID)
	}
	tool := in
	tool.Host = fmt.Sprint(hostID)
	second := f.create(tool) // 会话: 主机引用经闸门
	backfill := in
	backfill.HostID = hostID
	backfill.Provenance = &Provenance{Method: "file"}
	third := f.create(backfill) // 补上来源方法
	if second.Created || third.Created || second.Resource.ID != first.Resource.ID || third.Resource.ID != first.Resource.ID {
		t.Fatalf("repeated creates = %+v / %+v, want the existing resource %d", second, third, first.Resource.ID)
	}
	if got := f.ops(first.Resource.ID); !slices.Equal(got, []journal.Op{journal.OpCreated, journal.OpUpdated}) {
		t.Fatalf("journal ops = %v, want created then the backfill", got)
	}
	if e := f.last(first.Resource.ID); !slices.Equal(fieldsOf(e), []string{"source_method"}) {
		t.Fatalf("backfill detail = %v", e.Detail)
	}
	// 再来一次什么都不写
	f.create(backfill)
	if n := len(f.entries(first.Resource.ID)); n != 2 {
		t.Fatalf("a dedup hit without new metadata recorded something: %d entries", n)
	}
	created := f.entries(first.Resource.ID)[0].Entry
	if created.Actor != operatorActor || created.Detail["host_id"] != float64(hostID) || created.OrganizationID != f.org {
		t.Fatalf("created entry = %+v", created)
	}
}

func TestUpsertConcurrentSameSecretCreatesOne(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	results := make([]Result, 6)
	errs := make([]error, 6)
	for i := range results {
		wg.Go(func() {
			results[i], errs[i] = f.svc.Upsert(f.ctx, operatorActor, NewInput{OrganizationID: f.org, Kind: "redis", Address: "203.0.113.9:6379", Password: "same"})
		})
	}
	wg.Wait()
	created := 0
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("Upsert: %v", errs[i])
		}
		if r.Created {
			created++
		}
		if r.Resource.ID != results[0].Resource.ID {
			t.Fatalf("concurrent creates returned different resources: %d and %d", r.Resource.ID, results[0].Resource.ID)
		}
	}
	if created != 1 {
		t.Fatalf("%d concurrent creates reported created, want exactly 1", created)
	}
}

func TestUpsertAdmitsToolHostAtomically(t *testing.T) {
	f := newFixture(t)
	hostID, _ := f.newHost(f.org, false)
	f.hosts.admit = func(ctx context.Context, tx *journal.Tx, org int64, _ string) (int64, string, error) {
		_, err := tx.ExecContext(ctx, `INSERT INTO organization_hosts (organization_id, host_id, source, created_by_kind, created_by_id)
			VALUES ($1, $2, 'registered', 'user', 'test')`, org, hostID)
		return hostID, "", err
	}
	// 平面解析返回不存在的外键编号: 插入资源时失败, 前面的入组织写入必须随事务一起回滚.
	f.nets.resolve = func(NetworkQuery) int64 { return 1 << 50 }
	_, err := f.svc.Upsert(f.ctx, journal.Session(7, 0, ""), NewInput{OrganizationID: f.org, Kind: "ssh", Address: "x", Host: "h"})
	if err == nil {
		t.Fatal("Upsert with a missing network FK succeeded")
	}
	var n int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM organization_hosts WHERE organization_id = $1 AND host_id = $2`, f.org, hostID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("the admitted membership survived the failed create (%d rows)", n)
	}
	var resources int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM resources WHERE organization_id = $1`, f.org).Scan(&resources); err != nil || resources != 0 {
		t.Fatalf("resources after the failed create = %d, %v", resources, err)
	}
}

func TestUpsertExcludedHostSkipped(t *testing.T) {
	f := newFixture(t)
	f.hosts.admit = func(context.Context, *journal.Tx, int64, string) (int64, string, error) { return 0, "excluded", nil }
	res, err := f.svc.Upsert(f.ctx, journal.Session(9, 3, "task:t1:1"), NewInput{OrganizationID: f.org, Kind: "mysql",
		Address: "db.example.test:3306", Username: "app", Password: "pw", Host: "db.example.test", BasisRefs: []string{"l3", " l3 "}})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if !res.Created || res.Resource.HostID != nil || !slices.Equal(res.Skipped, []Skip{{Ref: "db.example.test", Reason: "excluded"}}) {
		t.Fatalf("Upsert = %+v, want stored without a host and the ref skipped", res)
	}
	e := f.last(res.Resource.ID)
	skipped, _ := e.Detail["skipped"].([]any)
	refs, _ := e.Detail["refs"].(map[string]any)
	if e.Op != journal.OpCreated || len(skipped) != 1 || fmt.Sprint(refs["basis"]) != "[l3]" || e.Actor.Label != "task:t1:1" {
		t.Fatalf("created entry = %+v", e)
	}
}

func TestUpsertRejectsMissingOrgAndNonMemberHost(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Upsert(f.ctx, operatorActor, NewInput{OrganizationID: 1 << 50, Kind: "ssh"})
	if status, key := keyOf(err); status != http.StatusNotFound || key != "organization.notFound" {
		t.Fatalf("Upsert in a missing organization = %v, want 404 organization.notFound", err)
	}
	_, err = f.svc.Upsert(f.ctx, operatorActor, NewInput{OrganizationID: f.org, Kind: "ssh", HostID: 1 << 50})
	if _, key := keyOf(err); key != "resource.hostNotMember" {
		t.Fatalf("Upsert with a non-member host = %v, want resource.hostNotMember", err)
	}
}

func TestUpsertAnchorsOnlyHostAddresses(t *testing.T) {
	f := newFixture(t)
	hostID, ip := f.newHost(f.org, true)
	_, foreignIP := f.newHost(f.newOrg(), true)
	cases := []struct {
		kind, address string
		want          int64
	}{
		{"postgresql", ip + ":5432", hostID},
		{"ssh", ip, hostID},
		{"redis", "redis://" + ip + ":6379", hostID},
		{"aws", ip, 0},   // 云资源的地址是服务端点
		{"other", ip, 0}, // other 不锚定
		{"mysql", "127.0.0.1:3306", 0},
		{"mysql", foreignIP + ":3306", 0}, // 不是本组织成员
	}
	for _, c := range cases {
		res := f.create(NewInput{Kind: c.kind, Address: c.address, Password: c.kind + c.address})
		if got := idOf(res.Resource.HostID); got != c.want {
			t.Errorf("%s %s anchored to %d, want %d", c.kind, c.address, got, c.want)
		}
	}
}

func TestUpsertTombstoneKeepsDeletedSecretAway(t *testing.T) {
	f := newFixture(t)
	in := NewInput{Kind: "ssh", Address: "203.0.113.20:22", Username: "ops", Password: "old-key"}
	first := f.create(in)
	if err := f.svc.Delete(f.ctx, operatorActor, 0, first.Resource.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	backfill := in
	backfill.Provenance = &Provenance{Method: "file", ResourceID: 0}
	backfill.RespectTombstone = true
	res := f.create(backfill)
	if !res.Tombstone || res.Created || res.Resource.ID != 0 {
		t.Fatalf("backfill of a deleted secret = %+v, want a tombstone hit", res)
	}
	// 会话即便带来源指针 (不设 RespectTombstone) 也可以重新登记已删除的密钥.
	sessionWithProv := in
	sessionWithProv.Provenance = &Provenance{Method: "manual"}
	if again := f.create(sessionWithProv); !again.Created || again.Resource.ID == first.Resource.ID {
		t.Fatalf("explicit create with provenance of a deleted secret = %+v, want a new resource", again)
	}
}

func TestUpsertNormalizesDefaultPortsAndBackfillsEmptyFields(t *testing.T) {
	f := newFixture(t)
	hostID, ip := f.newHost(f.org, true)
	lanA, lanB := f.newNetwork(f.org), f.newNetwork(f.org)

	// 默认端口规范化: 裸 IP 与带默认端口命中同一身份; 第二个请求按空缺单调补齐元信息与 basis_refs.
	first := f.create(NewInput{Kind: "ssh", Address: ip, Username: "ops", Password: "pw", NetworkID: lanA})
	if !first.Created || first.Resource.Address != ip+":22" {
		t.Fatalf("first create = %+v, want normalized %s:22", first, ip)
	}
	second := f.create(NewInput{
		Kind: "ssh", Address: ip + ":22", Username: "ops", Password: "pw", NetworkID: lanA,
		HostID: hostID, Title: "Bastion", Summary: "root access", Source: "/etc/ssh", BasisRefs: []string{"l7"},
	})
	if second.Created || second.Resource.ID != first.Resource.ID || second.Resource.Title != "Bastion" || second.Resource.Summary != "root access" || second.Resource.Source != "/etc/ssh" {
		t.Fatalf("normalized duplicate = %+v, want idempotent backfill on %d", second, first.Resource.ID)
	}
	e := f.last(first.Resource.ID)
	if refs, _ := e.Detail["refs"].(map[string]any); fmt.Sprint(refs["basis"]) != "[l7]" {
		t.Fatalf("idempotent hit journal = %+v, want basis [l7]", e)
	}

	// 不同平面上相同地址与密钥是两条独立资源.
	otherPlane := f.create(NewInput{Kind: "ssh", Address: ip, Username: "ops", Password: "pw", NetworkID: lanB})
	if !otherPlane.Created || otherPlane.Resource.ID == first.Resource.ID {
		t.Fatalf("same credential on another plane = %+v, want a distinct resource", otherPlane)
	}

	// 本机回环的各种写法 (localhost, ::1, 127.0.0.1, 带不带端口) 是同一个端点: 写成 127.0.0.1 并命中同一身份.
	localName := f.create(NewInput{Kind: "mysql", Address: "localhost", Username: "root", Password: "db", NetworkID: lanA})
	if !localName.Created || localName.Resource.Address != "127.0.0.1:3306" {
		t.Fatalf("localhost = %+v, want 127.0.0.1:3306", localName.Resource)
	}
	for _, spelling := range []string{"127.0.0.1", "LOCALHOST:3306", "[::1]:3306", "::1"} {
		if got := f.create(NewInput{Kind: "mysql", Address: spelling, Username: "root", Password: "db", NetworkID: lanA}); got.Created || got.Resource.ID != localName.Resource.ID {
			t.Fatalf("%s = %+v, want the same resource %d", spelling, got.Resource, localName.Resource.ID)
		}
	}
	// IP 写成标准形式 (IPv4 映射的 IPv6 写回 IPv4, IPv6 写成压缩形式), 主机名写成小写.
	for spelling, want := range map[string]string{"::ffff:10.0.0.7": "10.0.0.7:5432", "[2001:db8:0:0:0:0:0:9]:5432": "[2001:db8::9]:5432",
		"DB.Example.TEST": "db.example.test:5432"} {
		if got := f.create(NewInput{Kind: "postgresql", Address: spelling, Username: "app", Password: "db", NetworkID: lanA}); got.Resource.Address != want {
			t.Fatalf("%s = %s, want %s", spelling, got.Resource.Address, want)
		}
	}
}

// TestUpsertAdoptsTheTwinWhosePlaneIsUndecided: 除平面外身份相同的资源, 一边平面没定一边定了时是同一条: 给出平面的创建认下没定平面的
// 那条并补上平面; 没给平面的创建认下恰好一条定了平面的; 两个平面各有一条时说不清, 另建一条.
func TestUpsertAdoptsTheTwinWhosePlaneIsUndecided(t *testing.T) {
	f := newFixture(t)
	lanA, lanB := f.newNetwork(f.org), f.newNetwork(f.org)
	in := NewInput{Kind: "mysql", Address: "10.9.9.9:3306", Username: "app", Password: "pw"}
	unplaced := f.create(in).Resource
	if unplaced.NetworkID != nil {
		t.Fatalf("fixture: %+v must have no plane", unplaced)
	}
	onA := in
	onA.NetworkID = lanA
	if got := f.create(onA); got.Created || got.Resource.ID != unplaced.ID || idOf(got.Resource.NetworkID) != lanA {
		t.Fatalf("placed create = %+v, want %d adopted onto plane %d", got.Resource, unplaced.ID, lanA)
	}
	if e := f.last(unplaced.ID); !slices.Equal(fieldsOf(e), []string{"network_id"}) {
		t.Fatalf("adoption journal = %+v, want fields [network_id]", e)
	}
	if got := f.create(in); got.Created || got.Resource.ID != unplaced.ID {
		t.Fatalf("unplaced create = %+v, want the only placed twin %d", got.Resource, unplaced.ID)
	}
	onB := in
	onB.NetworkID = lanB
	other := f.create(onB)
	if !other.Created || other.Resource.ID == unplaced.ID {
		t.Fatalf("the same credential on another plane = %+v, want a distinct resource", other.Resource)
	}
	if got := f.create(in); !got.Created || got.Resource.NetworkID != nil {
		t.Fatalf("an unplaced create with twins on two planes = %+v, want a new unplaced resource", got.Resource)
	}
}

func TestUpsertProvenanceMustBeInOrganization(t *testing.T) {
	f := newFixture(t)
	other := f.newOrg()
	parent, err := f.svc.Upsert(f.ctx, operatorActor, NewInput{OrganizationID: other, Kind: "ssh", Address: "p"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Upsert(f.ctx, operatorActor, NewInput{OrganizationID: f.org, Kind: "mysql", Provenance: &Provenance{ResourceID: parent.Resource.ID}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Upsert from another organization's resource = %v, want invalid", err)
	}
	mine := f.create(NewInput{Address: "q"})
	srcHost, _ := f.newHost(f.org, true)
	child := f.create(NewInput{Kind: "mysql", Address: "r", Provenance: &Provenance{Method: "env", HostID: srcHost, ResourceID: mine.Resource.ID}})
	e := f.last(child.Resource.ID)
	if e.Detail["source_method"] != "env" || e.Detail["source_resource_id"] != float64(mine.Resource.ID) || e.Detail["source_host_id"] != float64(srcHost) {
		t.Fatalf("created detail = %v", e.Detail)
	}
}

// ---- 更新 ----

func TestUpdateNoopWritesNothing(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Title: "Bastion", Address: "203.0.113.30:22", Password: "pw", Extra: map[string]any{"port": 22}}).Resource
	time.Sleep(20 * time.Millisecond)
	got, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Title: ptr(" Bastion "), Password: ptr("pw"), Extra: map[string]any{"port": 22}, Status: ptr("valid")})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !got.UpdatedAt.Equal(c.UpdatedAt) || len(f.entries(c.ID)) != 1 {
		t.Fatalf("a no-op patch wrote: updated_at %v -> %v, %d entries", c.UpdatedAt, got.UpdatedAt, len(f.entries(c.ID)))
	}
}

func TestUpdatePatchKeepsSecretExtraKeys(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Address: "203.0.113.31:22", Password: "key", Extra: map[string]any{"passphrase": "pp", "port": float64(22)}}).Resource
	if c.Extra["passphrase"] != nil || !slices.Equal(c.SecretFields, []string{"password", "passphrase"}) {
		t.Fatalf("created read = %+v, want the passphrase redacted and listed", c)
	}
	// 客户端回传读到的 extra (没有密钥键) 并改一个键
	got, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Extra: map[string]any{"port": float64(2222), "user_hint": "ops"}})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got.Extra["port"] != float64(2222) || got.Extra["passphrase"] != nil {
		t.Fatalf("updated read extra = %v", got.Extra)
	}
	v, err := f.svc.Secret(f.ctx, c.ID)
	if err != nil || v.Extra["passphrase"] != "pp" || v.Extra["user_hint"] != "ops" {
		t.Fatalf("stored extra after a partial patch = %v, %v", v.Extra, err)
	}
	if e := f.last(c.ID); !slices.Equal(fieldsOf(e), []string{"extra"}) {
		t.Fatalf("partial extra patch fields = %v", fieldsOf(e))
	}
	// null 删键; 密钥键的变化记作 secret
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Extra: map[string]any{"passphrase": nil}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.svc.Secret(f.ctx, c.ID); v.Extra["passphrase"] != nil {
		t.Fatalf("null did not delete the key: %v", v.Extra)
	}
	if e := f.last(c.ID); !slices.Equal(fieldsOf(e), []string{"secret"}) {
		t.Fatalf("secret extra change fields = %v", fieldsOf(e))
	}
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Extra: map[string]any{"session_token": 5}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a non-string secret extra key = %v, want invalid", err)
	}
}

func TestUpdateToDuplicateIdentityIs409(t *testing.T) {
	f := newFixture(t)
	a := f.create(NewInput{Address: "203.0.113.40:22", Username: "a", Password: "same"}).Resource
	b := f.create(NewInput{Address: "203.0.113.40:22", Username: "b", Password: "same"}).Resource
	_, _, err := f.svc.Update(f.ctx, operatorActor, 0, b.ID, Patch{Username: ptr("a")})
	var e Error
	if !errors.As(err, &e) || e.Status != http.StatusConflict || e.Key != "resource.duplicate" || e.Args["id"] != a.ID || !errors.Is(err, ErrConflict) {
		t.Fatalf("Update to a duplicate identity = %v, want 409 resource.duplicate naming %d", err, a.ID)
	}
	if got, _ := f.svc.Get(f.ctx, 0, b.ID); got.Username != "b" || len(f.entries(b.ID)) != 1 {
		t.Fatalf("the rejected update left changes: %+v", got)
	}
}

// 改平面撞上目标平面里身份相同的资源时同样 409, 什么也不改.
func TestUpdateNetworkToADuplicateIdentityIs409(t *testing.T) {
	f := newFixture(t)
	lanA, lanB := f.newNetwork(f.org), f.newNetwork(f.org)
	a := f.create(NewInput{Address: "203.0.113.41:22", Username: "a", Password: "same", NetworkID: lanA}).Resource
	b := f.create(NewInput{Address: "203.0.113.41:22", Username: "a", Password: "same", NetworkID: lanB}).Resource
	if a.ID == b.ID {
		t.Fatalf("fixture: the same credential on two planes must be two resources")
	}
	_, _, err := f.svc.Update(f.ctx, operatorActor, 0, b.ID, Patch{NetworkID: ptr(lanA)})
	var e Error
	if !errors.As(err, &e) || e.Status != http.StatusConflict || e.Key != "resource.duplicate" || e.Args["id"] != a.ID {
		t.Fatalf("moving onto a plane that holds the same identity = %v, want 409 resource.duplicate naming %d", err, a.ID)
	}
	if got, _ := f.svc.Get(f.ctx, 0, b.ID); idOf(got.NetworkID) != lanB || len(f.entries(b.ID)) != 1 {
		t.Fatalf("the rejected update left changes: %+v", got)
	}
}

func TestUpdateJournalsChangedFieldsOnly(t *testing.T) {
	f := newFixture(t)
	hostID, ip := f.newHost(f.org, true)
	c := f.create(NewInput{Address: "203.0.113.60:22", Password: "pw"}).Resource
	got, _, err := f.svc.Update(f.ctx, journal.Session(5, 2, "task:t2:1"), f.org, c.ID, Patch{
		Password: ptr("rotated"), Status: ptr("invalid"), Address: ptr(ip + ":22"), Title: ptr(c.Title)})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if idOf(got.HostID) != hostID {
		t.Fatalf("an address change did not re-anchor: host %v, want %d", got.HostID, hostID)
	}
	e := f.last(c.ID)
	if !slices.Equal(fieldsOf(e), []string{"address", "status", "secret", "host_id"}) || e.Actor.Kind != journal.ActorSession {
		t.Fatalf("update entry = %+v", e)
	}
	if st, _ := e.Detail["status"].(map[string]any); st["from"] != "valid" || st["to"] != "invalid" {
		t.Fatalf("status detail = %v", e.Detail["status"])
	}
	// 范围外的组织看不到它
	if _, _, err := f.svc.Update(f.ctx, operatorActor, f.newOrg(), c.ID, Patch{Title: ptr("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update outside the scope = %v, want not found", err)
	}
	got, _, err = f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{HostID: ptr(int64(0))})
	if err != nil || got.HostID != nil {
		t.Fatalf("clearing host = %+v, %v", got, err)
	}
}

// ---- 校验结果 ----

func TestRecordVerificationUnchangedWritesNothing(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Address: "203.0.113.70:22", Password: "pw", Summary: "root shell"}).Resource
	v, _ := f.svc.Secret(f.ctx, c.ID)
	current, err := f.svc.RecordVerification(f.ctx, operatorActor, c.ID, Verification{Valid: true, Summary: "other", Fingerprint: v.Fingerprint})
	if err != nil || !current {
		t.Fatalf("RecordVerification = %v, %v", current, err)
	}
	if n := len(f.entries(c.ID)); n != 1 {
		t.Fatalf("an unchanged verification recorded %d entries", n)
	}
	hostID, _ := f.newHost(f.org, true)
	actor := journal.System("probe:9")
	if _, err := f.svc.RecordVerification(f.ctx, actor, c.ID, Verification{Valid: false, HostID: hostID, Fingerprint: v.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	e := f.last(c.ID)
	if !slices.Equal(fieldsOf(e), []string{"status", "host_id"}) || e.Actor != actor {
		t.Fatalf("verification entry = %+v", e)
	}
	// 同一结果重报: 空操作
	if _, err := f.svc.RecordVerification(f.ctx, actor, c.ID, Verification{Valid: false, HostID: hostID, Fingerprint: v.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.entries(c.ID)); n != 2 {
		t.Fatalf("a repeated verification recorded: %d entries", n)
	}
}

func TestRecordVerificationIgnoresRotatedSecret(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Address: "203.0.113.71:22", Password: "pw"}).Resource
	v, _ := f.svc.Secret(f.ctx, c.ID)
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Password: ptr("rotated")}); err != nil {
		t.Fatal(err)
	}
	current, err := f.svc.RecordVerification(f.ctx, operatorActor, c.ID, Verification{Valid: false, Fingerprint: v.Fingerprint})
	if err != nil || current {
		t.Fatalf("RecordVerification after rotation = %v, %v, want stale", current, err)
	}
	if got, _ := f.svc.Get(f.ctx, 0, c.ID); got.Status != "valid" {
		t.Fatalf("a stale verification changed the status to %s", got.Status)
	}
	if err := f.svc.Delete(f.ctx, operatorActor, 0, c.ID); err != nil {
		t.Fatal(err)
	}
	if current, err := f.svc.RecordVerification(f.ctx, operatorActor, c.ID, Verification{Valid: false, Fingerprint: v.Fingerprint}); err != nil || current {
		t.Fatalf("RecordVerification on a deleted resource = %v, %v", current, err)
	}
}

// ---- 参与方 ----

func TestRebindHostJournalsLiveRows(t *testing.T) {
	f := newFixture(t)
	from, _ := f.newHost(f.org, true)
	to, _ := f.newHost(f.org, true)
	live := f.create(NewInput{Address: "l", HostID: from, Provenance: &Provenance{HostID: from}}).Resource
	gone := f.create(NewInput{Address: "g", HostID: from}).Resource
	if err := f.svc.Delete(f.ctx, operatorActor, 0, gone.ID); err != nil {
		t.Fatal(err)
	}
	err := f.w.InTx(f.ctx, func(tx *journal.Tx) error {
		return f.svc.RebindHostsTx(f.ctx, tx, journal.System("merge"), map[int64]int64{from: to})
	})
	if err != nil {
		t.Fatalf("RebindHostsTx: %v", err)
	}
	var host, src, goneHost int64
	if err := f.db.QueryRowContext(f.ctx, `SELECT host_id, source_host_id FROM resources WHERE id = $1`, live.ID).Scan(&host, &src); err != nil || host != to || src != to {
		t.Fatalf("live resource after rebind = %d/%d, %v", host, src, err)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT host_id FROM resources WHERE id = $1`, gone.ID).Scan(&goneHost); err != nil || goneHost != to {
		t.Fatalf("deleted resource after rebind = %d, %v (history follows the merge)", goneHost, err)
	}
	e := f.last(live.ID)
	if !slices.Equal(fieldsOf(e), []string{"host_id", "source_host_id"}) || e.Detail["merged_from"] != float64(from) {
		t.Fatalf("rebind entry = %+v", e)
	}
	if got := f.ops(gone.ID); !slices.Equal(got, []journal.Op{journal.OpCreated, journal.OpDeleted}) {
		t.Fatalf("deleted resource journal = %v, want no rebind entry", got)
	}
}

// 平面归并后身份相同的资源并成编号小的那条: 子资源跟着走, 通知全部 MergeParticipants, 被并掉的行删掉 (不留墓碑),
// 记 deleted {merged_into}.
func TestRebindNetworkCollapsesDuplicateIdentities(t *testing.T) {
	f := newFixture(t)
	fromNet, toNet := f.newNetwork(f.org), f.newNetwork(f.org)
	fromHost, _ := f.newHost(f.org, true)
	toHost, _ := f.newHost(f.org, true)
	same := NewInput{Kind: "ssh", Address: "10.0.0.5:22", Username: "root", Password: "one-secret"}
	onFrom, onTo := same, same
	onFrom.HostID, onFrom.NetworkID = fromHost, fromNet
	onTo.HostID, onTo.NetworkID, onTo.Title = toHost, toNet, "Bastion"
	keep, drop := f.create(onFrom).Resource, f.create(onTo).Resource
	if keep.ID >= drop.ID {
		t.Fatalf("fixture: %d must be older than %d", keep.ID, drop.ID)
	}
	child := f.create(NewInput{Address: "child", Provenance: &Provenance{HostID: toHost, ResourceID: drop.ID}}).Resource

	var moved [][2]int64
	f.merges.merge = func(a, b int64) error { moved = append(moved, [2]int64{a, b}); return nil }
	f.nets.resolve = func(q NetworkQuery) int64 {
		if q.NetworkID > 0 {
			return q.NetworkID
		}
		return q.Current
	}
	err := f.w.InTx(f.ctx, func(tx *journal.Tx) error {
		if err := f.svc.RebindNetworkTx(f.ctx, tx, operatorActor, fromNet, toNet); err != nil {
			return err
		}
		return f.svc.RebindHostsTx(f.ctx, tx, operatorActor, map[int64]int64{fromHost: toHost})
	})
	if err != nil || !slices.Equal(moved, [][2]int64{{drop.ID, keep.ID}}) {
		t.Fatalf("RebindNetworkTx/RebindHostsTx = %v (participants: %v); want %d merged into %d", err, moved, drop.ID, keep.ID)
	}
	var rows int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM resources WHERE id = $1`, drop.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("the duplicate row = %d, %v; want it gone (no tombstone)", rows, err)
	}
	got, err := f.svc.Get(f.ctx, 0, keep.ID)
	if err != nil || idOf(got.HostID) != toHost || idOf(got.NetworkID) != toNet || got.Title != "Bastion" {
		t.Fatalf("the survivor = %+v, %v; want host %d, net %d and inherited title Bastion", got, err, toHost, toNet)
	}
	if c, err := f.svc.Get(f.ctx, 0, child.ID); err != nil || idOf(c.SourceResourceID) != keep.ID {
		t.Fatalf("the child = %+v, %v; want its source to be %d", c, err, keep.ID)
	}
	if e := f.last(drop.ID); e.Op != journal.OpDeleted || e.Detail["merged_into"] != float64(keep.ID) || e.Actor != operatorActor {
		t.Fatalf("journal of the duplicate = %+v", e)
	}
	if e := f.last(child.ID); !slices.Equal(fieldsOf(e), []string{"source_resource_id"}) || e.Detail["merged_resource"] != float64(drop.ID) {
		t.Fatalf("journal of the child = %+v", e)
	}
	// 同一份密钥之后再被抽到: 认到留下的那条, 不被墓碑挡掉.
	again := same
	again.HostID, again.NetworkID, again.Provenance, again.RespectTombstone = toHost, toNet, &Provenance{HostID: toHost}, true
	if res := f.create(again); res.Tombstone || res.Resource.ID != keep.ID {
		t.Fatalf("the same secret found again = %+v, want the survivor %d", res, keep.ID)
	}
}

// 主机归并让资源换了主机, 新主机的平面里已有身份相同的资源: 重推平面后并成编号小的一条.
func TestRebindHostsCollapsesIntoTheNewHostsPlane(t *testing.T) {
	f := newFixture(t)
	fromNet, toNet := f.newNetwork(f.org), f.newNetwork(f.org)
	fromHost, _ := f.newHost(f.org, true)
	toHost, _ := f.newHost(f.org, true)
	same := NewInput{Kind: "ssh", Address: "10.0.0.6:22", Username: "root", Password: "one-secret"}
	onTo, onFrom := same, same
	onTo.HostID, onTo.NetworkID = toHost, toNet
	onFrom.HostID, onFrom.NetworkID, onFrom.Title = fromHost, fromNet, "Bastion"
	keep, drop := f.create(onTo).Resource, f.create(onFrom).Resource
	if keep.ID >= drop.ID {
		t.Fatalf("fixture: %d must be older than %d", keep.ID, drop.ID)
	}
	f.nets.resolve = func(q NetworkQuery) int64 {
		switch {
		case q.NetworkID > 0:
			return q.NetworkID
		case q.HostID == toHost:
			return toNet
		case q.HostID == fromHost:
			return fromNet
		}
		return q.Current
	}
	var moved [][2]int64
	f.merges.merge = func(a, b int64) error { moved = append(moved, [2]int64{a, b}); return nil }
	if err := f.w.InTx(f.ctx, func(tx *journal.Tx) error {
		return f.svc.RebindHostsTx(f.ctx, tx, operatorActor, map[int64]int64{fromHost: toHost})
	}); err != nil || !slices.Equal(moved, [][2]int64{{drop.ID, keep.ID}}) {
		t.Fatalf("RebindHostsTx = %v (participants: %v); want %d merged into %d", err, moved, drop.ID, keep.ID)
	}
	if _, err := f.svc.Get(f.ctx, 0, drop.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the duplicate is still there: %v", err)
	}
	if got, err := f.svc.Get(f.ctx, 0, keep.ID); err != nil || idOf(got.HostID) != toHost || idOf(got.NetworkID) != toNet || got.Title != "Bastion" {
		t.Fatalf("the survivor = %+v, %v; want host %d, net %d and inherited title Bastion", got, err, toHost, toNet)
	}
}

// 启动对账给平面没定的资源推出平面, 那个平面里已有身份相同的资源: 并成编号小的一条.
func TestReconcileNetworksCollapsesIntoTheResolvedPlane(t *testing.T) {
	f := newFixture(t)
	lan := f.newNetwork(f.org)
	keep := f.create(NewInput{Kind: "mysql", Address: "10.4.4.5:3306", Username: "app", Password: "pw", NetworkID: lan}).Resource
	drop := f.create(NewInput{Kind: "mysql", Address: "10.4.4.5:3306", Username: "other", Password: "pw"}).Resource
	if drop.NetworkID != nil {
		t.Fatalf("fixture: %+v must have no plane", drop)
	}
	// 平面没定的同身份行 (Upsert 会认下, 这里直接写出存量里的样子).
	if _, err := f.db.ExecContext(f.ctx, `UPDATE resources SET username = 'app' WHERE id = $1`, drop.ID); err != nil {
		t.Fatal(err)
	}
	f.nets.resolve = func(q NetworkQuery) int64 {
		if q.OrganizationID == f.org {
			return lan
		}
		return q.Current
	}
	var moved [][2]int64
	f.merges.merge = func(a, b int64) error { moved = append(moved, [2]int64{a, b}); return nil }
	if _, err := f.svc.ReconcileNetworks(f.ctx, journal.System("startup")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(moved, [2]int64{drop.ID, keep.ID}) {
		t.Fatalf("merges = %v, want %d into %d", moved, drop.ID, keep.ID)
	}
	if _, err := f.svc.Get(f.ctx, 0, drop.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the unplaced twin is still there: %v", err)
	}
	if e := f.last(drop.ID); e.Op != journal.OpDeleted || e.Detail["merged_into"] != float64(keep.ID) {
		t.Fatalf("journal of the twin = %+v", e)
	}
}

// ---- 删除与取明文 ----

func TestDeleteClearsSecretsAndRecordsDeleted(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Title: "Jump", Address: "203.0.113.80:22", Password: "pw", Extra: map[string]any{"passphrase": "pp", "port": float64(22)}}).Resource
	if err := f.svc.Delete(f.ctx, operatorActor, 0, c.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var password, sha string
	var extra []byte
	if err := f.db.QueryRowContext(f.ctx, `SELECT password, secret_sha256, extra FROM resources WHERE id = $1`, c.ID).Scan(&password, &sha, &extra); err != nil {
		t.Fatal(err)
	}
	if password != "" || sha != secretHash("pw") || strings.Contains(string(extra), "passphrase") || !strings.Contains(string(extra), "port") {
		t.Fatalf("deleted row: password %q sha %q extra %s; want the secrets cleared and the digest kept", password, sha, extra)
	}
	e := f.last(c.ID)
	if e.Op != journal.OpDeleted || e.Detail["label"] != "Jump" {
		t.Fatalf("deleted entry = %+v", e)
	}
	if err := f.svc.Delete(f.ctx, operatorActor, 0, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v, want not found", err)
	}
}

func TestRevealJournalsBeforeReturningAndScopes(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Address: "203.0.113.90:22", Password: "pw", Extra: map[string]any{"session_token": "tok"}}).Resource
	if _, err := f.svc.Reveal(f.ctx, journal.Session(3, 0, ""), f.newOrg(), c.ID, "tool"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Reveal from another organization = %v, want not found", err)
	}
	if _, err := f.svc.Reveal(f.ctx, journal.Actor{}, 0, c.ID, "rest"); err == nil {
		t.Fatal("Reveal returned the secret although the journal entry could not be written")
	}
	if n := len(f.entries(c.ID)); n != 1 {
		t.Fatalf("failed reveals recorded %d entries", n)
	}
	v, err := f.svc.Reveal(f.ctx, journal.Session(3, 0, ""), f.org, c.ID, "tool")
	if err != nil || v.Password != "pw" || v.Extra["session_token"] != "tok" {
		t.Fatalf("Reveal = %+v, %v", v, err)
	}
	e := f.last(c.ID)
	if e.Op != journal.OpValueRead || e.Detail["via"] != "tool" || e.Actor.Kind != journal.ActorSession {
		t.Fatalf("value read entry = %+v", e)
	}
	if _, err := f.svc.Reveal(f.ctx, operatorActor, 0, c.ID, "rest"); err != nil {
		t.Fatal(err)
	}
	if got := f.ops(c.ID); !slices.Equal(got, []journal.Op{journal.OpCreated, journal.OpValueRead, journal.OpValueRead}) {
		t.Fatalf("journal = %v, want one value_read per read", got)
	}
}

// ---- 读取 ----

func TestListAndStubRedactSecretExtra(t *testing.T) {
	f := newFixture(t)
	c := f.create(NewInput{Kind: "alibaba-cloud", Username: "LTAI0000", Password: "sk", Extra: map[string]any{"session_token": "sts", "region": "cn-hangzhou"}}).Resource
	tokenOnly := f.create(NewInput{Kind: "aws", Username: "ASIA0000", Extra: map[string]any{"session_token": "sts2"}}).Resource
	page, err := f.svc.List(f.ctx, f.org, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(f.ctx, f.org, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.svc.Get(f.ctx, f.org, tokenOnly.ID)
	if err != nil {
		t.Fatal(err)
	}
	reads := append(page.Items, got, other)
	if len(page.Items) != 2 {
		t.Fatalf("list %d; want 2", len(page.Items))
	}
	for _, r := range reads {
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), "sts") || strings.Contains(string(raw), `"sk"`) {
			t.Fatalf("a read leaked a secret: %s", raw)
		}
		if !r.HasSecret {
			t.Fatalf("resource %d reads as having no secret: %+v", r.ID, r)
		}
	}
	if !slices.Equal(got.SecretFields, []string{"password", "session_token"}) || got.Extra["region"] != "cn-hangzhou" {
		t.Fatalf("Get = %+v", got)
	}
	if _, err := f.svc.Get(f.ctx, f.newOrg(), c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get outside the scope = %v", err)
	}
	if labels, err := f.svc.Labels(f.ctx, []int64{c.ID, 1 << 50}); err != nil || labels[c.ID] == "" || len(labels) != 1 {
		t.Fatalf("Labels = %v (%v)", labels, err)
	}
}

func TestJournalDetailNeverContainsSecret(t *testing.T) {
	f := newFixture(t)
	secrets := []string{"pw-AAAA", "pp-BBBB", "tok-CCCC", "pw-DDDD", "tok-EEEE"}
	c := f.create(NewInput{Address: "203.0.113.99:22", Password: secrets[0], Extra: map[string]any{"passphrase": secrets[1], "session_token": secrets[2]}}).Resource
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Password: ptr(secrets[3]), Extra: map[string]any{"session_token": secrets[4]}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Reveal(f.ctx, operatorActor, 0, c.ID, "rest"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(f.ctx, operatorActor, 0, c.ID); err != nil {
		t.Fatal(err)
	}
	entries := f.entries(c.ID)
	if len(entries) != 4 {
		t.Fatalf("%d entries, want created, updated, value_read, deleted", len(entries))
	}
	for _, e := range entries {
		raw, _ := json.Marshal(e.Entry.Detail)
		for _, s := range secrets {
			if strings.Contains(string(raw), s) {
				t.Fatalf("%s entry detail carries a secret: %s", e.Entry.Op, raw)
			}
		}
	}
	if got := fieldsOf(entries[1].Entry); !slices.Equal(got, []string{"secret"}) {
		t.Fatalf("secret rotation fields = %v, want [secret]", got)
	}
}

// newNetwork 建组织的一张私网, 测试推导的回答要落进有外键的列.
func (f *fixture) newNetwork(org int64) int64 {
	f.t.Helper()
	var id int64
	key := fmt.Sprintf("private:resource-svc-%d", rand.Int64())
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO networks (key, kind, name, organization_id) VALUES ($1, 'private', $1, $2) RETURNING id`,
		key, org).Scan(&id); err != nil {
		f.t.Fatalf("insert network: %v", err)
	}
	return id
}

// TestUpsertResolvesNetworkFromAddressHostAndSource: 登记时按地址的主机部分, 绑定的主机与读到它的主机推出平面, 写进行与流水;
// 服务商接口的资源按公网推.
func TestUpsertResolvesNetworkFromAddressHostAndSource(t *testing.T) {
	f := newFixture(t)
	lan := f.newNetwork(f.org)
	hostID, _ := f.newHost(f.org, true)
	sourceID, _ := f.newHost(f.org, true)
	f.nets.resolve = func(NetworkQuery) int64 { return lan }
	c := f.create(NewInput{Kind: "postgresql", Address: "postgres://10.0.0.5:5432/app", HostID: hostID, Password: "pw",
		Provenance: &Provenance{Method: "file", HostID: sourceID}}).Resource
	q := f.nets.take()
	if len(q) != 1 || q[0] != (NetworkQuery{OrganizationID: f.org, Address: "10.0.0.5", HostID: hostID}) {
		t.Fatalf("queries = %+v", q)
	}
	if idOf(c.NetworkID) != lan || f.last(c.ID).Detail["network_id"] != float64(lan) {
		t.Fatalf("network = %v, created entry = %+v", c.NetworkID, f.last(c.ID).Detail)
	}

	f.nets.resolve = nil
	api := f.create(NewInput{Kind: "openai", Password: "sk-x"}).Resource
	if q := f.nets.take(); len(q) != 1 || !q[0].Public || idOf(api.NetworkID) != 1 {
		t.Fatalf("API resource queries = %+v, network = %v", q, api.NetworkID)
	}
	unknown := f.create(NewInput{Kind: "mysql", Address: "10.9.9.9:3306", Password: "pw"}).Resource
	if unknown.NetworkID != nil {
		t.Fatalf("an undecidable address got network %d", *unknown.NetworkID)
	}
}

// TestUpdateRederivesNetworkOnlyWhenItsInputsChange: 改地址时重新推导 (不带眼下的平面), 给了平面时校验后照用, 改别的字段不推导.
func TestUpdateRederivesNetworkOnlyWhenItsInputsChange(t *testing.T) {
	f := newFixture(t)
	a, b := f.newNetwork(f.org), f.newNetwork(f.org)
	f.nets.resolve = func(NetworkQuery) int64 { return a }
	c := f.create(NewInput{Kind: "ssh", Address: "10.0.0.7:22", Password: "pw"}).Resource
	f.nets.take()

	title := "renamed"
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if q := f.nets.take(); len(q) != 0 {
		t.Fatalf("a title change derived the network: %+v", q)
	}

	// extra 里不参与推导的键改了, 平面不动 (操作员给的平面不丢); endpoint 改了才重推.
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Extra: map[string]any{"database": "app"}}); err != nil {
		t.Fatal(err)
	}
	if q := f.nets.take(); len(q) != 0 {
		t.Fatalf("an extra key outside the derivation derived the network: %+v", q)
	}
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Extra: map[string]any{"endpoint": "https://10.0.0.7:9000"}}); err != nil {
		t.Fatal(err)
	}
	if q := f.nets.take(); len(q) != 1 {
		t.Fatalf("an endpoint change must derive the network once, got %+v", q)
	}

	f.nets.resolve = func(NetworkQuery) int64 { return b }
	addr := "10.1.0.7:22"
	got, _, err := f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{Address: &addr})
	if err != nil {
		t.Fatal(err)
	}
	q := f.nets.take()
	if len(q) != 1 || q[0].Address != "10.1.0.7" || q[0].Current != 0 || idOf(got.NetworkID) != b ||
		!slices.Equal(fieldsOf(f.last(c.ID)), []string{"address", "network_id"}) {
		t.Fatalf("address change: queries %+v, network %v, entry %+v", q, got.NetworkID, f.last(c.ID))
	}

	f.nets.resolve = nil
	given := a
	got, _, err = f.svc.Update(f.ctx, operatorActor, 0, c.ID, Patch{NetworkID: &given})
	if err != nil {
		t.Fatal(err)
	}
	if q := f.nets.take(); len(q) != 1 || q[0].NetworkID != a || idOf(got.NetworkID) != a {
		t.Fatalf("given network: queries %+v, network %v", q, got.NetworkID)
	}
}

// TestRecordVerificationAnchorKeepsFittingNetwork: 校验锚定主机时带着眼下的平面推导, 配得上就留着.
func TestRecordVerificationAnchorKeepsFittingNetwork(t *testing.T) {
	f := newFixture(t)
	lan := f.newNetwork(f.org)
	f.nets.resolve = func(NetworkQuery) int64 { return lan }
	c := f.create(NewInput{Kind: "ssh", Address: "10.0.0.9:22", Password: "pw"}).Resource
	f.nets.take()
	v, _ := f.svc.Secret(f.ctx, c.ID)
	hostID, _ := f.newHost(f.org, true)
	f.nets.resolve = func(q NetworkQuery) int64 { return q.Current }
	if _, err := f.svc.RecordVerification(f.ctx, operatorActor, c.ID, Verification{Valid: true, HostID: hostID, Fingerprint: v.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	q := f.nets.take()
	if len(q) != 1 || q[0].HostID != hostID || q[0].Current != lan {
		t.Fatalf("anchor queries = %+v", q)
	}
	if !slices.Equal(fieldsOf(f.last(c.ID)), []string{"host_id"}) {
		t.Fatalf("a kept network was written again: %+v", f.last(c.ID))
	}
}

// TestUpsertRespectsTheTombstoneOfAPlaneTwin: 操作员在某个平面删掉的资源, 探针之后在没定平面的情况下再抽到它, 也不再建回来.
func TestUpsertRespectsTheTombstoneOfAPlaneTwin(t *testing.T) {
	f := newFixture(t)
	lan := f.newNetwork(f.org)
	gone := f.create(NewInput{Kind: "redis", Address: "10.7.7.7:6379", Password: "pw", NetworkID: lan}).Resource
	if err := f.svc.Delete(f.ctx, operatorActor, 0, gone.ID); err != nil {
		t.Fatal(err)
	}
	if res := f.create(NewInput{Kind: "redis", Address: "10.7.7.7:6379", Password: "pw", RespectTombstone: true}); !res.Tombstone || res.Created {
		t.Fatalf("an unplaced re-extraction of a deleted resource = %+v, want the tombstone respected", res)
	}
	if res := f.create(NewInput{Kind: "redis", Address: "10.7.7.7:6379", Password: "pw"}); !res.Created {
		t.Fatalf("an operator registering it again = %+v, want it created", res)
	}
}

// TestReconcileAddressesNormalizesAndCollapses: 启动对账把旧写法的地址改成规范写法: 与同平面已有资源撞上身份时并成编号小的一条,
// 墓碑也改写; 再跑一次什么也不写.
func TestReconcileAddressesNormalizesAndCollapses(t *testing.T) {
	f := newFixture(t)
	lan := f.newNetwork(f.org)
	legacy := f.create(NewInput{Kind: "mysql", Address: "10.1.1.1:3306", Username: "root", Password: "db", NetworkID: lan}).Resource
	alone := f.create(NewInput{Kind: "mysql", Address: "10.1.1.2:3306", Username: "ops", Password: "db", NetworkID: lan}).Resource
	tomb := f.create(NewInput{Kind: "mysql", Address: "10.1.1.3:3306", Username: "gone", Password: "db", NetworkID: lan}).Resource
	if err := f.svc.Delete(f.ctx, operatorActor, 0, tomb.ID); err != nil {
		t.Fatal(err)
	}
	for id, raw := range map[int64]string{legacy.ID: "localhost:3306", alone.ID: "::1", tomb.ID: "localhost"} {
		if _, err := f.db.ExecContext(f.ctx, `UPDATE resources SET address = $2 WHERE id = $1`, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	newer := f.create(NewInput{Kind: "mysql", Address: "127.0.0.1", Username: "root", Password: "db", NetworkID: lan}).Resource
	if newer.ID == legacy.ID {
		t.Fatalf("fixture: the legacy spelling must not match yet")
	}
	var moved [][2]int64
	f.merges.merge = func(a, b int64) error { moved = append(moved, [2]int64{a, b}); return nil }
	if _, err := f.svc.ReconcileAddresses(f.ctx, journal.System("startup")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(moved, [2]int64{newer.ID, legacy.ID}) {
		t.Fatalf("merges = %v, want %d into %d", moved, newer.ID, legacy.ID)
	}
	if got, err := f.svc.Get(f.ctx, 0, legacy.ID); err != nil || got.Address != "127.0.0.1:3306" {
		t.Fatalf("the survivor = %+v, %v; want 127.0.0.1:3306", got, err)
	}
	if got, err := f.svc.Get(f.ctx, 0, alone.ID); err != nil || got.Address != "127.0.0.1:3306" || !slices.Equal(fieldsOf(f.last(alone.ID)), []string{"address"}) {
		t.Fatalf("a lone legacy row = %+v, %v, entry %+v", got, err, f.last(alone.ID))
	}
	var tombAddr string
	if err := f.db.QueryRowContext(f.ctx, `SELECT address FROM resources WHERE id = $1`, tomb.ID).Scan(&tombAddr); err != nil || tombAddr != "127.0.0.1:3306" {
		t.Fatalf("the tombstone address = %q, %v", tombAddr, err)
	}
	before := len(f.entries(legacy.ID)) + len(f.entries(alone.ID))
	if _, err := f.svc.ReconcileAddresses(f.ctx, journal.System("startup")); err != nil {
		t.Fatal(err)
	}
	if n := len(f.entries(legacy.ID)) + len(f.entries(alone.ID)); n != before {
		t.Fatalf("a second reconcile wrote %d entries", n-before)
	}
}

// TestReconcileNetworksFillsOnlyUndecidedRows: 启动对账只推导平面为空的未删除行, 推出来的写上并记 updated, 再跑一次什么也不写.
func TestReconcileNetworksFillsOnlyUndecidedRows(t *testing.T) {
	f := newFixture(t)
	lan := f.newNetwork(f.org)
	c := f.create(NewInput{Kind: "mysql", Address: "10.4.4.4:3306", Password: "pw"}).Resource
	if c.NetworkID != nil {
		t.Fatalf("network = %d before the topology knew it", *c.NetworkID)
	}
	f.nets.resolve = func(NetworkQuery) int64 { return lan }
	if _, err := f.svc.ReconcileNetworks(f.ctx, journal.System("startup")); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(f.ctx, 0, c.ID)
	if err != nil || idOf(got.NetworkID) != lan || !slices.Equal(fieldsOf(f.last(c.ID)), []string{"network_id"}) {
		t.Fatalf("after reconcile: %+v, %v, entry %+v", got.NetworkID, err, f.last(c.ID))
	}
	before := len(f.entries(c.ID))
	if _, err := f.svc.ReconcileNetworks(f.ctx, journal.System("startup")); err != nil {
		t.Fatal(err)
	}
	if n := len(f.entries(c.ID)); n != before {
		t.Fatalf("a second reconcile wrote %d entries", n-before)
	}
}
