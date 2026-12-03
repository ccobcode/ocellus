package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 工具调用记录 (agent_tool_calls) 独立于会话保留, 供跨会话统计与执行日志核对.

type ToolCall struct {
	SessionID     int64
	RootSessionID int64
	WorkspaceID   int64
	Role          string
	ToolUseID     string
	Tool          string
	// Skill 与 SkillScope 仅在 Skill 工具调用时填充 (Scope 为 skill.ScopePlugin, ScopeGlobal 或 ScopeProject).
	Skill      string
	SkillScope string
	// Outcome 为 ok, error, denied, timeout, interrupted 或 unknown.
	Outcome string
	// Ms 为执行耗时 (毫秒), 未执行时为 nil.
	Ms         *int64
	OutputSize int
	Error      string
}

func (s *Store) RecordToolCalls(ctx context.Context, calls []ToolCall) error {
	if len(calls) == 0 {
		return nil
	}
	const cols = 12
	var b strings.Builder
	args := make([]any, 0, len(calls)*cols)
	for i, c := range calls {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(")
		for j := range cols {
			if j > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, "$%d", i*cols+j+1)
		}
		b.WriteString(")")
		args = append(args, c.SessionID, c.RootSessionID, c.WorkspaceID, c.Role, c.Tool, c.Skill, c.SkillScope, c.Outcome, c.Ms, c.OutputSize, c.Error, c.ToolUseID)
	}
	_, err := s.q.ExecContext(ctx, `
INSERT INTO agent_tool_calls (session_id, root_session_id, workspace_id, role, tool, skill, skill_scope, outcome, ms, output_size, error, tool_use_id)
VALUES `+b.String(), args...)
	return err
}

type ToolCallQuery struct {
	From        time.Time
	WorkspaceID int64
	SessionID   int64
	Role        string
	// RootSessionIDs 非 nil 时限定顶层会话及其子会话.
	RootSessionIDs []int64
}

func (q ToolCallQuery) where() (string, []any) {
	where, args := []string{"created_at >= $1"}, []any{q.From}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if q.WorkspaceID > 0 {
		add("workspace_id = $%d", q.WorkspaceID)
	}
	if q.SessionID > 0 {
		add("session_id = $%d", q.SessionID)
	}
	if q.Role != "" {
		add("role = $%d", q.Role)
	}
	if q.RootSessionIDs != nil {
		add("root_session_id = ANY($%d)", q.RootSessionIDs)
	}
	return strings.Join(where, " AND "), args
}

type CallAggregate struct {
	Name string
	// Scope 与 WorkspaceID 仅按 Skill 汇总时有效 (项目级 Skill 按工作空间区分, 其余为 0).
	Scope                                              string
	WorkspaceID                                        int64
	Calls                                              int
	Sessions                                           int
	OK, Errors, Denied, Timeouts, Interrupted, Unknown int
	// AvgMs 与 P95Ms 仅统计含执行耗时的调用, 无样本时为 0.
	AvgMs, P95Ms int64
	LastAt       time.Time
}

type callGroup struct {
	name, scope, workspace, by, where string
}

const skillWorkspace = "CASE WHEN skill_scope = 'project' THEN workspace_id ELSE 0 END"

var (
	byTool  = callGroup{name: "tool", scope: "''", workspace: "0", by: "tool"}
	bySkill = callGroup{name: "skill", scope: "skill_scope", workspace: skillWorkspace, by: "skill, skill_scope, " + skillWorkspace, where: "tool = 'Skill'"}
)

func (s *Store) ToolCallAggregates(ctx context.Context, q ToolCallQuery) ([]CallAggregate, error) {
	return s.callAggregates(ctx, q, byTool)
}

// SkillCallAggregates 按 (skill, skill_scope, 项目级工作空间) 汇总 Skill 工具调用.
func (s *Store) SkillCallAggregates(ctx context.Context, q ToolCallQuery) ([]CallAggregate, error) {
	return s.callAggregates(ctx, q, bySkill)
}

