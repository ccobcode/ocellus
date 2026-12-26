package automator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/event"
)

// 团队管理、唤醒与模板操作的领域错误。
var (
	ErrNotFound        = errors.New("not found")
	ErrInvalid         = errors.New("invalid request")
	ErrNoSuchWorkspace = errors.New("the workspace does not exist")
)

const catalogTimeout = 5 * time.Second

// AutomatorInfo 描述已声明的 Automator 元信息。
type AutomatorInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Plugin      string   `json:"plugin"`
	Roles       []string `json:"roles"`
	Team        bool     `json:"team"`
}

// Automators 按展示名排序返回已声明的 Automator。
func (e *Engine) Automators() []AutomatorInfo {
	cfg := e.cfg()
	out := make([]AutomatorInfo, 0, len(cfg.infos))
	for _, info := range cfg.infos {
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b AutomatorInfo) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return out
}

// AutomatorSessions 返回指定 Automator 全部团队名下的顶层会话 id（跨工作空间）。
func (e *Engine) AutomatorSessions(ctx context.Context, automatorID string) ([]int64, error) {
	return e.rs.AutomatorSessions(ctx, automatorID)
}

// TeamKey 返回团队稳定键（无模板为 automator_id，有模板为 automator_id/template）。
func TeamKey(automatorID, template string) string {
	if template == "" {
		return automatorID
	}
	return automatorID + "/" + template
}

