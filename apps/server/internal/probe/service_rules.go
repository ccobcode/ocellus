package probe

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type RuleUpdate struct {
	Key         *string          `json:"key,omitempty"`
	Name        *string          `json:"name,omitempty"`
	Kind        *string          `json:"kind,omitempty"`
	Category    *string          `json:"category,omitempty"`
	Pattern     *string          `json:"pattern,omitempty"`
	Spec        *json.RawMessage `json:"spec,omitempty"`
	Description *string          `json:"description,omitempty"`
	Enabled     *bool            `json:"enabled,omitempty"`
	Remark      *string          `json:"remark,omitempty"`
}

func ruleEntry(id int64, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{Kind: journal.KindProbeRule, EntityID: journal.ID(id), Op: op, Actor: actor, Detail: detail}
}

// CreateRule 创建探针规则, 记录流水并失效编译缓存.
func (s *Service) CreateRule(ctx context.Context, actor journal.Actor, r Rule) (Rule, error) {
	if err := normalizeRule(&r); err != nil {
		return Rule{}, err
	}
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO probe_rules (key, name, kind, category, pattern, spec, description, enabled, status, remark)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10)
			RETURNING id, created_at, updated_at`,
			r.Key, r.Name, r.Kind, r.Category, r.Pattern, string(r.Spec), r.Description, r.Enabled, r.Status, r.Remark,
		).Scan(&r.ID, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return ruleWriteErr(err, r.Name)
		}
		tx.Record(ruleEntry(r.ID, journal.OpCreated, actor, map[string]any{"key": r.Key, "name": r.Name, "kind": r.Kind, "enabled": r.Enabled}))
		return nil
	})
	if err != nil {
		return Rule{}, err
	}
	s.store.invalidateRules()
	return r, nil
}

// UpdateRule 按补丁更新探针规则并失效编译缓存 (无字段变化时空操作).
func (s *Service) UpdateRule(ctx context.Context, actor journal.Actor, id int64, in RuleUpdate) (Rule, error) {
	if id <= 0 {
		return Rule{}, invalidf("invalid probe rule id")
	}
	var out Rule
	changed := false
	// 读取, 合并与写回在同一事务内对行加锁, 避免并发部分更新互相覆盖.
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := scanRule(tx.QueryRowContext(ctx, `SELECT `+ruleCols+` FROM probe_rules WHERE id = $1 FOR UPDATE`, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return notFoundf("probe rule %d not found", id)
		}
		if err != nil {
			return err
		}
		out = cur
		next := cur
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = *v
			}
		}
		set(&next.Key, in.Key)
		set(&next.Name, in.Name)
		set(&next.Kind, in.Kind)
		set(&next.Category, in.Category)
		set(&next.Pattern, in.Pattern)
		set(&next.Description, in.Description)
		set(&next.Remark, in.Remark)
		if in.Spec != nil {
			next.Spec = *in.Spec
		}
		if in.Enabled != nil {
			next.Enabled = *in.Enabled
		}
		if err := normalizeRule(&next); err != nil {
			return err
		}
		var fields []string
		for _, f := range []struct {
			name    string
			changed bool
		}{
			{"key", cur.Key != next.Key}, {"name", cur.Name != next.Name}, {"kind", cur.Kind != next.Kind},
			{"category", cur.Category != next.Category}, {"pattern", cur.Pattern != next.Pattern},
			{"spec", !jsonEqual(cur.Spec, next.Spec)}, {"description", cur.Description != next.Description},
			{"enabled", cur.Enabled != next.Enabled}, {"remark", cur.Remark != next.Remark},
		} {
			if f.changed {
				fields = append(fields, f.name)
			}
		}
		if len(fields) == 0 {
			return nil
		}
		err = tx.QueryRowContext(ctx, `
			UPDATE probe_rules SET key = $1, name = $2, kind = $3, category = $4, pattern = $5, spec = $6::jsonb, description = $7,
				enabled = $8, status = $9, remark = $10
			WHERE id = $11
			RETURNING updated_at`,
			next.Key, next.Name, next.Kind, next.Category, next.Pattern, string(next.Spec), next.Description, next.Enabled, next.Status, next.Remark, id,
		).Scan(&next.UpdatedAt)
		if err != nil {
			return ruleWriteErr(err, next.Name)
		}
		out, changed = next, true
		tx.Record(ruleEntry(id, journal.OpUpdated, actor, map[string]any{"fields": fields}))
		return nil
	})
	if err != nil {
		return Rule{}, err
	}
	if changed {
		s.store.invalidateRules()
	}
	return out, nil
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	ra, _ := json.Marshal(x)
	rb, _ := json.Marshal(y)
	return bytes.Equal(ra, rb)
}

// DeleteRule 物理删除探针规则并失效编译缓存.
func (s *Service) DeleteRule(ctx context.Context, actor journal.Actor, id int64) error {
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var key, name string
		err := tx.QueryRowContext(ctx, `DELETE FROM probe_rules WHERE id = $1 RETURNING key, name`, id).Scan(&key, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return notFoundf("probe rule %d not found", id)
		}
		if err != nil {
			return err
		}
		tx.Record(ruleEntry(id, journal.OpDeleted, actor, map[string]any{"key": key, "name": name}))
		return nil
	})
	if err != nil {
		return err
	}
	s.store.invalidateRules()
	return nil
}

func (s *Service) ListRules(ctx context.Context, f RuleFilter) (httpx.Page[Rule], error) {
	return s.store.ListRules(ctx, f)
}

func (s *Service) GetRule(ctx context.Context, id int64) (*Rule, error) {
	return s.store.GetRule(ctx, id)
}

func (s *Service) EnabledRules(ctx context.Context) (string, []rule.ProbeRule, error) {
	return s.store.EnabledRules(ctx)
}

func settingsEntry(orgID int64, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: orgID, Kind: journal.KindProbeSettings, EntityID: strconv.FormatInt(orgID, 10), Op: op, Actor: actor, Detail: detail}
}

// SaveSettings 保存全局默认 (orgID=0) 或组织覆盖配置 (无变化时空操作), 仅影响后续自动触发与回填.
func (s *Service) SaveSettings(ctx context.Context, actor journal.Actor, orgID int64, raw SettingsInput) (Settings, error) {
	if orgID < 0 {
		return Settings{}, invalidf("organization_id must be >= 0")
	}
	if orgID > 0 {
		if err := s.requireOrganization(ctx, orgID); err != nil {
			return Settings{}, err
		}
	}
	in, err := normalizeSettingsInput(raw)
	if err != nil {
		return Settings{}, err
	}
	row, err := s.store.getSettingsRow(ctx, orgID)
	if err != nil {
		return Settings{}, err
	}
	base := defaultSettings(orgID)
	switch {
	case row != nil:
		base = *row
	case orgID > 0:
		if base, err = s.store.GetGlobalSettings(ctx); err != nil {
			return Settings{}, err
		}
	}
	fields := map[string]any{}
	if base.AutoProbe != in.AutoProbe {
		fields["auto_probe"] = map[string]any{"from": base.AutoProbe, "to": in.AutoProbe}
	}
	if !slices.Equal(sortedKinds(base.AutoKinds), sortedKinds(in.AutoKinds)) {
		fields["auto_kinds"] = map[string]any{"from": base.AutoKinds, "to": in.AutoKinds}
	}
	if base.AutoSurveyScope != in.AutoSurveyScope {
		fields["auto_survey_scope"] = map[string]any{"from": base.AutoSurveyScope, "to": in.AutoSurveyScope}
	}
	if base.MaxKeys != in.MaxKeys {
		fields["max_keys"] = map[string]any{"from": base.MaxKeys, "to": in.MaxKeys}
	}
	if row == nil && orgID > 0 {
		fields["inherited"] = map[string]any{"from": true, "to": false}
	}
	if len(fields) == 0 {
		if row != nil {
			return *row, nil
		}
		return base, nil
	}
	var out Settings
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		out, err = scanSettings(tx.QueryRowContext(ctx, `
			INSERT INTO probe_settings (organization_id, auto_probe, auto_kinds, auto_survey_scope, max_keys, updated_at)
			VALUES ($1, $2, $3, $4, $5, now())
			ON CONFLICT (organization_id) DO UPDATE SET auto_probe = EXCLUDED.auto_probe, auto_kinds = EXCLUDED.auto_kinds,
				auto_survey_scope = EXCLUDED.auto_survey_scope, max_keys = EXCLUDED.max_keys, updated_at = now()
			RETURNING `+settingsCols, orgID, in.AutoProbe, in.AutoKinds, in.AutoSurveyScope, in.MaxKeys).Scan)
		if err != nil {
			return err
		}
		tx.Record(settingsEntry(orgID, journal.OpUpdated, actor, map[string]any{"fields": fields}))
		return nil
	})
	return out, err
}

func sortedKinds(kinds []string) []string {
	out := slices.Clone(kinds)
	slices.Sort(out)
	return out
}

// ResetSettings 删除组织覆盖配置以继承全局默认 (无覆盖行时空操作).
func (s *Service) ResetSettings(ctx context.Context, actor journal.Actor, orgID int64) (OrganizationSettingsView, error) {
	if orgID <= 0 {
		return OrganizationSettingsView{}, invalidf("organization_id must be positive")
	}
	if err := s.requireOrganization(ctx, orgID); err != nil {
		return OrganizationSettingsView{}, err
	}
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM probe_settings WHERE organization_id = $1`, orgID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			tx.Record(settingsEntry(orgID, journal.OpDeleted, actor, nil))
		}
		return nil
	})
	if err != nil {
		return OrganizationSettingsView{}, err
	}
	return s.store.GetOrganizationSettings(ctx, orgID)
}

