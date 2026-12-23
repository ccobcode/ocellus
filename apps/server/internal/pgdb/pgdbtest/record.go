package pgdbtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Query 是一条执行过的 SQL 与它的参数.
type Query struct {
	SQL  string
	Args []any
}

// Recorder 记下经它的连接池执行的每一条 SQL, 供测试核对条数与执行计划.
type Recorder struct {
	mu      sync.Mutex
	queries []Query
}

func (r *Recorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, Query{SQL: d.SQL, Args: d.Args})
	return ctx
}

func (r *Recorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// During 返回 fn 执行期间记下的 SQL; 同一连接池上不能有别的并发查询.
func (r *Recorder) During(fn func()) []Query {
	r.mu.Lock()
	r.queries = nil
	r.mu.Unlock()
	fn()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.queries
}

// Record 在 TEST_DATABASE_URL (已迁移的库) 上另开一个带记录的连接池, 测试结束时关闭.
func Record(t *testing.T) (*sql.DB, *Recorder) {
	t.Helper()
	cfg, err := pgx.ParseConfig(strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")))
	if err != nil {
		t.Fatal(err)
	}
	r := &Recorder{}
	cfg.RuntimeParams["search_path"] = "public"
	cfg.Tracer = r
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	return db, r
}

// Node 是 JSON 格式执行计划里的一个节点.
type Node struct {
	Type     string `json:"Node Type"`
	Relation string `json:"Relation Name"`
	Filter   string `json:"Filter"`
	Plans    []Node `json:"Plans"`
}

// Walk 自顶向下访问每个节点.
func (n Node) Walk(visit func(Node)) {
	visit(n)
	for _, c := range n.Plans {
		c.Walk(visit)
	}
}

// Explain 关掉 off 里的规划器选项 (enable_seqscan 等) 后取 q 的执行计划. 被关掉的做法仍出现在计划里, 说明没有别的路可走:
// 判断的是索引够不够, 与测试库里有多少行无关.
func Explain(t *testing.T, db *sql.DB, q Query, off ...string) Node {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, name := range off {
		if _, err := tx.ExecContext(ctx, `SELECT set_config($1, 'off', true)`, name); err != nil {
			t.Fatal(err)
		}
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `EXPLAIN (FORMAT JSON) `+q.SQL, q.Args...).Scan(&raw); err != nil {
		t.Fatalf("explain %s: %v", q.SQL, err)
	}
	var out []struct{ Plan Node }
	if err := json.Unmarshal(raw, &out); err != nil || len(out) != 1 {
		t.Fatalf("decode the plan of %s: %v", q.SQL, err)
	}
	return out[0].Plan
}
