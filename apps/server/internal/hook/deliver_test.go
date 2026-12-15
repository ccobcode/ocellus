package hook

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	db, err := pgdb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open pgdb: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// testOrg 是测试独占的组织编号 (流水不建组织外键).
func testOrg() int64 { return 1<<40 + rand.Int64N(1<<40) }

// uniq 是测试独占的订阅者名片段: 共用测试库里别的测试的行不会被这里的投递领走.
func uniq() string { return fmt.Sprintf("t%d", rand.Int64N(1<<40)) }

// harness 是一套测试用的投递: 独占的 Motive 订阅者名与反应, 退避与扫描调短.
type harness struct {
	db     *sql.DB
	d      *Deliverer
	w      *journal.Writer
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newHarness(t *testing.T, db *sql.DB, changes *rt.ChangesHub, rs []Reaction) *harness {
	t.Helper()
	q := journal.NewQueue(db)
	d := newDeliverer(q, changes, "test.motive."+uniq(), rs)
	d.scan = 50 * time.Millisecond
	d.backoff = func(int) time.Duration { return 10 * time.Millisecond }
	d.resyncRetry = 100 * time.Millisecond
	return &harness{db: db, d: d, w: journal.NewWriter(db, routes(d.motive, rs, nil), d)}
}

func (h *harness) start(t *testing.T, motive MotiveSync) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.wg.Go(func() { h.d.Run(ctx, motive, ReactionDeps{}) })
	t.Cleanup(h.stop)
}

func (h *harness) stop() {
	if h.cancel != nil {
		h.cancel()
		h.wg.Wait()
		h.cancel = nil
	}
}

func (h *harness) commit(t *testing.T, entries ...journal.Entry) {
	t.Helper()
	if err := h.w.InTx(context.Background(), func(tx *journal.Tx) error {
		for _, e := range entries {
			tx.Record(e)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) pending(t *testing.T, subscriber string, org int64) (ordinary, resync int) {
	t.Helper()
	if err := h.db.QueryRowContext(context.Background(), `
		SELECT count(*) FILTER (WHERE journal_id IS NOT NULL), count(*) FILTER (WHERE journal_id IS NULL)
		FROM journal_deliveries WHERE subscriber = $1 AND organization_id = $2`, subscriber, org).Scan(&ordinary, &resync); err != nil {
		t.Fatal(err)
	}
	return ordinary, resync
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// unique 是测试独占的实体编号: 共用测试库里别的包按 (种类, 编号) 读流水的测试读不到这里的条目.
func unique() string { return journal.ID(testOrg()) }

func hostEntry(org int64, id string) journal.Entry {
	return journal.Entry{OrganizationID: org, Kind: journal.KindHost, EntityID: id, Op: journal.OpUpdated, Actor: journal.User("admin")}
}

// seen 记下反应或 Motive 收到的条目.
type seen struct {
	mu  sync.Mutex
	ids []int64
	ent []string
}

func (s *seen) add(c journal.Committed) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids = append(s.ids, c.ID)
	s.ent = append(s.ent, c.Entry.EntityID)
	return len(s.ids)
}

func (s *seen) entities() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ent...)
}

func (s *seen) idsOf() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.ids...)
}

func reaction(name string, run func(journal.Committed) error) Reaction {
	return Reaction{Name: name, Kind: journal.KindHost, Ops: []journal.Op{journal.OpUpdated}, Run: func(_ context.Context, _ ReactionDeps, c journal.Committed) error {
		return run(c)
	}}
}

// 至少一次: 反应失败两次之后成功, 同一条目投了三次, 行在成功之后删除.
func TestReactionRedeliversUntilItSucceeds(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	var got seen
	r := reaction(uniq(), func(c journal.Committed) error {
		if got.add(c) <= 2 {
			return errors.New("not yet")
		}
		return nil
	})
	h := newHarness(t, db, nil, []Reaction{r})
	h.start(t, nil)
	h.commit(t, hostEntry(org, "1"))
	eventually(t, "the reaction to succeed", func() bool { n, _ := h.pending(t, r.subscriber(), org); return n == 0 && len(got.idsOf()) >= 3 })
	ids := got.idsOf()
	if len(ids) != 3 || ids[0] != ids[1] || ids[1] != ids[2] {
		t.Fatalf("reaction saw journal ids %v, want the same entry three times", ids)
	}
}

