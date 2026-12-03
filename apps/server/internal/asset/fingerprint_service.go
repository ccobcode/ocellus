package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// FingerprintPatch 为指纹规则局部更新; 改名保留原业务键.
type FingerprintPatch struct {
	Name        *string `json:"name,omitempty"`
	Category    *string `json:"category,omitempty"`
	RuleDSL     *string `json:"rule_dsl,omitempty"`
	Description *string `json:"description,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
	Remark      *string `json:"remark,omitempty"`
}

func fingerprintExists(name string) error {
	return ConflictError{Msg: fmt.Sprintf("fingerprint %q already exists", name), Key: "fingerprint.exists", Args: map[string]any{"name": name}}
}

const (
	retagSQL = `UPDATE %s SET technologies = ARRAY(SELECT x FROM unnest(array_replace(technologies, $1, $2)) WITH ORDINALITY u(x, n) GROUP BY x ORDER BY min(n))
		WHERE $1 = ANY(technologies)`
	untagSQL = `UPDATE %s SET technologies = array_remove(technologies, $1) WHERE $1 = ANY(technologies)`
)

func retagTx(ctx context.Context, tx *journal.Tx, query string, args ...any) (int64, error) {
	var n int64
	for _, table := range []string{"endpoints", "sites"} {
		res, err := tx.ExecContext(ctx, fmt.Sprintf(query, table), args...)
		if err != nil {
			return 0, err
		}
		k, _ := res.RowsAffected()
		n += k
	}
	return n, nil
}

func createFingerprintTx(ctx context.Context, tx *journal.Tx, by journal.Actor, fp *Fingerprint) error {
	err := tx.QueryRowContext(ctx, `
		INSERT INTO fingerprints (key, name, category, rule_dsl, description, enabled, status, remark)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at, updated_at`,
		fp.Key, fp.Name, fp.Category, fp.RuleDSL, fp.Description, fp.Enabled, fp.Status, fp.Remark,
	).Scan(&fp.ID, &fp.CreatedAt, &fp.UpdatedAt)
	if pgdb.IsUniqueViolation(err) {
		return fingerprintExists(fp.Name)
	}
	if err != nil {
		return fingerprintWriteErr(err, fp.Name)
	}
	tx.Record(entry(0, journal.KindFingerprint, fp.ID, journal.OpCreated, by, map[string]any{"key": fp.Key, "name": fp.Name}))
	return nil
}

// updateFingerprintTx 行锁更新指纹规则; 改名时同事务替换资产标签并记录 retagged.
func updateFingerprintTx(ctx context.Context, tx *journal.Tx, by journal.Actor, id int64, p FingerprintPatch) (Fingerprint, bool, error) {
	cur, err := scanFingerprint(tx.QueryRowContext(ctx, `SELECT `+fingerprintCols+` FROM fingerprints WHERE id = $1 FOR UPDATE`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Fingerprint{}, false, NotFoundError{Msg: fmt.Sprintf("fingerprint %d not found", id), Key: "fingerprint.notFound", Args: map[string]any{"id": id}}
	}
	if err != nil {
		return Fingerprint{}, false, err
	}
	next := cur
	for _, f := range []struct {
		dst *string
		src *string
	}{{&next.Name, p.Name}, {&next.Category, p.Category}, {&next.RuleDSL, p.RuleDSL}, {&next.Description, p.Description}, {&next.Remark, p.Remark}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	if p.Enabled != nil {
		next.Enabled = *p.Enabled
	}
	if err := normalizeFingerprint(&next); err != nil {
		return Fingerprint{}, false, err
	}
	next.Key = cur.Key
	var fields []string
	for _, f := range []struct {
		name string
		diff bool
	}{
		{"name", next.Name != cur.Name}, {"category", next.Category != cur.Category}, {"rule_dsl", next.RuleDSL != cur.RuleDSL},
		{"description", next.Description != cur.Description}, {"enabled", next.Enabled != cur.Enabled}, {"remark", next.Remark != cur.Remark},
	} {
		if f.diff {
			fields = append(fields, f.name)
		}
	}
	if len(fields) == 0 {
		return cur, false, nil
	}
	out, err := scanFingerprint(tx.QueryRowContext(ctx, `
		UPDATE fingerprints SET name = $2, category = $3, rule_dsl = $4, description = $5, enabled = $6, status = $7, remark = $8
		WHERE id = $1
		RETURNING `+fingerprintCols, id, next.Name, next.Category, next.RuleDSL, next.Description, next.Enabled, next.Status, next.Remark).Scan)
	if pgdb.IsUniqueViolation(err) {
		return Fingerprint{}, false, fingerprintExists(next.Name)
	}
	if err != nil {
		return Fingerprint{}, false, fingerprintWriteErr(err, next.Name)
	}
	detail := map[string]any{"fields": fields}
	if next.Name != cur.Name {
		n, err := retagTx(ctx, tx, retagSQL, cur.Name, next.Name)
		if err != nil {
			return Fingerprint{}, false, err
		}
		detail["renamed_from"], detail["retagged"] = cur.Name, n
	}
	tx.Record(entry(0, journal.KindFingerprint, id, journal.OpUpdated, by, detail))
	return out, true, nil
}

// CreateFingerprint 创建指纹规则并作废编译缓存 (不追溯已有资产).
func (s *Service) CreateFingerprint(ctx context.Context, by journal.Actor, fp Fingerprint) (Fingerprint, error) {
	fp.Key = ""
	if err := normalizeFingerprint(&fp); err != nil {
		return Fingerprint{}, err
	}
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error { return createFingerprintTx(ctx, tx, by, &fp) }); err != nil {
		return Fingerprint{}, err
	}
	s.store.invalidateRules()
	return fp, nil
}

// UpdateFingerprint 局部更新指纹规则并在变更后作废编译缓存 (DSL 改动不追溯已有标签).
func (s *Service) UpdateFingerprint(ctx context.Context, by journal.Actor, id int64, p FingerprintPatch) (Fingerprint, error) {
	var out Fingerprint
	var changed bool
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		out, changed, err = updateFingerprintTx(ctx, tx, by, id, p)
		return err
	})
	if err != nil {
		return Fingerprint{}, err
	}
	if changed {
		s.store.invalidateRules()
	}
	return out, nil
}

// DeleteFingerprint 硬删指纹规则, 同事务清除资产标签并作废编译缓存 (录入表保留 installed_fingerprint_id).
func (s *Service) DeleteFingerprint(ctx context.Context, by journal.Actor, id int64) error {
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `DELETE FROM fingerprints WHERE id = $1 RETURNING name`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return NotFoundError{Msg: fmt.Sprintf("fingerprint %d not found", id), Key: "fingerprint.notFound", Args: map[string]any{"id": id}}
		}
		if err != nil {
			return err
		}
		n, err := retagTx(ctx, tx, untagSQL, name)
		if err != nil {
			return err
		}
		tx.Record(entry(0, journal.KindFingerprint, id, journal.OpDeleted, by, map[string]any{"name": name, "retagged": n}))
		return nil
	})
	if err != nil {
		return err
	}
	s.store.invalidateRules()
	return nil
}

func (s *Service) ListFingerprints(ctx context.Context, f FingerprintFilter) (httpx.Page[Fingerprint], error) {
	return s.store.ListFingerprints(ctx, f)
}

func (s *Service) GetFingerprint(ctx context.Context, id int64) (*Fingerprint, error) {
	return s.store.GetFingerprint(ctx, id)
}

func (s *Service) FingerprintConflict(ctx context.Context, key, name string) (*Fingerprint, error) {
	return s.store.FindFingerprintConflict(ctx, key, name)
}

func (s *Service) EnabledRules(ctx context.Context) (string, []rule.Rule, error) {
	return s.store.EnabledRules(ctx)
}
