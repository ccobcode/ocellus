package pgdb

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// 库里有与登录用户同名的 schema (默认 search_path 里的 "$user") 时, Ocellus 的连接仍然只看 public.
func TestOpenPinsTheSearchPathToPublic(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var user string
	if err := c.QueryRow(ctx, `SELECT current_user`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{user}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	_ = c.Close(ctx)

	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil || schema != "public" {
		t.Fatalf("current_schema() = %q (%v), want public", schema, err)
	}
}

func TestOrderSortsByAKnownColumnOrFallsBackToID(t *testing.T) {
	keys := map[string]string{"updated_at": "c.updated_at", "finished_at": "c.finished_at NULLS LAST"}
	for sort, want := range map[string]string{
		"":             "c.id DESC",
		"updated_at":   "c.updated_at ASC, c.id ASC",
		"-updated_at":  "c.updated_at DESC, c.id DESC",
		"finished_at":  "c.finished_at ASC NULLS LAST, c.id ASC",
		"-finished_at": "c.finished_at DESC NULLS LAST, c.id DESC",
		"password":     "c.id DESC",
		"-":            "c.id DESC",
	} {
		if got := Order(sort, keys, "c.id"); got != want {
			t.Errorf("Order(%q) = %q, want %q", sort, got, want)
		}
	}
}

// 关键词检索同常见搜索引擎: 空白分词, 命中任一词即入选, 命中词多的排在前面, 其次按调用方的排序.
func TestKeywordsMatchAnyWordAndRankByHits(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	ctx := context.Background()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // 临时表只在这一条连接上可见
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE kw (id int, body text);
		INSERT INTO kw VALUES (1, 'alpha'), (2, 'beta'), (3, 'Alpha and Beta'), (4, 'gamma'), (5, '100% alpha_')`); err != nil {
		t.Fatal(err)
	}
	list := func(q string) (ids []int, total int) {
		t.Helper()
		var w Filter
		w.Keywords("body ILIKE $%[1]d", q)
		page, err := List(ctx, db, "id", "pg_temp.kw", w, "id DESC", 0, 0, func(scan func(...any) error) (int, error) {
			var id int
			return id, scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		return page.Items, page.Total
	}
	for q, want := range map[string][]int{
		"":                 {5, 4, 3, 2, 1},
		"  ALPHA ":         {5, 3, 1},
		"alpha beta":       {3, 5, 2, 1},
		"beta alpha BETA":  {3, 5, 2, 1},
		"delta beta":       {3, 2},
		"delta epsilon":    nil,
		"100% alpha_ zeta": {5},
		"%":                {5},
	} {
		ids, total := list(q)
		if !slices.Equal(ids, want) || total != len(want) {
			t.Errorf("Keywords(%q) = %v (total %d), want %v", q, ids, total, want)
		}
	}
}

func TestStatusSetKeepsKnownStatusesAndNamesTheFirstUnknown(t *testing.T) {
	valid := []string{"pending", "authoring", "installed", "rejected"}
	for raw, want := range map[string][]string{
		"":                       nil,
		"all":                    nil,
		"Pending":                {"pending"},
		" pending , authoring ":  {"pending", "authoring"},
		"installed,installed":    {"installed"},
		"all,rejected":           {"rejected"},
		"pending,,authoring,all": {"pending", "authoring"},
	} {
		got, bad := StatusSet(raw, valid)
		if !slices.Equal(got, want) || bad != "" {
			t.Errorf("StatusSet(%q) = %v, %q, want %v", raw, got, bad, want)
		}
	}
	if got, bad := StatusSet("pending,bogus,nope", valid); got != nil || bad != "bogus" {
		t.Errorf("StatusSet with an unknown status = %v, %q, want nil and bogus", got, bad)
	}
}

// 分组计数与列表共用同一个 Filter: 关键词收窄后各组的数量随之变化.
func TestCountByGroupsTheRowsTheFilterSelects(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	ctx := context.Background()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // 临时表只在这一条连接上可见
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE grp (id int, status text, body text);
		INSERT INTO grp VALUES (1, 'pending', 'alpha'), (2, 'pending', 'beta'), (3, 'done', 'alpha beta'), (4, 'done', 'gamma')`); err != nil {
		t.Fatal(err)
	}
	var all Filter
	got, err := CountBy(ctx, db, "pg_temp.grp", "status", all)
	if err != nil || got["pending"] != 2 || got["done"] != 2 || len(got) != 2 {
		t.Fatalf("CountBy without a filter = %v (%v), want pending 2 and done 2", got, err)
	}
	var w Filter
	w.Keywords("body ILIKE $%[1]d", "alpha")
	got, err = CountBy(ctx, db, "pg_temp.grp", "status", w)
	if err != nil || got["pending"] != 1 || got["done"] != 1 || len(got) != 2 {
		t.Fatalf("CountBy under the keyword = %v (%v), want one of each", got, err)
	}
}
