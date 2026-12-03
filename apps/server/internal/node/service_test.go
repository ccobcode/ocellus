package node

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/internal/pgdb/pgdbtest"

	"github.com/ccobcode/ocellus/internal/journal"
)

// 这里的测试在 TEST_DATABASE_URL 的服务器上独占一个新建的库 (测试结束删掉), 与别的包的测试互不干扰.
var testDB *sql.DB

func TestMain(m *testing.M) { os.Exit(pgdbtest.Main(m, "node", &testDB)) }

func token() string { return fmt.Sprintf("%016x", rand.Uint64()) }

type fakeNetworks struct{ db *sql.DB }

func (n fakeNetworks) NetworkExists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := n.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM networks WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

type fakeTunnels struct {
	mu   sync.Mutex
	gone []int64
}

func (t *fakeTunnels) Disconnect(nodeID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gone = append(t.gone, nodeID)
}

type env struct {
	t       *testing.T
	ctx     context.Context
	w       *journal.Writer
	svc     *Service
	tunnels *fakeTunnels
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	w := journal.NewWriter(testDB, nil, nil)
	tunnels := &fakeTunnels{}
	return &env{t: t, ctx: context.Background(), w: w, tunnels: tunnels,
		svc: NewService(testDB, w, fakeNetworks{testDB}, tunnels)}
}

