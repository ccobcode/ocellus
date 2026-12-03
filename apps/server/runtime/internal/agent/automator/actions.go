package automator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

// 永久性动作错误: 跳过重试并写入 action.failed.
var (
	ErrBadAction     = errors.New("invalid action")
	ErrNoSuchLabel   = errors.New("the team has no session with this label")
	ErrSessionGone   = errors.New("the label's session was deleted") // start_session 不复用已删会话的标签
	ErrWorkspaceGone = errors.New("the team's workspace was deleted")
)

var errTeamGone = errors.New("the team no longer exists")
var errAlreadySent = errors.New("this key was already sent")

func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, harness.ErrNotFound), errors.Is(err, harness.ErrNoSuchRole), errors.Is(err, harness.ErrNotTopLevel),
		errors.Is(err, harness.ErrReadOnly), errors.Is(err, harness.ErrEmptyInput), errors.Is(err, harness.ErrNoWorkspace),
		errors.Is(err, harness.ErrBadRole), errors.Is(err, harness.ErrBadAttachment):
		return backoff.Permanent(err)
	}
	return err
}

// InputSender 为 Automator 动作投递输入时的默认 sender 标记.
const InputSender = "automator"

func (e *Engine) act(ctx context.Context, automatorID string, tm runstore.Team, a Action) error {
	if a.bad != nil {
		return backoff.Permanent(fmt.Errorf("%w: cannot decode %s: %v", ErrBadAction, a.Type, a.bad))
	}
	switch a.Type {
	case ActionStartSession, ActionSend, ActionStopSession, ActionSetRetry, ActionSetSession:
		if a.Label == "" {
			return backoff.Permanent(fmt.Errorf("%w: %s is missing label", ErrBadAction, a.Type))
		}
	}
	switch a.Type {
	case ActionStartSession:
		return e.startSession(ctx, automatorID, tm, a)
	case ActionSend:
		return e.send(ctx, automatorID, tm, a)
	case ActionStopSession:
		return e.stopSession(ctx, tm, a)
	case ActionSetRetry:
		return e.setRetry(ctx, tm, a)
	case ActionSetSession:
		return e.setSession(ctx, tm, a)
	case ActionNotifySession:
		return e.notifySession(ctx, tm, a)
	}
	return backoff.Permanent(fmt.Errorf("%w: unknown action %q", ErrBadAction, a.Type))
}

func (e *Engine) inTeamTx(ctx context.Context, tm runstore.Team, fn func(tx *store.Tx) error) error {
	return e.st.InTx(ctx, func(tx *store.Tx) error {
		exists, err := runstore.New(tx.Store).TeamExists(ctx, tm.ID)
		if err != nil {
			return err
		}
		if !exists {
			return errTeamGone
		}
		return fn(tx)
	})
}

func (e *Engine) notifySessionChanged(workspaceID int64) {
	if e.OnSessionChanged != nil && workspaceID > 0 {
		e.OnSessionChanged(workspaceID)
	}
}

func (e *Engine) notifyTeamActive(ctx context.Context, tm runstore.Team) {
	if e.OnTeamActive != nil && tm.Template != "" {
		e.OnTeamActive(ctx, tm.WorkspaceID, tm.AutomatorID, tm.Template)
	}
}

func (e *Engine) setRetry(ctx context.Context, tm runstore.Team, a Action) error {
	var plan *RetryPlan
	switch {
	case a.Attempt < 0 || a.Max < 0:
		return backoff.Permanent(fmt.Errorf("%w: set_retry's attempt and max cannot be negative", ErrBadAction))
	case a.Attempt > 0 && (a.Max < 1 || a.NextAt == nil || a.NextAt.IsZero()):
		return backoff.Permanent(fmt.Errorf("%w: set_retry with an attempt over 0 needs max (at least 1) and next_at", ErrBadAction))
	case a.Attempt > 0:
		plan = &RetryPlan{Attempt: a.Attempt, Max: a.Max, NextAt: a.NextAt.UTC()}
	}
	err := e.inTeamTx(ctx, tm, func(tx *store.Tx) error {
		found, err := runstore.New(tx.Store).SetRetryPlan(ctx, tm.ID, a.Label, plan)
		if err == nil && !found {
			err = backoff.Permanent(fmt.Errorf("%w: team #%d has no label %q", ErrNoSuchLabel, tm.ID, a.Label))
		}
		return err
	})
	if err == nil {
		e.notifySessionChanged(tm.WorkspaceID)
	}
	return err
}

