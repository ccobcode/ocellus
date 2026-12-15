package organization

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// Exclusion 是 exclusions 表中的一条目标排除规则 (organization_id=0 为全局模板, >0 为组织独立规则).
type Exclusion struct {
	ID             int64      `json:"id"`
	OrganizationID int64      `json:"organization_id"`
	Kind           string     `json:"kind"`
	Pattern        string     `json:"pattern"`
	Category       string     `json:"category"`
	Action         string     `json:"action"`
	Reason         string     `json:"reason"`
	Enabled        bool       `json:"enabled"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (e Exclusion) toRule() rule.Exclusion {
	return rule.Exclusion{
		ID:        e.ID,
		Kind:      e.Kind,
		Pattern:   e.Pattern,
		Category:  e.Category,
		Action:    e.Action,
		Reason:    e.Reason,
		Enabled:   e.Enabled,
		ExpiresAt: e.ExpiresAt,
	}
}

type ExclusionFilter struct {
	OrganizationID int64
	Kind           string
	Category       string
	Action         string
	Query          string
	Enabled        *bool
	Limit          int
	Offset         int
	Sort           string
}

type ExclusionInput struct {
	OrganizationID int64      `json:"organization_id"`
	Kind           string     `json:"kind,omitempty"`
	Pattern        string     `json:"pattern"`
	Category       string     `json:"category,omitempty"`
	Action         string     `json:"action,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	Enabled        *bool      `json:"enabled,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
}

type ExclusionBatchItem struct {
	Input     string     `json:"input"`
	Exclusion *Exclusion `json:"exclusion,omitempty"`
	Created   bool       `json:"created"`
	Error     string     `json:"error,omitempty"`
}

type ExclusionMatchResult struct {
	Target   string          `json:"target"`
	Host     string          `json:"host"`
	Excluded bool            `json:"excluded"`
	Match    *rule.Exclusion `json:"match,omitempty"`
}

type InvalidError struct{ Msg, Key string }

func (e InvalidError) Error() string { return e.Msg }

func (InvalidError) HTTPStatus() int { return http.StatusBadRequest }

