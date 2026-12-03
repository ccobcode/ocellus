package journal

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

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

// testOrg 是测试独占的组织编号 (流水不建组织外键), 与共用测试库里别的测试互不相干.
func testOrg() int64 { return 1<<40 + rand.Int64N(1<<40) }

// subscriberFor 是测试独占的订阅者名.
func subscriberFor(t *testing.T) string {
	return "test." + strings.ReplaceAll(t.Name(), "/", ".") + "." + ID(rand.Int64N(1<<40))
}

type recordingBus struct {
	mu    sync.Mutex
	calls [][]Committed
}

func (b *recordingBus) Committed(entries []Committed) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, entries)
}

func (b *recordingBus) snapshot() [][]Committed {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]Committed(nil), b.calls...)
}

func entry(org int64, kind Kind, id string, op Op, detail map[string]any) Entry {
	return Entry{OrganizationID: org, Kind: kind, EntityID: id, Op: op, Actor: User("admin"), Detail: detail}
}

func TestRecordMergesStateChangesPerEntity(t *testing.T) {
	type rec struct {
		op     Op
		detail map[string]any
	}
	cases := []struct {
		name string
		in   []Entry
		want []rec
	}{
		{
			name: "created swallows the later updates",
			in: []Entry{
				entry(1, KindResource, "7", OpCreated, map[string]any{"source_method": "file"}),
				entry(1, KindResource, "7", OpUpdated, map[string]any{"fields": []string{"title"}}),
			},
			want: []rec{{OpCreated, map[string]any{"source_method": "file", "fields": []any{"title"}}}},
		},
		{
			name: "created then deleted records nothing",
			in: []Entry{
				entry(1, KindResource, "7", OpCreated, nil),
				entry(1, KindResource, "7", OpUpdated, map[string]any{"fields": []string{"title"}}),
				entry(1, KindResource, "7", OpDeleted, nil),
			},
		},
		{
			name: "updates union their fields, keep the first from and the last to",
			in: []Entry{
				entry(1, KindResource, "7", OpUpdated, map[string]any{"fields": []string{"status"}, "status": map[string]any{"from": "unknown", "to": "valid"}}),
				entry(1, KindResource, "7", OpUpdated, map[string]any{"fields": []string{"status", "title"}, "status": map[string]any{"from": "valid", "to": "invalid"}}),
			},
			want: []rec{{OpUpdated, map[string]any{"fields": []any{"status", "title"}, "status": map[string]any{"from": "unknown", "to": "invalid"}}}},
		},
		{
			name: "a business verb swallows the update",
			in: []Entry{
				entry(1, KindFinding, "3", OpUpdated, map[string]any{"fields": []string{"summary"}}),
				entry(1, KindFinding, "3", OpStatusChanged, map[string]any{"from": "draft", "to": "confirmed"}),
			},
			want: []rec{{OpStatusChanged, map[string]any{"fields": []any{"summary"}, "from": "draft", "to": "confirmed"}}},
		},
		{
			name: "an update then a delete is a delete",
			in: []Entry{
				entry(1, KindResource, "7", OpUpdated, map[string]any{"fields": []string{"title"}}),
				entry(1, KindResource, "7", OpDeleted, map[string]any{"label": "ssh: root@h"}),
			},
			want: []rec{{OpDeleted, map[string]any{"label": "ssh: root@h"}}},
		},
		{
			name: "a verb after created is its own entry",
			in: []Entry{
				entry(1, KindSurvey, "9", OpCreated, nil),
				entry(1, KindSurvey, "9", OpFinished, map[string]any{"status": "completed"}),
			},
			want: []rec{{OpCreated, map[string]any{}}, {OpFinished, map[string]any{"status": "completed"}}},
		},
		{
			name: "actions are one entry each",
			in: []Entry{
				entry(1, KindResource, "7", OpValueRead, map[string]any{"via": "rest"}),
				entry(1, KindResource, "7", OpValueRead, map[string]any{"via": "tool"}),
			},
			want: []rec{{OpValueRead, map[string]any{"via": "rest"}}, {OpValueRead, map[string]any{"via": "tool"}}},
		},
		{
			name: "the same entity in two organizations is two entries",
			in: []Entry{
				entry(0, KindHost, "5", OpCreated, nil),
				entry(2, KindHost, "5", OpJoined, map[string]any{"source": "registered"}),
			},
			want: []rec{{OpCreated, map[string]any{}}, {OpJoined, map[string]any{"source": "registered"}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx := &Tx{}
			for _, e := range tc.in {
				tx.Record(e)
			}
			if tx.err != nil {
				t.Fatal(tx.err)
			}
			var got []rec
			for _, e := range tx.entries {
				got = append(got, rec{e.Op, e.Detail})
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("recorded %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestRecordRejectsInvalidEntries(t *testing.T) {
	for name, e := range map[string]Entry{
		"unknown kind": {Kind: "widget", EntityID: "1", Op: OpCreated, Actor: User("admin")},
		"unknown op":   {Kind: KindHost, EntityID: "1", Op: "poked", Actor: User("admin")},
		"no entity":    {Kind: KindHost, Op: OpCreated, Actor: User("admin")},
		"no actor":     {Kind: KindHost, EntityID: "1", Op: OpCreated},
		"bad detail":   {Kind: KindHost, EntityID: "1", Op: OpCreated, Actor: User("admin"), Detail: map[string]any{"c": make(chan int)}},
	} {
		tx := &Tx{}
		tx.Record(e)
		if tx.err == nil {
			t.Errorf("%s: Record accepted %+v", name, e)
		}
	}
}

func TestInTxWithoutEntriesWritesNothing(t *testing.T) {
	db := openDB(t)
	bus := &recordingBus{}
	w := NewWriter(db, []Route{{Subscriber: subscriberFor(t), Match: func(Entry) bool { return true }}}, bus)
	ran := false
	if err := w.InTx(context.Background(), func(tx *Tx) error {
		ran = true
		return tx.QueryRowContext(context.Background(), `SELECT 1`).Scan(new(int))
	}); err != nil {
		t.Fatal(err)
	}
	if !ran || len(bus.snapshot()) != 0 {
		t.Fatalf("a transaction without entries ran=%v and reached the bus %d times, want it run and never published", ran, len(bus.snapshot()))
	}
}

// 条目与它的待投递行在同一事务里: 提交时一起在, 回滚 (fn 出错, 条目不合法, 细节超长) 时一起没有, 也不进总线.
func TestEntriesAndDeliveriesCommitAndRollBackTogether(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	bus := &recordingBus{}
	org := testOrg()
	sub, other := subscriberFor(t), subscriberFor(t)+".other"
	w := NewWriter(db, []Route{
		{Subscriber: sub, Match: func(e Entry) bool { return e.Kind == KindResource }},
		{Subscriber: other, Match: func(e Entry) bool { return e.Kind == KindFinding }},
	}, bus)

	if err := w.InTx(ctx, func(tx *Tx) error {
		tx.Record(Entry{OrganizationID: org, Kind: KindResource, EntityID: "12", Op: OpCreated, Actor: Session(88, 3, "task:t4:2"), Detail: map[string]any{"host_id": 5}})
		tx.Record(Entry{OrganizationID: org, Kind: KindResource, EntityID: "12", Op: OpValueRead, Actor: User("admin"), Detail: map[string]any{"via": "rest"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Entries(ctx, Query{OrganizationID: org})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("committed %d entries, want 2: %+v", len(got), got)
	}
	created, read := got[0], got[1]
	if created.Entry.Op != OpCreated || !reflect.DeepEqual(created.Subscribers, []string{sub}) ||
		created.Entry.Actor != Session(88, 3, "task:t4:2") || created.Entry.Detail["host_id"] != float64(5) {
		t.Fatalf("created entry = %+v, want the session actor, its detail and one delivery for %s", created, sub)
	}
	if read.Entry.Op != OpValueRead || len(read.Subscribers) != 0 {
		t.Fatalf("value_read entry = %+v, want an action without deliveries", read)
	}
	calls := bus.snapshot()
	if len(calls) != 1 || len(calls[0]) != 2 || calls[0][0].ID != created.ID || !reflect.DeepEqual(calls[0][0].Subscribers, []string{sub}) || calls[0][1].ID != read.ID {
		t.Fatalf("bus got %+v, want both committed entries in id order with their subscribers", calls)
	}

	failures := map[string]func(tx *Tx) error{
		"fn error": func(tx *Tx) error {
			tx.Record(entry(org, KindResource, "13", OpCreated, nil))
			return errors.New("boom")
		},
		"invalid entry": func(tx *Tx) error {
			tx.Record(entry(org, KindResource, "13", OpCreated, nil))
			tx.Record(entry(org, "widget", "13", OpCreated, nil))
			return nil
		},
		"oversized detail": func(tx *Tx) error {
			tx.Record(entry(org, KindResource, "13", OpCreated, map[string]any{"blob": strings.Repeat("x", maxDetail)}))
			return nil
		},
	}
	for name, fn := range failures {
		if err := w.InTx(ctx, fn); err == nil {
			t.Fatalf("%s: InTx returned nil, want the error", name)
		}
	}
	after, err := w.Entries(ctx, Query{OrganizationID: org, AfterID: read.ID})
	if err != nil {
		t.Fatal(err)
	}
	var deliveries int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM journal_deliveries WHERE organization_id = $1`, org).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if len(after) != 0 || deliveries != 1 || len(bus.snapshot()) != 1 {
		t.Fatalf("rolled-back transactions left %d entries, %d deliveries (want only the first commit's 1) and %d bus calls", len(after), deliveries, len(bus.snapshot()))
	}
}

// 清扫删掉早于保留期的条目, 还有待投递行的留着, 投完之后的下一次清扫再删.
func TestRetentionKeepsEntriesWithPendingDeliveries(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	org := testOrg()
	sub := subscriberFor(t)
	w := NewWriter(db, []Route{{Subscriber: sub, Match: func(e Entry) bool { return e.EntityID == "pending" }}}, nil)
	for _, id := range []string{"old", "pending", "recent"} {
		if err := w.InTx(ctx, func(tx *Tx) error {
			tx.Record(entry(org, KindPath, id, OpCreated, nil))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE journal SET created_at = now() - interval '181 days' WHERE organization_id = $1 AND entity_id <> 'recent'`, org); err != nil {
		t.Fatal(err)
	}
	remaining := func() []string {
		t.Helper()
		got, err := w.Entries(ctx, Query{OrganizationID: org})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, c := range got {
			ids = append(ids, c.Entry.EntityID)
		}
		return ids
	}
	if _, err := w.sweep(ctx, time.Now().Add(-Retention)); err != nil {
		t.Fatal(err)
	}
	if got := remaining(); !reflect.DeepEqual(got, []string{"pending", "recent"}) {
		t.Fatalf("after the sweep %v remain, want the entry with a pending delivery and the recent one", got)
	}
	q := NewQueue(db)
	due, err := q.Due(ctx, sub, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("due = %+v (%v), want the one pending delivery", due, err)
	}
	if err := q.Done(ctx, []int64{due[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.sweep(ctx, time.Now().Add(-Retention)); err != nil {
		t.Fatal(err)
	}
	if got := remaining(); !reflect.DeepEqual(got, []string{"recent"}) {
		t.Fatalf("after delivery and a second sweep %v remain, want only the recent entry", got)
	}
}

// Resync 把一个组织此刻的全部普通行 (领到的与没领到的) 并成一条重同步行, 再并还是一条; Fold 只并掉给出的行, 别的留着; 整体退避中的
// 组织不领, 别的组织照领; Deferred 给出在等的重同步行的组织, Hasten 让它此刻到期.
func TestResyncFoldsDeliveriesIntoOneRowPerOrganization(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	org, other := testOrg(), testOrg()
	sub := subscriberFor(t)
	w := NewWriter(db, []Route{{Subscriber: sub, Match: func(Entry) bool { return true }}}, nil)
	q := NewQueue(db)
	write := func(o int64, id string) {
		t.Helper()
		if err := w.InTx(ctx, func(tx *Tx) error {
			tx.Record(entry(o, KindHost, id, OpUpdated, nil))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	id := func() string { return ID(testOrg()) } // 实体编号独占: 共用测试库里按 (种类, 编号) 读流水的测试读不到这里的条目
	count := func() (resyncs, ordinary int) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE journal_id IS NULL), count(*) FILTER (WHERE journal_id IS NOT NULL)
			FROM journal_deliveries WHERE subscriber = $1 AND organization_id = $2`, sub, org).Scan(&resyncs, &ordinary); err != nil {
			t.Fatal(err)
		}
		return resyncs, ordinary
	}
	write(org, id())
	write(org, id())
	write(org, id())
	write(other, id())
	due, err := q.DueOrganizations(ctx, sub, 10)
	if err != nil || len(due) != 4 || due[0].OrganizationID != min(org, other) {
		t.Fatalf("due = %+v (%v), want four rows ordered by organization", due, err)
	}
	var ids []int64
	for _, d := range due {
		if d.OrganizationID == org {
			ids = append(ids, d.ID)
		}
	}
	if err := q.Fold(ctx, sub, org, ids[:1], 0, "motive failing"); err != nil {
		t.Fatal(err)
	}
	if resyncs, ordinary := count(); resyncs != 1 || ordinary != 2 {
		t.Fatalf("after folding one row the organization has %d resync and %d ordinary rows, want one resync row and the two kept rows", resyncs, ordinary)
	}
	if org, err := q.Deferred(ctx, sub); err != nil || org != 0 {
		t.Fatalf("Deferred = %d (%v), want none while the resync row is due", org, err)
	}
	write(org, id())
	if err := q.Resync(ctx, sub, org, time.Hour, "motive absent"); err != nil {
		t.Fatal(err)
	}
	if err := q.Resync(ctx, sub, org, time.Hour, "motive absent"); err != nil {
		t.Fatal(err)
	}
	if resyncs, ordinary := count(); resyncs != 1 || ordinary != 0 {
		t.Fatalf("organization has %d resync and %d ordinary rows, want one resync row: every ordinary row folds, fetched or not", resyncs, ordinary)
	}
	due, err = q.DueOrganizations(ctx, sub, 10)
	if err != nil || len(due) != 1 || due[0].OrganizationID != other {
		t.Fatalf("due = %+v (%v), want only the other organization while this one waits for its resync", due, err)
	}
	if got, err := q.Deferred(ctx, sub); err != nil || got != org {
		t.Fatalf("Deferred = %d (%v), want the waiting organization %d", got, err, org)
	}
	if err := q.Hasten(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if due, err = q.DueOrganizations(ctx, sub, 10); err != nil || len(due) != 2 {
		t.Fatalf("due after Hasten = %+v (%v), want the resync row and the other organization's row", due, err)
	}
	if err := q.Drop(ctx, sub, org); err != nil {
		t.Fatal(err)
	}
	if err := q.Drop(ctx, sub, other); err != nil {
		t.Fatal(err)
	}
}

// 全局条目经 Audience 投给它在事务里选出的组织 (每个组织一行, 没有组织时不插); 组织条目照常投给自己的组织; 别的路由不受影响.
func TestAudienceFansGlobalEntriesOutPerOrganization(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	a, b, own := testOrg(), testOrg(), testOrg()
	sub := subscriberFor(t)
	plain := sub + ".plain"
	n := ID(rand.Int64N(1 << 40))
	e1, e2, e3, e4 := n+"1", n+"2", n+"3", n+"4"
	var asked [][]string
	w := NewWriter(db, []Route{
		{Subscriber: sub, Match: func(e Entry) bool { return e.Kind == KindAsset || e.Kind == KindHost },
			Audience: func(ctx context.Context, tx *Tx, entries []Entry) ([][]int64, error) {
				var ids []string
				out := make([][]int64, len(entries))
				for i, e := range entries {
					ids = append(ids, e.EntityID)
					switch e.EntityID {
					case e1:
						out[i] = []int64{b, a, a}
					case e2:
						out[i] = []int64{a}
					}
				}
				asked = append(asked, ids)
				return out, nil
			}},
		{Subscriber: plain, Match: func(e Entry) bool { return e.Kind == KindAsset }},
	}, nil)
	if err := w.InTx(ctx, func(tx *Tx) error {
		tx.Record(entry(0, KindAsset, e1, OpUpdated, nil))
		tx.Record(entry(0, KindAsset, e2, OpCreated, nil))
		tx.Record(entry(0, KindAsset, e3, OpDeleted, nil))
		tx.Record(entry(own, KindHost, e4, OpJoined, nil))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asked, [][]string{{e1, e2, e3}}) {
		t.Fatalf("Audience was asked for %v, want the three global entries in one call", asked)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT j.entity_id, d.subscriber, d.organization_id FROM journal_deliveries d JOIN journal j ON j.id = d.journal_id
		WHERE d.subscriber IN ($1, $2) ORDER BY j.entity_id, d.subscriber, d.organization_id`, sub, plain)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		entity, subscriber string
		org                int64
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.entity, &r.subscriber, &r.org); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	lo, hi := min(a, b), max(a, b)
	want := []row{
		{e1, sub, lo}, {e1, sub, hi}, {e1, plain, 0},
		{e2, sub, a}, {e2, plain, 0},
		{e3, plain, 0},
		{e4, sub, own},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("deliveries = %+v, want %+v", got, want)
	}
	entries, err := w.Entries(ctx, Query{Kind: KindAsset, EntityID: e1})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries of %s = %+v, want one", e1, entries)
	}
	if last := entries[0]; !reflect.DeepEqual(last.Subscribers, []string{sub, plain}) {
		t.Fatalf("fanned-out entry lists subscribers %v, want each subscriber once", entries[0].Subscribers)
	}
}

// TestOnlyAUserIsAnOperator: 只有控制台用户有操作员的权限; 会话, Automator, 节点与 Ocellus 自己的子系统都没有.
func TestOnlyAUserIsAnOperator(t *testing.T) {
	for _, c := range []struct {
		actor Actor
		want  bool
	}{
		{User("alice"), true},
		{Session(7, 1, "task:t1:1"), false},
		{Automator("nightly"), false},
		{Node(3), false},
		{System("startup"), false},
	} {
		if got := c.actor.Operator(); got != c.want {
			t.Errorf("%+v.Operator() = %v, want %v", c.actor, got, c.want)
		}
	}
}
