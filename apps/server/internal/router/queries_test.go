package router

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb/pgdbtest"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// newRecordedE2E 同 newE2E，领域 Service 的查询全部经记录的连接池；不跑后台循环，记下的只有请求自己的 SQL。
func newRecordedE2E(t *testing.T) (*e2e, *pgdbtest.Recorder) {
	t.Helper()
	openTestDB(t) // 没有库时跳过，并保证已迁移
	db, rec := pgdbtest.Record(t)
	return newE2EWith(t, e2eOptions{noDeliver: true, infra: func(i *wiring.Infra) { i.DB = db }}), rec
}

// growing 是随测绘规模增长的表：核心检索不许在它们上面全表扫描。
var growing = []string{"endpoints", "sites", "site_ips", "hosts"}

// 资产与主机的核心检索都有可用的索引：排序沿索引取页，每个检索字段的条件也都走索引。新增排序键或检索字段时在这里补一条。
func TestCoreSearchesHaveAnIndexToUse(t *testing.T) {
	e, rec := newRecordedE2E(t)
	assets := func(q string) string { return "/api/v1/assets?q=" + url.QueryEscape(q) }
	for _, path := range []string{
		"/api/v1/assets",
		"/api/v1/assets?sort=last_seen_at",
		"/api/v1/assets?sort=-last_seen_at",
		"/api/v1/assets?host=203.0.113.9",
		"/api/v1/assets?port=443",
		assets("grafana"),
		assets(`http.body.content="grafana"`),
		assets(`http.body.title="grafana"`),
		assets(`http.header="grafana"`),
		assets(`service.banner="grafana"`),
		assets(`service.app="grafana"`),
		assets(`cert.sha256="` + strings.Repeat("a", 64) + `"`),
		assets(`http.icon.hash=1`),
		"/api/v1/hosts",
		"/api/v1/hosts?q=grafana",
		"/api/v1/hosts?q=203.0.113.0/24&network_id=1",
	} {
		t.Run(path, func(t *testing.T) {
			queries := rec.During(func() {
				if code := e.do(t, "GET", path, nil, nil); code != http.StatusOK {
					t.Fatalf("GET %s = %d", path, code)
				}
			})
			if len(queries) == 0 {
				t.Fatal("no SQL was recorded")
			}
			for _, q := range queries {
				// 取页的语句（带 OFFSET）沿排序索引读，不读完再排；附带的关联查询每行只取几条，排序无妨，但同样不许全表扫描。
				paging := strings.Contains(q.SQL, "OFFSET")
				pgdbtest.Explain(t, e.db, q, "enable_seqscan", "enable_sort").Walk(func(n pgdbtest.Node) {
					if n.Type == "Seq Scan" && slices.Contains(growing, n.Relation) || n.Type == "Sort" && paging {
						t.Errorf("%s %s: no index serves\n%s", n.Type, n.Relation, q.SQL)
					}
				})
				if strings.HasPrefix(q.SQL, "SELECT count(*)") {
					// 计数：只留位图扫描，条件用得上索引就在 Index Cond 里，用不上才会成为 Filter；网段条件按范围走索引后仍要复核。
					pgdbtest.Explain(t, e.db, q, "enable_seqscan", "enable_indexscan", "enable_indexonlyscan", "enable_nestloop").Walk(func(n pgdbtest.Node) {
						if slices.Contains(growing, n.Relation) && n.Filter != "" && !strings.Contains(n.Filter, "<<=") {
							t.Errorf("%s %s: no index serves %s in\n%s", n.Type, n.Relation, n.Filter, q.SQL)
						}
					})
				}
			}
		})
	}
}

