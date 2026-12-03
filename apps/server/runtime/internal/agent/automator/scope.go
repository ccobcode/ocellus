package automator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// Scope 为规则与插件能力提供当前团队及工作空间的宿主视图.
type Scope struct {
	e   *Engine
	tm  runstore.Team
	api harnessAPI
	rs  *runstore.Store

	sessions []SessionInfo
	loaded   bool
}

var ErrSessionNotFound = harness.ErrNotFound

const SessionDeleted = "deleted"

// SessionInfo 为团队名下顶层会话的快照.
type SessionInfo struct {
	Label      string        `json:"label"`
	SessionID  int64         `json:"session_id"`
	Role       string        `json:"role"`
	Status     string        `json:"status"`
	Phase      session.Phase `json:"phase"`
	Round      int           `json:"round"`
	EndReason  string        `json:"end_reason"`
	StopReason string        `json:"stop_reason,omitempty"`
	Pinned     bool          `json:"pinned"`
	Attention  string        `json:"attention,omitempty"`
	RetryPlan  *RetryPlan    `json:"retry_plan"`
}

// UsageWindow 指定按时间窗聚合单个会话 (含子会话) 用量的参数.
type UsageWindow struct {
	SessionID int64      `json:"session_id"`
	Since     *time.Time `json:"since,omitempty"`
	Until     *time.Time `json:"until,omitempty"`
}

type UsageTotals struct {
	InputTokens              int64 `json:"input_tokens"`
	CachedInputTokens        int64 `json:"cached_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
}

// ScopeOf 构造工作空间 (及可选团队) 的宿主视图供插件工具与路由使用.
func (e *Engine) ScopeOf(workspaceID, teamID int64, automatorID string) *Scope {
	return &Scope{e: e, tm: runstore.Team{ID: teamID, WorkspaceID: workspaceID, AutomatorID: automatorID}, api: e.api, rs: e.rs}
}

func (s *Scope) Team() runstore.Team { return s.tm }

// TeamID 返回团队 id (无团队上下文为 0).
func (s *Scope) TeamID() int64 { return s.tm.ID }

func (s *Scope) AutomatorID() string { return s.tm.AutomatorID }

// Sessions 按创建顺序返回团队名下全部会话 (单次 Scope 内缓存).
func (s *Scope) Sessions(ctx context.Context) ([]SessionInfo, error) {
	if s.loaded {
		return s.sessions, nil
	}
	out := []SessionInfo{}
	if s.tm.ID > 0 {
		owned, err := s.rs.TeamSessions(ctx, s.tm.ID)
		if err != nil {
			return nil, err
		}
		ids := make([]int64, len(owned))
		for i, x := range owned {
			ids[i] = x.SessionID
		}
		found, err := s.api.SessionsByID(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, x := range owned {
			info := SessionInfo{
				Label: x.Label, SessionID: x.SessionID, Status: SessionDeleted,
				Pinned: x.Pinned, Attention: x.Attention, RetryPlan: x.RetryPlan,
			}
			if ss := found[x.SessionID]; ss != nil {
				info.Role, info.Status, info.Phase, info.Round, info.EndReason, info.StopReason = ss.Role, string(ss.Status), ss.Phase, ss.Round, ss.EndReason, ss.StopReason
			}
			out = append(out, info)
		}
	}
	s.sessions, s.loaded = out, true
	return out, nil
}

// SelfTeamTemplate 供插件在 team.list 回调时传入自身模板摘要, 避免宿主重入回调同一插件进程.
type SelfTeamTemplate struct {
	Automator   string   `json:"automator"`
	Template    string   `json:"template"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Roles       []string `json:"roles"`
}

