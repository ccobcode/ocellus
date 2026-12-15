// Package finding 管理安全漏洞记录 (findings 表).
package finding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var (
	ErrInvalid  = errors.New("invalid finding input")
	ErrNotFound = errors.New("finding not found")
)

var (
	Severities = []string{"critical", "high", "medium", "low"}
	// Categories 是按 OWASP Top 10:2025 归一化的封闭漏洞类型枚举 (含兜底 other).
	Categories = []string{
		"broken-access-control",
		"security-misconfiguration",
		"supply-chain-failures",
		"cryptographic-failures",
		"injection",
		"insecure-design",
		"authentication-failures",
		"integrity-failures",
		"logging-alerting-failures",
		"exceptional-conditions",
		"other",
	}
	Statuses       = []string{"draft", "confirmed", "dispatched", "retesting", "fixed", "accepted", "false_positive"}
	OpenStatuses   = []string{"draft", "confirmed", "dispatched", "retesting"}
	ClosedStatuses = []string{"fixed", "accepted", "false_positive"}
)

func Open(status string) bool { return slices.Contains(OpenStatuses, status) }

// ParseStatuses 解析逗号分隔的状态筛选 (支持 open/closed 组名; 空或 all 返回 nil).
func ParseStatuses(raw string) ([]string, error) {
	var out []string
	add := func(st string) {
		if !slices.Contains(out, st) {
			out = append(out, st)
		}
	}
	for _, part := range strings.Split(raw, ",") {
		st := strings.ToLower(strings.TrimSpace(part))
		switch {
		case st == "" || st == "all":
		case st == "open":
			for _, s := range OpenStatuses {
				add(s)
			}
		case st == "closed":
			for _, s := range ClosedStatuses {
				add(s)
			}
		case slices.Contains(Statuses, st):
			add(st)
		default:
			return nil, invalidf("unsupported status %q", st)
		}
	}
	return out, nil
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

type Finding struct {
	ID               int64     `json:"id"`
	Key              string    `json:"key"`
	OrganizationID   int64     `json:"organization_id"`
	Title            string    `json:"title"`
	Severity         string    `json:"severity"`
	Category         string    `json:"category"`
	Summary          string    `json:"summary"`
	BodyMD           string    `json:"body_md,omitempty"`
	Boundaries       string    `json:"boundaries,omitempty"`
	DerivationReason string    `json:"derivation_reason,omitempty"`
	ExpkitRuleID     string    `json:"expkit_rule_id,omitempty"`
	AssetIDs         []int64   `json:"asset_ids"`
	HostIDs          []int64   `json:"host_ids"`
	Status           string    `json:"status"`
	Remark           string    `json:"remark,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type Counts struct {
	Findings int `json:"findings"`
}

var findingSorts = map[string]string{
	"updated_at": "updated_at",
	"severity":   "array_position(ARRAY['low', 'medium', 'high', 'critical'], severity)",
}

type Filter struct {
	OrganizationID int64
	Severity       string
	Category       string
	Status         string
	AssetIDs       []int64
	HostIDs        []int64
	NoAssets       bool
	Query          string
	Limit          int
	Offset         int
	Sort           string
}

type Tally struct {
	OrganizationID int64
	Severity       string
	Category       string
	Status         string
	N              int
}

type HostTally struct {
	Host     string
	Severity string
	N        int
}

type store struct {
	db *sql.DB
}

func newStore(db *sql.DB) *store { return &store{db: db} }

const selectCols = `
	id, key, organization_id, title, severity, category, summary,
	body_md, boundaries, derivation_reason, expkit_rule_id, asset_ids, host_ids,
	status, remark, created_at, updated_at`

func scanFinding(scan func(...any) error) (Finding, error) {
	var f Finding
	// database/sql 不认 BIGINT[]: pgx 的 stdlib 按文本交出数组, 由 pgtype 解析.
	err := scan(
		&f.ID, &f.Key, &f.OrganizationID, &f.Title, &f.Severity, &f.Category, &f.Summary,
		&f.BodyMD, &f.Boundaries, &f.DerivationReason, &f.ExpkitRuleID, pgtype.NewMap().SQLScanner(&f.AssetIDs),
		pgtype.NewMap().SQLScanner(&f.HostIDs), &f.Status, &f.Remark, &f.CreatedAt, &f.UpdatedAt,
	)
	return f, err
}

func (s *store) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM findings WHERE deleted_at IS NULL`).Scan(&c.Findings)
	return c, err
}