// 一个反应一直失败, 同一条目的另一个反应照常投完; 失败的那行留着, 记下尝试次数与原因.
func TestFailingReactionDoesNotBlockAnother(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	var good seen
	bad := reaction(uniq(), func(journal.Committed) error { return errors.New("broken") })
	ok := reaction(uniq(), func(c journal.Committed) error { good.add(c); return nil })
	h := newHarness(t, db, nil, []Reaction{bad, ok})
	h.d.backoff = func(int) time.Duration { return time.Hour }
	h.start(t, nil)
	h.commit(t, hostEntry(org, "1"))
	eventually(t, "the healthy reaction", func() bool { n, _ := h.pending(t, ok.subscriber(), org); return n == 0 && len(good.idsOf()) == 1 })
	var attempts int
	var cause string
	eventually(t, "the failing reaction to back off", func() bool {
		err := db.QueryRow(`SELECT attempts, last_error FROM journal_deliveries WHERE subscriber = $1 AND organization_id = $2`, bad.subscriber(), org).Scan(&attempts, &cause)
		return err == nil && attempts == 1
	})
	if cause != "broken" {
		t.Fatalf("failing row last_error = %q, want the reaction's error", cause)
	}
}

// 别的进程 (另一个连接, 没有进程内的总线) 写下的条目由兜底扫描拿到.
func TestScanPicksUpEntriesWrittenByAnotherProcess(t *testing.T) {
	db := openDB(t)
	other := openDB(t)
	org := testOrg()
	var got seen
	r := reaction(uniq(), func(c journal.Committed) error { got.add(c); return nil })
	h := newHarness(t, db, nil, []Reaction{r})
	h.d.scan = 300 * time.Millisecond
	h.start(t, nil)
	time.Sleep(100 * time.Millisecond) // 启动时的那一轮已经投过
	cli := journal.NewWriter(other, routes(h.d.motive, h.d.reactions, nil), nil)
	if err := cli.InTx(context.Background(), func(tx *journal.Tx) error {
		tx.Record(hostEntry(org, "cli"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the scan to deliver the other process's entry", func() bool { return reflect.DeepEqual(got.entities(), []string{"cli"}) })
}

// 上次进程提交了而没投完的行在启动时立即投, 不等叫醒与扫描.
func TestStartupDeliversRowsLeftByTheLastRun(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	var got seen
	r := reaction(uniq(), func(c journal.Committed) error { got.add(c); return nil })
	h := newHarness(t, db, nil, []Reaction{r})
	h.d.scan = time.Hour
	h.commit(t, hostEntry(org, "left"))
	h.start(t, nil)
	eventually(t, "the startup pass", func() bool { return reflect.DeepEqual(got.entities(), []string{"left"}) })
}

// 编号小的事务后提交 (T1 先取到编号, 提交被挡住; T2 后取编号先提交并投完): 两条都投到, 不靠编号游标.
func TestCommitsOutOfIDOrderAreAllDelivered(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	org := testOrg()
	var got seen
	r := reaction(uniq(), func(c journal.Committed) error { got.add(c); return nil })
	h := newHarness(t, db, nil, []Reaction{r})
	h.start(t, nil)

	gate := "hook_gate_" + uniq()
	key := 1 + rand.Int64N(1<<31-1)
	for _, stmt := range []string{
		`CREATE TABLE ` + gate + ` (n int)`,
		`CREATE FUNCTION ` + gate + `_wait() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(` + fmt.Sprint(key) + `); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER ` + gate + `_commit AFTER INSERT ON ` + gate + ` DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ` + gate + `_wait()`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DROP TABLE IF EXISTS ` + gate)
		_, _ = db.Exec(`DROP FUNCTION IF EXISTS ` + gate + `_wait()`)
	})
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		t.Fatal(err)
	}

	first := make(chan error, 1)
	go func() {
		first <- h.w.InTx(ctx, func(tx *journal.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+gate+` VALUES (1)`); err != nil {
				return err
			}
			tx.Record(hostEntry(org, "first"))
			return nil
		})
	}()
	eventually(t, "the first transaction to hold its id and wait at commit", func() bool {
		var waiting bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND objid::bigint = $1)`, key).Scan(&waiting)
		return err == nil && waiting
	})
	h.commit(t, hostEntry(org, "second"))
	eventually(t, "the second commit to be delivered", func() bool { return reflect.DeepEqual(got.entities(), []string{"second"}) })

	if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, key); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first commit to be delivered", func() bool { return len(got.entities()) == 2 })
	ids := got.idsOf()
	if got.entities()[1] != "first" || ids[1] >= ids[0] {
		t.Fatalf("delivered %v with ids %v, want the later commit of the smaller id delivered too", got.entities(), ids)
	}
}

// fakeMotive 是测试用的 MotiveSync: fn 决定每一批的结果, 收到的批次 (与它的组织) 记下来.
type fakeMotive struct {
	mu      sync.Mutex
	batches []MotiveBatch
	orgs    []int64
	fn      func(MotiveBatch) error
}

func (m *fakeMotive) Sync(_ context.Context, org int64, b MotiveBatch) error {
	m.mu.Lock()
	m.batches = append(m.batches, b)
	m.orgs = append(m.orgs, org)
	fn := m.fn
	m.mu.Unlock()
	return fn(b)
}

// Ping 照 fn 对一个空批次的结果回答, 不记批次.
func (m *fakeMotive) Ping(context.Context, int64) error {
	m.mu.Lock()
	fn := m.fn
	m.mu.Unlock()
	return fn(MotiveBatch{})
}

func (m *fakeMotive) set(fn func(MotiveBatch) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fn = fn
}

func (m *fakeMotive) got() []MotiveBatch {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]MotiveBatch(nil), m.batches...)
}

