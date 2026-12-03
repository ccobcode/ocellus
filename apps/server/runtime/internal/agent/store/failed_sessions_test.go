package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 失败的会话 (ListFilter.Failed): 最近一轮因为出错没做完 (模型调用出错 api_error, 超过运行超时 timeout), 现在也没有进行中的轮 ——
// 新的一轮在跑的不算, 之后跑完了一轮的不算; 叫停 (stop), 用完轮次 (max_turns), 重启打断 (restart), hook 叫停或阻止 (hook_stop,
// input_blocked), 定义已不存在 (retired) 都不算; 空闲 (子会话还没停) 的照算. 不给工作空间时跨全部工作空间, 可以只看顶层会话.
// SessionCounts 按工作空间数同样的条件. 名单里的结束原因同 loop 里的取值.
func TestFailedSessionsAndCountsByWorkspace(t *testing.T) {
	if !slices.Equal(FailedEndReasons, []string{string(loop.EndAPIError), string(loop.EndTimeout)}) {
		t.Fatalf("失败的结束原因要同 loop 的取值: %v", FailedEndReasons)
	}
	st, ctx := testStore(t), context.Background()
	db := st.db
	mk := func(ws int64, parent *int64, status session.Status, endReason string) int64 {
		t.Helper()
		s := &session.Session{WorkspaceID: ws, ParentSessionID: parent, Role: "agent", Status: status}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		putRounds(t, db, s.ID, status, endReason)
		return s.ID
	}
	failed := mk(7, nil, session.Stopped, "api_error")
	mk(7, nil, session.Running, "api_error") // 新的一轮在跑
	mk(7, nil, session.Running, "timeout")   // 新的一轮在跑
	mk(7, nil, session.Stopped, "natural")   // 之后跑完了一轮
	for _, reason := range []string{"stop", "max_turns", "restart", "hook_stop", "input_blocked", "retired"} {
		mk(7, nil, session.Stopped, reason) // 没做完, 但不是因为出错
	}
	idle := mk(8, nil, session.Idle, "api_error")
	child := mk(8, &idle, session.Stopped, "api_error")
	timedOut := mk(9, nil, session.Stopped, "timeout") // 超过运行超时 (如模型请求卡住)
	mk(3, nil, session.Running, "")

	ids := func(f ListFilter) []int64 {
		t.Helper()
		list, err := st.Sessions(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, s := range list {
			out = append(out, s.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := ids(ListFilter{Failed: true}); !slices.Equal(got, []int64{failed, idle, child, timedOut}) {
		t.Fatalf("失败的会话 (跨工作空间): %v, 想要 %v", got, []int64{failed, idle, child, timedOut})
	}
	if got := ids(ListFilter{Failed: true, TopLevel: true}); !slices.Equal(got, []int64{failed, idle, timedOut}) {
		t.Fatalf("失败的顶层会话: %v", got)
	}
	if got := ids(ListFilter{Failed: true, WorkspaceID: 7}); !slices.Equal(got, []int64{failed}) {
		t.Fatalf("一个工作空间里失败的会话: %v", got)
	}
	if n, err := st.CountSessions(ctx, ListFilter{Failed: true, TopLevel: true}); err != nil || n != 3 {
		t.Fatalf("总数: %d %v", n, err)
	}
	for _, c := range []struct {
		f    ListFilter
		want string
	}{
		{ListFilter{Failed: true, TopLevel: true}, "map[7:1 8:1 9:1]"},
		{ListFilter{Statuses: []session.Status{session.Running, session.Idle}}, "map[3:1 7:2 8:1]"},
		{ListFilter{WorkspaceID: 10}, "map[]"},
	} {
		got, err := st.SessionCounts(ctx, c.f)
		if err != nil || fmt.Sprint(got) != c.want {
			t.Errorf("按工作空间数 %+v: %v %v, 想要 %s", c.f, got, err, c.want)
		}
	}
}

// 最近一次失败 (Error, ErrorModel, ErroredAt): SetRoundError 记下错误信息 (清洗过), 模型与时间; 会话只在最近一轮失败, 现在也没有进行中的轮时
// 带着它 (同失败的会话), 新的一轮在跑, 之后正常结束了一轮, 或从没记过失败都是空的. 会话列表与详情一样.
func TestSessionErrorFollowsTheLatestRound(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	db := st.db
	s := &session.Session{WorkspaceID: 7, Role: "agent"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	set := func(status session.Status, endReason string) *session.Session {
		t.Helper()
		if _, err := db.ExecContext(ctx, `DELETE FROM agent_rounds WHERE session_id=$1`, s.ID); err != nil {
			t.Fatal(err)
		}
		putRounds(t, db, s.ID, status, endReason)
		got, err := st.Session(ctx, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := set(session.Stopped, "api_error"); got.ErroredAt != nil || got.Error != "" {
		t.Fatalf("没记过失败: %+v", got)
	}
	if err := st.SetRoundError(ctx, s.ID, "POST \"https://api.example.com/v1/messages\": 404 Not Found\x00", "m-1"); err != nil {
		t.Fatal(err)
	}
	got := set(session.Stopped, "api_error")
	if got.ErroredAt == nil || got.Error != "POST \"https://api.example.com/v1/messages\": 404 Not Found\uFFFD" || got.ErrorModel != "m-1" ||
		time.Since(*got.ErroredAt) > time.Minute {
		t.Fatalf("最近一轮失败: %+v", got)
	}
	list, err := st.Sessions(ctx, ListFilter{Failed: true})
	if err != nil || len(list) != 1 || list[0].ErroredAt == nil || list[0].ErrorModel != "m-1" {
		t.Fatalf("会话列表同样带着: %+v %v", list, err)
	}
	if got := set(session.Idle, "timeout"); got.ErroredAt == nil {
		t.Fatal("空闲 (子会话还在跑) 照样带着")
	}
	if got := set(session.Running, "api_error"); got.ErroredAt != nil || got.Error != "" {
		t.Fatalf("新的一轮在跑: %+v", got)
	}
	if got := set(session.Stopped, "natural"); got.ErroredAt != nil || got.Error != "" {
		t.Fatalf("之后正常结束了一轮: %+v", got)
	}
}

// putRounds 在库里摆出会话的轮: 第 1 轮以 endReason 结束 (空串: 还没有结束的轮); status 是 running 时第 2 轮 (或第 1 轮) 正在执行,
// 否则没有进行中的轮. 会话行的状态与阶段随之写好.
func putRounds(t *testing.T, db *sql.DB, id int64, status session.Status, endReason string) {
	t.Helper()
	round := 0
	if endReason != "" {
		round = 1
		if _, err := db.Exec(`INSERT INTO agent_rounds (session_id, round, kind, ended_at, end_reason) VALUES ($1, 1, 'run', now(), $2)`, id, endReason); err != nil {
			t.Fatal(err)
		}
	}
	phase := session.PhaseNone
	if status == session.Running {
		round, phase = round+1, session.PhaseRunning
		if _, err := db.Exec(`INSERT INTO agent_rounds (session_id, round, kind) VALUES ($1, $2, 'run')`, id, round); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET status=$2, phase=$3, round=$4 WHERE id=$1`, id, status, phase, round); err != nil {
		t.Fatal(err)
	}
}