func (f Filter) where() (pgdb.Filter, error) {
	w := pgdb.Filter{Conds: []string{"deleted_at IS NULL"}}
	if f.OrganizationID > 0 {
		w.Add("organization_id = $%d", f.OrganizationID)
	}
	if sev := strings.ToLower(strings.TrimSpace(f.Severity)); sev != "" && sev != "all" {
		if !slices.Contains(Severities, sev) {
			return w, invalidf("unsupported severity %q", sev)
		}
		w.Add("severity = $%d", sev)
	}
	if cat := strings.ToLower(strings.TrimSpace(f.Category)); cat != "" && cat != "all" {
		if !slices.Contains(Categories, cat) {
			return w, invalidf("unsupported category %q", cat)
		}
		w.Add("category = $%d", cat)
	}
	statuses, err := ParseStatuses(f.Status)
	if err != nil {
		return w, err
	}
	if len(statuses) > 0 {
		w.Add("status = ANY($%d)", statuses)
	}
	switch {
	case len(f.AssetIDs) > 0 && len(f.HostIDs) > 0:
		w.Args = append(w.Args, f.AssetIDs, f.HostIDs)
		w.Conds = append(w.Conds, fmt.Sprintf("(asset_ids && $%d::bigint[] OR host_ids && $%d::bigint[])", len(w.Args)-1, len(w.Args)))
	case len(f.AssetIDs) > 0:
		w.Add("asset_ids && $%d::bigint[]", f.AssetIDs)
	case len(f.HostIDs) > 0:
		w.Add("host_ids && $%d::bigint[]", f.HostIDs)
	}
	if f.NoAssets {
		w.Conds = append(w.Conds, "cardinality(asset_ids) = 0 AND cardinality(host_ids) = 0")
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		w.Add("(title ILIKE $%[1]d OR summary ILIKE $%[1]d OR category ILIKE $%[1]d OR key ILIKE $%[1]d OR expkit_rule_id ILIKE $%[1]d)", pgdb.Contains(q))
	}
	return w, nil
}

func (s *store) List(ctx context.Context, f Filter) (httpx.Page[Finding], error) {
	w, err := f.where()
	if err != nil {
		return httpx.Page[Finding]{}, err
	}
	return pgdb.List(ctx, s.db, selectCols, "findings", w, pgdb.Order(f.Sort, findingSorts, "id"), f.Limit, f.Offset, scanFinding)
}

func (s *store) Tallies(ctx context.Context, f Filter) ([]Tally, error) {
	w, err := f.where()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT organization_id, severity, category, status, count(*)
		FROM findings WHERE `+strings.Join(w.Conds, " AND ")+`
		GROUP BY 1, 2, 3, 4`, w.Args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tally{}
	for rows.Next() {
		var t Tally
		if err := rows.Scan(&t.OrganizationID, &t.Severity, &t.Category, &t.Status, &t.N); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *store) AssetIDs(ctx context.Context, f Filter, open bool) ([]int64, error) {
	w, err := f.where()
	if err != nil {
		return nil, err
	}
	if open {
		w.Add("status = ANY($%d)", OpenStatuses)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT unnest(asset_ids) FROM findings WHERE `+strings.Join(w.Conds, " AND "), w.Args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *store) hostTallies(ctx context.Context, f Filter, hostOf, hostKey map[int64]string) ([]HostTally, error) {
	w, err := f.where()
	if err != nil {
		return nil, err
	}
	split := func(m map[int64]string) ([]int64, []string) {
		ids, keys := make([]int64, 0, len(m)), make([]string, 0, len(m))
		for id, k := range m {
			ids, keys = append(ids, id), append(keys, k)
		}
		return ids, keys
	}
	assetIDs, assetHosts := split(hostOf)
	hostIDs, hostKeys := split(hostKey)
	n := len(w.Args)
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT COALESCE(g.host, ''), severity, count(*)
		FROM findings
		LEFT JOIN LATERAL (
			SELECT m.host
			FROM unnest(asset_ids) a(id)
			JOIN unnest($%d::bigint[], $%d::text[]) m(id, host) ON m.id = a.id
			UNION
			SELECT k.host
			FROM unnest(host_ids) h(id)
			JOIN unnest($%d::bigint[], $%d::text[]) k(id, host) ON k.id = h.id
		) g ON TRUE
		WHERE %s
		GROUP BY 1, 2`, n+1, n+2, n+3, n+4, strings.Join(w.Conds, " AND ")), append(w.Args, assetIDs, assetHosts, hostIDs, hostKeys)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostTally{}
	for rows.Next() {
		var t HostTally
		if err := rows.Scan(&t.Host, &t.Severity, &t.N); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
