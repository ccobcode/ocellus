package probe

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	AutoSurveyOff    = "off"
	AutoSurveyPublic = "public"
	AutoSurveyAll    = "all"
)

var (
	AutoSurveyScopes = []string{AutoSurveyOff, AutoSurveyPublic, AutoSurveyAll}
	ProbeableKinds   = []string{
		"ssh", "mysql", "postgresql", "redis", "mongodb",
		"aws", "alibaba-cloud", "tencent-cloud", "s3", "openai", "anthropic",
	}
)

// Settings 表示探针自动触发与发现主机测绘策略 (organization_id=0 为全局默认).
type Settings struct {
	OrganizationID  int64    `json:"organization_id"`
	AutoProbe       bool     `json:"auto_probe"`
	AutoKinds       []string `json:"auto_kinds"`
	AutoSurveyScope string   `json:"auto_survey_scope"`
	// MaxKeys 限制单次检索型采集检视的标识符上限; 0 表示使用 prober 默认值.
	MaxKeys   int       `json:"max_keys"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AllowsKind 判断配置是否允许自动探测指定资源种类 (AutoKinds 为空允许全部可探测种类).
func (s Settings) AllowsKind(resourceKind string) bool {
	ct := strings.ToLower(strings.TrimSpace(resourceKind))
	if !slices.Contains(ProbeableKinds, ct) {
		return false
	}
	if len(s.AutoKinds) == 0 {
		return true
	}
	return slices.Contains(s.AutoKinds, ct)
}

type SettingsInput struct {
	AutoProbe       bool     `json:"auto_probe"`
	AutoKinds       []string `json:"auto_kinds"`
	AutoSurveyScope string   `json:"auto_survey_scope"`
	MaxKeys         int      `json:"max_keys"`
}

type OrganizationSettingsView struct {
	OrganizationID int64     `json:"organization_id"`
	Inherited      bool      `json:"inherited"`
	Effective      Settings  `json:"effective"`
	Global         Settings  `json:"global"`
	Custom         *Settings `json:"custom,omitempty"`
}

func defaultSettings(orgID int64) Settings {
	return Settings{
		OrganizationID:  orgID,
		AutoProbe:       false,
		AutoKinds:       []string{},
		AutoSurveyScope: AutoSurveyOff,
	}
}

func normalizeSettingsInput(in SettingsInput) (SettingsInput, error) {
	scope := strings.ToLower(strings.TrimSpace(in.AutoSurveyScope))
	if scope == "" {
		scope = AutoSurveyOff
	}
	if !slices.Contains(AutoSurveyScopes, scope) {
		return SettingsInput{}, invalidf("auto_survey_scope must be one of off, public, all")
	}
	seen := map[string]bool{}
	kinds := make([]string, 0, len(in.AutoKinds))
	for _, raw := range in.AutoKinds {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if !slices.Contains(ProbeableKinds, t) {
			return SettingsInput{}, invalidf("unsupported probe resource kind %q", raw)
		}
		if !seen[t] {
			seen[t] = true
			kinds = append(kinds, t)
		}
	}
	return SettingsInput{
		AutoProbe:       in.AutoProbe,
		AutoKinds:       kinds,
		AutoSurveyScope: scope,
		MaxKeys:         max(in.MaxKeys, 0),
	}, nil
}

const settingsCols = `organization_id, auto_probe, auto_kinds, auto_survey_scope, max_keys, updated_at`

func scanSettings(scan func(...any) error) (Settings, error) {
	var s Settings
	if err := scan(&s.OrganizationID, &s.AutoProbe, pgtype.NewMap().SQLScanner(&s.AutoKinds), &s.AutoSurveyScope, &s.MaxKeys, &s.UpdatedAt); err != nil {
		return s, err
	}
	if s.AutoKinds == nil {
		s.AutoKinds = []string{}
	}
	return s, nil
}

func (s *store) getSettingsRow(ctx context.Context, orgID int64) (*Settings, error) {
	row, err := scanSettings(s.db.QueryRowContext(ctx,
		`SELECT `+settingsCols+` FROM probe_settings WHERE organization_id = $1`, orgID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *store) GetGlobalSettings(ctx context.Context) (Settings, error) {
	row, err := s.getSettingsRow(ctx, 0)
	if err != nil {
		return Settings{}, err
	}
	if row == nil {
		return defaultSettings(0), nil
	}
	return *row, nil
}

func (s *store) GetOrganizationSettings(ctx context.Context, orgID int64) (OrganizationSettingsView, error) {
	if orgID <= 0 {
		return OrganizationSettingsView{}, invalidf("organization_id must be positive")
	}
	global, err := s.GetGlobalSettings(ctx)
	if err != nil {
		return OrganizationSettingsView{}, err
	}
	custom, err := s.getSettingsRow(ctx, orgID)
	if err != nil {
		return OrganizationSettingsView{}, err
	}
	if custom == nil {
		eff := global
		eff.OrganizationID = orgID
		return OrganizationSettingsView{
			OrganizationID: orgID,
			Inherited:      true,
			Effective:      eff,
			Global:         global,
		}, nil
	}
	return OrganizationSettingsView{
		OrganizationID: orgID,
		Inherited:      false,
		Effective:      *custom,
		Global:         global,
		Custom:         custom,
	}, nil
}

func (s *store) EffectiveSettings(ctx context.Context, orgID int64) (Settings, error) {
	if orgID > 0 {
		if custom, err := s.getSettingsRow(ctx, orgID); err != nil {
			return Settings{}, err
		} else if custom != nil {
			return *custom, nil
		}
	}
	global, err := s.GetGlobalSettings(ctx)
	if err != nil {
		return Settings{}, err
	}
	global.OrganizationID = orgID
	return global, nil
}
