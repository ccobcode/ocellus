// Package runstore 负责 Automator 与工作团队运行态持久化（agent_teams，团队会话归属，发送去重与定时），与 store 拆包以在编译期隔离 Harness 与编排层。
package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// Store 复用 store.Store 的连接或事务句柄。
type Store struct{ st *store.Store }

func New(st *store.Store) *Store { return &Store{st: st} }

// Team 按（workspace_id、automator_id、template）唯一映射工作空间内的工作团队。
type Team struct {
	ID            int64                   `json:"id"`
	WorkspaceID   int64                   `json:"workspace_id"`
	Name          string                  `json:"name"`
	AutomatorID   string                  `json:"automator_id"`
	Template      string                  `json:"template"`
	Description   string                  `json:"description"`
	RoleOverrides map[string]RoleOverride `json:"role_overrides"`
	CreatedAt     time.Time               `json:"created_at"`
	UpdatedAt     time.Time               `json:"updated_at"`
}

// RoleOverride 为团队内指定 Role 预设新会话初始模型与推理参数；空串跟随 Role 声明或全局默认。
type RoleOverride struct {
	Model    string `json:"model,omitempty"`
	Thinking string `json:"thinking,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

// Attention 标记团队会话的展示态（空串正常，paused 人工暂停，failed 逻辑失败）。
const (
	AttentionNone   = ""
	AttentionPaused = "paused"
	AttentionFailed = "failed"
)

func ValidAttention(v string) bool {
	return v == AttentionNone || v == AttentionPaused || v == AttentionFailed
}

// TeamSession 记录团队创建的顶层会话归属与展示状态。
type TeamSession struct {
	TeamID    int64      `json:"team_id"`
	SessionID int64      `json:"session_id"`
	Label     string     `json:"label"`
	Pinned    bool       `json:"pinned"`
	Attention string     `json:"attention"`
	RetryPlan *RetryPlan `json:"retry_plan"`
	CreatedAt time.Time  `json:"created_at"`
}

type Owner struct {
	TeamID      int64      `json:"team_id"`
	TeamName    string     `json:"team_name"`
	Template    string     `json:"template"`
	AutomatorID string     `json:"automator_id"`
	WorkspaceID int64      `json:"workspace_id"`
	Label       string     `json:"label"`
	Pinned      bool       `json:"pinned"`
	Attention   string     `json:"attention"`
	RetryPlan   *RetryPlan `json:"retry_plan"`
}

// RetryPlan 记录 Automator 经 set_retry 上报的退避重试计划（Attempt 从 1 计数），运行时仅透传展示。
type RetryPlan struct {
	Attempt int       `json:"attempt"`
	Max     int       `json:"max"`
	NextAt  time.Time `json:"next_at"`
}

type EnsureTeamParams struct {
	WorkspaceID int64
	Name        string
	AutomatorID string
	Template    string
	Description string
}

func scanRetryPlan(raw []byte) (*RetryPlan, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var p RetryPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

const teamCols = `id, workspace_id, name, automator_id, template, description, role_overrides, created_at, updated_at`

func scanTeam(r store.Scanner) (*Team, error) {
	var t Team
	var overrides []byte
	if err := r.Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.AutomatorID, &t.Template, &t.Description, &overrides, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, store.NotFound(err)
	}
	if err := json.Unmarshal(overrides, &t.RoleOverrides); err != nil {
		return nil, err
	}
	if t.RoleOverrides == nil {
		t.RoleOverrides = map[string]RoleOverride{}
	}
	return &t, nil
}

func (s *Store) Team(ctx context.Context, id int64) (*Team, error) {
	return scanTeam(s.st.QueryRowContext(ctx, `SELECT `+teamCols+` FROM agent_teams WHERE id=$1`, id))
}

func (s *Store) WorkspaceTeams(ctx context.Context, workspaceID int64) ([]*Team, error) {
	rows, err := s.st.QueryContext(ctx, `SELECT `+teamCols+` FROM agent_teams WHERE workspace_id=$1 ORDER BY id`, workspaceID)
	return store.Collect([]*Team{}, rows, err, scanTeam)
}

func (s *Store) WorkspaceAutomatorTeams(ctx context.Context, workspaceID int64, automatorID string) ([]*Team, error) {
	rows, err := s.st.QueryContext(ctx, `SELECT `+teamCols+` FROM agent_teams WHERE workspace_id=$1 AND automator_id=$2 ORDER BY id`, workspaceID, automatorID)
	return store.Collect([]*Team{}, rows, err, scanTeam)
}

func (s *Store) AutomatorTeams(ctx context.Context, automatorID string) ([]*Team, error) {
	rows, err := s.st.QueryContext(ctx, `SELECT `+teamCols+` FROM agent_teams WHERE automator_id=$1 ORDER BY id`, automatorID)
	return store.Collect([]*Team{}, rows, err, scanTeam)
}

// EnsureTeam 按（workspace_id、automator_id、template）幂等创建或同步团队名称与说明；未变更时跳过 UPDATE，避免读路径触发变更通知。
func (s *Store) EnsureTeam(ctx context.Context, p EnsureTeamParams) (*Team, error) {
	tm, err := scanTeam(s.st.QueryRowContext(ctx, `
INSERT INTO agent_teams (workspace_id, name, automator_id, template, description)
VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (workspace_id, automator_id, template) DO UPDATE
SET name = excluded.name, description = excluded.description, updated_at = now()
WHERE agent_teams.name <> excluded.name OR agent_teams.description <> excluded.description
RETURNING `+teamCols,
		p.WorkspaceID, p.Name, p.AutomatorID, p.Template, p.Description))
	if !errors.Is(err, store.ErrNotFound) {
		return tm, err
	}
	return scanTeam(s.st.QueryRowContext(ctx, `SELECT `+teamCols+` FROM agent_teams WHERE workspace_id=$1 AND automator_id=$2 AND template=$3`,
		p.WorkspaceID, p.AutomatorID, p.Template))
}

// SetRoleOverrides 整份替换团队的 RoleOverride 配置；团队不存在时返回 store.ErrNotFound。
func (s *Store) SetRoleOverrides(ctx context.Context, id int64, overrides map[string]RoleOverride) (*Team, error) {
	if overrides == nil {
		overrides = map[string]RoleOverride{}
	}
	b, err := json.Marshal(overrides)
	if err != nil {
		return nil, err
	}
	return scanTeam(s.st.QueryRowContext(ctx, `UPDATE agent_teams SET role_overrides=$2, updated_at=now() WHERE id=$1 RETURNING `+teamCols, id, string(b)))
}

func (s *Store) TeamExists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.st.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM agent_teams WHERE id=$1)`, id).Scan(&ok)
	return ok, err
}