// Motive 不在: 组织的行并成一条重同步行, 等待者立即返回; Motive 回来后重同步行到期投递, 批次带 Resync.
func TestMotiveAbsentCollapsesToOneResyncRow(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(MotiveBatch) error { return ErrMotiveAbsent }}
	h := newHarness(t, db, nil, nil)
	h.d.resyncRetry = 300 * time.Millisecond
	h.start(t, m)
	h.commit(t, hostEntry(org, "1"), hostEntry(org, "2"), hostEntry(org, "3"))
	eventually(t, "the collapse", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 1 })
	if b := m.got(); len(b) == 0 || len(b[0].Entries) != 3 || b[0].Resync {
		t.Fatalf("first motive batch = %+v, want the three committed entries", b)
	}
	start := time.Now()
	h.d.AwaitMotive(context.Background(), org, 2*time.Second)
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("AwaitMotive waited %v while motive is absent, want an immediate return", time.Since(start))
	}
	m.set(func(MotiveBatch) error { return nil })
	eventually(t, "the resync delivery", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 0 })
	b := m.got()
	if last := b[len(b)-1]; !last.Resync {
		t.Fatalf("last motive batch = %+v, want the resync", last)
	}
	if h.d.absent.Load() {
		t.Fatal("motive is still marked absent after a successful delivery")
	}
}

// Motive 不在: 组织此刻的全部普通行并进重同步行, 不只是这一轮领到的 (领取有上限), 积压不随停用的时长增长.
func TestMotiveAbsentFoldsEveryRowOfTheOrganization(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(MotiveBatch) error { return ErrMotiveAbsent }}
	h := newHarness(t, db, nil, nil)
	h.d.batch = 2
	h.d.resyncRetry = time.Hour
	h.commit(t, hostEntry(org, unique()), hostEntry(org, unique()), hostEntry(org, unique()))
	h.start(t, m)
	eventually(t, "every row folded", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 1 })
	if b := m.got(); len(b) != 1 || len(b[0].Entries) != 2 {
		t.Fatalf("motive batches = %+v, want one batch of the two rows the pass could take", b)
	}
}

