// Package store 是 Agent 模块持久化层与 runtime schema 迁移入口 (含 runstore 所用表), 表带 agent_ 前缀, 版本表为 agent_goose_version.
// 状态变更与事件写入经 InTx 同事务提交; 仅在事务内成立的状态跃迁方法定义在 Tx 上.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"

	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var ErrNotFound = errors.New("not found")

type q interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Store struct {
	db *sql.DB // 事务内为 nil
	q  q
	// obs 在连接池与派生事务间共享; log 仅在事务内非 nil, 用于汇集待提交变更.
	obs *observer
	log *Commit
}

// Open 在指定连接池上执行 runtime schema 迁移并建立 Store; 库版本高于内置迁移时拒绝打开.
func Open(ctx context.Context, db *sql.DB) (*Store, error) {
	if err := migrate(ctx, db); err != nil {
		return nil, err
	}
	return &Store{db: db, q: cleaningQ{db}, obs: &observer{}}, nil
}

const versionTable = "agent_goose_version"

func migrate(ctx context.Context, db *sql.DB) error {
	sub, err := fsSub()
	if err != nil {
		return err
	}
	return sqldb.Migrate(ctx, db, sub, versionTable)
}

// Tx 为绑定在写事务上的 Store; 需要读改写原子性的状态跃迁方法仅定义在 Tx 上.
type Tx struct{ *Store }

// InTx 在写事务内执行 fn (嵌套调用复用当前事务), 返回错误或 panic 均回滚以立即释放 schema 写锁.
// 提交成功后向观察者投递完整 Commit; Commit 回包报错时仅投递变更方面与事实, 省略消息列表.
func (s *Store) InTx(ctx context.Context, fn func(tx *Tx) error) error {
	if s.db == nil {
		return fn(&Tx{s})
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	in := &Store{q: cleaningQ{tx}, obs: s.obs, log: &Commit{}}
	if err := fn(&Tx{in}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		s.obs.deliver(Commit{Changed: in.log.Changed, Deleted: in.log.Deleted, Events: in.log.Events, Facts: in.log.Facts})
		return err
	}
	s.obs.deliver(*in.log)
	return nil
}

// Optional 在 SAVEPOINT 内执行可失败的诊断写入; 失败时仅回滚保存点并返回错误, 外层事务继续.
func (tx *Tx) Optional(ctx context.Context, fn func() error) error {
	if _, err := tx.q.ExecContext(ctx, `SAVEPOINT optional`); err != nil {
		return err
	}
	if err := fn(); err != nil {
		if _, rerr := tx.q.ExecContext(ctx, `ROLLBACK TO SAVEPOINT optional`); rerr != nil {
			return rerr
		}
		return err
	}
	_, err := tx.q.ExecContext(ctx, `RELEASE SAVEPOINT optional`)
	return err
}

// ExecContext 供 runstore 复用连接或事务 (由 arch 测试约束仅 runstore 调用); 仅在 RowsAffected > 0 时按写表记录变更事实.
func (s *Store) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := s.q.ExecContext(ctx, query, args...)
	if err == nil {
		if n, aerr := res.RowsAffected(); aerr != nil || n > 0 {
			s.noteWrites(query)
		}
	}
	return res, err
}

// QueryContext 供 runstore 执行只读查询; 写语句须走 ExecContext 或带 RETURNING 的 QueryRowContext.
func (s *Store) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.q.QueryContext(ctx, query, args...)
}

// QueryRowContext 供 runstore 执行单行查询或带 RETURNING 的写语句; Scan 成功时记录写表变更事实.
func (s *Store) QueryRowContext(ctx context.Context, query string, args ...any) *Row {
	return &Row{Row: s.q.QueryRowContext(ctx, query, args...), s: s, query: query}
}

type Row struct {
	*sql.Row
	s     *Store
	query string
}

func (r *Row) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if err == nil {
		r.s.noteWrites(r.query)
	}
	return err
}

type Scanner = interface{ Scan(...any) error }

// Collect 遍历并关闭 rows, 逐行经 scan 追加至 out.
func Collect[T any](out []T, rows *sql.Rows, err error, scan func(Scanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func ScanValue[T any](r Scanner) (T, error) {
	var v T
	err := r.Scan(&v)
	return v, err
}

func Ptr[T any](n sql.Null[T]) *T {
	if !n.Valid {
		return nil
	}
	return &n.V
}

func micros(interval string) string {
	return "(EXTRACT(EPOCH FROM " + interval + ") * 1000000)::bigint"
}

func epochMicros(at string) string {
	return "(EXTRACT(EPOCH FROM " + at + ") * 1000000)::bigint"
}

func NotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