// DeleteWorkspaceTeams 删除工作空间的全部团队，外键级联清理会话归属与发送记录。
func (s *Store) DeleteWorkspaceTeams(ctx context.Context, workspaceID int64) error {
	_, err := s.st.ExecContext(ctx, `DELETE FROM agent_teams WHERE workspace_id=$1`, workspaceID)
	return err
}

func (s *Store) HasTeams(ctx context.Context, workspaceID int64) (bool, error) {
	var ok bool
	err := s.st.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM agent_teams WHERE workspace_id=$1)`, workspaceID).Scan(&ok)
	return ok, err
}

func (s *Store) TeamWorkspaces(ctx context.Context) ([]int64, error) {
	rows, err := s.st.QueryContext(ctx, `SELECT DISTINCT workspace_id FROM agent_teams ORDER BY workspace_id`)
	return store.Collect([]int64{}, rows, err, store.ScanValue[int64])
}

// RetryingWorkspaces 列出有团队会话正在退避重试的工作空间 id；超出退避上限的慢速重试与逾期未执行的计划不算。
func (s *Store) RetryingWorkspaces(ctx context.Context) ([]int64, error) {
	rows, err := s.st.QueryContext(ctx, `
SELECT DISTINCT tm.workspace_id `+ownedSessions+`
WHERE (a.retry_plan->>'attempt')::int <= (a.retry_plan->>'max')::int
  AND (a.retry_plan->>'next_at')::timestamptz > now() - interval '5 minutes'`)
	return store.Collect([]int64{}, rows, err, store.ScanValue[int64])
}

// TemplateWorkspaces 按模板 id 返回已产生过团队会话的工作空间 id 集合。
func (s *Store) TemplateWorkspaces(ctx context.Context, automatorID string) (map[string][]int64, error) {
	rows, err := s.st.QueryContext(ctx, `
