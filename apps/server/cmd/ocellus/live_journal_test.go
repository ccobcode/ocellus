package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/resource"
)

// Service 的写入 -> 流水 -> 投递 -> 真实的 Motive 边车 (进程内插件路由): 投影的桩与关系, 去重的信号, 重投无害, 删漏洞不发否定, 重同步剪掉残桩.
func TestJournalReachesTheRealMotiveSidecar(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping the journal to Motive test")
	}
	motiveDir, err := filepath.Abs("../../../../deploy/plugins/motive")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(motiveDir, "plugin.json")); err != nil {
		t.Skipf("built-in motive bundle not built yet at %s", motiveDir)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dsn = freshDatabase(t, dsn)
	pgDB, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { _ = pgDB.Close() })
	st := liveStack(t, ctx, config.Config{
		Home:        t.TempDir(),
		DatabaseURL: dsn,
		AuthSecret:  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Developer:   true,
		PluginsDirs: []string{motiveDir},
	}, pgDB)
	svc, deliverer := st.svc, st.deliverer

	admin := journal.User("admin")
	org, err := svc.Organizations.Create(ctx, admin, fmt.Sprintf("Journal-Live-%d", time.Now().UnixNano()), "")
	if err != nil {
		t.Fatal(err)
	}
	// 会话写下漏洞 (它的资产引用登记资产并让主机入组织), 再写下锚定在那台主机上的资源与它派生的资源.
	session := journal.Session(88, 0, "")
	vuln, err := svc.Findings.Create(ctx, session, org.ID, finding.NewInput{Title: "Weak SSH password", Severity: "high",
		Category: "authentication-failures", AssetRefs: []string{"10.20.30.40:22"}, Status: "draft"})
	if err != nil || len(vuln.Finding.AssetIDs) != 1 {
		t.Fatalf("create the finding = %+v, %v", vuln, err)
	}
	assetID := vuln.Finding.AssetIDs[0]
	a, err := svc.Assets.Asset(ctx, assetID)
	if err != nil {
		t.Fatal(err)
	}
	hostID := a.HostID
	parent, err := svc.Resources.Create(ctx, session, resource.NewInput{OrganizationID: org.ID, Kind: "ssh", Username: "root", Password: "first-secret", HostID: hostID})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.Resources.Create(ctx, session, resource.NewInput{OrganizationID: org.ID, Kind: "ssh", Username: "deploy", Password: "NEVER-IN-MOTIVE",
		HostID: hostID, Provenance: &resource.Provenance{Method: "file", ResourceID: parent.Resource.ID}})
	if err != nil {
		t.Fatal(err)
	}
	deliverer.AwaitMotive(ctx, org.ID, 10*time.Second)
	pending, err := journal.NewQueue(pgDB).Pending(ctx, hook.SubscriberMotive, org.ID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending motive rows after AwaitMotive = %v, %v; want none", pending, err)
	}

	// read 是 Motive 库里这个组织的桩与关系 (直接读 motive schema, 不经图的折叠与冷热).
	read := func() (map[string]bool, []string, string) {
		t.Helper()
		nodes := map[string]bool{}
		var edges []string
		var dump strings.Builder
		rows, err := pgDB.QueryContext(ctx, `SELECT node_id, summary || ' ' || payload::text FROM motive.graph_nodes WHERE workspace_id = $1`, org.ID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, content string
			if err := rows.Scan(&id, &content); err != nil {
				t.Fatal(err)
			}
			nodes[id] = true
			dump.WriteString(content + "\n")
		}
		rows.Close()
		rows, err = pgDB.QueryContext(ctx, `SELECT source_node_id || ' -' || kind || '-> ' || target_node_id FROM motive.relations WHERE workspace_id = $1`, org.ID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var e string
			if err := rows.Scan(&e); err != nil {
				t.Fatal(err)
			}
			edges = append(edges, e)
		}
		rows.Close()
		slices.Sort(edges)
		return nodes, edges, dump.String()
	}
	hostNode, assetNode := hook.NodeID("host", hostID), hook.NodeID("asset", assetID)
	parentNode, childNode, findingNode := hook.NodeID("resource", parent.Resource.ID), hook.NodeID("resource", child.Resource.ID), hook.NodeID("finding", vuln.Finding.ID)
	nodes, edges, body := read()
	for _, n := range []string{hostNode, assetNode, parentNode, childNode, findingNode} {
		if !nodes[n] {
			t.Fatalf("node %s missing from the Motive graph %v", n, nodes)
		}
	}
	for _, e := range []string{
		hostNode + " -has_asset-> " + assetNode,
		hostNode + " -asset_ref-> " + parentNode,
		hostNode + " -asset_ref-> " + childNode,
		childNode + " -basis-> " + parentNode,
		assetNode + " -asset_ref-> " + findingNode,
	} {
		if !slices.Contains(edges, e) {
			t.Fatalf("edge %s missing from %v", e, edges)
		}
	}
	if strings.Contains(body, "NEVER-IN-MOTIVE") {
		t.Fatal("a resource secret reached the Motive graph")
	}
	signals := func() []string {
		t.Helper()
		rows, err := pgDB.QueryContext(ctx, `SELECT trigger_kind || ' ' || COALESCE(trigger_node_id, '') FROM motive.reasoning_queue
			WHERE workspace_id = $1 ORDER BY seq`, org.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	wantSignals := []string{"finding.created " + findingNode, "resource.created " + parentNode, "resource.created " + childNode}
	if got := signals(); !slices.Equal(got, wantSignals) {
		t.Fatalf("signals = %v, want %v", got, wantSignals)
	}

	// 重投 (进程在投完之前退出): 同样的条目再投一次, 图不变, 信号不重复.
	redeliver(t, pgDB, org.ID)
	deliverer.AwaitMotive(ctx, org.ID, 10*time.Second)
	if _, again, _ := read(); !slices.Equal(again, edges) {
		t.Fatalf("edges after a redelivery = %v, want %v", again, edges)
	}
	if got := signals(); !slices.Equal(got, wantSignals) {
		t.Fatalf("signals after a redelivery = %v, want %v", got, wantSignals)
	}

	// 操作员删漏洞: 桩没了, 没有否定信号; 资产只剩 has_asset, 一并回收.
	if err := svc.Findings.Delete(ctx, admin, org.ID, vuln.Finding.ID); err != nil {
		t.Fatal(err)
	}
	deliverer.AwaitMotive(ctx, org.ID, 10*time.Second)
	if nodes, _, _ := read(); nodes[findingNode] || nodes[assetNode] {
		t.Fatalf("the deleted finding or its loose asset is still in the graph: %v", nodes)
	}
	if got := signals(); !slices.Equal(got, wantSignals) {
		t.Fatalf("signals after deleting the finding = %v, want no refutation", got)
	}

	// Motive 不在期间资源被删 (这条删除没有投到, 测试直接改行模拟): 重同步按此刻的状态重建, 剪掉残桩.
	if _, err := pgDB.ExecContext(ctx, `UPDATE resources SET deleted_at = now() WHERE id = $1`, child.Resource.ID); err != nil {
		t.Fatal(err)
	}
	if err := journal.NewQueue(pgDB).Resync(ctx, hook.SubscriberMotive, org.ID, 0, "test"); err != nil {
		t.Fatal(err)
	}
	deliverer.AwaitMotive(ctx, org.ID, 10*time.Second)
	nodes, edges, _ = read()
	if nodes[childNode] || !nodes[parentNode] || !nodes[hostNode] || slices.Contains(edges, childNode+" -basis-> "+parentNode) {
		t.Fatalf("after the resync nodes = %v, edges = %v; want the deleted resource gone and the rest kept", nodes, edges)
	}
	if got := signals(); !slices.Equal(got, wantSignals) {
		t.Fatalf("the resync signaled: %v", got)
	}
}

// redeliver 为组织已投完的 Motive 条目重新插待投递行 (同一条目重投).
func redeliver(t *testing.T, db *sql.DB, org int64) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO journal_deliveries (subscriber, organization_id, journal_id)
		SELECT $1, $2, id FROM journal WHERE organization_id IN (0, $2) AND kind IN ('host', 'asset', 'resource', 'finding')`,
		hook.SubscriberMotive, org); err != nil {
		t.Fatal(err)
	}
}