func (e *Engine) setSession(ctx context.Context, tm runstore.Team, a Action) error {
	if a.Attention != nil && !runstore.ValidAttention(*a.Attention) {
		return backoff.Permanent(fmt.Errorf("%w: set_session attention must be '', 'paused' or 'failed', got %q", ErrBadAction, *a.Attention))
	}
	err := e.inTeamTx(ctx, tm, func(tx *store.Tx) error {
		found, err := runstore.New(tx.Store).SetTeamSession(ctx, tm.ID, a.Label, a.Pinned, a.Attention)
		if err == nil && !found {
			err = backoff.Permanent(fmt.Errorf("%w: team #%d has no label %q", ErrNoSuchLabel, tm.ID, a.Label))
		}
		return err
	})
	if err == nil {
		e.notifySessionChanged(tm.WorkspaceID)
	}
	return err
}

// checkTeamRole 校验 roleName 归属当前团队 (模板团队按模板 Role, 非模板团队按清单 Roles 或插件归属).
// 同插件回调且模板缓存未命中时回退清单 Roles 以避免重入死锁.
func (e *Engine) checkTeamRole(ctx context.Context, tm runstore.Team, roleName, callingPlugin string) error {
	info, ok := e.cfg().infos[tm.AutomatorID]
	if !ok {
		return backoff.Permanent(fmt.Errorf("%w: Automator %q is not registered", ErrBadAction, tm.AutomatorID))
	}
	if info.Team {
		tpls := e.anyCachedTemplates(tm.AutomatorID)
		if tpls == nil {
			if callingPlugin != "" && callingPlugin == info.Plugin {
				if len(info.Roles) > 0 && !slices.Contains(info.Roles, roleName) {
					return backoff.Permanent(fmt.Errorf("%w: role %q does not belong to team #%d (%s/%s)", ErrBadAction, roleName, tm.ID, tm.AutomatorID, tm.Template))
				}
				if len(info.Roles) == 0 && PluginOf(roleName) != info.Plugin {
					return backoff.Permanent(fmt.Errorf("%w: role %q does not belong to plugin %s", ErrBadAction, roleName, info.Plugin))
				}
				return nil
			}
			port := e.cfg().teams[tm.AutomatorID]
			if port == nil {
				return backoff.Permanent(fmt.Errorf("%w: Automator %s has no team templates", ErrBadAction, tm.AutomatorID))
			}
			tctx, cancel := context.WithTimeout(ctx, catalogTimeout)
			var err error
			tpls, err = port.Templates(tctx)
			cancel()
			if err != nil {
				return fmt.Errorf("%w: %v", ErrTeamCall, err)
			}
			tpls.normalize()
			e.setCachedTemplates(tctx, tm.AutomatorID, tpls)
		}
		tpl, found := tpls.template(tm.Template)
		if !found {
			return backoff.Permanent(fmt.Errorf("%w: team #%d template %q does not exist", ErrBadAction, tm.ID, tm.Template))
		}
		allowed := templateRoles(tpl, info)
		if !slices.Contains(allowed, roleName) {
			return backoff.Permanent(fmt.Errorf("%w: role %q does not belong to team #%d (%s/%s)", ErrBadAction, roleName, tm.ID, tm.AutomatorID, tm.Template))
		}
		return nil
	}
	if len(info.Roles) > 0 {
		if !slices.Contains(info.Roles, roleName) {
			return backoff.Permanent(fmt.Errorf("%w: role %q does not belong to team #%d (%s)", ErrBadAction, roleName, tm.ID, tm.AutomatorID))
		}
		return nil
	}
	if PluginOf(roleName) != info.Plugin {
		return backoff.Permanent(fmt.Errorf("%w: role %q does not belong to plugin %s", ErrBadAction, roleName, info.Plugin))
	}
	return nil
}

