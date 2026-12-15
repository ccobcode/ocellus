// Package sqldb 封装单 PostgreSQL schema 的 pgx 连接池, 迁移与写串行化.
// 连接固定 search_path 与 UTC 时区: 时间使用 TIMESTAMPTZ (事务内 now() 一致), JSON 按原文存储以保持模型历史逐字节稳定.
// 同 schema 的事务与事务外写操作均持会话级 advisory lock 串行执行, 读操作无锁; 等锁超过 LockTimeout 返回 IsBusy.
// 事务内读写必须经当前事务连接执行, 严禁再从连接池取连接写库以免自锁.
package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// RuntimeSchema 是运行时数据表所在的 schema.
const RuntimeSchema = "runtime"

// LockTimeout 是写锁与行锁的等待上限.
const LockTimeout = 30 * time.Second

// Open 确保 schema 存在并返回固定 search_path 的连接池.
func Open(ctx context.Context, dsn, schema string) (*sql.DB, error) {
	k, err := Connector(dsn, schema)
	if err != nil {
		return nil, err
	}
	if err := CreateSchema(ctx, dsn, schema); err != nil {
		return nil, err
	}
	db := sql.OpenDB(k)
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open the database (schema %s): %w", schema, err)
	}
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}

// Connector 返回固定 search_path, UTC 时区与 schema 写锁的连接器, 需调用方确保 schema 存在.
func Connector(dsn, schema string) (driver.Connector, error) {
	if !validSchema(schema) {
		return nil, fmt.Errorf("invalid schema name %q", schema)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse the database URL: %w", err)
	}
	cfg.RuntimeParams["search_path"] = schema
	cfg.RuntimeParams["timezone"] = "UTC"
	cfg.RuntimeParams["lock_timeout"] = fmt.Sprintf("%dms", LockTimeout.Milliseconds())
	inner := stdlib.GetConnector(*cfg, stdlib.OptionAfterConnect(func(_ context.Context, c *pgx.Conn) error {
		c.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC}})
		return nil
	}))
	return &connector{inner: inner, key: lockKey(schema)}, nil
}

// WithSchema 返回经 options 参数固定 search_path 的 postgres:// 连接串 (保留原有 options), 供插件边车使用.
func WithSchema(dsn, schema string) (string, error) {
	if !validSchema(schema) {
		return "", fmt.Errorf("invalid schema name %q", schema)
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", errors.New("the database URL must be a postgres:// URL")
	}
	q := u.Query()
	q.Set("options", strings.TrimSpace(q.Get("options")+" -c search_path="+schema))
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20") // 空格写成 %20: 有的客户端不把 + 当空格
	return u.String(), nil
}

// Migrate 经按 schema 隔离的会话锁将 db 迁移至 fsys 最新版本; 库版本高于内置迁移时拒绝启动.
func Migrate(ctx context.Context, db *sql.DB, fsys fs.FS, table string) error {
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return fmt.Errorf("read the current schema: %w", err)
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(lockKey("migrate:" + schema)))
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, fsys, goose.WithTableName(table), goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("migrations of schema %s: %w", schema, err)
	}
	current, latest, err := p.GetVersions(ctx)
	if err != nil {
		return fmt.Errorf("migrations of schema %s: %w", schema, err)
	}
	if current > latest {
		return fmt.Errorf("schema %s is at version %d (%s), newer than the latest migration %d; it was written by a newer build", schema, current, table, latest)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("migrate schema %s: %w", schema, err)
	}
	return nil
}

// DropSchema 级联删除 schema (测试清理用).
func DropSchema(ctx context.Context, dsn, schema string) error {
	if !validSchema(schema) {
		return fmt.Errorf("invalid schema name %q", schema)
	}
	return withConn(ctx, dsn, func(c *pgx.Conn) error {
		_, err := c.Exec(ctx, `DROP SCHEMA IF EXISTS `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
		return err
	})
}

var schemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func validSchema(s string) bool { return schemaRE.MatchString(s) && !strings.HasPrefix(s, "pg_") }

func CreateSchema(ctx context.Context, dsn, schema string) error {
	if !validSchema(schema) {
		return fmt.Errorf("invalid schema name %q", schema)
	}
	return withConn(ctx, dsn, func(c *pgx.Conn) error {
		_, err := c.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{schema}.Sanitize())
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "42P06") { // 并发创建冲突
			return nil
		}
		if err != nil {
			return fmt.Errorf("create schema %s: %w", schema, err)
		}
		return nil
	})
}