SELECT DISTINCT tm.template, tm.workspace_id
FROM agent_teams tm
JOIN agent_team_sessions s ON s.team_id = tm.id
WHERE tm.automator_id=$1 AND tm.template <> ''
ORDER BY tm.template, tm.workspace_id`, automatorID)
	type pair struct {
		tpl string
		ws  int64
	}
	list, err := store.Collect(nil, rows, err, func(r store.Scanner) (pair, error) {
		var p pair
		err := r.Scan(&p.tpl, &p.ws)
		return p, err
	})
	if err != nil {
		return nil, err
	}
	out := map[string][]int64{}
	for _, p := range list {
		out[p.tpl] = append(out[p.tpl], p.ws)
	}
	return out, nil
}

// AddTeamSession 在创建顶层会话的同一事务内登记团队归属。
func (s *Store) AddTeamSession(ctx context.Context, teamID, sessionID int64, label string, pinned bool) error {
	_, err := s.st.ExecContext(ctx, `INSERT INTO agent_team_sessions (team_id, session_id, label, pinned) VALUES ($1,$2,$3,$4)`, teamID, sessionID, label, pinned)
	return err
}

// SetTeamSession 更新团队标签对应会话的 pinned 与 attention（nil 字段保持不变），标签不存在时返回 false。
func (s *Store) SetTeamSession(ctx context.Context, teamID int64, label string, pinned *bool, attention *string) (bool, error) {
	if pinned == nil && attention == nil {
		var ok bool
		err := s.st.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM agent_team_sessions WHERE team_id=$1 AND label=$2)`, teamID, label).Scan(&ok)
		return ok, err
	}
	res, err := s.st.ExecContext(ctx, `
UPDATE agent_team_sessions
SET pinned = COALESCE($3, pinned),
    attention = COALESCE($4, attention),
    updated_at = now()
WHERE team_id=$1 AND label=$2`, teamID, label, pinned, attention)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetRetryPlan 写入或清空（plan 为 nil）团队标签对应会话的重试计划，标签不存在时返回 false。
func (s *Store) SetRetryPlan(ctx context.Context, teamID int64, label string, plan *RetryPlan) (bool, error) {
	var raw any
	if plan != nil {
		b, err := json.Marshal(plan)
		if err != nil {
			return false, err
		}
		raw = string(b)
	}
	res, err := s.st.ExecContext(ctx, `UPDATE agent_team_sessions SET retry_plan=$3, updated_at=now() WHERE team_id=$1 AND label=$2`, teamID, label, raw)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) TeamSessions(ctx context.Context, teamID int64) ([]TeamSession, error) {
	rows, err := s.st.QueryContext(ctx, `
SELECT team_id, session_id, label, pinned, attention, retry_plan, created_at FROM agent_team_sessions WHERE team_id=$1 ORDER BY created_at, session_id`, teamID)
	return store.Collect([]TeamSession{}, rows, err, func(r store.Scanner) (TeamSession, error) {
		var x TeamSession
		var plan []byte
		if err := r.Scan(&x.TeamID, &x.SessionID, &x.Label, &x.Pinned, &x.Attention, &plan, &x.CreatedAt); err != nil {
			return x, err
		}
		var err error
		x.RetryPlan, err = scanRetryPlan(plan)
		return x, err
	})
}