// startSession 按 (team_id, label) 幂等创建顶层会话; Role 须归属当前团队.
func (e *Engine) startSession(ctx context.Context, automatorID string, tm runstore.Team, a Action) error {
	roleName := strings.TrimSpace(a.Role)
	if roleName == "" {
		return backoff.Permanent(fmt.Errorf("%w: start_session is missing role", ErrBadAction))
	}
	if tm.ID <= 0 {
		return backoff.Permanent(fmt.Errorf("%w: workspace #%d has no team for %s", ErrBadAction, tm.WorkspaceID, automatorID))
	}
	if err := e.checkTeamRole(ctx, tm, roleName, ""); err != nil {
		return err
	}
	if id, ok, err := e.rs.SessionOfLabel(ctx, tm.ID, a.Label); err != nil || ok {
		if err != nil {
			return err
		}
		if _, err := e.api.Session(ctx, id); errors.Is(err, harness.ErrNotFound) {
			return backoff.Permanent(fmt.Errorf("%w: team #%d, label %q, session #%d", ErrSessionGone, tm.ID, a.Label, id))
		} else if err != nil {
			return err
		}
		return nil
	}
	if e.LookupWorkspace != nil {
		ws, err := e.LookupWorkspace(ctx, tm.WorkspaceID)
		if err != nil {
			return err
		}
		if !ws.Exists {
			return backoff.Permanent(fmt.Errorf("%w: team #%d, workspace #%d", ErrWorkspaceGone, tm.ID, tm.WorkspaceID))
		}
	}
	e.notifyTeamActive(ctx, tm)
	pinned := a.Pinned != nil && *a.Pinned
	// 应用团队为该 Role 预设的初始模型与推理参数 (空项跟随 Role 默认).
	preset := tm.RoleOverrides[roleName]
	_, err := e.api.CreateSession(ctx, harness.CreateParams{
		WorkspaceID: tm.WorkspaceID, Role: roleName, Title: a.Title, TitleManual: pinned && strings.TrimSpace(a.Title) != "",
		Input: a.Input, Kind: session.InputExternal, Sender: InputSender,
		Model: preset.Model, Thinking: preset.Thinking, Effort: preset.Effort,
		OnCreate: func(ctx context.Context, tx *store.Store, s *session.Session) error {
			rs := runstore.New(tx)
			exists, err := rs.TeamExists(ctx, tm.ID)
			if err != nil {
				return err
			}
			if !exists {
				return errTeamGone
			}
			return rs.AddTeamSession(ctx, tm.ID, s.ID, a.Label, pinned)
		},
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errTeamGone):
		return errTeamGone
	case sqldb.IsUnique(err):
		if _, ok, qerr := e.rs.SessionOfLabel(ctx, tm.ID, a.Label); qerr == nil && ok {
			return nil
		}
	}
	return classify(err)
}

