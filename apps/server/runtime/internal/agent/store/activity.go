package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// 工作空间动态统计: 仅计入已开跑的轮次 (RoundRun) 且排除回收站会话.

type ActivityQuery struct {
	// Days 为统计天数 (含今天, 至少 1).
	Days int
	// TimeZone 为分天时区 (IANA 名, 空串按 UTC).
	TimeZone string
	Limit    int
	// Now 为统计基准时间, 零值取当前时间.
	Now time.Time
	// ExcludeRoles 排除对应顶层会话 Role 的整棵会话树.
	ExcludeRoles []string
}

type WorkspaceActivity struct {
	WorkspaceID int64 `json:"workspace_id"`
	// Rounds 为近 Days 天每日开跑轮数 (含子会话, 由早到晚).
	Rounds []int `json:"rounds"`
}

type FinishedRound struct {
	SessionID       int64     `json:"session_id"`
	WorkspaceID     int64     `json:"workspace_id"`
	ParentSessionID *int64    `json:"parent_session_id,omitempty"`
	Title           string    `json:"title"`
	Role            string    `json:"role"`
	StartedAt       time.Time `json:"started_at"`
	EndedAt         time.Time `json:"ended_at"`
	// Steps 为该轮的 tool_call 与非空 thinking 片段总数.
	Steps int `json:"steps"`
}

