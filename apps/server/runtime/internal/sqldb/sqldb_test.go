package sqldb_test

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

func exec(t *testing.T, db interface {
	Exec(string, ...any) (sql.Result, error)
}, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// 一个事务里的 now() 都是事务开始的时刻 (同一事务写下的时间彼此相等), 事务之外每次取当前时间; 读出来的时间是 UTC.
func TestNowIsTheTransactionStartWithinATransaction(t *testing.T) {
	db := storetest.OpenPool(t)
	exec(t, db, `CREATE TABLE t (n BIGINT, at TIMESTAMPTZ NOT NULL DEFAULT now())`)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	exec(t, tx, `INSERT INTO t (n) VALUES (1)`)
	time.Sleep(2 * time.Millisecond)
	exec(t, tx, `INSERT INTO t (n, at) VALUES (2, now())`)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var distinct int
	if err := db.QueryRow(`SELECT count(DISTINCT at) FROM t`).Scan(&distinct); err != nil || distinct != 1 {
		t.Fatalf("times written in one transaction differ: %d distinct (%v)", distinct, err)
	}
	var first, a, b time.Time
	if err := db.QueryRow(`SELECT at FROM t WHERE n = 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if first.Location() != time.UTC {
		t.Fatalf("times read back in %v, want UTC", first.Location())
	}
	if err := db.QueryRow(`SELECT now()`).Scan(&a); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := db.QueryRow(`SELECT now()`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	if !a.After(first) || !b.After(a) {
		t.Fatalf("now() outside a transaction does not advance: tx %v, then %v, %v", first, a, b)
	}
}

// 写事务彼此串行: 后开的事务等先开的提交之后才开始, 它读得到先提交的写, 它写下的 now() 也在后面.
// 事务外的一条写同样等着开着的事务.
func TestWritesOnASchemaAreSerial(t *testing.T) {
	db := storetest.OpenPool(t)
	exec(t, db, `CREATE TABLE c (id BIGINT PRIMARY KEY, n BIGINT NOT NULL, at TIMESTAMPTZ)`)
	exec(t, db, `INSERT INTO c VALUES (1, 0, NULL)`)

	first, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := first.QueryRow(`SELECT n FROM c WHERE id = 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		tx, err := db.Begin()
		if err != nil {
			done <- err
			return
		}
		var m int
		if err := tx.QueryRow(`SELECT n FROM c WHERE id = 1`).Scan(&m); err != nil {
			done <- err
			return
		}
		if _, err := tx.Exec(`UPDATE c SET n = $1, at = now() WHERE id = 1`, m+1); err != nil {
			done <- err
			return
		}
		done <- tx.Commit()
	}()
	go func() {
		_, err := db.Exec(`UPDATE c SET n = n + 10 WHERE id = 1`)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("a writer went ahead while a transaction was open: %v", err)
	default:
	}
	if _, err := first.Exec(`UPDATE c SET n = $1, at = now() WHERE id = 1`, n+1); err != nil {
		t.Fatal(err)
	}
	var firstAt time.Time
	if err := first.QueryRow(`SELECT now()`).Scan(&firstAt); err != nil {
		t.Fatal(err)
	}
	if err := first.Commit(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	var got int
	var at time.Time
	if err := db.QueryRow(`SELECT n, at FROM c WHERE id = 1`).Scan(&got, &at); err != nil {
		t.Fatal(err)
	}
	if got != 12 {
		t.Fatalf("a read-then-write lost an update: n = %d, want 12", got)
	}
	if !at.After(firstAt) {
		t.Fatalf("the later transaction wrote an earlier now(): %v after %v", at, firstAt)
	}
}

// WithSchema 的连接串连上来落在那个 schema 里.
func TestWithSchemaPointsTheSearchPathAtTheSchema(t *testing.T) {
	schema := storetest.Schema(t)
	dsn, err := sqldb.WithSchema(storetest.URL(t), schema)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRowContext(context.Background(), `SELECT current_schema()`).Scan(&got); err != nil || got != schema {
		t.Fatalf("current_schema() = %q (%v), want %q", got, err, schema)
	}
	// 连接串原有的 options 保留, search_path 追加在后
	u, err := url.Parse(storetest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("options", "-c application_name=kept")
	u.RawQuery = q.Encode()
	withOpts, err := sqldb.WithSchema(u.String(), schema)
	if err != nil {
		t.Fatal(err)
	}
	db2, err := sql.Open("pgx", withOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var app string
	if err := db2.QueryRowContext(context.Background(), `SELECT current_schema(), current_setting('application_name')`).Scan(&got, &app); err != nil || got != schema || app != "kept" {
		t.Fatalf("current_schema() = %q, application_name = %q (%v)", got, app, err)
	}
}

// 唯一键与主键冲突认作 IsUnique, 别的约束错误不算.
func TestIsUnique(t *testing.T) {
	db := storetest.OpenPool(t)
	exec(t, db, `CREATE TABLE p (id BIGINT PRIMARY KEY)`)
	exec(t, db, `CREATE TABLE k (id BIGINT PRIMARY KEY, p BIGINT REFERENCES p (id))`)
	exec(t, db, `INSERT INTO p VALUES (1)`)
	exec(t, db, `INSERT INTO k VALUES (1, 1)`)
	for query, want := range map[string]bool{
		`INSERT INTO k VALUES (1, 1)`: true,
		`INSERT INTO k VALUES (2, 9)`: false,
	} {
		_, err := db.Exec(query)
		if err == nil || sqldb.IsUnique(err) != want {
			t.Errorf("%s: IsUnique(%v) != %v", query, err, want)
		}
	}
}
