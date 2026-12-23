// Package pgdb 管理 Ocellus (public schema) 的 PostgreSQL 连接池, 嵌入迁移与通用分页/邻接查询.
package pgdb

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Open 连接数据库并执行嵌入迁移; 固定 search_path=public, 避免 "$user" 或其他 schema 遮蔽 Ocellus 表.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse the database URL: %w", err)
	}
	cfg.RuntimeParams["search_path"] = "public"
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(24)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	if err := Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// Migrate 经 goose 会话锁串行执行嵌入迁移 (版本记于 public.goose_db_version), 库版本高于当前构建时拒绝执行.
func Migrate(ctx context.Context, db *sql.DB) error {
	fsys, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, fsys, goose.WithSessionLocker(locker), goose.WithAllowOutofOrder(true))
	if err != nil {
		return fmt.Errorf("load postgres migrations: %w", err)
	}
	current, latest, err := p.GetVersions(ctx)
	if err != nil {
		return fmt.Errorf("read the postgres migration version: %w", err)
	}
	if current > latest {
		return fmt.Errorf("the database is at migration version %d, newer than the latest migration %d; it was written by a newer build", current, latest)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("apply postgres migrations: %w", err)
	}
	return nil
}

func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// EscapeLike 转义 LIKE/ILIKE 通配符 (默认转义符为反斜杠), 用户输入按字面匹配.
func EscapeLike(s string) string { return likeEscaper.Replace(s) }

// Contains 返回按字面子串匹配 s 的 LIKE/ILIKE 模式.
func Contains(s string) string { return "%" + EscapeLike(s) + "%" }

// Filter 构造列表 WHERE 条件: Conds 仅接收代码常量片段 (AND 拼接), 参数经 Args 绑定.
type Filter struct {
	Conds []string
	Args  []any
	// hits 为多词检索的逐词命中条件, List 据此按命中词数排序 (见 Keywords).
	hits []string
}

// Add 加一条条件: cond 里的 %d (或 %[1]d) 填 v 的占位符编号.
func (f *Filter) Add(cond string, v any) {
	f.Args = append(f.Args, v)
	f.Conds = append(f.Conds, fmt.Sprintf(cond, len(f.Args)))
}

// Words 把检索词按空白切开, 忽略大小写去重.
func Words(q string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.Fields(q) {
		if k := strings.ToLower(w); !seen[k] {
			seen[k] = true
			out = append(out, w)
		}
	}
	return out
}

// Keywords 加关键词检索, 同常见搜索引擎: q 按空白切词, 命中任一词即入选, 多词时 List 把命中词多的排在前面.
// cond 是单个词的匹配条件, 其中 %[1]d 填该词字面子串 ILIKE 模式的占位符.
func (f *Filter) Keywords(cond, q string) {
	var hits []string
	for _, w := range Words(q) {
		f.Args = append(f.Args, Contains(w))
		hits = append(hits, fmt.Sprintf(cond, len(f.Args)))
	}
	if len(hits) > 0 {
		f.Conds = append(f.Conds, AnyOf(hits))
		f.hits = hits
	}
}