func withConn(ctx context.Context, dsn string, fn func(*pgx.Conn) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect to the database: %w", err)
	}
	defer c.Close(context.Background())
	return fn(c)
}

func lockKey(name string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("ocellus.write:" + name))
	return int64(h.Sum64())
}

type connector struct {
	inner driver.Connector
	key   int64
}

func (k *connector) Connect(ctx context.Context) (driver.Conn, error) {
	c, err := k.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &conn{Conn: c.(*stdlib.Conn), key: k.key}, nil
}

func (k *connector) Driver() driver.Driver { return k.inner.Driver() }

// conn 为 pgx 连接附加 schema 级写锁: 事务全程持锁, 事务外写操作在执行及读取返回行期间持锁.
type conn struct {
	*stdlib.Conn
	key    int64
	inTx   bool
	locked bool
	bad    bool // 解锁失败时标记连接废弃, 关闭连接自动释锁
}

func (c *conn) lock(ctx context.Context) error {
	if _, err := c.Conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, []driver.NamedValue{{Ordinal: 1, Value: c.key}}); err != nil {
		return err
	}
	c.locked = true
	return nil
}

func (c *conn) unlock() {
	if !c.locked {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, []driver.NamedValue{{Ordinal: 1, Value: c.key}}); err != nil {
		c.bad = true
		return
	}
	c.locked = false
}

func (c *conn) Begin() (driver.Tx, error) { return c.BeginTx(context.Background(), driver.TxOptions{}) }

func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := c.lock(ctx); err != nil {
		return nil, err
	}
	tx, err := c.Conn.BeginTx(ctx, opts)
	if err != nil {
		c.unlock()
		return nil, err
	}
	c.inTx = true
	return &txn{Tx: tx, c: c}, nil
}

// writeStmt 匹配写语句 (含 CTE 中的写), 误判仅多持一次写锁.
var writeStmt = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|MERGE|TRUNCATE)\b`)

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.inTx || !writeStmt.MatchString(query) {
		return c.Conn.ExecContext(ctx, query, args)
	}
	if err := c.lock(ctx); err != nil {
		return nil, err
	}
	defer c.unlock()
	return c.Conn.ExecContext(ctx, query, args)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.inTx || !writeStmt.MatchString(query) {
		return c.Conn.QueryContext(ctx, query, args)
	}
	if err := c.lock(ctx); err != nil {
		return nil, err
	}
	rows, err := c.Conn.QueryContext(ctx, query, args)
	if err != nil {
		c.unlock()
		return nil, err
	}
	return &lockedRows{Rows: rows.(*stdlib.Rows), c: c}, nil
}

func (c *conn) ResetSession(ctx context.Context) error {
	if c.locked {
		c.unlock()
	}
	if c.bad {
		return driver.ErrBadConn
	}
	return c.Conn.ResetSession(ctx)
}

func (c *conn) IsValid() bool { return !c.bad }

type txn struct {
	driver.Tx
	c *conn
}

func (t *txn) Commit() error {
	err := t.Tx.Commit()
	t.c.inTx = false
	t.c.unlock()
	return err
}

func (t *txn) Rollback() error {
	err := t.Tx.Rollback()
	t.c.inTx = false
	t.c.unlock()
	return err
}

// lockedRows 在事务外写查询返回行关闭时释放写锁.
type lockedRows struct {
	*stdlib.Rows
	c *conn
}

func (r *lockedRows) Close() error {
	err := r.Rows.Close()
	r.c.unlock()
	return err
}

// IsUnique 判断 err 是否为唯一键 (或主键) 冲突.
func IsUnique(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.Code == "23505"
}

// IsBusy 判断 err 是否为等锁超时 (lock_timeout 耗尽), 供调用方触发重试.
func IsBusy(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.Code == "55P03"
}
