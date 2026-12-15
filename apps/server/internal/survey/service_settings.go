package survey

import (
	"context"
	"strconv"

	"github.com/ccobcode/ocellus/internal/journal"
)

func settingsEntry(orgID int64, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{
		OrganizationID: orgID,
		Kind:           journal.KindSurveyDerivation,
		EntityID:       strconv.FormatInt(orgID, 10),
		Op:             op,
		Actor:          actor,
		Detail:         detail,
	}
}

// SaveSettings 保存全局默认 (orgID=0) 或组织覆盖配置 (无变化时空操作), 仅影响后续发现的派生主机.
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
	if base.AutoScope != in.AutoScope {
		fields["auto_scope"] = map[string]any{"from": base.AutoScope, "to": in.AutoScope}
	}
	if base.MaxDepth != in.MaxDepth {
		fields["max_depth"] = map[string]any{"from": base.MaxDepth, "to": in.MaxDepth}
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
			INSERT INTO survey_derivation (organization_id, auto_scope, max_depth, updated_at)
			VALUES ($1, $2, $3, now())
			ON CONFLICT (organization_id) DO UPDATE SET auto_scope = EXCLUDED.auto_scope, max_depth = EXCLUDED.max_depth,
				updated_at = now()
			RETURNING `+settingsCols, orgID, in.AutoScope, in.MaxDepth).Scan)
		if err != nil {
			return err
		}
		tx.Record(settingsEntry(orgID, journal.OpUpdated, actor, map[string]any{"fields": fields}))
		return nil
	})
	return out, err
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
		res, err := tx.ExecContext(ctx, `DELETE FROM survey_derivation WHERE organization_id = $1`, orgID)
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
	ok, err := s.orgs.OrganizationExists(ctx, orgID)
	if err != nil {
		return err
	}
	if !ok {
		return notFoundf("organization %d not found", orgID)
	}
	return nil
}

func effectiveSettingsCached(ctx context.Context, tx *journal.Tx, cache map[int64]Settings, orgID int64) (Settings, error) {
	if cfg, ok := cache[orgID]; ok {
		return cfg, nil
	}
	cfg, err := effectiveSettings(ctx, tx, orgID)
	if err != nil {
		return Settings{}, err
	}
	cache[orgID] = cfg
	return cfg, nil
}
