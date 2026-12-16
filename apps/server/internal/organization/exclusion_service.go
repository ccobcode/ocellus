package organization

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const maxImportLines = 500

// OptionalTime 表示 JSON 补丁中的可空时间: 未传则 Set=false, 传 null 则 Set=true 且 Time=nil.
type OptionalTime struct {
	Set  bool
	Time *time.Time
}

func (o *OptionalTime) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Time = nil
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(b, &t); err != nil {
		return err
	}
	t = t.UTC()
	o.Time = &t
	return nil
}

// ExclusionPatch 为排除规则补丁 (未传字段保留; 作用域不可变更; kind/pattern 仅传其一时与现值合并规整).
type ExclusionPatch struct {
	Kind      *string      `json:"kind,omitempty"`
	Pattern   *string      `json:"pattern,omitempty"`
	Category  *string      `json:"category,omitempty"`
	Action    *string      `json:"action,omitempty"`
	Reason    *string      `json:"reason,omitempty"`
	Enabled   *bool        `json:"enabled,omitempty"`
	ExpiresAt OptionalTime `json:"expires_at"`
}

// ExclusionImport 是一次排除规则导入: 每行 "pattern" 或 "pattern # reason", 空行与 # 开头的注释行忽略; 没写原因的行用 Reason.
type ExclusionImport struct {
	OrganizationID int64
	Lines          string
	Category       string
	Action         string
	Reason         string
	ExpiresAt      *time.Time
}

func exclusionRecord(e Exclusion, op journal.Op, by journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: e.OrganizationID, Kind: journal.KindExclusion, EntityID: journal.ID(e.ID), Op: op, Actor: by, Detail: detail}
}

func duplicateExclusion(kind, pattern string) error {
	return ConflictError{Msg: fmt.Sprintf("exclusion %s (%s) already exists", pattern, kind), Key: "exclusion.duplicate"}
}

