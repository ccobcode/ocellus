package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// 宿主能力 (见 @docs/runtime/plugin-protocol.md#宿主能力): 插件处理调用期间经 ctx.call 回调宿主.

type capability func(ctx context.Context, c *callScope, raw json.RawMessage) (any, error)

var capabilities = map[string]capability{
	"session.get":     sessionGet,
	"session.history": sessionHistory,
	"session.usage":   sessionUsage,
	"session.stop":    sessionStop,
	"session.notify":  sessionNotify,
	"tool_call.list":  toolCallList,
	"tool_call.get":   toolCallGet,
	"team.list":       teamList,
	"automator.wake":  automatorWake,
	"artifact.create": createArtifact,
	"data.changed":    dataChanged,
}

type callScope struct {
	r           *Registrar
	workspaceID int64
	teamID      int64
	automatorID string
	env         contrib.ToolEnv
	scope       *contrib.AutomatorScope
	canWake     bool
}

func toolScope(r *Registrar, env contrib.ToolEnv, owner *contrib.Owner) *callScope {
	c := &callScope{r: r, env: env}
	if env != nil {
		c.workspaceID = env.WorkspaceID()
	}
	if owner != nil {
		c.teamID = owner.TeamID
		c.automatorID = owner.AutomatorID
	}
	return c
}

func workspaceScope(r *Registrar, workspaceID int64) *callScope {
	return &callScope{r: r, workspaceID: workspaceID}
}

func (c *callScope) Call(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	run, ok := capabilities[name]
	if !ok {
		return nil, fmt.Errorf("unknown host capability %q", name)
	}
	return run(ctx, c, raw)
}

func (c *callScope) workspace() (int64, error) {
	if c.workspaceID <= 0 {
		return 0, fmt.Errorf("the current call context has no workspace access")
	}
	return c.workspaceID, nil
}

func (c *callScope) view(ctx context.Context, short string, teamID int64) (*contrib.AutomatorScope, error) {
	if c.scope != nil {
		if short != "" && c.r.AutomatorID(short) != c.scope.AutomatorID() {
			return nil, fmt.Errorf("inside automator.invoke only this Automator's (%s) view can be read", c.scope.AutomatorID())
		}
		if teamID > 0 && teamID != c.scope.TeamID() {
			return nil, fmt.Errorf("inside automator.invoke only this team's (#%d) view can be read", c.scope.TeamID())
		}
		return c.scope, nil
	}
	workspaceID, err := c.workspace()
	if err != nil {
		return nil, err
	}
	if teamID == 0 {
		teamID = c.teamID
	}
	return c.r.Scope(workspaceID, teamID, short)
}

func params[T any](raw json.RawMessage) (T, error) {
	var in T
	if present(raw) {
		if err := json.Unmarshal(raw, &in); err != nil {
			return in, err
		}
	}
	return in, nil
}

func sessionGet(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	in, err := params[struct {
		SessionID int64 `json:"session_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	return s.Session(ctx, in.SessionID)
}

func sessionHistory(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	in, err := params[struct {
		SessionID int64 `json:"session_id"`
		After     int   `json:"after"`
		Limit     int   `json:"limit"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 20
	}
	return s.History(ctx, in.SessionID, in.After, in.Limit)
}

// session.usage 按时间窗口汇总本工作空间会话及其子会话的 token 用量.
func sessionUsage(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	in, err := params[struct {
		SessionID int64                 `json:"session_id"`
		Since     *time.Time            `json:"since"`
		Until     *time.Time            `json:"until"`
		Windows   []contrib.UsageWindow `json:"windows"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	windows := in.Windows
	if len(windows) == 0 && in.SessionID > 0 {
		windows = []contrib.UsageWindow{{SessionID: in.SessionID, Since: in.Since, Until: in.Until}}
	}
	return s.SessionUsage(ctx, windows)
}

// session.stop 立即停止本插件团队在当前工作空间中的会话 (automator.invoke 内禁用, 改由 stop_session 动作).
func sessionStop(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	if c.scope != nil {
		return nil, fmt.Errorf("session.stop cannot be called inside automator.invoke (return a stop_session action instead)")
	}
	in, err := params[struct {
		SessionID int64  `json:"session_id"`
		TeamID    int64  `json:"team_id"`
		Label     string `json:"label"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", in.TeamID)
	if err != nil {
		return nil, err
	}
	return nil, s.StopSession(ctx, c.r.plugin, in.SessionID, in.TeamID, in.Label)
}

// session.notify 向当前工作空间的指定会话投递外部输入 (automator.invoke 内禁用, 改由 notify_session 动作).
func sessionNotify(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	if c.scope != nil {
		return nil, fmt.Errorf("session.notify cannot be called inside automator.invoke (return a notify_session action instead)")
	}
	in, err := params[struct {
		SessionID int64  `json:"session_id"`
		Text      string `json:"text"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	return nil, s.NotifySession(ctx, in.SessionID, c.r.plugin, in.Text)
}

func toolCallList(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	in, err := params[struct {
		SessionID          int64  `json:"session_id"`
		IncludeDescendants bool   `json:"include_descendants"`
		After              string `json:"after"`
		Limit              int    `json:"limit"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	return s.ToolCalls(ctx, contrib.ToolCallsQuery{SessionID: in.SessionID, IncludeDescendants: in.IncludeDescendants, After: in.After, Limit: in.Limit})
}

func toolCallGet(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	in, err := params[struct {
		SessionID int64  `json:"session_id"`
		ToolUseID string `json:"tool_use_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	return s.ToolCall(ctx, in.SessionID, in.ToolUseID)
}

func teamList(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	in, err := params[struct {
		SelfTemplates []contrib.SelfTeamTemplate `json:"self_templates"`
	}](raw)
	if err != nil {
		return nil, err
	}
	s, err := c.view(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	teams, err := s.TeamsForPlugin(ctx, c.r.plugin, in.SelfTemplates)
	if err != nil {
		return nil, err
	}
	return map[string]any{"current_team_id": s.TeamID(), "teams": teams}, nil
}

// automator.wake 为当前工作空间中本插件的 Automator 排入 wake 事件 (仅插件路由与工具调用可用).
func automatorWake(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	if !c.canWake && c.env == nil {
		return nil, fmt.Errorf("the host capability automator.wake is only available in plugin routes and tool calls")
	}
	in, err := params[struct {
		Automator string `json:"automator"`
		TeamID    int64  `json:"team_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	workspaceID, err := c.workspace()
	if err != nil {
		return nil, fmt.Errorf("automator.wake can only be called in a workspace-scoped route or tool call")
	}
	return nil, c.r.Wake(ctx, in.Automator, workspaceID, in.TeamID)
}

func dataChanged(_ context.Context, c *callScope, _ json.RawMessage) (any, error) {
	workspaceID, err := c.workspace()
	if err != nil {
		return nil, err
	}
	c.r.DataChanged(workspaceID)
	return nil, nil
}

func createArtifact(ctx context.Context, c *callScope, raw json.RawMessage) (any, error) {
	workspaceID, err := c.workspace()
	if err != nil {
		return nil, err
	}
	var in contrib.Artifact
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	a := contrib.Artifact{WorkspaceID: workspaceID, MediaType: in.MediaType, Source: in.Source, Content: in.Content}
	if err := c.r.opts.Host.CreateArtifact(ctx, &a); err != nil {
		return nil, err
	}
	a.Content = nil
	return &a, nil
}
