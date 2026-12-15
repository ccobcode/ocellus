package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 执行单元读库出错退出之后, 不靠别处再叫醒, 自己按退避重来: 不重来的话并行派生的子会话一直不动, 父会话等到超时.
func TestUnitRetriesAfterAReadErrorWithoutAnotherWake(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	rule := faults.fail("processed_at IS NULL ORDER BY id", 2) // 取输入的读连着失败两次
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "读库出错两次后自己重来, 跑完这一轮", func() bool { return roundsDone(mustSession(t, e, s.ID)) >= 1 })
	if n := faults.hits(rule); n != 2 {
		t.Fatalf("故障应命中两次: %d", n)
	}
}

// 拿到执行名额之后, 交给 runRound 之前 panic: 名额要还回来 (只有一个名额时, 漏还就再也开不了轮);
// 排队的那一轮输入还在却没有执行单元, 兜底叫醒接住它.
func TestPanicBeforeTheRoundRunsReturnsTheSlot(t *testing.T) {
	e, _ := newEnvFull(t, openDB(t), okModel("done"), Config{MaxConcurrentRounds: 1}, nil, mkRole("chat"))
	var boom atomic.Bool
	boom.Store(true)
	e.h.seams.beforeBegin = func(int64) {
		if boom.CompareAndSwap(true, false) {
			panic("boom before the round runs")
		}
	}
	ctx := context.Background()
	first, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "第一个会话的执行单元 panic 后退出", func() bool { return !boom.Load() && e.h.unitOf(first.ID) == nil })
	second, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "two"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "名额还回来了, 第二个会话跑完", func() bool { return roundsDone(mustSession(t, e, second.ID)) >= 1 })
	if got := mustSession(t, e, first.ID); roundsDone(got) != 0 || !got.Queued() {
		t.Fatalf("第一个会话应还在排队: %+v", got)
	}
	e.h.reviveOrphans()
	waitFor(t, "兜底叫醒之后第一个会话跑完", func() bool { return roundsDone(mustSession(t, e, first.ID)) >= 1 })
}

// 这一轮开始了 (运行中, 有截止时间, 不在等子会话), 执行单元却不在了: 兜底叫醒让它结束这一轮, 不再一直"运行中".
func TestReviveOrphansEndsARoundWhoseLoopIsGone(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
	e.h.reviveOrphans()
	waitFor(t, "兜底叫醒结束没有 loop 的这一轮", func() bool { return mustSession(t, e, s.ID).Status != session.Running })
}

// 排队却没有事做的会话 (输入被别处作废, 状态没改回去), 没有执行单元: 兜底叫醒让它把状态改回去, 不再一直"运行中".
func TestReviveOrphansSettlesAQueuedSessionWithNothingToDo(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET status='running', phase='queued' WHERE id=$1`, s.ID); err != nil {
		t.Fatal(err)
	}
	if !mustSession(t, e, s.ID).Queued() {
		t.Fatal("precondition: the session is queued")
	}
	e.h.reviveOrphans()
	waitFor(t, "the fallback wake settles the queued session", func() bool { return mustSession(t, e, s.ID).Status == session.Stopped })
}

// suspendedOnChild 造一个挂在等待点上的会话: 等一个还没停的子会话 (child 为 true 时建出来; 否则等的是不存在的会话, 过了截止时间才读得通),
// 截止时间在 in 之后, 没有安排定时器.
func suspendedOnChild(t *testing.T, e *env, db *sql.DB, in time.Duration, child bool) *session.Session {
	t.Helper()
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	waitOn := int64(999999)
	if child {
		c := &session.Session{WorkspaceID: 1, ParentSessionID: &s.ID, Depth: 1, Role: "chat", Status: session.Running}
		if err := e.st.CreateSession(ctx, c); err != nil {
			t.Fatal(err)
		}
		waitOn = c.ID
	}
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"t1","name":"SessionSpawn","input":{}}]`)})
	batch, _ := json.Marshal([]loop.BatchCall{{Call: loop.ToolCall{ID: "t1", Name: "SessionSpawn"}, Decision: loop.DecisionAllow, Waiting: &loop.Wait{Kind: waitSessions, IDs: []int64{waitOn}}}})
	putInRound(t, db, s.ID, 1, 0, session.PhaseSuspended, `batch=$4, deadline_at=now() + $5 * interval '1 microsecond'`, batch, in.Microseconds())
	return mustSession(t, e, s.ID)
}

// 挂起的轮过了截止时间, 定时器却没了 (如重启前后的空档): 兜底叫醒接住它, 按超时结束.
func TestReviveOrphansEndsASuspendedRoundPastItsDeadline(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	s := suspendedOnChild(t, e, db, -time.Minute, false)
	e.h.reviveOrphans()
	waitFor(t, "the fallback wake ends the round as timeout", func() bool {
		cur := mustSession(t, e, s.ID)
		return cur.Status != session.Running && cur.EndReason == "timeout"
	})
}

// 挂起的轮被叫醒时还在等: 定时器照库里的截止时间重新安排 (截止时间可能刚变过), 到点按超时结束.
func TestAWakeWhileStillWaitingArmsTheDeadlineTimer(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	s := suspendedOnChild(t, e, db, 500*time.Millisecond, true)
	e.h.wake(s.ID)
	waitFor(t, "the re-armed timer ends the round as timeout", func() bool {
		cur := mustSession(t, e, s.ID)
		return cur.Status != session.Running && cur.EndReason == "timeout"
	})
}