// TeamsForPlugin 返回工作空间内可用团队视图; 对 callingPlugin 使用 selfTemplates 或已落库记录, 避免重入.
func (s *Scope) TeamsForPlugin(ctx context.Context, callingPlugin string, selfTemplates []SelfTeamTemplate) ([]TeamView, error) {
	if s.e == nil {
		return nil, errors.New("the Automator engine is unavailable")
	}
	if s.tm.WorkspaceID <= 0 {
		return nil, fmt.Errorf("%w: workspace_id is required", ErrInvalid)
	}
	if err := s.e.automatorWorkspace(ctx, s.tm.WorkspaceID); err != nil {
		return nil, err
	}
	infos := s.e.Automators()
	existing, err := s.e.rs.WorkspaceTeams(ctx, s.tm.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]TeamView, 0, len(infos))
	for _, info := range infos {
		if !info.Team {
			tm, err := s.e.ensureTeam(ctx, existing, runstore.EnsureTeamParams{
				WorkspaceID: s.tm.WorkspaceID,
				Name:        cmp.Or(info.Name, info.ID),
				AutomatorID: info.ID,
				Description: info.Description,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, s.e.teamView(tm, info.Roles))
			continue
		}
		if callingPlugin != "" && info.Plugin == callingPlugin {
			matched := false
			for _, st := range selfTemplates {
				aid := strings.TrimSpace(st.Automator)
				if !strings.Contains(aid, ":") && aid != "" {
					aid = callingPlugin + ":" + aid
				}
				if aid != "" && aid != info.ID {
					continue
				}
				tplID := strings.TrimSpace(st.Template)
				if tplID == "" {
					continue
				}
				matched = true
				tm, err := s.e.ensureTeam(ctx, existing, runstore.EnsureTeamParams{
					WorkspaceID: s.tm.WorkspaceID,
					Name:        cmp.Or(strings.TrimSpace(st.Name), tplID),
					AutomatorID: info.ID,
					Template:    tplID,
					Description: st.Description,
				})
				if err != nil {
					return nil, err
				}
				out = append(out, s.e.teamView(tm, st.Roles))
			}
			if !matched {
				for _, tm := range existing {
					if tm.AutomatorID == info.ID {
						out = append(out, s.e.teamView(tm, nil))
					}
				}
			}
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, catalogTimeout)
		tpls, err := s.e.catalogTemplates(tctx, info.ID)
		cancel()
		if err != nil {
			slog.Warn("automator: load team templates for team.list", "automator", info.ID, "err", err)
			continue
		}
		for _, tpl := range tpls.Templates {
			tm, err := s.e.ensureTeam(ctx, existing, runstore.EnsureTeamParams{
				WorkspaceID: s.tm.WorkspaceID,
				Name:        cmp.Or(tpl.Label, tpl.ID),
				AutomatorID: info.ID,
				Template:    tpl.ID,
				Description: tpl.Description,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, s.e.teamView(tm, templateRoles(tpl, info)))
		}
	}
	return out, nil
}

// SessionUsage 按时间窗汇总工作空间内指定会话 (含子会话) 的 token 用量.
func (s *Scope) SessionUsage(ctx context.Context, windows []UsageWindow) (UsageTotals, error) {
	if len(windows) == 0 {
		return UsageTotals{}, nil
	}
	if s.e == nil {
		return UsageTotals{}, errors.New("the Automator engine is unavailable")
	}
	ids := make([]int64, 0, len(windows))
	for _, w := range windows {
		if w.SessionID <= 0 {
			return UsageTotals{}, fmt.Errorf("%w: session_id must be positive", ErrInvalid)
		}
		ids = append(ids, w.SessionID)
	}
	found, err := s.api.SessionsByID(ctx, ids)
	if err != nil {
		return UsageTotals{}, err
	}
	list := make([]store.Window, 0, len(windows))
	for _, w := range windows {
		ss := found[w.SessionID]
		if ss == nil {
			continue
		}
		if ss.WorkspaceID != s.tm.WorkspaceID {
			return UsageTotals{}, noSession(ErrSessionNotFound, w.SessionID)
		}
		list = append(list, store.Window{SessionID: w.SessionID, Since: w.Since, Until: w.Until})
	}
	if len(list) == 0 {
		return UsageTotals{}, nil
	}
	sums, err := s.e.st.UsageOfWindows(ctx, map[int64][]store.Window{1: list})
	if err != nil {
		return UsageTotals{}, err
	}
	u := sums[1]
	return UsageTotals{
		InputTokens:              int64(u.Input),
		CachedInputTokens:        int64(u.CacheRead),
		CacheCreationInputTokens: int64(u.CacheWrite),
		OutputTokens:             int64(u.Output),
	}, nil
}

// StopSession 停止工作空间内归属调用插件团队的会话 (按 session_id 或 team_id+label 定位).
func (s *Scope) StopSession(ctx context.Context, callingPlugin string, sessionID, teamID int64, label string) error {
	if s.e == nil {
		return errors.New("the Automator engine is unavailable")
	}
	if sessionID <= 0 {
		if teamID <= 0 {
			teamID = s.tm.ID
		}
		if teamID <= 0 || strings.TrimSpace(label) == "" {
			return fmt.Errorf("%w: session.stop needs session_id or (team_id, label)", ErrInvalid)
		}
		tm, err := s.rs.Team(ctx, teamID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if tm.WorkspaceID != s.tm.WorkspaceID || (callingPlugin != "" && PluginOf(tm.AutomatorID) != callingPlugin) {
			return ErrSessionNotFound
		}
		id, ok, err := s.rs.SessionOfLabel(ctx, tm.ID, label)
		if err != nil || !ok {
			return err
		}
		sessionID = id
	} else {
		ss, err := s.Session(ctx, sessionID)
		if errors.Is(err, ErrSessionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		owner, err := s.e.OwnerOf(ctx, ss.ID)
		if err != nil {
			return err
		}
		if owner == nil || (callingPlugin != "" && PluginOf(owner.AutomatorID) != callingPlugin) {
			return fmt.Errorf("%w: session #%d does not belong to plugin %s", ErrInvalid, ss.ID, callingPlugin)
		}
	}
	err := s.api.Stop(ctx, sessionID)
	if errors.Is(err, harness.ErrNotFound) {
		return nil
	}
	return err
}

// NotifySession 向工作空间内指定会话投递外部输入 (子会话自动路由到顶层会话).
func (s *Scope) NotifySession(ctx context.Context, sessionID int64, sender, text string) error {
	if sessionID <= 0 || strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: session.notify requires session_id and non-empty text", ErrInvalid)
	}
	ss, err := s.Session(ctx, sessionID)
	if err != nil {
		return noSession(err, sessionID)
	}
	root := cmp.Or(ss.RootSessionID, ss.ID)
	return s.api.Send(ctx, root, harness.SendParams{
		Text:   text,
		Kind:   session.InputExternal,
		Sender: cmp.Or(strings.TrimSpace(sender), InputSender),
	})
}

func (s *Scope) Session(ctx context.Context, id int64) (*session.Session, error) {
	ss, err := s.api.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if ss.WorkspaceID != s.tm.WorkspaceID {
		return nil, ErrSessionNotFound
	}
	return ss, nil
}

func (s *Scope) History(ctx context.Context, id int64, after, limit int) ([]session.Message, error) {
	if _, err := s.Session(ctx, id); err != nil {
		return nil, err
	}
	return s.api.History(ctx, id, after, limit)
}

type (
	ToolCallRecord = harness.ToolCallRecord
	ToolCallsQuery = harness.ToolCallRecordQuery
)

func (s *Scope) ToolCalls(ctx context.Context, q ToolCallsQuery) ([]ToolCallRecord, error) {
	if _, err := s.Session(ctx, q.SessionID); err != nil {
		return nil, noSession(err, q.SessionID)
	}
	return s.api.ToolCallRecords(ctx, q)
}

func (s *Scope) ToolCall(ctx context.Context, sessionID int64, toolUseID string) (*ToolCallRecord, error) {
	if _, err := s.Session(ctx, sessionID); err != nil {
		return nil, noSession(err, sessionID)
	}
	return s.api.ToolCallRecord(ctx, sessionID, toolUseID)
}

func noSession(err error, id int64) error {
	if errors.Is(err, ErrSessionNotFound) {
		return fmt.Errorf("%w: session #%d does not exist", ErrSessionNotFound, id)
	}
	return err
}