// lockScope 校验作用域并加 FOR KEY SHARE 锁, 防止事务期间组织被并发删除 (orgID=0 为全局模板).
func lockScope(ctx context.Context, tx *journal.Tx, orgID int64) error {
	if orgID < 0 {
		return invalidf("organization_id cannot be negative")
	}
	if orgID == 0 {
		return nil
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id = $1 FOR KEY SHARE`, orgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func insertExclusionTx(ctx context.Context, tx *journal.Tx, orgID int64, kind, pattern, category, action, reason string, enabled bool, expiresAt *time.Time) (Exclusion, bool, error) {
	e, err := scanExclusion(tx.QueryRowContext(ctx, `
		INSERT INTO exclusions (organization_id, kind, pattern, category, action, reason, enabled, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (organization_id, kind, pattern) DO NOTHING
		RETURNING `+exclusionCols, orgID, kind, pattern, category, action, reason, enabled, expiresAt).Scan)
	if err == nil {
		return e, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Exclusion{}, false, err
	}
	e, err = scanExclusion(tx.QueryRowContext(ctx, `SELECT `+exclusionCols+` FROM exclusions WHERE organization_id = $1 AND kind = $2 AND pattern = $3`,
		orgID, kind, pattern).Scan)
	return e, false, err
}

func normalizeReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if len(reason) > 500 {
		return "", invalidf("reason is too long (max 500 chars)")
	}
	return reason, nil
}

func normalizeAction(raw string) (string, error) {
	a, err := rule.NormalizeExclusionAction(raw)
	if err != nil {
		return "", InvalidError{Msg: err.Error(), Key: "exclusion.invalid"}
	}
	return a, nil
}

func normalizeCategory(raw string) (string, error) {
	c, err := rule.NormalizeExclusionCategory(raw)
	if err != nil {
		return "", InvalidError{Msg: err.Error(), Key: "exclusion.invalid"}
	}
	return c, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// UpsertExclusion 按 (作用域, 类型, 模式) 合并排除规则: 同作用域已存在同类同模式规则时返回既有行与 created=false, 否则新建.
func (s *Service) UpsertExclusion(ctx context.Context, by journal.Actor, in ExclusionInput) (Exclusion, bool, error) {
	kind, pattern, err := rule.NormalizeExclusion(in.Kind, in.Pattern)
	if err != nil {
		return Exclusion{}, false, InvalidError{Msg: err.Error(), Key: "exclusion.invalid"}
	}
	cat, err := normalizeCategory(in.Category)
	if err != nil {
		return Exclusion{}, false, err
	}
	action, err := normalizeAction(in.Action)
	if err != nil {
		return Exclusion{}, false, err
	}
	reason, err := normalizeReason(in.Reason)
	if err != nil {
		return Exclusion{}, false, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	var e Exclusion
	var created bool
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if err := lockScope(ctx, tx, in.OrganizationID); err != nil {
			return err
		}
		e, created, err = insertExclusionTx(ctx, tx, in.OrganizationID, kind, pattern, cat, action, reason, enabled, utcPtr(in.ExpiresAt))
		if err != nil || !created {
			return err
		}
		tx.Record(exclusionRecord(e, journal.OpCreated, by, map[string]any{"kind": kind, "pattern": pattern, "action": action, "via": "api"}))
		return nil
	})
	if err != nil {
		return Exclusion{}, false, err
	}
	if created {
		s.store.invalidateExclusions(e.OrganizationID)
	}
	return e, created, nil
}

// UpdateExclusion 按补丁更新规则 (无实质变更不写库不记流水; 同作用域模式冲突返回 409).
func (s *Service) UpdateExclusion(ctx context.Context, by journal.Actor, id int64, p ExclusionPatch) (Exclusion, error) {
	var out Exclusion
	changed := false
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := scanExclusion(tx.QueryRowContext(ctx, `SELECT `+exclusionCols+` FROM exclusions WHERE id = $1 FOR UPDATE`, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return notFoundf("exclusion %d not found", id)
		}
		if err != nil {
			return err
		}
		out = cur
		next := cur
		if p.Kind != nil || p.Pattern != nil {
			kind, pattern := cur.Kind, cur.Pattern
			if p.Kind != nil {
				kind = *p.Kind
			}
			if p.Pattern != nil {
				pattern = *p.Pattern
			}
			if next.Kind, next.Pattern, err = rule.NormalizeExclusion(kind, pattern); err != nil {
				return InvalidError{Msg: err.Error(), Key: "exclusion.invalid"}
			}
		}
		if p.Category != nil {
			if next.Category, err = normalizeCategory(*p.Category); err != nil {
				return err
			}
		}
		if p.Action != nil {
			if next.Action, err = normalizeAction(*p.Action); err != nil {
				return err
			}
		}
		if p.Reason != nil {
			if next.Reason, err = normalizeReason(*p.Reason); err != nil {
				return err
			}
		}
		if p.Enabled != nil {
			next.Enabled = *p.Enabled
		}
		if p.ExpiresAt.Set {
			next.ExpiresAt = utcPtr(p.ExpiresAt.Time)
		}
		var fields []string
		for _, f := range []struct {
			name string
			diff bool
		}{
			{"kind", next.Kind != cur.Kind},
			{"pattern", next.Pattern != cur.Pattern},
			{"category", next.Category != cur.Category},
			{"action", next.Action != cur.Action},
			{"reason", next.Reason != cur.Reason},
			{"enabled", next.Enabled != cur.Enabled},
			{"expires_at", !sameTime(next.ExpiresAt, cur.ExpiresAt)},
		} {
			if f.diff {
				fields = append(fields, f.name)
			}
		}
		if len(fields) == 0 {
			return nil
		}
		out, err = scanExclusion(tx.QueryRowContext(ctx, `
			UPDATE exclusions SET kind = $2, pattern = $3, category = $4, action = $5, reason = $6, enabled = $7, expires_at = $8
			WHERE id = $1
			RETURNING `+exclusionCols, id, next.Kind, next.Pattern, next.Category, next.Action, next.Reason, next.Enabled, next.ExpiresAt).Scan)
		if pgdb.IsUniqueViolation(err) {
			return duplicateExclusion(next.Kind, next.Pattern)
		}
		if err != nil {
			return err
		}
		changed = true
		tx.Record(exclusionRecord(out, journal.OpUpdated, by, map[string]any{"fields": fields}))
		return nil
	})
	if err != nil {
		return Exclusion{}, err
	}
	if changed {
		s.store.invalidateExclusions(out.OrganizationID)
	}
	return out, nil
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (s *Service) DeleteExclusion(ctx context.Context, by journal.Actor, id int64) (Exclusion, error) {
	var e Exclusion
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		e, err = scanExclusion(tx.QueryRowContext(ctx, `DELETE FROM exclusions WHERE id = $1 RETURNING `+exclusionCols, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return notFoundf("exclusion %d not found", id)
		}
		if err != nil {
			return err
		}
		tx.Record(exclusionRecord(e, journal.OpDeleted, by, map[string]any{"kind": e.Kind, "pattern": e.Pattern}))
		return nil
	})
	if err != nil {
		return Exclusion{}, err
	}
	s.store.invalidateExclusions(e.OrganizationID)
	return e, nil
}

// ImportExclusions 同事务批量导入规则 (上限 500 行): 无效行逐项记录 Error 不中断, 既有规则返回 Created=false.
func (s *Service) ImportExclusions(ctx context.Context, by journal.Actor, in ExclusionImport) ([]ExclusionBatchItem, error) {
	cat, err := normalizeCategory(in.Category)
	if err != nil {
		return nil, err
	}
	action, err := normalizeAction(in.Action)
	if err != nil {
		return nil, err
	}
	defaultReason, err := normalizeReason(in.Reason)
	if err != nil {
		return nil, err
	}
	type line struct {
		raw, kind, pattern, reason string
		err                        error
	}
	var lines []line
	for _, raw := range strings.Split(in.Lines, "\n") {
		text := strings.TrimSpace(raw)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if len(lines) >= maxImportLines {
			return nil, InvalidError{Msg: fmt.Sprintf("too many exclusion lines (max %d)", maxImportLines), Key: "request.tooMany"}
		}
		l := line{raw: text, reason: defaultReason}
		pat := text
		if before, after, ok := strings.Cut(text, "#"); ok {
			pat = strings.TrimSpace(before)
			if r := strings.TrimSpace(after); r != "" {
				l.reason, l.err = normalizeReason(r)
			}
		}
		if l.err == nil {
			l.kind, l.pattern, l.err = rule.NormalizeExclusion("", pat)
		}
		lines = append(lines, l)
	}
	items := make([]ExclusionBatchItem, 0, len(lines))
	created := 0
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if err := lockScope(ctx, tx, in.OrganizationID); err != nil {
			return err
		}
		for _, l := range lines {
			if l.err != nil {
				items = append(items, ExclusionBatchItem{Input: l.raw, Error: l.err.Error()})
				continue
			}
			e, isNew, err := insertExclusionTx(ctx, tx, in.OrganizationID, l.kind, l.pattern, cat, action, l.reason, true, utcPtr(in.ExpiresAt))
			if err != nil {
				return err
			}
			items = append(items, ExclusionBatchItem{Input: l.raw, Exclusion: &e, Created: isNew})
			if isNew {
				created++
				tx.Record(exclusionRecord(e, journal.OpCreated, by, map[string]any{"kind": e.Kind, "pattern": e.Pattern, "action": e.Action, "via": "import"}))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if created > 0 {
		s.store.invalidateExclusions(in.OrganizationID)
	}
	return items, nil
}

// CloneGlobalExclusions 将全局模板缺失的规则补齐到指定组织 (既有规则保持组织副本不变).
func (s *Service) CloneGlobalExclusions(ctx context.Context, by journal.Actor, orgID int64) (int64, error) {
	if orgID <= 0 {
		return 0, invalidf("organization_id must be positive")
	}
	var n int64
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if err := lockScope(ctx, tx, orgID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `
			INSERT INTO exclusions (organization_id, kind, pattern, category, action, reason, enabled, expires_at)
			SELECT $1, kind, pattern, category, action, reason, enabled, expires_at FROM exclusions WHERE organization_id = 0
			ON CONFLICT (organization_id, kind, pattern) DO NOTHING
			RETURNING `+exclusionCols, orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanExclusion(rows.Scan)
			if err != nil {
				return err
			}
			n++
			tx.Record(exclusionRecord(e, journal.OpCreated, by, map[string]any{"kind": e.Kind, "pattern": e.Pattern, "action": e.Action, "via": "clone"}))
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		s.store.invalidateExclusions(orgID)
	}
	return n, nil
}

func (s *Service) ListExclusions(ctx context.Context, f ExclusionFilter) (httpx.Page[Exclusion], error) {
	if f.OrganizationID > 0 {
		ok, err := s.store.Exists(ctx, f.OrganizationID)
		if err != nil {
			return httpx.Page[Exclusion]{}, err
		}
		if !ok {
			return httpx.Page[Exclusion]{}, ErrNotFound
		}
	}
	return s.store.ListExclusions(ctx, f)
}

func (s *Service) GetExclusion(ctx context.Context, id int64) (Exclusion, error) {
	return s.store.GetExclusion(ctx, id)
}

func (s *Service) TestExclusion(ctx context.Context, orgID int64, target string) (ExclusionMatchResult, error) {
	return s.store.TestExclusion(ctx, orgID, target)
}

// MatchExclusion 校验目标是否命中指定作用域当前生效且拦截 action 的排除规则 (读缓存).
func (s *Service) MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error) {
	return s.store.MatchExclusion(ctx, orgID, action, target)
}

// MatchExclusionTx 同 MatchExclusion, 缓存未命中时在调用方事务内读库.
func (s *Service) MatchExclusionTx(ctx context.Context, tx *journal.Tx, orgID int64, action, target string) (*rule.Exclusion, error) {
	return s.store.matchExclusion(ctx, tx, orgID, action, target)
}

// ActiveExclusions 返回指定作用域全部启用规则 (含已过期项, 读缓存).
func (s *Service) ActiveExclusions(ctx context.Context, orgID int64) ([]rule.Exclusion, error) {
	return s.store.ActiveExclusions(ctx, orgID)
}