func (s *Store) callAggregates(ctx context.Context, q ToolCallQuery, g callGroup) ([]CallAggregate, error) {
	where, args := q.where()
	if g.where != "" {
		where += " AND " + g.where
	}
	// 连续插值计算 P95 耗时 (k = 0.95*(n-1))
	rows, err := s.q.QueryContext(ctx, fmt.Sprintf(`
SELECT name, scope, workspace, count(*), count(DISTINCT session_id),
       count(*) FILTER (WHERE outcome = 'ok'), count(*) FILTER (WHERE outcome = 'error'), count(*) FILTER (WHERE outcome = 'denied'),
       count(*) FILTER (WHERE outcome = 'timeout'), count(*) FILTER (WHERE outcome = 'interrupted'), count(*) FILTER (WHERE outcome = 'unknown'),
       CAST(COALESCE(round(avg(ms)), 0) AS BIGINT),
       CAST(COALESCE(round(sum(CASE WHEN rn = lo + 1 THEN ms * (1 - (k - lo)) WHEN rn = lo + 2 THEN ms * (k - lo) END)), 0) AS BIGINT),
       max(created_at)
FROM (
  SELECT *, CAST(floor(k) AS BIGINT) AS lo FROM (
    SELECT %[1]s AS name, %[2]s AS scope, %[3]s AS workspace, session_id, outcome, ms, created_at,
           row_number() OVER (PARTITION BY %[5]s ORDER BY ms NULLS LAST) AS rn,
           0.95 * (count(ms) OVER (PARTITION BY %[5]s) - 1) AS k
    FROM agent_tool_calls WHERE %[4]s
  ) AS ranked
) AS calls
GROUP BY name, scope, workspace`, g.name, g.scope, g.workspace, where, g.by), args...)
	return Collect(nil, rows, err, func(r Scanner) (CallAggregate, error) {
		var a CallAggregate
		err := r.Scan(&a.Name, &a.Scope, &a.WorkspaceID, &a.Calls, &a.Sessions, &a.OK, &a.Errors, &a.Denied, &a.Timeouts, &a.Interrupted, &a.Unknown,
			&a.AvgMs, &a.P95Ms, &a.LastAt)
		return a, err
	})
}

// CallFailure 表示非 ok 结局的工具或 Skill 调用.
type CallFailure struct {
	Name        string    `json:"-"`
	Scope       string    `json:"-"`
	SessionID   int64     `json:"session_id"`
	WorkspaceID int64     `json:"workspace_id"`
	Outcome     string    `json:"outcome"`
	Error       string    `json:"error"`
	At          time.Time `json:"at"`
}

func (s *Store) RecentToolFailures(ctx context.Context, q ToolCallQuery, perName int) ([]CallFailure, error) {
	return s.recentFailures(ctx, q, byTool, perName)
}

func (s *Store) RecentSkillFailures(ctx context.Context, q ToolCallQuery, perName int) ([]CallFailure, error) {
	return s.recentFailures(ctx, q, bySkill, perName)
}

func (s *Store) recentFailures(ctx context.Context, q ToolCallQuery, g callGroup, perName int) ([]CallFailure, error) {
	where, args := q.where()
	if g.where != "" {
		where += " AND " + g.where
	}
	args = append(args, perName)
	rows, err := s.q.QueryContext(ctx, fmt.Sprintf(`
SELECT name, scope, session_id, workspace_id, outcome, error, created_at FROM (
  SELECT %[1]s AS name, %[2]s AS scope, session_id, workspace_id, outcome, error, created_at,
         row_number() OVER (PARTITION BY %[3]s ORDER BY created_at DESC, id DESC) AS n
  FROM agent_tool_calls WHERE %[4]s AND outcome <> 'ok'
) f WHERE n <= $%[5]d ORDER BY name, created_at DESC`, g.name, g.scope, g.by, where, len(args)), args...)
	return Collect(nil, rows, err, func(r Scanner) (CallFailure, error) {
		var f CallFailure
		err := r.Scan(&f.Name, &f.Scope, &f.SessionID, &f.WorkspaceID, &f.Outcome, &f.Error, &f.At)
		return f, err
	})
}

