package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 排队等执行名额的会话: stop 让它停下, stop 返回之后这一轮不开跑.
func TestStopCancelsSessionQueuedForASlot(t *testing.T) {
	db := openDB(t)
	started, gate := make(chan struct{}), make(chan struct{})
	m := slotHolder(started, gate, "ok")
	e, _ := newEnvFull(t, db, m, Config{MaxConcurrentRounds: 1}, nil, mkRole("blocker"), mkRole("chat"))
	defer closeOnce(gate)
	ctx := context.Background()
	b, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "blocker", Input: "go"})
	waitCh(t, started)
	c, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hello"})
	time.Sleep(200 * time.Millisecond) // c 的执行单元在等名额

	if err := e.h.Stop(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if q, _ := e.st.QueuedInputs(ctx, c.ID); len(q) > 0 {
		t.Fatalf("stop 应作废排队的输入")
	}
	if k := e.eventKinds(t, c.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("排队的会话也要有一个 Stop: %v", k)
	}
	closeOnce(gate)
	e.waitRoundsDone(t, b.ID, 1)
	time.Sleep(300 * time.Millisecond)
	cur, _ := e.h.Session(ctx, c.ID)
	if cur.Status != session.Stopped || cur.EndReason != "stop" || cur.Round != 1 || roundsDone(cur) != 1 {
		t.Fatalf("排队的轮被 stop 打断也算一轮: %+v", cur)
	}
	if h := e.historyText(t, c.ID); strings.Contains(h, "[assistant]") {
		t.Fatalf("stop 返回之后这一轮不该照跑:\n%s", h)
	}
}

// ---- 建会话与派生子会话是一个事务 ----

// 会话一旦存在就带着第一条输入: 调用方的 ctx 在 SessionStart hook 期间被取消 (客户端断开, 关闭), 会话照样跑起来;
// OnCreate 失败则整体回滚, 不留会话.
func TestCreateSessionIsAtomicAndSurvivesCallerCancel(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	cctx, cancel := context.WithCancel(context.Background())
	e.h.RegisterHook(hook.Hook{Name: "cancel-caller", Event: hook.SessionStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		cancel()
		return contextOut(hook.SessionStart, "ctx-from-hook"), nil
	}})
	s, err := e.h.CreateSession(cctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	h := e.historyText(t, s.ID)
	i, j := strings.Index(h, "ctx-from-hook"), strings.Index(h, "[user] go")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("hook 追加的上下文应在第一条输入之前:\n%s", h)
	}

	before := mustCount(t, db, `SELECT count(*) FROM agent_sessions`)
	_, err = e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "x",
		OnCreate: func(context.Context, *store.Store, *session.Session) error { return errors.New("boom") }})
	if err == nil {
		t.Fatalf("OnCreate 失败应让创建失败")
	}
	if after := mustCount(t, db, `SELECT count(*) FROM agent_sessions`); after != before {
		t.Fatalf("创建应整体回滚: %d -> %d", before, after)
	}
}

// 登记等待点的同时运行超时恰好到了: 这一轮不能就这样挂起, 按超时结束.
func TestSuspendDoesNotSwallowATimeoutThatArrivedWhileRegisteringTheWaitPoint(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"t2","name":"SessionSpawn","input":{}}]`)})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
	cur := mustSession(t, e, s.ID)
	batch := []loop.BatchCall{{Call: loop.ToolCall{ID: "t2", Name: "SessionSpawn"}, Decision: loop.DecisionAllow, Waiting: &loop.Wait{Kind: waitSessions, IDs: []int64{999}}}}
	u := &unit{h: e.h, id: s.ID}
	u.suspend(&flipCtx{Context: ctx}, cur, loop.Result{End: loop.EndSuspended, Batch: batch})
	got := mustSession(t, e, s.ID)
	if roundsDone(got) != 1 || got.EndReason != "timeout" || len(got.Batch) != 0 {
		t.Fatalf("a timeout that arrived while registering the wait point must end the round as timeout: %+v", got)
	}
}

// "挂起"的窗口里到的取消原因: 关闭什么也不写, stop 先把这一批的结果写进历史, 运行超时按 timeout 结束.
func TestSuspendHonoursWhyTheContextWasCancelled(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	mk := func() (*session.Session, []loop.BatchCall) {
		s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
		_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
		_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"t1","name":"Read","input":{}},{"type":"tool_call","tool_use_id":"t2","name":"SessionSpawn","input":{}}]`)})
		putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
		cur := mustSession(t, e, s.ID)
		done := loop.ToolResult{Output: "READ-OK"}
		batch := []loop.BatchCall{
			{Call: loop.ToolCall{ID: "t1", Name: "Read"}, Decision: loop.DecisionAllow, Result: &done},
			{Call: loop.ToolCall{ID: "t2", Name: "SessionSpawn"}, Decision: loop.DecisionAllow, Waiting: &loop.Wait{Kind: waitSessions, IDs: []int64{999}}},
		}
		return cur, batch
	}
	run := func(cause error, s *session.Session, batch []loop.BatchCall) {
		u := &unit{h: e.h, id: s.ID}
		cctx, cancel := context.WithCancelCause(ctx)
		cancel(cause)
		u.suspend(cctx, s, loop.Result{End: loop.EndSuspended, Batch: batch})
	}

	// 关闭: 什么也不写 (现场留给重启矫正).
	s1, b1 := mk()
	run(errShutdown, s1, b1)
	if cur := mustSession(t, e, s1.ID); roundsDone(cur) != 0 || cur.EndReason != "" || len(cur.Batch) != 0 {
		t.Fatalf("关闭不写任何记录: %+v", cur)
	}
	// stop: 这一批已跑完的结果写进历史, 其余交给 stopOne.
	s2, b2 := mk()
	run(loop.ErrStop, s2, b2)
	if h := e.historyText(t, s2.ID); !strings.Contains(h, "result READ-OK") {
		t.Fatalf("stop 时这一批已跑完的结果要写进历史:\n%s", h)
	}
	if cur := mustSession(t, e, s2.ID); roundsDone(cur) != 0 {
		t.Fatalf("结束这一轮归 stopOne: %+v", cur)
	}
	// 运行超时: 按 timeout 结束, 这一批已跑完的结果写进历史.
	s3, b3 := mk()
	run(context.DeadlineExceeded, s3, b3)
	if cur := mustSession(t, e, s3.ID); cur.EndReason != "timeout" || roundsDone(cur) != 1 {
		t.Fatalf("a run timeout should end the round as timeout: %+v", cur)
	}
	if h := e.historyText(t, s3.ID); !strings.Contains(h, "result READ-OK") {
		t.Fatalf("on timeout the finished results of the batch go into the history:\n%s", h)
	}
}