func (e *Engine) send(ctx context.Context, _ string, tm runstore.Team, a Action) error {
	if strings.TrimSpace(a.Text) == "" {
		return backoff.Permanent(fmt.Errorf("%w: send is missing text", ErrBadAction))
	}
	id, ok, err := e.rs.SessionOfLabel(ctx, tm.ID, a.Label)
	if err != nil {
		return err
	}
	if !ok {
		return backoff.Permanent(fmt.Errorf("%w: team #%d has no label %q", ErrNoSuchLabel, tm.ID, a.Label))
	}
	if a.Key != "" {
		sent, err := e.rs.Sent(ctx, tm.ID, a.Key)
		if err != nil || sent {
			return err
		}
	}
	err = e.api.Send(ctx, id, harness.SendParams{
		Text: a.Text, Kind: session.InputExternal, Sender: InputSender,
		OnEnqueue: func(ctx context.Context, tx *store.Store) error {
			rs := runstore.New(tx)
			exists, err := rs.TeamExists(ctx, tm.ID)
			if err != nil {
				return err
			}
			if !exists {
				return errTeamGone
			}
			if a.Key == "" {
				return nil
			}
			fresh, err := rs.RecordSend(ctx, tm.ID, a.Key, id)
			if err != nil {
				return err
			}
			if !fresh {
				return errAlreadySent
			}
			return nil
		},
	})
	switch {
	case err == nil, errors.Is(err, errAlreadySent):
		return nil
	case errors.Is(err, errTeamGone):
		return errTeamGone
	case errors.Is(err, harness.ErrNotFound):
		return backoff.Permanent(fmt.Errorf("%w: team #%d, label %q, session #%d", ErrSessionGone, tm.ID, a.Label, id))
	}
	return classify(err)
}

func (e *Engine) notifySession(ctx context.Context, tm runstore.Team, a Action) error {
	if a.SessionID <= 0 {
		return backoff.Permanent(fmt.Errorf("%w: notify_session is missing session_id", ErrBadAction))
	}
	if strings.TrimSpace(a.Text) == "" {
		return backoff.Permanent(fmt.Errorf("%w: notify_session is missing text", ErrBadAction))
	}
	s, err := e.api.Session(ctx, a.SessionID)
	if errors.Is(err, harness.ErrNotFound) {
		return backoff.Permanent(fmt.Errorf("%w: session #%d does not exist", ErrSessionGone, a.SessionID))
	}
	if err != nil {
		return err
	}
	if s.WorkspaceID != tm.WorkspaceID {
		return backoff.Permanent(fmt.Errorf("%w: session #%d is not in the team's workspace #%d", ErrBadAction, a.SessionID, tm.WorkspaceID))
	}
	root := cmp.Or(s.RootSessionID, s.ID)
	if a.Key != "" {
		sent, err := e.rs.Sent(ctx, tm.ID, a.Key)
		if err != nil || sent {
			return err
		}
	}
	err = e.api.Send(ctx, root, harness.SendParams{
		Text: a.Text, Kind: session.InputExternal, Sender: InputSender,
		OnEnqueue: func(ctx context.Context, tx *store.Store) error {
			rs := runstore.New(tx)
			exists, err := rs.TeamExists(ctx, tm.ID)
			if err != nil {
				return err
			}
			if !exists {
				return errTeamGone
			}
			if a.Key == "" {
				return nil
			}
			fresh, err := rs.RecordSend(ctx, tm.ID, a.Key, root)
			if err != nil {
				return err
			}
			if !fresh {
				return errAlreadySent
			}
			return nil
		},
	})
	switch {
	case err == nil, errors.Is(err, errAlreadySent):
		return nil
	case errors.Is(err, errTeamGone):
		return errTeamGone
	case errors.Is(err, harness.ErrNotFound):
		return backoff.Permanent(fmt.Errorf("%w: session #%d does not exist", ErrSessionGone, root))
	}
	return classify(err)
}

func (e *Engine) stopSession(ctx context.Context, tm runstore.Team, a Action) error {
	id, ok, err := e.rs.SessionOfLabel(ctx, tm.ID, a.Label)
	if err != nil {
		return err
	}
	if !ok {
		return backoff.Permanent(fmt.Errorf("%w: team #%d has no label %q", ErrNoSuchLabel, tm.ID, a.Label))
	}
	if err := e.api.Stop(ctx, id); err != nil && !errors.Is(err, harness.ErrNotFound) {
		return classify(err)
	}
	return nil
}