// SessionsByRole 从 agent_usage 与 agent_tool_calls 联合统计各 Role 在各工作空间的去重会话数 (role -> workspace_id -> count).
func (s *Store) SessionsByRole(ctx context.Context, q ToolCallQuery) (map[string]map[int64]int, error) {
	where, args := q.where()
	rows, err := s.q.QueryContext(ctx, `
SELECT role, workspace_id, count(DISTINCT session_id) FROM (
  SELECT role, workspace_id, session_id FROM agent_usage WHERE `+where+`
  UNION SELECT role, workspace_id, session_id FROM agent_tool_calls WHERE `+where+`
) x GROUP BY role, workspace_id`, args...)
	type count struct {
		role      string
		workspace int64
		n         int
	}
	counts, err := Collect(nil, rows, err, func(r Scanner) (count, error) {
		var c count
		err := r.Scan(&c.role, &c.workspace, &c.n)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	out := map[string]map[int64]int{}
	for _, c := range counts {
		if out[c.role] == nil {
			out[c.role] = map[int64]int{}
		}
		out[c.role][c.workspace] = c.n
	}
	return out, nil
}

// ToolCallRecord 为历史中 tool_result 与其前置同 tool_use_id tool_call 配对后的视图; Truncated 与 Cursor 由 Harness 填充.
type ToolCallRecord struct {
	ToolUseID string `json:"tool_use_id"`
	// ProviderID 为供应商原始调用 id (同模型回发时经 loop.forModel 还原, 否则使用 Ocellus 的 tool_use_id), 跨轮可能重复.
	ProviderID string          `json:"provider_id"`
	SessionID  int64           `json:"session_id"`
	Seq        int             `json:"seq"`
	Ord        int             `json:"-"`
	Tool       string          `json:"tool"`
	Input      json.RawMessage `json:"input"`
	Output     string          `json:"output"`
	Truncated  bool            `json:"truncated"`
	Outcome    string          `json:"outcome"`
	At         time.Time       `json:"at"`
	Cursor     string          `json:"cursor"`
}

type RecordPos struct {
	At        time.Time
	SessionID int64
	Seq, Ord  int
}

func toolCallRecords(results string) string {
	return `
SELECT session_id, seq, ord, created_at, id, output, call->>'name', call->'input', COALESCE(call->>'provider_id', ''), COALESCE(outcome, '')
FROM (
  SELECT r.*,
    (SELECT cp.value FROM agent_messages cm, ` + each("cm.parts", "cp") + `
     WHERE cm.session_id = r.session_id AND cm.seq < r.seq AND cm.role = 'assistant'
       AND ` + part("cp") + `->>'type' = 'tool_call' AND ` + part("cp") + `->>'tool_use_id' = r.id
     ORDER BY cm.seq DESC LIMIT 1) AS call,
    (SELECT outcome FROM agent_tool_calls t WHERE t.session_id = r.session_id AND t.tool_use_id = r.id ORDER BY t.id DESC LIMIT 1) AS outcome
  FROM (` + results + `) r
) AS x
ORDER BY created_at, session_id, seq, ord`
}

func scanToolCallRecord(r Scanner) (ToolCallRecord, error) {
	var x ToolCallRecord
	var name sql.NullString
	var input []byte
	err := r.Scan(&x.SessionID, &x.Seq, &x.Ord, &x.At, &x.ToolUseID, &x.Output, &name, &input, &x.ProviderID, &x.Outcome)
	x.Tool = name.String
	if len(input) > 0 {
		x.Input = json.RawMessage(input)
	}
	return x, err
}

// ToolCallRecords 按 (created_at, session_id, seq, ord) 升序分页读取已完成工具调用 (游标 after 为 nil 从头读取).
func (s *Store) ToolCallRecords(ctx context.Context, sessionIDs []int64, after *RecordPos, limit int) ([]ToolCallRecord, error) {
	if len(sessionIDs) == 0 {
		return []ToolCallRecord{}, nil
	}
	var at any
	var sid int64
	var seq, ord int
	if after != nil {
		at, sid, seq, ord = after.At, after.SessionID, after.Seq, after.Ord
	}
	rows, err := s.q.QueryContext(ctx, toolCallRecords(`
  SELECT m.session_id, m.seq, p.key AS ord, m.created_at, `+part("p")+`->>'tool_use_id' AS id, COALESCE(`+part("p")+`->>'output', '') AS output
  FROM agent_messages m, `+each("m.parts", "p")+`
  WHERE m.session_id = ANY($1) AND m.role = 'user' AND ($2::timestamptz IS NULL OR m.created_at >= $2)
    AND `+part("p")+`->>'type' = 'tool_result' AND COALESCE(`+part("p")+`->>'tool_use_id', '') <> ''
    AND ($2::timestamptz IS NULL OR (m.created_at, m.session_id, m.seq, p.key) > ($2, $3, $4, $5))
  ORDER BY m.created_at, m.session_id, m.seq, p.key
  LIMIT $6`), sessionIDs, at, sid, seq, ord, limit)
	return Collect([]ToolCallRecord{}, rows, err, scanToolCallRecord)
}

// ToolCallRecord 按 tool_use_id 读取最近一条已完成调用记录; 不存在返回 ErrNotFound.
func (s *Store) ToolCallRecord(ctx context.Context, sessionID int64, toolUseID string) (*ToolCallRecord, error) {
	rows, err := s.q.QueryContext(ctx, toolCallRecords(`
  SELECT m.session_id, m.seq, p.key AS ord, m.created_at, `+part("p")+`->>'tool_use_id' AS id, COALESCE(`+part("p")+`->>'output', '') AS output
  FROM agent_messages m, `+each("m.parts", "p")+`
  WHERE m.session_id = $1 AND m.role = 'user' AND `+part("p")+`->>'type' = 'tool_result' AND `+part("p")+`->>'tool_use_id' = $2
  ORDER BY m.seq DESC, p.key DESC
  LIMIT 1`), sessionID, toolUseID)
	list, err := Collect(nil, rows, err, scanToolCallRecord)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (s *Store) ToolCallName(ctx context.Context, sessionID int64, beforeSeq int, toolUseID string) (string, error) {
	var name string
	err := s.q.QueryRowContext(ctx, `SELECT `+part("p")+`->>'name' FROM agent_messages m, `+each("m.parts", "p")+`
WHERE m.session_id=$1 AND m.seq<$2 AND m.role='assistant' AND `+part("p")+`->>'type'='tool_call' AND `+part("p")+`->>'tool_use_id'=$3
ORDER BY m.seq DESC LIMIT 1`, sessionID, beforeSeq, toolUseID).Scan(&name)
	return name, NotFound(err)
}
