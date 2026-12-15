package survey

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"strings"
	"time"
)

// 自动派生测绘范围: off 仅登记不自动测绘, public 仅测绘公网目标, all 覆盖可达内网目标.
const (
	AutoScopeOff    = "off"
	AutoScopePublic = "public"
	AutoScopeAll    = "all"
)

var AutoScopes = []string{AutoScopeOff, AutoScopePublic, AutoScopeAll}

// Settings 表示测绘自动派生策略 (organization_id=0 为全局默认); MaxDepth 为 0 时使用 MaxAutoDepth.
type Settings struct {
	OrganizationID int64     `json:"organization_id"`
	AutoScope      string    `json:"auto_scope"`
	MaxDepth       int       `json:"max_depth"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (s Settings) DepthCap() int {
	if s.MaxDepth > 0 {
		return s.MaxDepth
	}
	return MaxAutoDepth
}

func (s Settings) AllowsDerived(isIP bool, addr string) bool {
	switch s.AutoScope {
	case AutoScopeOff:
		return false
	case AutoScopePublic:
		return isPublicTarget(isIP, addr)
	default:
		return true
	}
}

func isPublicTarget(isIP bool, addr string) bool {
	if !isIP {
		return true
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	return ip.IsValid() && !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified())
}

type SettingsInput struct {
	AutoScope string `json:"auto_scope"`
	MaxDepth  int    `json:"max_depth"`
}

type OrganizationSettingsView struct {
	OrganizationID int64     `json:"organization_id"`
	Inherited      bool      `json:"inherited"`
	Effective      Settings  `json:"effective"`
	Global         Settings  `json:"global"`
	Custom         *Settings `json:"custom,omitempty"`
}

func defaultSettings(orgID int64) Settings {
	return Settings{OrganizationID: orgID, AutoScope: AutoScopeAll}
}

func normalizeSettingsInput(in SettingsInput) (SettingsInput, error) {
	scope := strings.ToLower(strings.TrimSpace(in.AutoScope))
	if scope == "" {
		scope = AutoScopeAll
	}
	for _, ok := range AutoScopes {
		if scope == ok {
			return SettingsInput{AutoScope: scope, MaxDepth: max(in.MaxDepth, 0)}, nil
		}
	}
	return SettingsInput{}, invalidf("auto_scope must be one of off, public, all")
}

const settingsCols = `organization_id, auto_scope, max_depth, updated_at`

func scanSettings(scan func(...any) error) (Settings, error) {
	var s Settings
	if err := scan(&s.OrganizationID, &s.AutoScope, &s.MaxDepth, &s.UpdatedAt); err != nil {
		return s, err
	}
	return s, nil
}

func (s *store) getSettingsRow(ctx context.Context, orgID int64) (*Settings, error) {
	return settingsRow(ctx, s.db, orgID)
}

type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func settingsRow(ctx context.Context, q rowQueryer, orgID int64) (*Settings, error) {
	row, err := scanSettings(q.QueryRowContext(ctx,
		`SELECT `+settingsCols+` FROM survey_derivation WHERE organization_id = $1`, orgID).Scan)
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
		return OrganizationSettingsView{OrganizationID: orgID, Inherited: true, Effective: eff, Global: global}, nil
	}
	return OrganizationSettingsView{
		OrganizationID: orgID,
		Inherited:      false,
		Effective:      *custom,
		Global:         global,
		Custom:         custom,
	}, nil
}

// effectiveSettings 经 q 读取组织生效配置 (无组织配置时继承全局, 全局缺省时取默认值).
func effectiveSettings(ctx context.Context, q rowQueryer, orgID int64) (Settings, error) {
	if orgID > 0 {
		if custom, err := settingsRow(ctx, q, orgID); err != nil {
			return Settings{}, err
		} else if custom != nil {
			return *custom, nil
		}
	}
	global, err := settingsRow(ctx, q, 0)
	if err != nil {
		return Settings{}, err
	}
	if global == nil {
		return defaultSettings(orgID), nil
	}
	global.OrganizationID = orgID
	return *global, nil
}