// 列表的 SQL 条数与返回的行数无关：同样的数据取 2 行与取一整页执行的语句一样多。逐行再查（N+1）会在这里失败。
// 不拿 1 行作比：首行可能恰好用不到某条成批的查询（平面列表的首行是没有组织的公网平面）。
func TestListsRunAFixedNumberOfQueries(t *testing.T) {
	e, rec := newRecordedE2E(t)
	ctx := context.Background()
	org := e.org(t, "Queries")
	post := func(path string, body map[string]any) {
		t.Helper()
		if code, raw := e.doRaw(t, "POST", path, body, nil); code != http.StatusOK && code != http.StatusCreated {
			t.Fatalf("POST %s = %d: %s", path, code, raw)
		}
	}
	const rows = 5
	n := time.Now().UnixNano() % 1e9
	// 只删自己登记的主机：按地址前缀删会带上别的测试的主机，其中一台被平面引用（RESTRICT）就整条失败，留下的资产影响后面的测试。
	var hostIDs []int64
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(ctx, `DELETE FROM hosts WHERE id = ANY($1)`, hostIDs)
	})
	for i := range rows {
		ip := fmt.Sprintf("198.51.100.%d", 100+i)
		h := e.member(t, org.ID, 1, ip)
		e.org(t, fmt.Sprintf("Queries %d", i))
		site := e.member(t, org.ID, 1, fmt.Sprintf("www.queries-%d-%d.com", n, i))
		hostIDs = append(hostIDs, h.ID, site.ID)
		if _, err := e.db.ExecContext(ctx, `INSERT INTO endpoints (ip, port, transport, host_id) VALUES ($1, $2, 'tcp', $3) ON CONFLICT DO NOTHING`, ip, 8000+i, h.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.ExecContext(ctx, `INSERT INTO surveys (organization_id, host_id, host, status, created_by_kind, created_by_id) VALUES ($1, $2, $3, 'succeeded', 'user', 'admin')`, org.ID, h.ID, ip); err != nil {
			t.Fatal(err)
		}
		post("/api/v1/resources", map[string]any{"organization_id": org.ID, "host_id": h.ID, "kind": "ssh", "address": ip + ":22", "username": "ops", "password": "pw"})
		post("/api/v1/networks", map[string]any{"organization_id": org.ID, "slug": fmt.Sprintf("queries-%d-%d", n, i), "name": "LAN", "cidr": fmt.Sprintf("10.70.%d.0/24", i)})
		post("/api/v1/nodes", map[string]any{"name": fmt.Sprintf("queries-%d-%d", n, i)})
		post("/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": fmt.Sprintf("exit-%d", i),
			"hops": []map[string]any{{"kind": "proxy", "proxy_url": fmt.Sprintf("socks5://203.0.113.%d:1080", 10+i)}}})
	}
	scope := fmt.Sprintf("organization_id=%d", org.ID)
	for _, path := range []string{
		"/api/v1/organizations?", "/api/v1/hosts?" + scope, "/api/v1/hosts?", "/api/v1/hosts/groups?" + scope, "/api/v1/assets?" + scope,
		"/api/v1/surveys?" + scope, "/api/v1/resources?" + scope, "/api/v1/networks?" + scope, "/api/v1/nodes?", "/api/v1/bridges?" + scope,
		"/api/v1/exclusions?" + scope, "/api/v1/fingerprints?", "/api/v1/probe-rules?",
	} {
		t.Run(path, func(t *testing.T) {
			count := func(limit int) (items int, queries []pgdbtest.Query) {
				t.Helper()
				var page struct {
					Items []any `json:"items"`
				}
				queries = rec.During(func() {
					if code := e.do(t, "GET", fmt.Sprintf("%s&limit=%d", path, limit), nil, &page); code != http.StatusOK {
						t.Fatalf("GET %s = %d", path, code)
					}
				})
				return len(page.Items), queries
			}
			few, first := count(2)
			many, all := count(50)
			if few != 2 || many < rows {
				t.Fatalf("the list holds %d and %d rows, want 2 and at least %d", few, many, rows)
			}
			if len(all) != len(first) {
				var sqls []string
				for _, q := range all {
					sqls = append(sqls, strings.Join(strings.Fields(q.SQL), " "))
				}
				t.Errorf("%d rows take %d queries but 2 rows take %d:\n%s", many, len(all), len(first), strings.Join(sqls, "\n"))
			}
		})
	}
}
