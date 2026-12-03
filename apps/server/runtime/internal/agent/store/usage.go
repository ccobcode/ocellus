package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Usage struct {
	SessionID     int64
	RootSessionID int64
	WorkspaceID   int64
	Role          string
	Model         string
	Kind          string
	Input         int
	Output        int
	CacheRead     int
	CacheWrite    int
	Reasoning     int
}

func (s *Store) RecordUsage(ctx context.Context, u Usage) error {
	_, err := s.q.ExecContext(ctx, `
INSERT INTO agent_usage (session_id, root_session_id, workspace_id, role, model, kind, input, output, cache_read, cache_write, reasoning)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		u.SessionID, u.RootSessionID, u.WorkspaceID, u.Role, u.Model, cmp.Or(u.Kind, "turn"), u.Input, u.Output, u.CacheRead, u.CacheWrite, u.Reasoning)
	return err
}

func (s *Store) SessionUsage(ctx context.Context, sessionID int64) (Usage, error) {
	var u Usage
	err := s.q.QueryRowContext(ctx, `
SELECT COALESCE(SUM(input),0), COALESCE(SUM(output),0), COALESCE(SUM(cache_read),0), COALESCE(SUM(cache_write),0), COALESCE(SUM(reasoning),0)
FROM agent_usage WHERE session_id=$1`, sessionID).Scan(&u.Input, &u.Output, &u.CacheRead, &u.CacheWrite, &u.Reasoning)
	if errors.Is(err, sql.ErrNoRows) {
		return u, nil
	}
	u.SessionID = sessionID
	return u, err
}

// Window 限定会话统计时间窗 [Since, Until), nil 表示不设边界.
type Window struct {
	SessionID    int64
	Since, Until *time.Time
}

var (
	windowFirst = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	windowLast  = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
)

// UsageOfWindows 按分组汇总指定会话及其子会话在半开时间窗 [Since, Until) 内的用量 (group -> windows); 忽略无用量分组, 要求同会话窗口互不重叠.
func (s *Store) UsageOfWindows(ctx context.Context, groups map[int64][]Window) (map[int64]Usage, error) {
	out := map[int64]Usage{}
	var windows [][4]any
	for g, list := range groups {
		for _, w := range list {
			windows = append(windows, [4]any{g, w.SessionID, timeOr(w.Since, windowFirst), timeOr(w.Until, windowLast)})
		}
	}
	if len(windows) == 0 {
		return out, nil
	}
	encoded, err := json.Marshal(windows)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.QueryContext(ctx, `
WITH g AS (
  SELECT (value->>0)::bigint AS grp, (value->>1)::bigint AS sid, (value->>2)::timestamptz AS since, (value->>3)::timestamptz AS until
  FROM jsonb_array_elements($1::jsonb)
)
SELECT g.grp, sum(u.input), sum(u.output), sum(u.cache_read), sum(u.cache_write), sum(u.reasoning)
FROM g JOIN agent_usage u ON (u.session_id = g.sid OR u.root_session_id = g.sid) AND u.created_at >= g.since AND u.created_at < g.until
GROUP BY g.grp`, string(encoded))
	type sum struct {
		group int64
		u     Usage
	}
	list, err := Collect(nil, rows, err, func(r Scanner) (sum, error) {
		var x sum
		err := r.Scan(&x.group, &x.u.Input, &x.u.Output, &x.u.CacheRead, &x.u.CacheWrite, &x.u.Reasoning)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		out[x.group] = x.u
	}
	return out, nil
}

func timeOr(t *time.Time, or time.Time) time.Time {
	if t == nil {
		return or
	}
	return *t
}

func (s *Store) SessionRequests(ctx context.Context, sessionID int64) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `SELECT count(*) FROM agent_usage WHERE session_id=$1`, sessionID).Scan(&n)
	return n, err
}

type UsageQuery struct {
	From        time.Time
	WorkspaceID int64
	SessionID   int64
	Role        string
	// Bucket 为 "hour" 时按小时分桶, 否则按天.
	Bucket string
	// TimeZone 为分桶时区 (IANA 名, 空串按 UTC).
	TimeZone string
}

type UsageAggregate struct {
	Bucket      string // "2006-01-02" 或 "2006-01-02 15:00"
	Model       string
	Kind        string
	Role        string
	WorkspaceID int64
	SessionID   int64
	Input       int // 含缓存子项的总输入
	Cached      int // 缓存读取
	CacheWrite  int
	Output      int
	Reasoning   int
	Requests    int
}

// quarterMicros 为 SQL 侧 15 分钟预聚合粒度 (微秒); 全球时区偏移与夏令时切换均为 15 分钟整数倍, 可在 Go 侧无损归入本地小时或天.
const quarterMicros = 15 * 60 * 1_000_000

func quarterStart(n int64, loc *time.Location) time.Time {
	return time.UnixMicro(n * quarterMicros).In(loc)
}

func (s *Store) UsageAggregates(ctx context.Context, q UsageQuery) ([]UsageAggregate, error) {
	loc, err := time.LoadLocation(q.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("time zone %q: %w", q.TimeZone, err)
	}
	where, args := `created_at >= $1`, []any{q.From}
	if q.WorkspaceID > 0 {
		args = append(args, q.WorkspaceID)
		where += fmt.Sprintf(` AND workspace_id=$%d`, len(args))
	}
	if q.SessionID > 0 {
		args = append(args, q.SessionID)
		where += fmt.Sprintf(` AND session_id=$%d`, len(args))
	}
	if q.Role != "" {
		args = append(args, q.Role)
		where += fmt.Sprintf(` AND role=$%d`, len(args))
	}
	args = append(args, quarterMicros)
	layout := "2006-01-02"
	if q.Bucket == "hour" {
		layout = "2006-01-02 15:00"
	}
	rows, err := s.q.QueryContext(ctx, fmt.Sprintf(`
SELECT `+epochMicros("created_at")+` / $%d AS quarter, model, kind, role, workspace_id, session_id,
       sum(input), sum(cache_read), sum(cache_write), sum(output), sum(reasoning), count(*)
FROM agent_usage WHERE %s
GROUP BY quarter, model, kind, role, workspace_id, session_id
ORDER BY quarter`, len(args), where), args...)
	type quarter struct {
		n int64
		a UsageAggregate
	}
	list, err := Collect(nil, rows, err, func(r Scanner) (quarter, error) {
		var x quarter
		a := &x.a
		err := r.Scan(&x.n, &a.Model, &a.Kind, &a.Role, &a.WorkspaceID, &a.SessionID,
			&a.Input, &a.Cached, &a.CacheWrite, &a.Output, &a.Reasoning, &a.Requests)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	var out []UsageAggregate
	at := map[UsageAggregate]int{} // 分组键 -> out 索引
	for _, x := range list {
		a := x.a
		a.Bucket = quarterStart(x.n, loc).Format(layout)
		key := UsageAggregate{Bucket: a.Bucket, Model: a.Model, Kind: a.Kind, Role: a.Role, WorkspaceID: a.WorkspaceID, SessionID: a.SessionID}
		i, ok := at[key]
		if !ok {
			at[key] = len(out)
			out = append(out, a)
			continue
		}
		o := &out[i]
		o.Input += a.Input
		o.Cached += a.Cached
		o.CacheWrite += a.CacheWrite
		o.Output += a.Output
		o.Reasoning += a.Reasoning
		o.Requests += a.Requests
	}
	return out, nil
}