const (
	orgSettings = `organization_id = $1`
	orgInFlight = `organization_id = $1 AND status IN ('queued', 'running')`
)

func orgDeletionCounts(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, orgID int64) (map[string]int64, error) {
	var settings, inFlight int64
	err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM probe_settings WHERE `+orgSettings+`),
		(SELECT count(*) FROM probes WHERE `+orgInFlight+`)`, orgID).Scan(&settings, &inFlight)
	return map[string]int64{"probe_settings": settings, "probes_cancelled": inFlight}, err
}

// OrganizationDeletingTx 在组织删除事务内删除组织探针配置覆盖并返回受影响计数 (probes 随组织外键级联删除).
func (s *Service) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, _ journal.Actor) (map[string]int64, error) {
	counts, err := orgDeletionCounts(ctx, tx, orgID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM probe_settings WHERE `+orgSettings, orgID); err != nil {
		return nil, err
	}
	return counts, nil
}

func (s *Service) OrganizationDeletionPreview(ctx context.Context, orgID int64) (map[string]int64, map[string]any, error) {
	counts, err := orgDeletionCounts(ctx, s.store.db, orgID)
	return counts, nil, err
}

func (s *Service) GetGlobalSettings(ctx context.Context) (Settings, error) {
	return s.store.GetGlobalSettings(ctx)
}

func (s *Service) GetOrganizationSettings(ctx context.Context, orgID int64) (OrganizationSettingsView, error) {
	if orgID > 0 {
		if err := s.requireOrganization(ctx, orgID); err != nil {
			return OrganizationSettingsView{}, err
		}
	}
	return s.store.GetOrganizationSettings(ctx, orgID)
}

// requireOrganization 在组织不存在时返回 404.
func (s *Service) requireOrganization(ctx context.Context, orgID int64) error {
	ok, err := s.orgs.Exists(ctx, orgID)
	if err != nil {
		return err
	}
	if !ok {
		return notFoundf("organization %d not found", orgID)
	}
	return nil
}