func (e InvalidError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

type NotFoundError struct{ Msg, Key string }

func (e NotFoundError) Error() string { return e.Msg }

func (NotFoundError) HTTPStatus() int { return http.StatusNotFound }

func (e NotFoundError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func notFoundf(format string, args ...any) error {
	return NotFoundError{Msg: fmt.Sprintf(format, args...)}
}

type ConflictError struct {
	Msg, Key string
	Args     map[string]any
}

func (e ConflictError) Error() string { return e.Msg }

func (ConflictError) HTTPStatus() int { return http.StatusConflict }

func (e ConflictError) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

// ExcludedError 表示目标命中组织排除规则 (映射 HTTP 403, key=exclusion.matched).
type ExcludedError struct {
	Target string
	Rule   rule.Exclusion
}

func Excluded(target string, m rule.Exclusion) error { return ExcludedError{Target: target, Rule: m} }

func (e ExcludedError) Error() string {
	msg := fmt.Sprintf("%s is excluded by the %s rule %s", e.Target, e.Rule.Kind, e.Rule.Pattern)
	if e.Rule.Reason != "" {
		msg += " (" + e.Rule.Reason + ")"
	}
	return msg
}

func (ExcludedError) HTTPStatus() int { return http.StatusForbidden }

func (e ExcludedError) ErrorKey() (string, map[string]any) {
	return "exclusion.matched", map[string]any{"target": e.Target, "kind": e.Rule.Kind, "pattern": e.Rule.Pattern, "reason": e.Rule.Reason}
}

const exclusionCols = `id, organization_id, kind, pattern, category, action, reason, enabled, expires_at, created_at, updated_at`

func scanExclusion(scan func(...any) error) (Exclusion, error) {
	var e Exclusion
	var exp sql.NullTime
	err := scan(&e.ID, &e.OrganizationID, &e.Kind, &e.Pattern, &e.Category, &e.Action, &e.Reason, &e.Enabled, &exp, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return e, err
	}
	if exp.Valid {
		t := exp.Time.UTC()
		e.ExpiresAt = &t
	}
	return e, nil
}

// exclusionCache 是按组织缓存的排除规则; gen 每次作废加一, 读库期间被作废的结果不进缓存.
type exclusionCache struct {
	gen   uint64
	byOrg map[int64]*exclusionEntry
}

// exclusionEntry 缓存组织启用规则与编译匹配器; until 为最早未过期规则时刻, 到点重编.
type exclusionEntry struct {
	rules []rule.Exclusion
	set   *rule.ExclusionSet
	until time.Time
}

func compileExclusionEntry(rules []rule.Exclusion, now time.Time) *exclusionEntry {
	e := &exclusionEntry{rules: rules, set: rule.CompileExclusionSet(rules, now)}
	for _, r := range rules {
		if r.ExpiresAt != nil && r.ExpiresAt.After(now) && (e.until.IsZero() || r.ExpiresAt.Before(e.until)) {
			e.until = *r.ExpiresAt
		}
	}
	return e
}

func (s *store) invalidateExclusions(orgID int64) {
	s.exclMu.Lock()
	defer s.exclMu.Unlock()
	s.exclCache.gen++
	if orgID < 0 {
		clear(s.exclCache.byOrg)
		return
	}
	delete(s.exclCache.byOrg, orgID)
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// exclusionsOf 读缓存; 未命中时经 q 读库 (事务内调用传入该事务, 避免再占连接池).
func (s *store) exclusionsOf(ctx context.Context, q queryer, orgID int64) (*exclusionEntry, error) {
	if orgID < 0 {
		orgID = 0
	}
	s.exclMu.RLock()
	cached, gen := s.exclCache.byOrg[orgID], s.exclCache.gen
	s.exclMu.RUnlock()
	now := time.Now()
	if cached != nil && (cached.until.IsZero() || now.Before(cached.until)) {
		return cached, nil
	}

	var list []rule.Exclusion
	if cached != nil {
		list = cached.rules
	} else {
		rows, err := q.QueryContext(ctx,
			`SELECT `+exclusionCols+` FROM exclusions WHERE organization_id = $1 AND enabled = TRUE ORDER BY id`, orgID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		list = make([]rule.Exclusion, 0)
		for rows.Next() {
			e, err := scanExclusion(rows.Scan)
			if err != nil {
				return nil, err
			}
			list = append(list, e.toRule())
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	entry := compileExclusionEntry(list, now)

	s.exclMu.Lock()
	if s.exclCache.gen == gen {
		if s.exclCache.byOrg == nil {
			s.exclCache.byOrg = map[int64]*exclusionEntry{}
		}
		s.exclCache.byOrg[orgID] = entry
	}
	s.exclMu.Unlock()
	return entry, nil
}

func (s *store) ActiveExclusions(ctx context.Context, orgID int64) ([]rule.Exclusion, error) {
	e, err := s.exclusionsOf(ctx, s.db, orgID)
	if err != nil {
		return nil, err
	}
	return e.rules, nil
}

func (s *store) ExclusionSetFor(ctx context.Context, orgID int64) (*rule.ExclusionSet, error) {
	e, err := s.exclusionsOf(ctx, s.db, orgID)
	if err != nil {
		return nil, err
	}
	return e.set, nil
}

func (s *store) MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error) {
	return s.matchExclusion(ctx, s.db, orgID, action, target)
}

func (s *store) matchExclusion(ctx context.Context, q queryer, orgID int64, action, target string) (*rule.Exclusion, error) {
	e, err := s.exclusionsOf(ctx, q, orgID)
	if err != nil {
		return nil, err
	}
	if m, ok := e.set.Match(target, action); ok {
		return &m, nil
	}
	return nil, nil
}

// TestExclusion 按 all -> survey -> probe 顺序匹配, 返回限制最宽的首条规则.
func (s *store) TestExclusion(ctx context.Context, orgID int64, target string) (ExclusionMatchResult, error) {
	clean := strings.TrimSpace(target)
	if clean == "" {
		return ExclusionMatchResult{}, invalidf("target is required")
	}
	host := rule.ExtractExclusionHost(clean)
	var m *rule.Exclusion
	for _, action := range rule.ExclusionActions {
		var err error
		if m, err = s.MatchExclusion(ctx, orgID, action, clean); err != nil {
			return ExclusionMatchResult{}, err
		}
		if m != nil {
			break
		}
	}
	return ExclusionMatchResult{
		Target:   clean,
		Host:     host,
		Excluded: m != nil,
		Match:    m,
	}, nil
}

func (s *store) ListExclusions(ctx context.Context, f ExclusionFilter) (httpx.Page[Exclusion], error) {
	if f.OrganizationID < 0 {
		return httpx.Page[Exclusion]{}, invalidf("organization_id cannot be negative")
	}
	var w pgdb.Filter
	w.Add("organization_id = $%d", f.OrganizationID)
	if f.Kind != "" {
		w.Add("kind = $%d", strings.ToLower(strings.TrimSpace(f.Kind)))
	}
	if f.Category != "" {
		w.Add("category = $%d", strings.ToLower(strings.TrimSpace(f.Category)))
	}
	if f.Action != "" {
		w.Add("action = $%d", strings.ToLower(strings.TrimSpace(f.Action)))
	}
	if f.Enabled != nil {
		w.Add("enabled = $%d", *f.Enabled)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pat := pgdb.Contains(q)
		w.Add("(pattern ILIKE $%[1]d OR reason ILIKE $%[1]d)", pat)
	}
	order := pgdb.Order(f.Sort, map[string]string{
		"updated_at": "updated_at",
		"created_at": "created_at",
		"expires_at": "expires_at",
		"pattern":    "pattern",
	}, "id")
	return pgdb.List(ctx, s.db, exclusionCols, "exclusions", w, order, f.Limit, f.Offset, scanExclusion)
}

func (s *store) GetExclusion(ctx context.Context, id int64) (Exclusion, error) {
	e, err := scanExclusion(s.db.QueryRowContext(ctx, `SELECT `+exclusionCols+` FROM exclusions WHERE id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Exclusion{}, notFoundf("exclusion %d not found", id)
	}
	return e, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func cloneGlobalExclusions(ctx context.Context, q execer, orgID int64) (int64, error) {
	res, err := q.ExecContext(ctx, `
		INSERT INTO exclusions (organization_id, kind, pattern, category, action, reason, enabled, expires_at)
		SELECT $1, kind, pattern, category, action, reason, enabled, expires_at
		FROM exclusions
		WHERE organization_id = 0
		ON CONFLICT (organization_id, kind, pattern) DO NOTHING`, orgID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
