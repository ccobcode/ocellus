package finding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

func pgTypeIDs(p *[]int64) any { return pgtype.NewMap().SQLScanner(p) }

type orgStub struct{ db *sql.DB }

func (o orgStub) Exists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := o.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// assetStub 解析引用: "a<编号>" 是本组织的资产, "h<编号>" 是主机, "x<编号>" 是别的组织的资产 (略过, host.notMember), "skip" 命中排除规则;
// write 不为空时在调用方的事务里先执行它 (闸门的写入).
type assetStub struct {
	write func(ctx context.Context, tx *journal.Tx, org int64, ref string) error
}

func (a assetStub) ResolveRefTx(ctx context.Context, tx *journal.Tx, _ journal.Actor, org int64, ref string) (Ref, error) {
	if a.write != nil {
		if err := a.write(ctx, tx, org, ref); err != nil {
			return Ref{}, err
		}
	}
	if ref == "skip" {
		return Ref{Skipped: "excluded"}, nil
	}
	id, err := strconv.ParseInt(ref[1:], 10, 64)
	if err != nil {
		return Ref{}, fmt.Errorf("bad ref %q", ref)
	}
	switch ref[0] {
	case 'a':
		return Ref{AssetID: id}, nil
	case 'h':
		return Ref{HostID: id}, nil
	}
	return Ref{Skipped: "host.notMember"}, nil
}

type ruleStub map[string]bool

func (r ruleStub) HasRule(id string) bool { return r[id] }

type fixture struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	w      *journal.Writer
	assets *assetStub
	svc    *Service
	org    int64
}

var (
	operatorActor = journal.User("admin")
	sessionActor  = journal.Session(42, 3, "task:t1:1")
)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL finding service test")
	}
	ctx := context.Background()
	db, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{t: t, ctx: ctx, db: db, w: journal.NewWriter(db, nil, nil), assets: &assetStub{}}
	f.svc = NewService(db, f.w, Deps{Organizations: orgStub{db}, Assets: f.assets, Rules: ruleStub{"CVE-2024-0001": true}})
	f.org = f.newOrg()
	return f
}

func (f *fixture) newOrg() int64 {
	f.t.Helper()
	var id int64
	name := fmt.Sprintf("finding-svc-%d", rand.Int64())
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, name).Scan(&id); err != nil {
		f.t.Fatalf("insert organization: %v", err)
	}
	f.t.Cleanup(func() { _, _ = f.db.ExecContext(context.Background(), `DELETE FROM organizations WHERE id = $1`, id) })
	return id
}

func (f *fixture) create(actor journal.Actor, in NewInput) Finding {
	f.t.Helper()
	if in.Title == "" {
		in.Title = "SQL injection in login"
	}
	res, err := f.svc.Create(f.ctx, actor, f.org, in)
	if err != nil {
		f.t.Fatalf("Create(%+v): %v", in, err)
	}
	return res.Finding
}

func (f *fixture) entries(id int64) []journal.Entry {
	f.t.Helper()
	got, err := f.w.Entries(f.ctx, journal.Query{Kind: journal.KindFinding, EntityID: journal.ID(id)})
	if err != nil {
		f.t.Fatalf("journal entries: %v", err)
	}
	out := make([]journal.Entry, len(got))
	for i, c := range got {
		out[i] = c.Entry
	}
	return out
}

func (f *fixture) last(id int64) journal.Entry {
	f.t.Helper()
	got := f.entries(id)
	if len(got) == 0 {
		f.t.Fatalf("finding %d has no journal entry", id)
	}
	return got[len(got)-1]
}

func keyOf(err error) (int, string) {
	var e Error
	if !errors.As(err, &e) {
		return 0, ""
	}
	return e.Status, e.Key
}

func ptr[T any](v T) *T { return &v }

func ids(v any) []int64 {
	var out []int64
	list, _ := v.([]any)
	for _, x := range list {
		out = append(out, int64(x.(float64)))
	}
	return out
}

func strs(v any) []string {
	var out []string
	list, _ := v.([]any)
	for _, x := range list {
		out = append(out, x.(string))
	}
	return out
}

