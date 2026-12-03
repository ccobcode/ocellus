package harness

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

// 可注入故障的数据库连接: 查询文本含某个子串就失败 (若干次, 或一直失败直到撤掉). 包在真驱动 (sqldb 的连接) 外面 ——
// 用来测"数据库短暂不可用"的路径, 不必把整个连接池关掉 (那样单元什么也干不了).

var errInjected = errors.New("injected database fault")

type faultRule struct {
	skip      int // 先放过这么多次匹配, 再开始失败
	substr    string
	remaining int // <0: 一直失败
	hits      int
}

type faultSet struct {
	mu      sync.Mutex
	rules   []*faultRule
	watches []*faultRule
	// lostCommits: 接下来这么多次提交, 服务器端真的提交了, 但回给调用方的是错误 (回包丢了).
	lostCommits int
	// commitRules: 事务里执行过含 substr 的语句的提交, 回包丢失 (若干次).
	commitRules []*faultRule
}

// loseCommitReplyWhen 让接下来 times 次,执行过含 substr 的语句的事务提交成功落库却返回错误 (回包丢了).
func (f *faultSet) loseCommitReplyWhen(substr string, times int) *faultRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &faultRule{substr: substr, remaining: times}
	f.commitRules = append(f.commitRules, r)
	return r
}

func (f *faultSet) takeLostCommitFor(queries []string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.commitRules {
		if r.remaining == 0 {
			continue
		}
		for _, q := range queries {
			if strings.Contains(q, r.substr) {
				r.remaining--
				r.hits++
				return true
			}
		}
	}
	return false
}

// loseCommitReplies 让接下来 n 次提交成功落库却返回错误 (提交成功但回包丢失).
func (f *faultSet) loseCommitReplies(n int) {
	f.mu.Lock()
	f.lostCommits = n
	f.mu.Unlock()
}

func (f *faultSet) takeLostCommit() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lostCommits > 0 {
		f.lostCommits--
		return true
	}
	return false
}

type faultTx struct {
	driver.Tx
	faults  *faultSet
	conn    *faultConn
	queries []string
}

func (t *faultTx) Commit() error {
	err := t.Tx.Commit()
	t.conn.tx = nil
	if err == nil && (t.faults.takeLostCommit() || t.faults.takeLostCommitFor(t.queries)) {
		return errInjected
	}
	return err
}

func (t *faultTx) Rollback() error {
	t.conn.tx = nil
	return t.Tx.Rollback()
}

// watch 只数文本含 substr 的语句执行了几次 (不注入故障), 用 hits 读数.
func (f *faultSet) watch(substr string) *faultRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &faultRule{substr: substr}
	f.watches = append(f.watches, r)
	return r
}

// fail 让之后文本含 substr 的语句失败 times 次 (times<0 一直失败), 返回规则 (hits 数它拦了几次).
func (f *faultSet) fail(substr string, times int) *faultRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &faultRule{substr: substr, remaining: times}
	f.rules = append(f.rules, r)
	return r
}

// failAfter 同 fail, 但先放过前 skip 次匹配的语句 (让前几次成功, 之后的失败).
func (f *faultSet) failAfter(substr string, skip, times int) *faultRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &faultRule{substr: substr, remaining: times, skip: skip}
	f.rules = append(f.rules, r)
	return r
}

func (f *faultSet) clear() {
	f.mu.Lock()
	f.rules = nil
	f.mu.Unlock()
}

func (f *faultSet) hits(r *faultRule) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return r.hits
}

func (f *faultSet) check(query string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.watches {
		if strings.Contains(query, w.substr) {
			w.hits++
		}
	}
	for _, r := range f.rules {
		if r.remaining == 0 || !strings.Contains(query, r.substr) {
			continue
		}
		if r.skip > 0 {
			r.skip--
			continue
		}
		r.hits++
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
	tx     *faultTx // 这条连接上正在进行的事务 (记下它执行过的语句)
}

func (c *faultConn) note(q string) {
	if c.tx != nil {
		c.tx.queries = append(c.tx.queries, q)
	}
}

func (c *faultConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.faults.check(q); err != nil {
		return nil, err
	}
	c.note(q)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *faultConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.faults.check(q); err != nil {
		return nil, err
	}
	c.note(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c *faultConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	if err := c.faults.check(q); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
}

func (c *faultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	c.tx = &faultTx{Tx: tx, faults: c.faults, conn: c}
	return c.tx, nil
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

// openFaultDB 同 openDB (测试独占的 schema, 一条连接), 但连接可以注入故障.
func openFaultDB(t *testing.T) (*sql.DB, *faultSet) {
	t.Helper()
	base := storetest.Connector(t, storetest.Schema(t))
	faults := &faultSet{}
	db := sql.OpenDB(&faultConnector{base: base, faults: faults})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db, faults
}