// CatalogTeam 表示全局共享目录中的可用团队定义。
type CatalogTeam struct {
	Key          string   `json:"key"`
	AutomatorID  string   `json:"automator_id"`
	Template     string   `json:"template"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Plugin       string   `json:"plugin"`
	Roles        []string `json:"roles"`
	HasTemplates bool     `json:"has_templates"`
}

// TeamView 表示工作空间内的团队视图。
type TeamView struct {
	ID            int64                            `json:"id"`
	WorkspaceID   int64                            `json:"workspace_id"`
	Key           string                           `json:"key"`
	Name          string                           `json:"name"`
	AutomatorID   string                           `json:"automator_id"`
	Template      string                           `json:"template"`
	Description   string                           `json:"description"`
	Plugin        string                           `json:"plugin"`
	Roles         []string                         `json:"roles"`
	HasTemplates  bool                             `json:"has_templates"`
	Available     bool                             `json:"available"`
	RoleOverrides map[string]runstore.RoleOverride `json:"role_overrides"`
	CreatedAt     time.Time                        `json:"created_at"`
	UpdatedAt     time.Time                        `json:"updated_at"`
}

// Catalog 按 Automator 展示名与模板顺序返回全局可用团队。
func (e *Engine) Catalog(ctx context.Context) []CatalogTeam {
	infos := e.Automators()
	out := make([]CatalogTeam, 0, len(infos))
	for _, info := range infos {
		if !info.Team {
			roles := info.Roles
			if roles == nil {
				roles = []string{}
			}
			out = append(out, CatalogTeam{
				Key:         TeamKey(info.ID, ""),
				AutomatorID: info.ID,
				Name:        cmp.Or(info.Name, info.ID),
				Description: info.Description,
				Plugin:      info.Plugin,
				Roles:       roles,
			})
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, catalogTimeout)
		tpls, err := e.catalogTemplates(tctx, info.ID)
		cancel()
		if err != nil {
			slog.Warn("automator: load team templates for catalog", "automator", info.ID, "err", err)
			continue
		}
		for _, tpl := range tpls.Templates {
			out = append(out, CatalogTeam{
				Key:          TeamKey(info.ID, tpl.ID),
				AutomatorID:  info.ID,
				Template:     tpl.ID,
				Name:         cmp.Or(tpl.Label, tpl.ID),
				Description:  tpl.Description,
				Plugin:       info.Plugin,
				Roles:        templateRoles(tpl, info),
				HasTemplates: true,
			})
		}
	}
	return out
}

func templateRoles(tpl TeamTemplate, info AutomatorInfo) []string {
	out := make([]string, 0, len(tpl.Roles))
	for _, r := range tpl.Roles {
		name := r.Name
		if i := slices.IndexFunc(info.Roles, func(h string) bool {
			return h == name || strings.HasSuffix(h, ":"+name)
		}); i >= 0 {
			name = info.Roles[i]
		}
		out = append(out, name)
	}
	return out
}

func (e *Engine) teamView(tm *runstore.Team, rolesOverride []string) TeamView {
	info, ok := e.cfg().infos[tm.AutomatorID]
	roles := rolesOverride
	if roles == nil {
		roles = info.Roles
	}
	if roles == nil {
		roles = []string{}
	}
	name := tm.Name
	if name == "" {
		name = cmp.Or(info.Name, tm.AutomatorID)
	}
	return TeamView{
		ID:            tm.ID,
		WorkspaceID:   tm.WorkspaceID,
		Key:           TeamKey(tm.AutomatorID, tm.Template),
		Name:          name,
		AutomatorID:   tm.AutomatorID,
		Template:      tm.Template,
		Description:   tm.Description,
		Plugin:        PluginOf(tm.AutomatorID),
		Roles:         roles,
		HasTemplates:  info.Team,
		Available:     ok,
		RoleOverrides: tm.RoleOverrides,
		CreatedAt:     tm.CreatedAt,
		UpdatedAt:     tm.UpdatedAt,
	}
}

// 团队 Role 预设允许的思考模式与推理强度取值（空串跟随 Role 默认）。
var (
	overrideThinkings = []string{"", "enabled", "disabled"}
	overrideEfforts   = []string{"", "low", "medium", "high", "xhigh", "max"}
)

// SetRoleOverrides 全量替换团队各 Role 的模型与推理预设（空项不存，仅作用于后续新建的顶层会话）；
// 调用方负责校验模型存在性。
func (e *Engine) SetRoleOverrides(ctx context.Context, workspaceID, teamID int64, overrides map[string]runstore.RoleOverride) (TeamView, error) {
	teams, err := e.Teams(ctx, workspaceID)
	if err != nil {
		return TeamView{}, err
	}
	i := slices.IndexFunc(teams, func(t TeamView) bool { return t.ID == teamID })
	if i < 0 {
		return TeamView{}, fmt.Errorf("%w: team #%d in workspace #%d", ErrNotFound, teamID, workspaceID)
	}
	team := teams[i]
	if !team.Available {
		return TeamView{}, fmt.Errorf("%w: team #%d's Automator %s is not installed", ErrInvalid, teamID, team.AutomatorID)
	}
	clean := make(map[string]runstore.RoleOverride, len(overrides))
	for role, o := range overrides {
		if !slices.Contains(team.Roles, role) {
			return TeamView{}, fmt.Errorf("%w: team #%d has no role %q", ErrInvalid, teamID, role)
		}
		o = runstore.RoleOverride{Model: strings.TrimSpace(o.Model), Thinking: strings.TrimSpace(o.Thinking), Effort: strings.TrimSpace(o.Effort)}
		if !slices.Contains(overrideThinkings, o.Thinking) {
			return TeamView{}, fmt.Errorf("%w: thinking of %q must be one of enabled, disabled or empty", ErrInvalid, role)
		}
		if !slices.Contains(overrideEfforts, o.Effort) {
			return TeamView{}, fmt.Errorf("%w: effort of %q must be one of low, medium, high, xhigh, max or empty", ErrInvalid, role)
		}
		if o != (runstore.RoleOverride{}) {
			clean[role] = o
		}
	}
	tm, err := e.rs.SetRoleOverrides(ctx, teamID, clean)
	if err != nil {
		return TeamView{}, err
	}
	return e.teamView(tm, team.Roles), nil
}

// Teams 确保工作空间已物化全部目录团队并返回完整列表（可用团队在前，已卸载插件记录在后）。
func (e *Engine) Teams(ctx context.Context, workspaceID int64) ([]TeamView, error) {
	if workspaceID <= 0 {
		return nil, fmt.Errorf("%w: workspace_id is required", ErrInvalid)
	}
	if err := e.automatorWorkspace(ctx, workspaceID); err != nil {
		return nil, err
	}
	catalog := e.Catalog(ctx)
	existing, err := e.rs.WorkspaceTeams(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]TeamView, 0, len(catalog))
	seen := make(map[int64]bool, len(catalog))
	for _, ct := range catalog {
		tm, err := e.ensureTeam(ctx, existing, runstore.EnsureTeamParams{
			WorkspaceID: workspaceID,
			Name:        ct.Name,
			AutomatorID: ct.AutomatorID,
			Template:    ct.Template,
			Description: ct.Description,
		})
		if err != nil {
			return nil, err
		}
		seen[tm.ID] = true
		out = append(out, e.teamView(tm, ct.Roles))
	}
	for _, tm := range existing {
		if seen[tm.ID] {
			continue
		}
		v := e.teamView(tm, nil)
		v.Available = false
		out = append(out, v)
	}
	return out, nil
}

// ensureTeam 优先复用 existing 中未变化的团队记录，仅在缺失或名称/说明变更时写库。
func (e *Engine) ensureTeam(ctx context.Context, existing []*runstore.Team, p runstore.EnsureTeamParams) (*runstore.Team, error) {
	for _, tm := range existing {
		if tm.AutomatorID == p.AutomatorID && tm.Template == p.Template {
			if tm.Name == p.Name && tm.Description == p.Description {
				return tm, nil
			}
			break
		}
	}
	return e.rs.EnsureTeam(ctx, p)
}

func (e *Engine) automatorWorkspace(ctx context.Context, workspaceID int64) error {
	if e.LookupWorkspace == nil {
		return nil
	}
	ws, err := e.LookupWorkspace(ctx, workspaceID)
	if err != nil {
		return err
	}
	if !ws.Exists {
		return fmt.Errorf("%w: #%d", ErrNoSuchWorkspace, workspaceID)
	}
	return nil
}

// Wake 为工作空间中指定 Automator 的团队写入 wake 事件（teamID > 0 时限定该团队）。
func (e *Engine) Wake(ctx context.Context, automatorID string, workspaceID, teamID int64) error {
	cfg := e.cfg()
	if _, ok := cfg.infos[automatorID]; !ok {
		return fmt.Errorf("%w: %q", ErrNotFound, automatorID)
	}
	if !slices.ContainsFunc(cfg.rules, func(r *boundRule) bool { return r.automatorID == automatorID && r.On.kind == triggerWake }) {
		return nil
	}
	if teamID > 0 {
		tm, err := e.rs.Team(ctx, teamID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil || tm.WorkspaceID != workspaceID || tm.AutomatorID != automatorID {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"team_id": tm.ID, "automator_id": automatorID, "workspace_id": workspaceID})
		return e.st.AppendEvent(ctx, &session.Event{Source: SourceWake, Kind: KindWake, Payload: payload})
	}
	teams, err := e.rs.WorkspaceAutomatorTeams(ctx, workspaceID, automatorID)
	if err != nil || len(teams) == 0 {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"automator_id": automatorID, "workspace_id": workspaceID})
	return e.st.AppendEvent(ctx, &session.Event{Source: SourceWake, Kind: KindWake, Payload: payload})
}

type Owner = runstore.Owner
type RetryPlan = runstore.RetryPlan
type RoleOverride = runstore.RoleOverride

// OwnerOf 返回会话（含子会话）归属的团队及顶层会话元数据，非团队会话返回 nil。
func (e *Engine) OwnerOf(ctx context.Context, sessionID int64) (*Owner, error) {
	tm, owned, err := e.teamOfSession(ctx, sessionID)
	if err != nil || tm == nil {
		return nil, err
	}
	return &Owner{
		TeamID: tm.ID, TeamName: tm.Name, Template: tm.Template, AutomatorID: tm.AutomatorID, WorkspaceID: tm.WorkspaceID,
		Label: owned.Label, Pinned: owned.Pinned, Attention: owned.Attention, RetryPlan: owned.RetryPlan,
	}, nil
}

// Owners 批量查询顶层会话归属团队（仅包含团队会话）。
func (e *Engine) Owners(ctx context.Context, rootSessionIDs []int64) (map[int64]Owner, error) {
	return e.rs.OwnersOf(ctx, rootSessionIDs)
}

// TeamSessionIDs 返回指定范围的团队顶层会话 id（workspaceID/teamID 为 0 表示不限）。
func (e *Engine) TeamSessionIDs(ctx context.Context, workspaceID, teamID int64) ([]int64, error) {
	return e.rs.TeamSessionIDs(ctx, workspaceID, teamID)
}

// PinnedSessions 返回置顶团队顶层会话 id（workspaceID 为 0 表示全部工作空间）。
func (e *Engine) PinnedSessions(ctx context.Context, workspaceID int64) ([]int64, error) {
	return e.rs.PinnedSessions(ctx, workspaceID)
}

// TeamWorkspaces 返回存在团队记录的工作空间 id。
func (e *Engine) TeamWorkspaces(ctx context.Context) ([]int64, error) {
	return e.rs.TeamWorkspaces(ctx)
}

// RetryingWorkspaces 返回有团队会话正在退避重试的工作空间 id。
func (e *Engine) RetryingWorkspaces(ctx context.Context) ([]int64, error) {
	return e.rs.RetryingWorkspaces(ctx)
}

// ForgetWorkspace 在工作空间存在团队时幂等写入 workspace.deleted 事件以触发清理。
func (e *Engine) ForgetWorkspace(ctx context.Context, workspaceID int64) error {
	has, err := e.rs.HasTeams(ctx, workspaceID)
	if err != nil {
		return err
	}
	if has {
		if _, err := e.st.AppendWorkspaceEventOnce(ctx, SourceDomain, event.KindWorkspaceDeleted, workspaceID); err != nil {
			return err
		}
	}
	return nil
}
