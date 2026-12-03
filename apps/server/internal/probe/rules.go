package probe

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var (
	ruleKeySepRE = regexp.MustCompile(`[^a-z0-9]+`)
	likeEscaper  = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
)

func slugRuleKey(raw string) string {
	s := strings.Trim(ruleKeySepRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "-"), "-")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

func normalizeRule(r *Rule) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return invalidf("probe rule name is required")
	}
	if utf8.RuneCountInString(r.Name) > 64 {
		return invalidf("probe rule name must be at most 64 characters")
	}
	r.Key = slugRuleKey(r.Key)
	if r.Key == "" {
		r.Key = slugRuleKey(r.Name)
	}
	if r.Key == "" {
		r.Key = fmt.Sprintf("probe-rule-%x", strings.ToLower(r.Name))
		if len(r.Key) > 64 {
			r.Key = r.Key[:64]
		}
	}
	r.Kind = strings.ToLower(strings.TrimSpace(r.Kind))
	r.Category = strings.ToLower(strings.TrimSpace(r.Category))
	if r.Category == "" {
		r.Category = "credential"
	}
	r.Pattern = strings.TrimSpace(r.Pattern)
	r.Description = strings.TrimSpace(r.Description)
	r.Remark = strings.TrimSpace(r.Remark)
	if len(bytes.TrimSpace(r.Spec)) == 0 {
		r.Spec = json.RawMessage(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(r.Spec, &obj); err != nil || obj == nil {
		return invalidf("spec must be a JSON object")
	}
	canonicalSpec, err := json.Marshal(obj)
	if err != nil {
		return invalidf("encode spec: %v", err)
	}
	r.Spec = canonicalSpec
	if err := rule.ValidateProbeRule(rule.ProbeRule{
		Key:      r.Key,
		Name:     r.Name,
		Kind:     r.Kind,
		Category: r.Category,
		Pattern:  r.Pattern,
		Spec:     r.Spec,
	}); err != nil {
		var inv rule.InvalidError
		if errors.As(err, &inv) {
			return InvalidError{Msg: inv.Msg}
		}
		return err
	}
	if r.Enabled {
		r.Status = "active"
	} else {
		r.Status = "disabled"
	}
	return nil
}

func ruleWriteErr(err error, name string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return conflictf("probe rule %q already exists", name)
		case "23514":
			return invalidf("probe rule violates constraint %s", pgErr.ConstraintName)
		}
	}
	return err
}

const ruleCols = `id, key, name, kind, category, pattern, spec, COALESCE(description, ''), enabled, status, remark, created_at, updated_at`

func scanRule(scan func(...any) error) (Rule, error) {
	var r Rule
	var spec []byte
	err := scan(
		&r.ID, &r.Key, &r.Name, &r.Kind, &r.Category, &r.Pattern, &spec,
		&r.Description, &r.Enabled, &r.Status, &r.Remark, &r.CreatedAt, &r.UpdatedAt,
	)
	if len(spec) == 0 {
		r.Spec = json.RawMessage(`{}`)
	} else {
		r.Spec = spec
	}
	return r, err
}

func (s *store) invalidateRules() {
	s.rulesMu.Lock()
	s.rulesSet = nil
	s.rulesRaw = nil
	s.rulesGen++
	s.rulesMu.Unlock()
}

// loadRules 加载并缓存启用的探针规则编译集, 规则写入时通过 rulesGen 失效缓存.
func (s *store) loadRules(ctx context.Context) (*rule.ProbeSet, []rule.ProbeRule, error) {
	s.rulesMu.Lock()
	if s.rulesSet != nil {
		set, list := s.rulesSet, s.rulesRaw
		s.rulesMu.Unlock()
		return set, list, nil
	}
	gen := s.rulesGen
	s.rulesMu.Unlock()

	rows, err := s.db.QueryContext(ctx, `
		SELECT key, name, kind, category, pattern, spec
		FROM probe_rules
		WHERE enabled = TRUE
		ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	list := []rule.ProbeRule{}
	for rows.Next() {
		var r rule.ProbeRule
		var spec []byte
		if err := rows.Scan(&r.Key, &r.Name, &r.Kind, &r.Category, &r.Pattern, &spec); err != nil {
			return nil, nil, err
		}
		r.Spec = spec
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	set := rule.CompileProbeSet(list)

	s.rulesMu.Lock()
	if s.rulesGen == gen {
		s.rulesSet = set
		s.rulesRaw = list
	}
	s.rulesMu.Unlock()
	return set, list, nil
}

// EnabledRules 返回启用规则集及其版本摘要, 供节点心跳按版本增量拉取.
func (s *store) EnabledRules(ctx context.Context) (string, []rule.ProbeRule, error) {
	set, list, err := s.loadRules(ctx)
	if err != nil {
		return "", nil, err
	}
	return set.Revision(), list, nil
}

func (s *store) ListRules(ctx context.Context, f RuleFilter) (httpx.Page[Rule], error) {
	var w pgdb.Filter
	if name := strings.TrimSpace(f.Name); name != "" {
		w.Add("(name ILIKE $%[1]d OR key ILIKE $%[1]d OR description ILIKE $%[1]d)", "%"+likeEscaper.Replace(name)+"%")
	}
	if k := strings.ToLower(strings.TrimSpace(f.Kind)); k != "" && k != "all" {
		w.Add("kind = $%d", k)
	}
	if cat := strings.ToLower(strings.TrimSpace(f.Category)); cat != "" && cat != "all" {
		w.Add("category = $%d", cat)
	}
	if f.Enabled != nil {
		w.Add("enabled = $%d", *f.Enabled)
	}
	return pgdb.List(ctx, s.db, ruleCols, "probe_rules", w, pgdb.Order(f.Sort, map[string]string{"updated_at": "updated_at"}, "id"), f.Limit, f.Offset, scanRule)
}

func (s *store) GetRule(ctx context.Context, id int64) (*Rule, error) {
	if id <= 0 {
		return nil, invalidf("invalid probe rule id")
	}
	r, err := scanRule(s.db.QueryRowContext(ctx, `SELECT `+ruleCols+` FROM probe_rules WHERE id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("probe rule %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}