// LiveSession 为运行中或空闲 (running/idle) 的顶层会话摘要.
type LiveSession struct {
	SessionID   int64  `json:"session_id"`
	WorkspaceID int64  `json:"workspace_id"`
	Title       string `json:"title"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	// Waiting 为 phase='suspended', Queued 为 phase='queued'.
	Waiting        bool       `json:"waiting"`
	Queued         bool       `json:"queued"`
	RoundStartedAt *time.Time `json:"round_started_at,omitempty"`
	// Tool 为运行中且末条消息为带 tool_call 的 assistant 消息时的待决调用.
	Tool *LiveTool `json:"tool,omitempty"`
}

// LatestSession 为工作空间最近活跃的顶层会话 (取整棵会话树最新消息时间, 无消息时取创建时间, 含已停止与已归档).
type LatestSession struct {
	SessionID   int64     `json:"session_id"`
	WorkspaceID int64     `json:"workspace_id"`
	Title       string    `json:"title"`
	Role        string    `json:"role"`
	At          time.Time `json:"at"`
}

type LiveTool struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type Activity struct {
	ByWorkspace []WorkspaceActivity `json:"by_workspace"`
	Live        []LiveSession       `json:"live"`
	Rounds      []FinishedRound     `json:"rounds"`
	Latest      []LatestSession     `json:"latest"`
}

func (s *Store) Activity(ctx context.Context, q ActivityQuery) (*Activity, error) {
	loc, err := time.LoadLocation(q.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("time zone %q: %w", q.TimeZone, err)
	}
	days := max(q.Days, 1)
	now := q.Now
	if now.IsZero() {
		now = time.Now()
	}
	y, mo, d := now.In(loc).Date()
	from := time.Date(y, mo, d-days+1, 0, 0, 0, 0, loc)
	out := &Activity{ByWorkspace: []WorkspaceActivity{}, Live: []LiveSession{}, Rounds: []FinishedRound{}, Latest: []LatestSession{}}
	hidden := append([]string{}, q.ExcludeRoles...) // 构造非 nil 切片, 避免 PostgreSQL <> ALL(NULL) 过滤全部行

	byWorkspace := map[int64]*WorkspaceActivity{}
	workspace := func(id int64) *WorkspaceActivity {
		p := byWorkspace[id]
		if p == nil {
			p = &WorkspaceActivity{WorkspaceID: id, Rounds: make([]int, days)}
			byWorkspace[id] = p
		}
		return p
	}

	// 按 15 分钟桶聚合后在 Go 侧按时区归天 (见 quarterMicros)
	type quarterCount struct {
		WorkspaceID int64
		Quarter     int64
		N           int
	}
	rows, err := s.q.QueryContext(ctx, `
SELECT s.workspace_id, `+epochMicros("r.started_at")+` / $3, count(*)
FROM agent_rounds r JOIN agent_sessions s ON s.id = r.session_id JOIN agent_sessions root ON root.id = s.root_session_id
WHERE r.started_at >= $1 AND r.kind = $2 AND s.deleted_at IS NULL AND root.role <> ALL($4)
GROUP BY 1, 2`, from, RoundRun, quarterMicros, hidden)
	counts, err := Collect(nil, rows, err, func(r Scanner) (quarterCount, error) {
		var c quarterCount
		return c, r.Scan(&c.WorkspaceID, &c.Quarter, &c.N)
	})
	if err != nil {
		return nil, err
	}
	for _, c := range counts {
		y, mo, d := quarterStart(c.Quarter, loc).Date()
		day := time.Date(y, mo, d, 0, 0, 0, 0, loc)
		if i := int(day.Sub(from).Hours()/24 + 0.5); i >= 0 && i < days {
			workspace(c.WorkspaceID).Rounds[i] += c.N
		}
	}

	for _, p := range byWorkspace {
		out.ByWorkspace = append(out.ByWorkspace, *p)
	}

	rows, err = s.q.QueryContext(ctx, `
WITH top AS (
	SELECT r.session_id, r.round, s.workspace_id, s.parent_session_id, s.title, s.role, r.started_at, r.ended_at
	FROM agent_rounds r JOIN agent_sessions s ON s.id = r.session_id JOIN agent_sessions root ON root.id = s.root_session_id
	WHERE r.started_at >= $1 AND r.ended_at IS NOT NULL AND r.kind = $3 AND s.deleted_at IS NULL AND root.role <> ALL($4)
	ORDER BY r.ended_at DESC, r.session_id DESC LIMIT $2
)
SELECT t.session_id, t.workspace_id, t.parent_session_id, t.title, t.role, t.started_at, t.ended_at,
	(SELECT count(*) FROM agent_messages m, `+textParts+`
		WHERE m.session_id = t.session_id AND m.round = t.round
			AND (`+part("p")+`->>'type' = 'tool_call' OR (`+part("p")+`->>'type' = 'thinking' AND COALESCE(`+part("p")+`->>'text', '') <> '')))
FROM top t ORDER BY t.ended_at DESC, t.session_id DESC`, from, max(q.Limit, 1), RoundRun, hidden)
	out.Rounds, err = Collect(out.Rounds, rows, err, func(r Scanner) (FinishedRound, error) {
		var f FinishedRound
		return f, r.Scan(&f.SessionID, &f.WorkspaceID, &f.ParentSessionID, &f.Title, &f.Role, &f.StartedAt, &f.EndedAt, &f.Steps)
	})
	if err != nil {
		return nil, err
	}

	rows, err = s.q.QueryContext(ctx, `
SELECT s.id, s.workspace_id, s.title, s.role, s.status,
	s.phase = 'suspended',
	s.phase = 'queued',
	(SELECT started_at FROM agent_rounds WHERE session_id = s.id AND round = s.round AND s.phase IN ('running', 'suspended')),
	last.role, last.parts
FROM agent_sessions s
LEFT JOIN agent_messages last ON last.session_id = s.id AND last.seq = (SELECT max(seq) FROM agent_messages WHERE session_id = s.id)
WHERE s.parent_session_id IS NULL AND s.status IN ('running', 'idle') AND s.deleted_at IS NULL AND s.role <> ALL($1)
ORDER BY s.updated_at DESC, s.id DESC`, hidden)
	out.Live, err = Collect(out.Live, rows, err, func(r Scanner) (LiveSession, error) {
		var l LiveSession
		var lastRole *string
		var lastParts []byte
		if err := r.Scan(&l.SessionID, &l.WorkspaceID, &l.Title, &l.Role, &l.Status, &l.Waiting, &l.Queued, &l.RoundStartedAt, &lastRole, &lastParts); err != nil {
			return l, err
		}
		if l.Status == "running" && lastRole != nil && *lastRole == "assistant" {
			l.Tool = pendingTool(lastParts)
		}
		return l, nil
	})
	if err != nil {
		return nil, err
	}

	rows, err = s.q.QueryContext(ctx, `
SELECT id, workspace_id, title, role, at FROM (
	SELECT r.id, r.workspace_id, r.title, r.role, t.at,
		row_number() OVER (PARTITION BY r.workspace_id ORDER BY t.at DESC, r.id DESC) AS n
	FROM (
		SELECT s.root_session_id, max(COALESCE((SELECT created_at FROM agent_messages WHERE session_id = s.id ORDER BY seq DESC LIMIT 1), s.created_at)) AS at
		FROM agent_sessions s
		WHERE s.deleted_at IS NULL
		GROUP BY s.root_session_id
	) t JOIN agent_sessions r ON r.id = t.root_session_id
	WHERE r.role <> ALL($1)
) WHERE n = 1
ORDER BY workspace_id`, hidden)
	out.Latest, err = Collect(out.Latest, rows, err, func(r Scanner) (LatestSession, error) {
		var l LatestSession
		return l, r.Scan(&l.SessionID, &l.WorkspaceID, &l.Title, &l.Role, &l.At)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// pendingTool 提取末条助手消息的最后一个 tool_call.
func pendingTool(parts []byte) *LiveTool {
	var ps []struct {
		Type  string          `json:"type"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(parts, &ps) != nil {
		return nil
	}
	for i := len(ps) - 1; i >= 0; i-- {
		if ps[i].Type == "tool_call" {
			in := ps[i].Input
			if len(in) == 0 {
				in = json.RawMessage(`{}`)
			}
			return &LiveTool{Name: ps[i].Name, Input: in}
		}
	}
	return nil
}
