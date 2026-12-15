package store

import (
	"context"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 工作空间动态: 轮按一轮的记录 (agent_rounds) 统计, 按指定时区分天; 没开跑就结束的轮不算, 进行中的轮不算结束; 步数数这一轮的消息;
// 运行中的会话此刻在等的工具调用取最后一条助手消息里的.
func TestActivityCountsRoundsByLocalDayAndReportsWhatLiveSessionsAreDoing(t *testing.T) {
	st := testStore(t)
	db := st.db
	ctx := context.Background()
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, shanghai)
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, shanghai) }

	mk := func(workspaceID int64, title string) int64 {
		s := &session.Session{WorkspaceID: workspaceID, Role: "agent", Title: title}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	msg := func(sid int64, seq, round int, role, kind, parts string, when time.Time) {
		if _, err := db.Exec(`INSERT INTO agent_messages (session_id, seq, round, role, kind, parts, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			sid, seq, round, role, kind, parts, when); err != nil {
			t.Fatal(err)
		}
	}
	// round 记一轮: ended 为零值是进行中
	round := func(sid int64, n int, kind string, started, ended time.Time, reason string) {
		var end any
		if !ended.IsZero() {
			end = ended
		}
		if _, err := db.Exec(`INSERT INTO agent_rounds (session_id, round, kind, started_at, ended_at, end_reason) VALUES ($1,$2,$3,$4,$5,$6)`,
			sid, n, kind, started, end, reason); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE agent_sessions SET round=$2 WHERE id=$1`, sid, n); err != nil {
			t.Fatal(err)
		}
	}

	// 工作空间 1 的会话: 昨晚一轮 (思考 + 一次调用), 今天凌晨又开一轮 (从一条通知开始), 正在等 Read 的结果.
	// 今天 00:30 在上海是 UTC 的 11 月 1 日, 按上海分天要算今天.
	a := mk(1, "规划")
	msg(a, 0, 1, "user", "input", `[{"type":"text","text":"开始"}]`, at(1, 23, 0))
	msg(a, 1, 1, "assistant", "", `[{"type":"thinking","text":"想一想"},{"type":"thinking","text":""},{"type":"tool_call","name":"Bash","input":{"command":"ls"}}]`, at(1, 23, 5))
	msg(a, 2, 1, "user", "", `[{"type":"tool_result","output":"ok"}]`, at(1, 23, 6))
	msg(a, 3, 1, "assistant", "", `[{"type":"text","text":"好了"}]`, at(1, 23, 10))
	round(a, 1, RoundRun, at(1, 23, 0), at(1, 23, 10), "natural")
	msg(a, 4, 2, "user", "synthetic", `[{"type":"text","text":"<task-notification>...</task-notification>"}]`, at(2, 0, 30))
	msg(a, 5, 2, "assistant", "", `[{"type":"text","text":"先读一下"},{"type":"tool_call","name":"Read","input":{"file_path":"/workspace/a.md"}}]`, at(2, 0, 31))
	round(a, 2, RoundRun, at(2, 0, 30), time.Time{}, "")
	if _, err := db.Exec(`UPDATE agent_sessions SET status='running', phase='running', deadline_at=now() + interval '1 hour' WHERE id=$1`, a); err != nil {
		t.Fatal(err)
	}

	// 工作空间 2 的会话: 今天一轮, 已结束, 轮中插进来的通知不另算一轮; 没开跑就结束的一轮不算; 子会话也算轮数.
	b := mk(2, "核对")
	msg(b, 0, 1, "user", "input", `[{"type":"text","text":"看一下"}]`, at(2, 9, 0))
	msg(b, 1, 1, "assistant", "", `[{"type":"tool_call","name":"Glob","input":{}}]`, at(2, 9, 1))
	msg(b, 2, 1, "user", "", `[{"type":"tool_result","output":"x"}]`, at(2, 9, 2))
	msg(b, 3, 1, "user", "synthetic", `[{"type":"text","text":"<task-notification>...</task-notification>"}]`, at(2, 9, 2))
	msg(b, 4, 1, "assistant", "", `[{"type":"text","text":"完成"}]`, at(2, 9, 3))
	round(b, 1, RoundRun, at(2, 9, 0), at(2, 9, 3), "natural")
	round(b, 2, RoundUnstarted, at(2, 9, 20), at(2, 9, 20), "input_blocked")
	child := &session.Session{WorkspaceID: 2, Role: "agent", Title: "子", ParentSessionID: &b, RootSessionID: b, Depth: 1}
	if err := st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	msg(child.ID, 0, 1, "user", "synthetic", `[{"type":"text","text":"任务"}]`, at(2, 9, 1))
	msg(child.ID, 1, 1, "assistant", "", `[{"type":"text","text":"交回"}]`, at(2, 9, 2))
	round(child.ID, 1, RoundRun, at(2, 9, 1), at(2, 9, 2), "natural")

	// 窗口之前的轮不算
	old := mk(2, "很早以前")
	round(old, 1, RoundRun, at(2, 9, 30).AddDate(0, -1, 0), at(2, 9, 31).AddDate(0, -1, 0), "natural")

	got, err := st.Activity(ctx, ActivityQuery{Days: 14, TimeZone: "Asia/Shanghai", Limit: 10, Now: now})
	if err != nil {
		t.Fatal(err)
	}

	byWorkspace := map[int64]WorkspaceActivity{}
	for _, p := range got.ByWorkspace {
		byWorkspace[p.WorkspaceID] = p
	}
	p1, p2 := byWorkspace[1], byWorkspace[2]
	if len(p1.Rounds) != 14 || p1.Rounds[12] != 1 || p1.Rounds[13] != 1 {
		t.Fatalf("工作空间 1 按上海分天: 昨天 1 轮, 今天 1 轮, 实际 %v", p1.Rounds)
	}
	if p2.Rounds[13] != 2 || sum(p2.Rounds) != 2 {
		t.Fatalf("工作空间 2 今天 2 轮 (含子会话, 没开跑的不算), 窗口之前的不算: %v", p2.Rounds)
	}

	finished := map[int64]FinishedRound{}
	for _, r := range got.Rounds {
		if _, dup := finished[r.SessionID]; dup {
			t.Fatalf("进行中的轮与没开跑的轮不算结束的轮: %+v", got.Rounds)
		}
		finished[r.SessionID] = r
	}
	ra := finished[a]
	if ra.Steps != 2 || !ra.StartedAt.Equal(at(1, 23, 0)) || !ra.EndedAt.Equal(at(1, 23, 10)) {
		t.Fatalf("会话 a 结束的一轮: 两步 (空的思考不算), 从开始到结束: %+v", ra)
	}
	if rb := finished[b]; rb.Steps != 1 || rb.WorkspaceID != 2 || rb.Title != "核对" {
		t.Fatalf("会话 b 的一轮: %+v", rb)
	}
	if rc := finished[child.ID]; rc.ParentSessionID == nil || *rc.ParentSessionID != b {
		t.Fatalf("子会话的一轮带父会话: %+v", rc)
	}
	if len(got.Rounds) > 0 && got.Rounds[0].SessionID != b {
		t.Fatalf("最近结束的在前: %+v", got.Rounds)
	}

	if len(got.Live) != 1 {
		t.Fatalf("运行中的顶层会话只有 a: %+v", got.Live)
	}
	l := got.Live[0]
	if l.SessionID != a || l.Status != "running" || l.Queued || l.Waiting || l.Tool == nil || l.Tool.Name != "Read" ||
		string(l.Tool.Input) != `{"file_path":"/workspace/a.md"}` || l.RoundStartedAt == nil || !l.RoundStartedAt.Equal(at(2, 0, 30)) {
		t.Fatalf("a 在等 Read, 这一轮从它开始的时间算: %+v tool=%+v", l, l.Tool)
	}

	if _, err := st.Activity(ctx, ActivityQuery{Days: 14, TimeZone: "Nowhere/Such"}); err == nil {
		t.Fatal("不认识的时区要报错")
	}

	// 挂在等待点上的轮在等, 不算排队; 排队的轮还没开始
	for _, c := range []struct {
		phase           session.Phase
		waiting, queued bool
	}{{session.PhaseSuspended, true, false}, {session.PhaseQueued, false, true}} {
		if _, err := st.q.ExecContext(ctx, `UPDATE agent_sessions SET phase=$2 WHERE id=$1`, a, c.phase); err != nil {
			t.Fatal(err)
		}
		got, err = st.Activity(ctx, ActivityQuery{Days: 14, TimeZone: "Asia/Shanghai", Limit: 10, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		if l := got.Live[0]; l.Waiting != c.waiting || l.Queued != c.queued || (c.queued && l.RoundStartedAt != nil) {
			t.Fatalf("%s: %+v", c.phase, l)
		}
	}
}

func sum(xs []int) int {
	n := 0
	for _, x := range xs {
		n += x
	}
	return n
}

// 每个工作空间最近动过的顶层会话: 不限时间, 已停止与已归档的都算, 子会话的消息算到顶层会话上, 没有消息的按创建时间.
func TestActivityLatestSessionPerWorkspace(t *testing.T) {
	st := testStore(t)
	db := st.db
	ctx := context.Background()
	now := time.Now()
	mk := func(workspaceID int64, title string, parent int64) int64 {
		s := &session.Session{WorkspaceID: workspaceID, Role: "agent", Title: title}
		if parent != 0 {
			s.ParentSessionID, s.RootSessionID, s.Depth = &parent, parent, 1
		}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	msg := func(sid int64, seq int, when time.Time) {
		if _, err := db.Exec(`INSERT INTO agent_messages (session_id, seq, role, kind, parts, created_at) VALUES ($1,$2,'user','input','[]',$3)`,
			sid, seq, when); err != nil {
			t.Fatal(err)
		}
	}

	// 工作空间 1: 两个月前停下的会话 a; 会话 b 自己的消息更早, 但它的子会话上个月还有消息, 所以 b 最近
	a := mk(1, "早先的会话", 0)
	msg(a, 0, now.AddDate(0, -2, 0))
	b := mk(1, "派活的会话", 0)
	msg(b, 0, now.AddDate(0, -3, 0))
	c := mk(1, "子", b)
	msg(c, 0, now.AddDate(0, -1, 0))
	// 工作空间 2: 已归档的会话也算
	d := mk(2, "归档了的", 0)
	msg(d, 0, now.AddDate(-1, 0, 0))
	if _, err := db.Exec(`UPDATE agent_sessions SET archived_at=now() WHERE id=$1`, d); err != nil {
		t.Fatal(err)
	}
	// 工作空间 3: 还没有消息的会话按创建时间
	e := mk(3, "", 0)

	got, err := st.Activity(ctx, ActivityQuery{Days: 14, TimeZone: "UTC", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	latest := map[int64]LatestSession{}
	for _, l := range got.Latest {
		if _, dup := latest[l.WorkspaceID]; dup {
			t.Fatalf("一个工作空间只有一条: %+v", got.Latest)
		}
		latest[l.WorkspaceID] = l
	}
	if l := latest[1]; l.SessionID != b || l.Title != "派活的会话" || !l.At.Equal(now.AddDate(0, -1, 0).Truncate(time.Microsecond)) {
		t.Fatalf("工作空间 1 是 b, 时间取子会话的消息: %+v", l)
	}
	if l := latest[2]; l.SessionID != d {
		t.Fatalf("工作空间 2 是已归档的 d: %+v", l)
	}
	if l := latest[3]; l.SessionID != e || l.At.IsZero() {
		t.Fatalf("工作空间 3 是没有消息的 e, 时间是创建时间: %+v", l)
	}
	if len(latest) != 3 {
		t.Fatalf("没有会话的工作空间没有: %+v", got.Latest)
	}
}