// Where 返回 f 的 WHERE 子句 (带前导空格), 无条件时为空串.
func (f Filter) Where() string {
	if len(f.Conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(f.Conds, " AND ")
}

// StatusSet 解析逗号分隔的状态筛选: 取值须在 valid 内, 空或 all 表示不限 (返回 nil); bad 为首个不认识的取值.
func StatusSet(raw string, valid []string) (set []string, bad string) {
	for _, part := range strings.Split(raw, ",") {
		st := strings.ToLower(strings.TrimSpace(part))
		switch {
		case st == "" || st == "all":
		case !slices.Contains(valid, st):
			return nil, st
		case !slices.Contains(set, st):
			set = append(set, st)
		}
	}
	return set, ""
}

// CountBy 按 col 分组统计 from 中满足 f 的行数; from 与 col 必须为调用方代码常量.
func CountBy(ctx context.Context, db *sql.DB, from, col string, f Filter) (map[string]int, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+col+", count(*) FROM "+from+f.Where()+" GROUP BY "+col, f.Args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}

// AnyOf 把逐词命中条件合成 "命中任一词".
func AnyOf(hits []string) string { return "(" + strings.Join(hits, " OR ") + ")" }

// ByHits 在 order 前加上按命中词数从多到少的排序; 不足两个词时原样返回.
func ByHits(hits []string, order string) string {
	if len(hits) < 2 {
		return order
	}
	n := make([]string, len(hits))
	for i, h := range hits {
		n[i] = "(" + h + ")::int"
	}
	return "(" + strings.Join(n, " + ") + ") DESC, " + order
}

// Order 按白名单 keys 生成 ORDER BY 片段 (前缀 "-" 为倒序, 未知键回落 id DESC); 附加同方向的 id 保证翻页稳定, 按 `列 DESC, id DESC` 建的索引正反两个方向都用得上.
// 可空列在 keys 里写成 "列 NULLS LAST", 空值恒排最后; 非空列不写, 否则倒序与索引的空值次序不符, 排序用不上索引.
func Order(sort string, keys map[string]string, id string) string {
	col, ok := keys[strings.TrimPrefix(sort, "-")]
	if !ok {
		return id + " DESC"
	}
	dir := " ASC"
	if strings.HasPrefix(sort, "-") {
		dir = " DESC"
	}
	nulls := ""
	if bare, ok := strings.CutSuffix(col, nullsLast); ok {
		col, nulls = bare, nullsLast
	}
	return col + dir + nulls + ", " + id + dir
}

const nullsLast = " NULLS LAST"

// List 执行分页查询 (默认 50, 上限 200); cols, from 与 order 必须为调用方代码常量.
func List[T any](ctx context.Context, db *sql.DB, cols, from string, f Filter, order string, limit, offset int, scan func(func(...any) error) (T, error)) (httpx.Page[T], error) {
	return list(ctx, db, cols, from+f.Where(), from+f.Where(), f, ByHits(f.hits, order), limit, offset, scan)
}

// ListBranches 同 List, 查询的 view 是 branches 各视图的 UNION ALL. 排序与 LIMIT 不会下推进 UNION ALL 里带联结的分支, 直接查 view 要读完全部行;
// 这里让每个分支 (以 view 为别名, 条件照常引用) 各自按 order 取前 offset+limit 行再合并, 分支内的排序索引得以生效.
func ListBranches[T any](ctx context.Context, db *sql.DB, cols, view string, branches []string, f Filter, order string, limit, offset int, scan func(func(...any) error) (T, error)) (httpx.Page[T], error) {
	order = ByHits(f.hits, order)
	parts := make([]string, len(branches))
	for i, b := range branches {
		parts[i] = fmt.Sprintf("(SELECT * FROM %s AS %s%s ORDER BY %s LIMIT $%d::bigint + $%d::bigint)", b, view, f.Where(), order, len(f.Args)+1, len(f.Args)+2)
	}
	return list(ctx, db, cols, view+f.Where(), "("+strings.Join(parts, " UNION ALL ")+") AS "+view, f, order, limit, offset, scan)
}

// list 计 countFrom 的总数并取 pageFrom 的一页; pageFrom 里 LIMIT 与 OFFSET 的占位符紧随 f.Args 之后.
func list[T any](ctx context.Context, db *sql.DB, cols, countFrom, pageFrom string, f Filter, order string, limit, offset int, scan func(func(...any) error) (T, error)) (httpx.Page[T], error) {
	if limit <= 0 {
		limit = 50
	}
	page := httpx.Page[T]{Items: []T{}}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+countFrom, f.Args...).Scan(&page.Total); err != nil {
		return httpx.Page[T]{}, err
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT %s FROM %s ORDER BY %s LIMIT $%d OFFSET $%d", cols, pageFrom, order, len(f.Args)+1, len(f.Args)+2),
		append(f.Args, min(limit, 200), max(offset, 0))...)
	if err != nil {
		return httpx.Page[T]{}, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scan(rows.Scan)
		if err != nil {
			return httpx.Page[T]{}, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