// network 建一个私网平面 (它的组织只为满足私网必有主人的约束).
func (e *env) network() int64 {
	e.t.Helper()
	k := token()
	var org, id int64
	if err := testDB.QueryRowContext(e.ctx, `INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, "org-"+k).Scan(&org); err != nil {
		e.t.Fatal(err)
	}
	if err := testDB.QueryRowContext(e.ctx, `INSERT INTO networks (key, kind, name, organization_id) VALUES ($1, 'private', $1, $2) RETURNING id`,
		"private:"+k, org).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) entries(id int64) []journal.Committed {
	e.t.Helper()
	out, err := e.w.Entries(e.ctx, journal.Query{Kind: journal.KindNode, EntityID: journal.ID(id)})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) create(name string, networkID int64) Node {
	e.t.Helper()
	n, tok, err := e.svc.Create(e.ctx, journal.User("admin"), name, networkID)
	if err != nil {
		e.t.Fatal(err)
	}
	if !strings.HasPrefix(tok, fmt.Sprintf("%s%d_", tokenPrefix, n.ID)) {
		e.t.Fatalf("token %q", tok)
	}
	return n
}

func errKey(err error) string {
	var k interface {
		ErrorKey() (string, map[string]any)
	}
	if errors.As(err, &k) {
		key, _ := k.ErrorKey()
		return key
	}
	return ""
}

func TestCreateRecordsTheNodeForBothEntries(t *testing.T) {
	e := newEnv(t)
	name := "edge-" + token()
	n, tok, err := e.svc.Create(e.ctx, journal.System("cli"), name, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.NetworkID != 1 || n.Status != Active {
		t.Fatalf("node = %+v", n)
	}
	if got, err := e.svc.Authenticate(e.ctx, tok); err != nil || got.ID != n.ID {
		t.Fatalf("authenticate = %+v, %v", got, err)
	}
	got := e.entries(n.ID)
	if len(got) != 1 || got[0].Entry.Op != journal.OpCreated || got[0].Entry.Actor != journal.System("cli") || got[0].Entry.OrganizationID != 0 ||
		got[0].Entry.Detail["name"] != name || got[0].Entry.Detail["network_id"] != float64(1) {
		t.Fatalf("entries = %+v", got)
	}
	if _, _, err := e.svc.Create(e.ctx, journal.User("admin"), name, 0); errKey(err) != "node.nameTaken" {
		t.Fatalf("duplicate name = %v", err)
	}
	if _, _, err := e.svc.Create(e.ctx, journal.User("admin"), "x-"+token(), 1<<50); errKey(err) != "network.notFound" {
		t.Fatalf("missing network = %v", err)
	}
	if _, _, err := e.svc.Create(e.ctx, journal.User("admin"), "bad name", 0); errKey(err) != "node.nameInvalid" {
		t.Fatalf("invalid name = %v", err)
	}
	if _, _, err := e.svc.Create(e.ctx, journal.Actor{}, "y-"+token(), 0); err == nil {
		t.Fatal("a write without an actor was accepted")
	}
	resident := e.create("lan-"+token(), e.network())
	if len(e.entries(resident.ID)) != 1 {
		t.Fatal("the resident node was not recorded")
	}
}

func TestSetNetworkRecordsTheMoveAndRefusesRevokedNodes(t *testing.T) {
	e := newEnv(t)
	n := e.create("mover-"+token(), 0)
	to := e.network()
	moved, err := e.svc.SetNetwork(e.ctx, journal.User("admin"), n.ID, to)
	if err != nil || moved.NetworkID != to {
		t.Fatalf("moved = %+v, %v", moved, err)
	}
	got := e.entries(n.ID)
	want := map[string]any{"from": float64(1), "to": float64(to)}
	if len(got) != 2 || got[1].Entry.Op != journal.OpUpdated || fmt.Sprint(got[1].Entry.Detail["network_id"]) != fmt.Sprint(want) {
		t.Fatalf("entries = %+v", got)
	}
	if _, err := e.svc.SetNetwork(e.ctx, journal.User("admin"), n.ID, to); err != nil || len(e.entries(n.ID)) != 2 {
		t.Fatalf("moving to the same network recorded: %v", err)
	}
	if _, err := e.svc.SetNetwork(e.ctx, journal.User("admin"), n.ID, 1<<50); errKey(err) != "network.notFound" {
		t.Fatalf("missing network = %v", err)
	}
	if _, err := e.svc.Revoke(e.ctx, journal.User("admin"), n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetNetwork(e.ctx, journal.User("admin"), n.ID, 1); errKey(err) != "node.revoked" {
		t.Fatalf("moving a revoked node = %v", err)
	}
}

func TestRevokeIsOnceAndDisconnectsTheTunnel(t *testing.T) {
	e := newEnv(t)
	n := e.create("gone-"+token(), 0)
	r, err := e.svc.Revoke(e.ctx, journal.User("admin"), n.ID)
	if err != nil || r.Status != Revoked {
		t.Fatalf("revoked = %+v, %v", r, err)
	}
	if _, err := e.svc.Revoke(e.ctx, journal.User("admin"), n.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.entries(n.ID); !slices.Equal([]journal.Op{got[0].Entry.Op, got[1].Entry.Op}, []journal.Op{journal.OpCreated, journal.OpRevoked}) || len(got) != 2 {
		t.Fatalf("entries = %+v", got)
	}
	if !slices.Equal(e.tunnels.gone, []int64{n.ID}) {
		t.Fatalf("disconnected %v", e.tunnels.gone)
	}
	if err := e.svc.See(e.ctx, n.ID, Contact{InstanceID: "i", Capacity: 1}); errKey(err) != "node.revoked" {
		t.Fatalf("contact after revoke = %v", err)
	}
	if _, err := e.svc.Revoke(e.ctx, journal.User("admin"), 1<<50); !errors.As(err, new(NotFoundError)) {
		t.Fatalf("revoke of a missing node = %v", err)
	}
}

func TestDeleteNeedsARevokedNode(t *testing.T) {
	e := newEnv(t)
	n := e.create("del-"+token(), 0)
	if err := e.svc.Delete(e.ctx, journal.User("admin"), n.ID); errKey(err) != "node.revokeFirst" {
		t.Fatalf("delete of an active node = %v", err)
	}
	if _, err := e.svc.Revoke(e.ctx, journal.User("admin"), n.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(e.ctx, journal.User("admin"), n.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.entries(n.ID); len(got) != 3 || got[2].Entry.Op != journal.OpDeleted {
		t.Fatalf("entries = %+v", got)
	}
	if _, err := e.svc.Get(e.ctx, n.ID); !errors.As(err, new(NotFoundError)) {
		t.Fatalf("get after delete = %v", err)
	}
	if names, err := e.svc.Names(e.ctx); err != nil || names[n.ID] != n.Name {
		t.Fatalf("names keep the deleted node: %v, %v", names[n.ID], err)
	}
	if err := e.svc.Delete(e.ctx, journal.User("admin"), n.ID); !errors.As(err, new(NotFoundError)) {
		t.Fatalf("second delete = %v", err)
	}
}

func TestNetworkParticipantsRebindAndPurge(t *testing.T) {
	e := newEnv(t)
	from, to := e.network(), e.network()
	live := e.create("live-"+token(), from)
	dead := e.create("dead-"+token(), from)
	if _, err := e.svc.Revoke(e.ctx, journal.User("admin"), dead.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(e.ctx, journal.User("admin"), dead.ID); err != nil {
		t.Fatal(err)
	}
	var moved int64
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		var err error
		moved, err = e.svc.RebindNetworkTx(e.ctx, tx, journal.User("admin"), from, to)
		return err
	}); err != nil || moved != 2 {
		t.Fatalf("rebound %d, %v", moved, err)
	}
	// 活着的节点记一条 updated, 平面编号不在 detail 顶层 (不是换平面); 已删除的不记.
	entries := e.entries(live.ID)
	last := entries[len(entries)-1].Entry
	merged, _ := last.Detail["merged"].(map[string]any)
	if _, top := last.Detail["network_id"]; last.Op != journal.OpUpdated || top || merged["from"] != float64(from) || merged["to"] != float64(to) {
		t.Fatalf("rebind entry of the live node = %+v", last)
	}
	if gone := e.entries(dead.ID); gone[len(gone)-1].Entry.Op != journal.OpDeleted {
		t.Fatalf("the deleted node must get no rebind entry, last = %+v", gone[len(gone)-1].Entry)
	}
	if cur, err := e.svc.Get(e.ctx, live.ID); err != nil || cur.NetworkID != to {
		t.Fatalf("live node = %+v, %v", cur, err)
	}
	err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		_, err := e.svc.PurgeDeletedTx(e.ctx, tx, to)
		return err
	})
	if errKey(err) != "network.hasNodes" || !strings.Contains(err.Error(), live.Name) {
		t.Fatalf("purge with a live node = %v", err)
	}
	if _, err := e.svc.Revoke(e.ctx, journal.User("admin"), live.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(e.ctx, journal.User("admin"), live.ID); err != nil {
		t.Fatal(err)
	}
	var purged int64
	if err := e.w.InTx(e.ctx, func(tx *journal.Tx) error {
		var err error
		purged, err = e.svc.PurgeDeletedTx(e.ctx, tx, to)
		return err
	}); err != nil || purged != 2 {
		t.Fatalf("purged %d, %v", purged, err)
	}
	if names, _ := e.svc.Names(e.ctx); names[live.ID] != "" || names[dead.ID] != "" {
		t.Fatal("purged nodes are still named")
	}
}