// Motive 回来时 (不在期间每轮扫描至多探一次), 在等的重同步行立即到期, 不等它的退避; 之后会话工具照常等投递.
func TestMotiveReturningHastensTheResync(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(MotiveBatch) error { return ErrMotiveAbsent }}
	h := newHarness(t, db, nil, nil)
	h.d.resyncRetry = time.Hour
	h.start(t, m)
	h.commit(t, hostEntry(org, unique()))
	eventually(t, "the collapse", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 1 })
	m.set(func(MotiveBatch) error { return nil })
	eventually(t, "the resync once motive is back", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 0 })
	if b := m.got(); !b[len(b)-1].Resync || h.d.absent.Load() {
		t.Fatalf("last batch = %+v, absent = %v; want the resync delivered and motive marked present", b[len(b)-1], h.d.absent.Load())
	}
}

// 组织已删: 它的 Motive 行全部删掉, 不重试.
func TestMotiveOrganizationGoneDropsItsRows(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(MotiveBatch) error { return ErrOrganizationGone }}
	h := newHarness(t, db, nil, nil)
	h.start(t, m)
	h.commit(t, hostEntry(org, "1"))
	eventually(t, "the rows to be dropped", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 0 })
	if len(m.got()) != 1 {
		t.Fatalf("motive was called %d times for a deleted organization, want once", len(m.got()))
	}
}

// 暂时失败时组织整体退避, 连续 motiveMaxAttempts 次之后并成重同步, 重同步投完后行全部删掉.
func TestRepeatedMotiveFailureBecomesResync(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(b MotiveBatch) error {
		if b.Resync {
			return nil
		}
		return errors.New("sidecar busy")
	}}
	h := newHarness(t, db, nil, nil)
	h.start(t, m)
	h.commit(t, hostEntry(org, "1"), hostEntry(org, "2"))
	eventually(t, "the resync to be delivered", func() bool {
		b := m.got()
		return len(b) > 0 && b[len(b)-1].Resync
	})
	eventually(t, "the rows to be gone", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 0 })
	b := m.got()
	if len(b) != motiveMaxAttempts+1 {
		t.Fatalf("motive saw %d batches, want %d failing ones then the resync", len(b), motiveMaxAttempts)
	}
	for _, x := range b[:motiveMaxAttempts] {
		if x.Resync || len(x.Entries) != 2 {
			t.Fatalf("failing batch = %+v, want both entries of the organization together", x)
		}
	}
}

// 连续失败转重同步时只并掉纯投影的行: 信号 (事件, 不能从状态重算) 与主机归并 (把 Motive 自己的关系搬到留下的桩) 的行留着,
// 随重同步一起投.
func TestRepeatedMotiveFailureKeepsSignalsAndMerges(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(b MotiveBatch) error {
		if b.Resync {
			return nil
		}
		return errors.New("sidecar busy")
	}}
	h := newHarness(t, db, nil, nil)
	h.start(t, m)
	actor := journal.User("admin")
	into := unique()
	h.commit(t,
		hostEntry(org, into),
		journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: unique(), Op: journal.OpCreated, Actor: actor},
		journal.Entry{OrganizationID: org, Kind: journal.KindHost, EntityID: unique(), Op: journal.OpMerged, Actor: actor, Detail: map[string]any{"into": into}},
		journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: unique(), Op: journal.OpUpdated, Actor: actor, Detail: map[string]any{"fields": []string{"title"}}},
	)
	eventually(t, "the resync to be delivered", func() bool {
		b := m.got()
		return len(b) > 0 && b[len(b)-1].Resync
	})
	eventually(t, "the rows to be gone", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 0 })
	last := m.got()[len(m.got())-1]
	var kept []string
	for _, c := range last.Entries {
		kept = append(kept, string(c.Entry.Kind)+"."+string(c.Entry.Op))
	}
	if !reflect.DeepEqual(kept, []string{"resource.created", "host.merged"}) {
		t.Fatalf("the resync carried %v, want the signal and the merge rows only", kept)
	}
}

