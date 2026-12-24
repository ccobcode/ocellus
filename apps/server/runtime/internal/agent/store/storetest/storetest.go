// Package storetest 为测试创建隔离的 PostgreSQL schema 或独立数据库（基于 TEST_DATABASE_URL），测试结束自动清理。
package storetest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

func URL(t testing.TB) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is not set; point it at a PostgreSQL database for tests (make test sets it from deploy/.env)")
	}
	return dsn
}

// Schema 在 TEST_DATABASE_URL 中创建测试独占空 schema 并在清理阶段删除。
func Schema(t testing.TB) string {
	t.Helper()
	dsn := URL(t)
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	schema := "test_" + hex.EncodeToString(b)
	if err := sqldb.CreateSchema(context.Background(), dsn, schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sqldb.DropSchema(context.Background(), dsn, schema); err != nil {
			t.Errorf("drop test schema %s: %v", schema, err)
		}
	})
	return schema
}

// Database 创建测试独占空库（供全运行时多 schema 装配测试使用）并在清理阶段删除。
func Database(t testing.TB) string {
	t.Helper()
	dsn := URL(t)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	name := "test_" + hex.EncodeToString(b)
	admin := func(stmt string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return err
		}
		defer c.Close(context.Background())
		// DROP DATABASE 在 PostgreSQL 里会等在途的检查点落盘并再跑一次，并行测试期间可超过 30 秒。
		_, err = c.Exec(context.Background(), stmt)
		return err
	}
	if err := admin(`CREATE DATABASE ` + pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("create test database %s: %v", name, err)
	}
	t.Cleanup(func() {
		if err := admin(`DROP DATABASE IF EXISTS ` + pgx.Identifier{name}.Sanitize() + ` WITH (FORCE)`); err != nil {
			t.Errorf("drop test database %s: %v", name, err)
		}
	})
	u.Path = "/" + name
	return u.String()
}

// Open 在独占 schema 上打开单连接池（MaxOpenConns=1），用于在测试期暴露事务内二次借连接导致的写锁死锁。
func Open(t testing.TB) *sql.DB {
	t.Helper()
	db := OpenPool(t)
	db.SetMaxOpenConns(1)
	return db
}

// OpenPool 在独占 schema 上按默认连接池配置打开数据库。
func OpenPool(t testing.TB) *sql.DB {
	t.Helper()
	return OpenSchema(t, Schema(t))
}

// OpenSchema 打开指定 schema（供同一测试重开复用），清理阶段关闭。
func OpenSchema(t testing.TB, schema string) *sql.DB {
	t.Helper()
	db, err := sqldb.Open(context.Background(), URL(t), schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func Connector(t testing.TB, schema string) driver.Connector {
	t.Helper()
	k, err := sqldb.Connector(URL(t), schema)
	if err != nil {
		t.Fatal(err)
	}
	return k
}