func TestCreateBySessionIsDraft(t *testing.T) {
	f := newFixture(t)
	fd := f.create(sessionActor, NewInput{Severity: "high", Category: "injection", AssetRefs: []string{"a5", "h7", "a5"},
		BasisRefs: []string{"l1"}, ConcludeRefs: []string{"h2"}})
	if fd.Status != "draft" || fd.Key != fmt.Sprintf("finding:%d", fd.ID) || !slices.Equal(fd.AssetIDs, []int64{5}) || !slices.Equal(fd.HostIDs, []int64{7}) {
		t.Fatalf("session create = %+v", fd)
	}
	var key string
	if err := f.db.QueryRowContext(f.ctx, `SELECT key FROM findings WHERE id = $1`, fd.ID).Scan(&key); err != nil || key != fd.Key {
		t.Fatalf("stored key = %q, %v", key, err)
	}
	e := f.last(fd.ID)
	refs, _ := e.Detail["refs"].(map[string]any)
	if e.Op != journal.OpCreated || e.Actor != sessionActor || e.Detail["status"] != "draft" || !slices.Equal(ids(e.Detail["asset_ids"]), []int64{5}) ||
		!slices.Equal(ids(e.Detail["host_ids"]), []int64{7}) || !slices.Equal(strs(refs["basis"]), []string{"l1"}) || !slices.Equal(strs(refs["concludes"]), []string{"h2"}) {
		t.Fatalf("created entry = %+v", e)
	}
	_, err := f.svc.Create(f.ctx, sessionActor, f.org, NewInput{Title: "x", Status: "confirmed"})
	if status, key := keyOf(err); status != http.StatusForbidden || key != "finding.transitionReserved" {
		t.Fatalf("session create as confirmed = %v, want 403", err)
	}
}