// AwaitMotive 在这个组织此刻的行投完时返回, 投不完时到时返回; 没有在跑的 Motive 投递时立即返回.
func TestAwaitMotiveReturnsOnDeliveryOrTimeout(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	org := testOrg()
	idle := newHarness(t, db, nil, nil)
	start := time.Now()
	idle.d.AwaitMotive(ctx, org, 2*time.Second)
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("AwaitMotive waited without a running motive delivery")
	}

	release := make(chan struct{})
	m := &fakeMotive{fn: func(MotiveBatch) error { <-release; return nil }}
	h := newHarness(t, db, nil, nil)
	h.start(t, m)
	h.commit(t, hostEntry(org, "1"))
	returned := make(chan time.Duration, 1)
	go func() {
		s := time.Now()
		h.d.AwaitMotive(ctx, org, 5*time.Second)
		returned <- time.Since(s)
	}()
	select {
	case <-returned:
		t.Fatal("AwaitMotive returned before the delivery")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if waited := <-returned; waited > 2*time.Second {
		t.Fatalf("AwaitMotive returned %v after the call, want soon after the delivery", waited)
	}

	busy := newHarness(t, db, nil, nil)
	busy.d.backoff = func(int) time.Duration { return time.Hour }
	busy.start(t, &fakeMotive{fn: func(MotiveBatch) error { return errors.New("sidecar busy") }})
	busy.commit(t, hostEntry(org, "2"))
	start = time.Now()
	busy.d.AwaitMotive(ctx, org, 300*time.Millisecond)
	if waited := time.Since(start); waited < 250*time.Millisecond || waited > 2*time.Second {
		t.Fatalf("AwaitMotive with an undeliverable row returned after %v, want the 300ms bound", waited)
	}
}

