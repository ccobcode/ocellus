package automator_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

// 可注入故障的数据库连接: 查询文本含某个子串就失败 (若干次, 或一直失败直到撤掉). 包在真驱动 (sqldb 的连接) 外面 ——
// 用来测"数据库短暂不可用"的路径, 不必把整个连接池关掉 (那样单元什么也干不了).

var errInjected = errors.New("injected database fault")

type faultRule struct {
	substr    string
	remaining int // <0: 一直失败
}

type faultSet struct {
	mu    sync.Mutex
	rules []*faultRule
}

// fail 让之后文本含 substr 的语句失败 times 次 (times<0 一直失败).
func (f *faultSet) fail(substr string, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules = append(f.rules, &faultRule{substr: substr, remaining: times})
}

func (f *faultSet) check(query string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rules {
		if r.remaining == 0 || !strings.Contains(query, r.substr) {
			continue
		}
		if r.remaining > 0 {
			r.remaining--
		}
		return errInjected
	}
	return nil
}

type faultConnector struct {
	base   driver.Connector
	faults *faultSet
}

func (c *faultConnector) Connect(ctx context.Context) (driver.Conn, error) {
	cn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &faultConn{Conn: cn, faults: c.faults}, nil
}

func (c *faultConnector) Driver() driver.Driver { return c.base.Driver() }

// faultConn 转发驱动连接支持的全部可选接口 (含参数转换 CheckNamedValue) (少了其中任何一个, database/sql 会退回到预编译路径或旧的无 ctx 接口).
type faultConn struct {
	driver.Conn
	faults *faultSet
}

func (c *faultConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.faults.check(q); err != nil {
		return nil, err
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *faultConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.faults.check(q); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c *faultConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	if err := c.faults.check(q); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
}

func (c *faultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *faultConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *faultConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

// CheckNamedValue 转交给底下的连接: 参数 (数组等) 照驱动的规矩转换.
func (c *faultConn) CheckNamedValue(v *driver.NamedValue) error {
	if ch, ok := c.Conn.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(v)
	}
	return driver.ErrSkip
}

func (c *faultConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

// openFaultDB 同 setup 里的库 (这个测试的库 dbSchema, 一条连接), 但连接可以注入故障.
func openFaultDB(t *testing.T) (*sql.DB, *faultSet) {
	t.Helper()
	base := storetest.Connector(t, dbSchema(t))
	faults := &faultSet{}
	db := sql.OpenDB(&faultConnector{base: base, faults: faults})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db, faults
}

// openFaultStore 同 openFaultDB, 并在它上面开 Agent 的 store.
func openFaultStore(t *testing.T) (*store.Store, *sql.DB, *faultSet) {
	t.Helper()
	db, faults := openFaultDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return st, db, faults
}