func (s *Store) SessionOfLabel(ctx context.Context, teamID int64, label string) (int64, bool, error) {
	var id int64
	err := s.st.QueryRowContext(ctx, `SELECT session_id FROM agent_team_sessions WHERE team_id=$1 AND label=$2`, teamID, label).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

const ownedSessions = `FROM agent_team_sessions a JOIN agent_teams tm ON tm.id = a.team_id`

// TeamOfSession 按顶层会话 id 查询所属团队及归属记录；无归属时返回 nil。
func (s *Store) TeamOfSession(ctx context.Context, rootSessionID int64) (*Team, TeamSession, error) {
	var tm Team
	var x TeamSession
	var plan []byte
	err := s.st.QueryRowContext(ctx, `
SELECT tm.id, tm.workspace_id, tm.name, tm.automator_id, tm.template, tm.description, tm.created_at, tm.updated_at,
       a.session_id, a.label, a.pinned, a.attention, a.retry_plan, a.created_at
`+ownedSessions+` WHERE a.session_id=$1`, rootSessionID).
		Scan(&tm.ID, &tm.WorkspaceID, &tm.Name, &tm.AutomatorID, &tm.Template, &tm.Description, &tm.CreatedAt, &tm.UpdatedAt,
			&x.SessionID, &x.Label, &x.Pinned, &x.Attention, &plan, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, TeamSession{}, nil
	}
	if err == nil {
		x.RetryPlan, err = scanRetryPlan(plan)
	}
	if err != nil {
		return nil, TeamSession{}, err
	}
	x.TeamID = tm.ID
	return &tm, x, nil
}

// TeamSessionIDs 列出团队名下的顶层会话 id；workspaceID 或 teamID 为 0 表示不限。
func (s *Store) TeamSessionIDs(ctx context.Context, workspaceID, teamID int64) ([]int64, error) {
	rows, err := s.st.QueryContext(ctx, `
SELECT a.session_id `+ownedSessions+`
WHERE ($1 = 0 OR tm.workspace_id = $1) AND ($2 = 0 OR a.team_id = $2) ORDER BY a.session_id`, workspaceID, teamID)
	return store.Collect([]int64{}, rows, err, store.ScanValue[int64])
}

// PinnedSessions 列出置顶的顶层会话 id；workspaceID 为 0 表示跨全部工作空间。
func (s *Store) PinnedSessions(ctx context.Context, workspaceID int64) ([]int64, error) {
	rows, err := s.st.QueryContext(ctx, `
SELECT a.session_id `+ownedSessions+`
WHERE a.pinned AND ($1 = 0 OR tm.workspace_id = $1) ORDER BY a.session_id`, workspaceID)
	return store.Collect([]int64{}, rows, err, store.ScanValue[int64])
}

func (s *Store) OwnersOf(ctx context.Context, rootSessionIDs []int64) (map[int64]Owner, error) {
	out := map[int64]Owner{}
	if len(rootSessionIDs) == 0 {
		return out, nil
	}
	rows, err := s.st.QueryContext(ctx, `
SELECT a.session_id, tm.id, tm.name, tm.template, tm.automator_id, tm.workspace_id, a.label, a.pinned, a.attention, a.retry_plan
`+ownedSessions+` WHERE a.session_id = ANY($1)`, rootSessionIDs)
	type row struct {
		id int64
		o  Owner
	}
	list, err := store.Collect(nil, rows, err, func(r store.Scanner) (row, error) {
		var x row
		var plan []byte
		if err := r.Scan(&x.id, &x.o.TeamID, &x.o.TeamName, &x.o.Template, &x.o.AutomatorID, &x.o.WorkspaceID, &x.o.Label, &x.o.Pinned, &x.o.Attention, &plan); err != nil {
			return x, err
		}
		var err error
		x.o.RetryPlan, err = scanRetryPlan(plan)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		out[x.id] = x.o
	}
	return out, nil
}

func (s *Store) OwnerAutomator(ctx context.Context, rootSessionID int64) (string, error) {
	owners, err := s.OwnersOf(ctx, []int64{rootSessionID})
	return owners[rootSessionID].AutomatorID, err
}

type GoneSession struct {
	SessionID   int64
	AutomatorID string
}

// GoneSessions 列出所属团队的 Automator 未在 declared 中声明的顶层会话。
func (s *Store) GoneSessions(ctx context.Context, declared []string) ([]GoneSession, error) {
	if declared == nil {
		declared = []string{}
	}
	rows, err := s.st.QueryContext(ctx, `
SELECT a.session_id, tm.automator_id FROM agent_team_sessions a
JOIN agent_teams tm ON tm.id = a.team_id
WHERE tm.automator_id <> ALL($1) ORDER BY a.session_id`, declared)
	return store.Collect(nil, rows, err, func(r store.Scanner) (GoneSession, error) {
		var g GoneSession
		err := r.Scan(&g.SessionID, &g.AutomatorID)
		return g, err
	})
}

func (s *Store) AutomatorSessions(ctx context.Context, automatorID string) ([]int64, error) {
	rows, err := s.st.QueryContext(ctx, `
SELECT a.session_id `+ownedSessions+` WHERE tm.automator_id = $1`, automatorID)
	return store.Collect([]int64{}, rows, err, store.ScanValue[int64])
}

// RecordSend 按（teamID、key）幂等记录发送去重键，已存在时返回 false。
func (s *Store) RecordSend(ctx context.Context, teamID int64, key string, sessionID int64) (bool, error) {
	res, err := s.st.ExecContext(ctx, `
INSERT INTO agent_team_sends (team_id, key, session_id) VALUES ($1,$2,$3) ON CONFLICT (team_id, key) DO NOTHING`, teamID, key, sessionID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) ForgetEventSends(ctx context.Context, teamIDs []int64, prefix string) error {
	if len(teamIDs) == 0 {
		return nil
	}
	_, err := s.st.ExecContext(ctx, `DELETE FROM agent_team_sends WHERE team_id = ANY($1) AND starts_with(key, $2)`, teamIDs, prefix)
	return err
}

func (s *Store) Sent(ctx context.Context, teamID int64, key string) (bool, error) {
	var ok bool
	err := s.st.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM agent_team_sends WHERE team_id=$1 AND key=$2)`, teamID, key).Scan(&ok)
	return ok, err
}

func (s *Store) Timer(ctx context.Context, rule string) (last time.Time, ok bool, err error) {
	err = s.st.QueryRowContext(ctx, `SELECT last_fired_at FROM agent_timers WHERE rule=$1`, rule).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return last, err == nil, err
}

func (s *Store) SetTimer(ctx context.Context, rule string, t time.Time) error {
	_, err := s.st.ExecContext(ctx, `
INSERT INTO agent_timers (rule, last_fired_at) VALUES ($1,$2)
ON CONFLICT (rule) DO UPDATE SET last_fired_at=EXCLUDED.last_fired_at`, rule, t)
	return err
}