func TestCreateByOperatorDraftOrConfirmedOnly(t *testing.T) {
	f := newFixture(t)
	if fd := f.create(operatorActor, NewInput{}); fd.Status != "confirmed" || fd.Severity != "medium" || fd.Category != "other" {
		t.Fatalf("operator default create = %+v", fd)
	}
	if fd := f.create(operatorActor, NewInput{Status: "draft"}); fd.Status != "draft" {
		t.Fatalf("operator draft = %+v", fd)
	}
	if _, err := f.svc.Create(f.ctx, operatorActor, f.org, NewInput{Title: "x", Status: "fixed"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("operator create as fixed = %v, want invalid", err)
	}
	if _, err := f.svc.Create(f.ctx, operatorActor, 0, NewInput{OrganizationID: 1 << 50, Title: "x"}); func() bool { s, k := keyOf(err); return s != 404 || k != "organization.notFound" }() {
		t.Fatalf("create in a missing organization = %v", err)
	}
	if _, err := f.svc.Create(f.ctx, operatorActor, f.org, NewInput{OrganizationID: f.newOrg(), Title: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("create outside the scope = %v, want invalid", err)
	}
}

func TestCreateAndUpdateCheckRule(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.Create(f.ctx, operatorActor, f.org, NewInput{Title: "x", ExpkitRuleID: "missing"}); func() bool { _, k := keyOf(err); return k != "finding.ruleNotInstalled" }() {
		t.Fatalf("create with a missing rule = %v", err)
	}
	fd := f.create(operatorActor, NewInput{ExpkitRuleID: "CVE-2024-0001"})
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, fd.ID, Patch{ExpkitRuleID: ptr("missing")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("update to a missing rule = %v, want invalid", err)
	}
	// 规则后来被删: 不改这个字段的更新照常
	f.svc.deps.Rules = ruleStub{}
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, fd.ID, Patch{Summary: ptr("still here"), ExpkitRuleID: ptr("CVE-2024-0001")}); err != nil {
		t.Fatalf("update keeping a removed rule = %v", err)
	}
}

// TestCreateSkipsForeignAssetID: 别的组织的资产编号同别的不可入引用一样略过并说明, 漏洞照常落库.
func TestCreateSkipsForeignAssetID(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.Create(f.ctx, operatorActor, f.org, NewInput{Title: "x", AssetRefs: []string{"a1", "x9"}})
	if err != nil || !slices.Equal(res.Skipped, []Skip{{Ref: "x9", Reason: "host.notMember"}}) || !slices.Equal(res.Finding.AssetIDs, []int64{1}) {
		t.Fatalf("create with a foreign asset = %+v, %v; want it saved with x9 skipped", res, err)
	}
}

func TestCreateRefsAreAtomic(t *testing.T) {
	f := newFixture(t)
	var hostID int64
	ip := fmt.Sprintf("198.19.%d.%d", rand.IntN(256), 1+rand.IntN(254))
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO hosts (key, ip) VALUES ('', $1::inet) RETURNING id`, ip).Scan(&hostID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID) })
	f.assets.write = func(ctx context.Context, tx *journal.Tx, org int64, ref string) error {
		if ref != "h1" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO organization_hosts (organization_id, host_id, source, created_by_kind, created_by_id)
			VALUES ($1, $2, 'registered', 'session', '42')`, org, hostID)
		return err
	}
	if _, err := f.svc.Create(f.ctx, sessionActor, f.org, NewInput{Title: "x", AssetRefs: []string{"h1", "h?"}}); err == nil {
		t.Fatal("create with a malformed reference after an admitted host succeeded")
	}
	var n int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM organization_hosts WHERE organization_id = $1`, f.org).Scan(&n); err != nil || n != 0 {
		t.Fatalf("memberships after the rolled back create = %d, %v", n, err)
	}
}

func TestCreateSkipsExcludedRefs(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.Create(f.ctx, sessionActor, f.org, NewInput{Title: "x", AssetRefs: []string{"skip", "a3"}})
	if err != nil || !slices.Equal(res.Skipped, []Skip{{Ref: "skip", Reason: "excluded"}}) || !slices.Equal(res.Finding.AssetIDs, []int64{3}) {
		t.Fatalf("Create = %+v, %v", res, err)
	}
	if sk, _ := f.last(res.Finding.ID).Detail["skipped"].([]any); len(sk) != 1 {
		t.Fatalf("created entry skipped = %v", sk)
	}
}

// 流转表的全部状态对 x 两种发起人.
func TestTransitionTable(t *testing.T) {
	operatorOnly := map[[2]string]bool{}
	sessionToo := map[[2]string]bool{{"draft", "confirmed"}: true, {"draft", "false_positive"}: true}
	for _, p := range [][2]string{
		{"confirmed", "dispatched"}, {"confirmed", "fixed"}, {"confirmed", "accepted"}, {"confirmed", "false_positive"},
		{"dispatched", "confirmed"}, {"dispatched", "retesting"}, {"dispatched", "fixed"}, {"dispatched", "accepted"}, {"dispatched", "false_positive"},
		{"retesting", "dispatched"}, {"retesting", "fixed"}, {"retesting", "accepted"}, {"retesting", "false_positive"},
		{"fixed", "confirmed"}, {"fixed", "retesting"},
		{"accepted", "confirmed"}, {"accepted", "dispatched"}, {"accepted", "fixed"},
		{"false_positive", "confirmed"},
	} {
		operatorOnly[p] = true
	}
	for _, from := range Statuses {
		for _, to := range Statuses {
			if from == to {
				continue
			}
			pair := [2]string{from, to}
			for _, actor := range []journal.Actor{operatorActor, sessionActor} {
				err := checkTransition(from, to, actor)
				status, key := keyOf(err)
				switch {
				case sessionToo[pair] || (operatorOnly[pair] && actor == operatorActor):
					if err != nil {
						t.Errorf("%s -> %s by %s = %v, want allowed", from, to, actor.Kind, err)
					}
				case operatorOnly[pair]:
					if status != http.StatusForbidden || key != "finding.transitionReserved" {
						t.Errorf("%s -> %s by %s = %v, want 403", from, to, actor.Kind, err)
					}
				default:
					if status != http.StatusConflict || key != "finding.transition" {
						t.Errorf("%s -> %s by %s = %v, want 409", from, to, actor.Kind, err)
					}
				}
			}
		}
	}
}

func TestStatusChangeRecordsFromToAndRemark(t *testing.T) {
	f := newFixture(t)
	fd := f.create(sessionActor, NewInput{})
	got, _, err := f.svc.Update(f.ctx, sessionActor, f.org, fd.ID, Patch{Status: ptr("false_positive"), Remark: ptr("the parameter is cast to int"), Summary: ptr("not exploitable")})
	if err != nil || got.Status != "false_positive" {
		t.Fatalf("refute = %+v, %v", got, err)
	}
	e := f.last(fd.ID)
	if e.Op != journal.OpStatusChanged || e.Detail["from"] != "draft" || e.Detail["to"] != "false_positive" ||
		e.Detail["remark"] != "the parameter is cast to int" || !slices.Equal(strs(e.Detail["fields"]), []string{"summary", "remark"}) || e.Actor != sessionActor {
		t.Fatalf("status_changed entry = %+v", e)
	}
	// 会话不能推进生命周期的后段, 任何流转回不到 draft; 被拒的流转什么也不写
	if _, _, err := f.svc.Update(f.ctx, sessionActor, f.org, fd.ID, Patch{Status: ptr("confirmed"), Title: ptr("changed")}); func() bool { s, _ := keyOf(err); return s != 403 }() {
		t.Fatalf("session false_positive -> confirmed = %v, want 403", err)
	}
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, fd.ID, Patch{Status: ptr("draft")}); func() bool { s, _ := keyOf(err); return s != 409 }() {
		t.Fatalf("back to draft = %v, want 409", err)
	}
	if cur, _ := f.svc.Get(f.ctx, 0, fd.ID); cur.Title != fd.Title || cur.Status != "false_positive" || len(f.entries(fd.ID)) != 2 {
		t.Fatalf("rejected transitions changed the finding: %+v", cur)
	}
	// 设成当前状态是空操作
	if _, _, err := f.svc.Update(f.ctx, operatorActor, 0, fd.ID, Patch{Status: ptr("false_positive")}); err != nil || len(f.entries(fd.ID)) != 2 {
		t.Fatalf("same status = %v, %d entries", err, len(f.entries(fd.ID)))
	}
}

func TestConcurrentTransitionsSerialize(t *testing.T) {
	f := newFixture(t)
	fd := f.create(operatorActor, NewInput{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, to := range []string{"accepted", "false_positive"} {
		wg.Go(func() { _, _, errs[i] = f.svc.Update(f.ctx, operatorActor, 0, fd.ID, Patch{Status: ptr(to)}) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if s, _ := keyOf(err); s != http.StatusConflict {
			t.Fatalf("losing transition = %v, want 409", err)
		}
	}
	if ok != 1 || len(f.entries(fd.ID)) != 2 {
		t.Fatalf("%d transitions applied (%d entries), want exactly one", ok, len(f.entries(fd.ID)))
	}
}

func TestUpdateReplacesAssetRefs(t *testing.T) {
	f := newFixture(t)
	fd := f.create(sessionActor, NewInput{AssetRefs: []string{"a1", "a2"}})
	got, skipped, err := f.svc.Update(f.ctx, sessionActor, f.org, fd.ID, Patch{AssetRefs: &[]string{"a2", "h9", "skip"}, DerivationReason: ptr("time-based payload")})
	if err != nil || !slices.Equal(got.AssetIDs, []int64{2}) || !slices.Equal(got.HostIDs, []int64{9}) || len(skipped) != 1 || got.DerivationReason != "time-based payload" {
		t.Fatalf("Update = %+v, %v, %v", got, skipped, err)
	}
	e := f.last(fd.ID)
	if e.Op != journal.OpUpdated || !slices.Equal(strs(e.Detail["fields"]), []string{"derivation_reason", "asset_ids", "host_ids"}) {
		t.Fatalf("updated entry = %+v", e)
	}
	// 同一集合换个顺序: 空操作
	time.Sleep(10 * time.Millisecond)
	again, _, err := f.svc.Update(f.ctx, sessionActor, f.org, fd.ID, Patch{AssetRefs: &[]string{"h9", "a2"}, Title: ptr(fd.Title)})
	if err != nil || !again.UpdatedAt.Equal(got.UpdatedAt) || len(f.entries(fd.ID)) != 2 {
		t.Fatalf("no-op update = %+v, %v, %d entries", again, err, len(f.entries(fd.ID)))
	}
	// 范围外的组织看不到它
	if _, _, err := f.svc.Update(f.ctx, sessionActor, f.newOrg(), fd.ID, Patch{Title: ptr("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update outside the scope = %v", err)
	}
}

func TestAssetDeleteRewritesFindingAssetIDs(t *testing.T) {
	f := newFixture(t)
	hit := f.create(operatorActor, NewInput{AssetRefs: []string{"a101", "a102", "a103"}})
	both := f.create(operatorActor, NewInput{AssetRefs: []string{"a102", "a104"}})
	gone := f.create(operatorActor, NewInput{AssetRefs: []string{"a101"}})
	other := f.create(operatorActor, NewInput{AssetRefs: []string{"a200"}})
	if err := f.svc.Delete(f.ctx, operatorActor, 0, gone.ID); err != nil {
		t.Fatal(err)
	}
	err := f.w.InTx(f.ctx, func(tx *journal.Tx) error {
		return f.svc.RewriteAssetRefsTx(f.ctx, tx, operatorActor, map[int64]int64{101: 0, 102: 104})
	})
	if err != nil {
		t.Fatalf("RewriteAssetRefsTx: %v", err)
	}
	check := func(id int64, want []int64) {
		var got []int64
		if err := f.db.QueryRowContext(f.ctx, `SELECT asset_ids FROM findings WHERE id = $1`, id).Scan(pgTypeIDs(&got)); err != nil || !slices.Equal(got, want) {
			t.Errorf("finding %d asset_ids = %v (%v), want %v", id, got, err, want)
		}
	}
	check(hit.ID, []int64{104, 103})
	check(both.ID, []int64{104})
	check(gone.ID, []int64{101})
	check(other.ID, []int64{200})
	e := f.last(hit.ID)
	if !slices.Equal(ids(e.Detail["asset_deleted"]), []int64{101}) || !slices.Equal(ids(e.Detail["merged_from"]), []int64{102}) {
		t.Fatalf("rewrite entry = %+v", e)
	}
	if n := len(f.entries(other.ID)); n != 1 {
		t.Fatalf("an unaffected finding got %d entries", n)
	}
	if n := len(f.entries(gone.ID)); n != 2 {
		t.Fatalf("a deleted finding got a rewrite entry: %d entries", n)
	}
	// 主机归并
	hosted := f.create(operatorActor, NewInput{AssetRefs: []string{"h7", "h8"}})
	if err := f.w.InTx(f.ctx, func(tx *journal.Tx) error { return f.svc.RewriteHostRefsTx(f.ctx, tx, operatorActor, 7, 8) }); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(f.ctx, 0, hosted.ID); !slices.Equal(got.HostIDs, []int64{8}) || f.last(hosted.ID).Detail["merged_from"] != float64(7) {
		t.Fatalf("host merge rewrite = %+v, %+v", got.HostIDs, f.last(hosted.ID))
	}
}

func TestDeleteRecordsStatusAndScopes(t *testing.T) {
	f := newFixture(t)
	fd := f.create(sessionActor, NewInput{})
	if err := f.svc.Delete(f.ctx, operatorActor, f.newOrg(), fd.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete outside the scope = %v", err)
	}
	if err := f.svc.Delete(f.ctx, operatorActor, 0, fd.ID); err != nil {
		t.Fatal(err)
	}
	if e := f.last(fd.ID); e.Op != journal.OpDeleted || e.Detail["status"] != "draft" {
		t.Fatalf("deleted entry = %+v", e)
	}
	if err := f.svc.Delete(f.ctx, operatorActor, 0, fd.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v", err)
	}
	if _, _, err := f.svc.Update(f.ctx, sessionActor, f.org, fd.ID, Patch{Status: ptr("confirmed")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update of a deleted finding = %v", err)
	}
	if ok, err := f.svc.InOrg(f.ctx, f.org, fd.ID); ok || err != nil {
		t.Fatalf("InOrg of a deleted finding = %v, %v", ok, err)
	}
}

func TestReadsMatchHostRefs(t *testing.T) {
	f := newFixture(t)
	onAsset := f.create(operatorActor, NewInput{Severity: "high", AssetRefs: []string{"a301"}})
	onHost := f.create(operatorActor, NewInput{Severity: "low", AssetRefs: []string{"h401"}})
	none := f.create(operatorActor, NewInput{})
	list := func(flt Filter) []int64 {
		page, err := f.svc.List(f.ctx, f.org, flt)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, it := range page.Items {
			out = append(out, it.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := list(Filter{AssetIDs: []int64{301}, HostIDs: []int64{401}}); !slices.Equal(got, []int64{onAsset.ID, onHost.ID}) {
		t.Fatalf("asset or host filter = %v", got)
	}
	if got := list(Filter{HostIDs: []int64{401}}); !slices.Equal(got, []int64{onHost.ID}) {
		t.Fatalf("host filter = %v", got)
	}
	if got := list(Filter{NoAssets: true}); !slices.Equal(got, []int64{none.ID}) {
		t.Fatalf("no-assets filter = %v", got)
	}
	tallies, err := f.svc.HostTallies(f.ctx, f.org, Filter{}, map[int64]string{301: "10.0.0.1"}, map[int64]string{401: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"10.0.0.1/high": 1, "example.test/low": 1, "/medium": 1}
	if len(tallies) != len(want) {
		t.Fatalf("host tallies = %+v", tallies)
	}
	for _, tl := range tallies {
		if want[tl.Host+"/"+tl.Severity] != tl.N {
			t.Fatalf("host tallies = %+v", tallies)
		}
	}
	if hosts, err := f.svc.HostIDs(f.ctx, f.org, Filter{}, true); err != nil || !slices.Equal(hosts, []int64{401}) {
		t.Fatalf("HostIDs = %v, %v", hosts, err)
	}
	if got, err := f.svc.Get(f.ctx, f.org, onHost.ID); err != nil || !slices.Equal(got.HostIDs, []int64{401}) {
		t.Fatalf("Get = %+v, %v", got, err)
	}
}