// 控制台事实: 提交的事务每个组织一条, 带改动的实体种类 (动作不算, 接管浏览器会话这样的业务动词算); 回滚的事务什么也不发.
func TestConsoleFactsCarryTheCommittedKinds(t *testing.T) {
	db := openDB(t)
	hub := rt.NewChangesHub()
	frames, stop := hub.Subscribe()
	defer stop()
	<-frames // 连上时的 reset
	h := newHarness(t, db, hub, nil)
	a, b := testOrg(), testOrg()
	if a > b {
		a, b = b, a
	}
	actor := journal.User("admin")
	h.commit(t,
		journal.Entry{OrganizationID: a, Kind: journal.KindResource, EntityID: "1", Op: journal.OpCreated, Actor: actor},
		journal.Entry{OrganizationID: a, Kind: journal.KindHost, EntityID: "2", Op: journal.OpJoined, Actor: actor},
		journal.Entry{OrganizationID: a, Kind: journal.KindExpkitRule, EntityID: "r", Op: journal.OpRan, Actor: actor},
		journal.Entry{OrganizationID: b, Kind: journal.KindFinding, EntityID: "3", Op: journal.OpCreated, Actor: actor},
		journal.Entry{OrganizationID: b, Kind: journal.KindBrowserSession, EntityID: "4", Op: journal.OpTakenOver, Actor: actor},
		journal.Entry{OrganizationID: b, Kind: journal.KindBrowserSession, EntityID: "5", Op: journal.OpEvaluated, Actor: actor},
	)
	select {
	case f := <-frames:
		want := []rt.ChangeFact{
			{Topic: TopicOcellus, Workspace: a, What: []string{"host", "resource"}},
			{Topic: TopicOcellus, Workspace: b, What: []string{"browser_session", "finding"}},
		}
		if !reflect.DeepEqual(f.Facts, want) {
			t.Fatalf("facts = %+v, want %+v", f.Facts, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no change frame after a commit")
	}
	err := h.w.InTx(context.Background(), func(tx *journal.Tx) error {
		tx.Record(journal.Entry{OrganizationID: a, Kind: journal.KindResource, EntityID: "1", Op: journal.OpUpdated, Actor: actor})
		return errors.New("rolled back")
	})
	if err == nil {
		t.Fatal("InTx swallowed the error")
	}
	select {
	case f := <-frames:
		t.Fatalf("a rolled-back transaction published %+v", f)
	case <-time.After(3 * changesWindow):
	}
	// 网桥就绪 (节点隧道连断) 不是库写入, 它的事实同样带种类: 种类为空在控制台是 "全部重取", 只留给 reset.
	h.d.BridgesChanged(a)
	select {
	case f := <-frames:
		if want := []rt.ChangeFact{{Topic: TopicOcellus, Workspace: a, What: []string{"bridge"}}}; !reflect.DeepEqual(f.Facts, want) {
			t.Fatalf("bridge readiness facts = %+v, want %+v", f.Facts, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no change frame for the bridge readiness")
	}
}

// 指纹改名或删除时同一事务改了资产上的标签 (retagged > 0): 事实另带 asset, 控制台重取资产; 没改到资产时只是 fingerprint.
func TestFingerprintRetagFactNamesAssets(t *testing.T) {
	db := openDB(t)
	hub := rt.NewChangesHub()
	frames, stop := hub.Subscribe()
	defer stop()
	<-frames
	h := newHarness(t, db, hub, nil)
	for _, tc := range []struct {
		retagged int64
		want     []string
	}{{3, []string{"asset", "fingerprint"}}, {0, []string{"fingerprint"}}} {
		h.commit(t, journal.Entry{Kind: journal.KindFingerprint, EntityID: unique(), Op: journal.OpDeleted,
			Actor: journal.User("admin"), Detail: map[string]any{"name": "nginx", "retagged": tc.retagged}})
		select {
		case f := <-frames:
			if want := []rt.ChangeFact{{Topic: TopicOcellus, What: tc.want}}; !reflect.DeepEqual(f.Facts, want) {
				t.Fatalf("retagged %d: facts = %+v, want %+v", tc.retagged, f.Facts, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no change frame after a commit")
		}
	}
}

// changesWindow 是变更流的合并窗口.
const changesWindow = 200 * time.Millisecond

func TestMotiveRouteSkipsUnprojectedChanges(t *testing.T) {
	e := func(org int64, kind journal.Kind, op journal.Op, detail map[string]any) journal.Entry {
		return journal.Entry{OrganizationID: org, Kind: kind, EntityID: "1", Op: op, Detail: detail}
	}
	for _, tc := range []struct {
		e    journal.Entry
		want bool
	}{
		{e(0, journal.KindHost, journal.OpUpdated, nil), true},
		{e(0, journal.KindAsset, journal.OpDeleted, nil), true},
		{e(5, journal.KindResource, journal.OpCreated, nil), true},
		{e(5, journal.KindResource, journal.OpUpdated, map[string]any{"fields": []any{"remark", "route"}}), false},
		{e(5, journal.KindResource, journal.OpUpdated, map[string]any{"fields": []any{"remark", "status"}}), true},
		{e(5, journal.KindResource, journal.OpUpdated, nil), true},
		{e(5, journal.KindFinding, journal.OpUpdated, map[string]any{"fields": []any{"body_md"}}), false},
		{e(5, journal.KindFinding, journal.OpStatusChanged, map[string]any{"fields": []any{"body_md"}}), true},
		{e(5, journal.KindSurvey, journal.OpFinished, nil), true},
		{e(0, journal.KindSurvey, journal.OpFinished, nil), false},
		{e(5, journal.KindSurvey, journal.OpCreated, nil), false},
		{e(5, journal.KindSurvey, journal.OpReported, nil), true},
		{e(5, journal.KindProbe, journal.OpFinished, nil), true},
		{e(5, journal.KindProbe, journal.OpClaimed, nil), false},
		{e(5, journal.KindOrganization, journal.OpDeleted, nil), false},
		{e(5, journal.KindBridge, journal.OpUpdated, nil), false},
	} {
		if got := motiveRoute(tc.e); got != tc.want {
			t.Errorf("motiveRoute(%s %s %v) = %v, want %v", tc.e.Kind, tc.e.Op, tc.e.Detail, got, tc.want)
		}
	}
}

func TestActorConversions(t *testing.T) {
	for _, tc := range []struct {
		in   journal.Actor
		want motiveActor
	}{
		{journal.User("admin"), motiveActor{Kind: "user", ID: "admin"}},
		{journal.Session(88, 3, "task:t4:2"), motiveActor{Kind: "session", ID: "88", SessionID: 88, TeamID: 3, TaskLabel: "task:t4:2"}},
		{journal.Automator("a1"), motiveActor{Kind: "automator", ID: "a1"}},
		{journal.Node(7), motiveActor{Kind: "automator", ID: "ocellus:node:7"}},
		{journal.System("cli"), motiveActor{Kind: "automator", ID: "ocellus"}},
	} {
		if got := toMotiveActor(tc.in); got != tc.want {
			t.Errorf("toMotiveActor(%+v) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

// fixedAudience 是测试用的 MotiveAudience: 主机的成员组织是给定的.
type fixedAudience map[int64][]int64

func (a fixedAudience) HostOrganizationsTx(_ context.Context, _ *journal.Tx, hostIDs []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	for _, h := range hostIDs {
		out[h] = a[h]
	}
	return out, nil
}

// 主机与资产的全局条目投给主机的每个成员组织 (各自一批); 会话写完后等它的组织 (AwaitMotive) 等的就是这次写入给它的那一行.
func TestWorldFactsReachEveryMemberOrganization(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	a, b := testOrg(), testOrg()
	release := make(chan struct{})
	m := &fakeMotive{fn: func(MotiveBatch) error { <-release; return nil }}
	h := newHarness(t, db, nil, nil)
	h.w = journal.NewWriter(db, routes(h.d.motive, nil, fixedAudience{5: {a, b}}), h.d)
	h.start(t, m)
	h.commit(t,
		journal.Entry{Kind: journal.KindAsset, EntityID: "40", Op: journal.OpCreated, Actor: journal.Node(3), Detail: map[string]any{"host_id": 5}},
		journal.Entry{Kind: journal.KindHost, EntityID: "9", Op: journal.OpMerged, Actor: journal.User("admin"), Detail: map[string]any{"into": 5}},
		journal.Entry{Kind: journal.KindAsset, EntityID: "41", Op: journal.OpUpdated, Actor: journal.Node(3), Detail: map[string]any{"host_id": 6}},
	)
	for _, org := range []int64{a, b} {
		if n, _ := h.pending(t, h.d.motive, org); n != 2 {
			t.Fatalf("organization %d has %d motive rows, want the asset and the merge", org, n)
		}
	}
	if n, _ := h.pending(t, h.d.motive, 0); n != 0 {
		t.Fatalf("%d motive rows at organization 0, want none", n)
	}
	returned := make(chan struct{})
	go func() { h.d.AwaitMotive(ctx, a, 5*time.Second); close(returned) }()
	select {
	case <-returned:
		t.Fatal("AwaitMotive returned before the organization's rows were delivered")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("AwaitMotive did not return after the delivery")
	}
	eventually(t, "both organizations' deliveries", func() bool {
		na, _ := h.pending(t, h.d.motive, a)
		nb, _ := h.pending(t, h.d.motive, b)
		return na == 0 && nb == 0
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	got := map[int64][]string{}
	for i, batch := range m.batches {
		for _, c := range batch.Entries {
			got[m.orgs[i]] = append(got[m.orgs[i]], c.Entry.EntityID)
		}
	}
	if want := []string{"40", "9"}; !reflect.DeepEqual(got[a], want) || !reflect.DeepEqual(got[b], want) {
		t.Fatalf("batches by organization = %v, want %v for both", got, want)
	}
}

// Motive 一直拒收的信号不永久卡住组织: 随重同步再失败到 motiveDeadAttempts 次后丢掉, 重同步单独投完.
func TestRejectedMotiveSignalIsDroppedAfterTheDeadLimit(t *testing.T) {
	db := openDB(t)
	org := testOrg()
	m := &fakeMotive{fn: func(b MotiveBatch) error {
		if len(b.Entries) > 0 {
			return errors.New("motive answered 400: bad signal")
		}
		return nil
	}}
	h := newHarness(t, db, nil, nil)
	h.d.resyncRetry = 10 * time.Millisecond
	h.start(t, m)
	h.commit(t, journal.Entry{OrganizationID: org, Kind: journal.KindResource, EntityID: unique(), Op: journal.OpCreated, Actor: journal.User("admin")})
	eventually(t, "the rows to be gone", func() bool { n, r := h.pending(t, h.d.motive, org); return n == 0 && r == 0 })
	b := m.got()
	if last := b[len(b)-1]; !last.Resync || len(last.Entries) != 0 {
		t.Fatalf("last batch = %+v, want the resync alone", last)
	}
	// 第 motiveMaxAttempts 次失败并成重同步 (信号行保留原次数), 之后随重同步再试到第 motiveDeadAttempts 次, 最后单投重同步.
	if want := motiveDeadAttempts + 2; len(b) != want {
		t.Fatalf("motive saw %d batches, want %d", len(b), want)
	}
}
