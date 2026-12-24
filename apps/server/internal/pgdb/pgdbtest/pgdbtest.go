// Package pgdbtest 让一个包的测试在 TEST_DATABASE_URL 所在的服务器上独占一个新建的库：投递、队列与领取会处理库里全部的待办行，
// 不能碰别的包并行使用的共用库。只给测试用（服务器的账号要能建库）。
package pgdbtest

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

// Main 在 TEST_DATABASE_URL 所在的服务器上建一个名为 test_<prefix>_<随机> 的库，把 TEST_DATABASE_URL 改指向它，跑 m.Run，之后删掉
// 这个库；db 不为 nil 时另经 pgdb.Open（跑迁移）打开它交给 *db。没设 TEST_DATABASE_URL 时照常跑（要库的测试自行跳过）。回答给
// os.Exit 的退出码。
func Main(m *testing.M, prefix string, db **sql.DB) int {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		return m.Run()
	}
	u, err := url.Parse(dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "parse TEST_DATABASE_URL:", err)
		return 1
	}
	name := pgx.Identifier{fmt.Sprintf("test_%s_%016x", prefix, rand.Uint64())}.Sanitize()
	if err := admin(dsn, `CREATE DATABASE `+name); err != nil {
		fmt.Fprintln(os.Stderr, "create the test database:", err)
		return 1
	}
	defer func() { _ = admin(dsn, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`) }()
	u.Path = "/" + strings.Trim(name, `"`)
	if err := os.Setenv("TEST_DATABASE_URL", u.String()); err != nil {
		fmt.Fprintln(os.Stderr, "point TEST_DATABASE_URL at the test database:", err)
		return 1
	}
	if db != nil {
		if *db, err = pgdb.Open(context.Background(), u.String()); err != nil {
			fmt.Fprintln(os.Stderr, "open the test database:", err)
			return 1
		}
		defer (*db).Close()
	}
	return m.Run()
}

// admin 在服务器的管理连接（TEST_DATABASE_URL 原来指的库）上执行一句 DDL。
func admin(dsn, stmt string) error {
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
