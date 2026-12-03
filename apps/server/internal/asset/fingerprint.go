package asset

import (
	"context"
	"database/sql"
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
	fingerprintKeySepRE = regexp.MustCompile(`[^a-z0-9]+`)
	countryCodeRE       = regexp.MustCompile(`^[A-Z]{2}$`)
)

func slugFingerprintKey(raw string) string {
	s := strings.Trim(fingerprintKeySepRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "-"), "-")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

func normalizeFingerprint(fp *Fingerprint) error {
	fp.Name = strings.TrimSpace(fp.Name)
	if fp.Name == "" {
		return invalidf("fingerprint name is required")
	}
	if utf8.RuneCountInString(fp.Name) > 64 {
		return invalidf("fingerprint name must be at most 64 characters")
	}
	fp.Key = slugFingerprintKey(fp.Key)
	if fp.Key == "" {
		fp.Key = slugFingerprintKey(fp.Name)
	}
	if fp.Key == "" {
		fp.Key = fmt.Sprintf("rule-%x", strings.ToLower(fp.Name))
		if len(fp.Key) > 64 {
			fp.Key = fp.Key[:64]
		}
	}
	fp.Category = strings.ToLower(strings.TrimSpace(fp.Category))
	if fp.Category == "" {
		fp.Category = "service"
	}
	if !rule.ValidCategory(fp.Category) {
		return invalidf("category %q is not supported", fp.Category)
	}
	fp.Description = strings.TrimSpace(fp.Description)
	fp.Remark = strings.TrimSpace(fp.Remark)
	dsl := strings.TrimSpace(fp.RuleDSL)
	if dsl == "" {
		return invalidf("rule_dsl cannot be empty")
	}
	clause, err := ParseDSL(dsl)
	if err != nil {
		return err
	}
	if clause == nil || clause.SQL == "" {
		return invalidf("invalid rule_dsl syntax")
	}
	fp.RuleDSL = dsl
	if fp.Enabled {
		fp.Status = "active"
	} else {
		fp.Status = "disabled"
	}
	return nil
}

func fingerprintWriteErr(err error, name string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return conflictf("fingerprint %q already exists", name)
		case "23514":
			return invalidf("fingerprint violates constraint %s", pgErr.ConstraintName)
		}
	}
	return err
}

const fingerprintCols = `id, key, name, category, rule_dsl, COALESCE(description, ''), enabled, status, remark, created_at, updated_at`

func scanFingerprint(scan func(...any) error) (Fingerprint, error) {
	var fp Fingerprint
	err := scan(
		&fp.ID, &fp.Key, &fp.Name, &fp.Category, &fp.RuleDSL,
		&fp.Description, &fp.Enabled, &fp.Status, &fp.Remark, &fp.CreatedAt, &fp.UpdatedAt,
	)
	return fp, err
}

func (s *store) invalidateRules() {
	s.rulesMu.Lock()
	s.rulesSet = nil
	s.rulesRaw = nil
	s.rulesGen++
	s.rulesMu.Unlock()
}

func (s *store) loadRules(ctx context.Context, q querier) (*rule.Set, []rule.Rule, error) {
	s.rulesMu.Lock()
	if s.rulesSet != nil {
		set, list := s.rulesSet, s.rulesRaw
		s.rulesMu.Unlock()
		return set, list, nil
	}
	gen := s.rulesGen
	s.rulesMu.Unlock()

	rows, err := q.QueryContext(ctx, `
		SELECT key, name, category, rule_dsl
		FROM fingerprints
		WHERE enabled = TRUE
		ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	list := []rule.Rule{}
	for rows.Next() {
		var r rule.Rule
		if err := rows.Scan(&r.Key, &r.Name, &r.Category, &r.DSL); err != nil {
			return nil, nil, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	set := rule.CompileSet(list)

	s.rulesMu.Lock()
	if s.rulesGen == gen {
		s.rulesSet = set
		s.rulesRaw = list
	}
	s.rulesMu.Unlock()
	return set, list, nil
}

// EnabledRules 返回当前启用的指纹规则及版本摘要, 供节点差量同步.
func (s *store) EnabledRules(ctx context.Context) (string, []rule.Rule, error) {
	set, list, err := s.loadRules(ctx, s.db)
	if err != nil {
		return "", nil, err
	}
	return set.Revision(), list, nil
}

func (s *store) ListFingerprints(ctx context.Context, f FingerprintFilter) (httpx.Page[Fingerprint], error) {
	var w pgdb.Filter
	if name := strings.TrimSpace(f.Name); name != "" {
		w.Add("(name ILIKE $%[1]d OR key ILIKE $%[1]d)", "%"+likeEscaper.Replace(name)+"%")
	}
	if cat := strings.ToLower(strings.TrimSpace(f.Category)); cat != "" {
		w.Add("category = $%d", cat)
	}
	if f.Enabled != nil {
		w.Add("enabled = $%d", *f.Enabled)
	}
	return pgdb.List(ctx, s.db, fingerprintCols, "fingerprints", w, pgdb.Order(f.Sort, map[string]string{"updated_at": "updated_at"}, "id"), f.Limit, f.Offset, scanFingerprint)
}

func (s *store) GetFingerprint(ctx context.Context, id int64) (*Fingerprint, error) {
	if id <= 0 {
		return nil, invalidf("invalid fingerprint id")
	}
	fp, err := scanFingerprint(s.db.QueryRowContext(ctx, `
		SELECT `+fingerprintCols+`
		FROM fingerprints WHERE id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("fingerprint %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	return &fp, nil
}
