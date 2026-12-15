package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// ---- 刚创建的会话算已停止 ----

func TestNewSessionIsStopped(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("hi"), Config{}, nil, mkRole("chat"))
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := e.h.Session(context.Background(), s.ID)
	if s.Status != session.Stopped || cur.Status != session.Stopped || cur.Round != 0 {
		t.Fatalf("刚创建的会话应是已停止: %+v / %+v", s, cur)
	}
	// 它生来就停着, 不是"进入"已停止, 所以没有 Stop; 创建时触发 SessionStart.
	if k := e.eventKinds(t, 0); strings.Join(k, ",") != "SessionStart" {
		t.Fatalf("事件 = %v", k)
	}
}

// ---- 删除只对顶层会话 ----

func TestDeleteOnlyTopLevelAndTheSubtreeGoesWithIt(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("bg")}
	e, _ := newEnvFull(t, db, bp, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	waitCh(t, started)
	kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	child := kids[0].ID

	if err := e.h.Delete(context.Background(), child); !errors.Is(err, ErrNotTopLevel) {
		t.Fatalf("子会话不单独删除: %v", err)
	}
	if err := e.h.Delete(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Session(context.Background(), s.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("顶层会话应已删除: %v", err)
	}
	if _, err := e.h.Session(context.Background(), child); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("子树应随之删除: %v", err)
	}
	// 先 stop 再删数据: Stop / SubagentStop 照常触发, 没有删除专属的事件.
	k := e.eventKinds(t, 0)
	if count(k, "SubagentStop:stop") != 1 {
		t.Fatalf("删除前应先 stop 子树: %v", k)
	}
	for _, x := range k {
		if strings.Contains(strings.ToLower(x), "delete") {
			t.Fatalf("不该有删除专属的事件: %v", k)
		}
	}
}

// 普通 Stop (API) 与 Delete 同样退避重试到成功: 一次临时写库失败不会把会话留在停止中 (或没删完) 直到重启; 调用方的 ctx 只决定还等不等.
func TestStopAndDeleteRetryUntilTheyAreDone(t *testing.T) {
	defer func(old backoff.Policy) { untilDone = old }(untilDone)
	untilDone = backoff.Policy{Initial: time.Millisecond, Max: time.Millisecond}
	db, faults := openFaultDB(t)
	started := make(chan struct{}, 2)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		started <- struct{}{}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	a, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	rule := faults.fail("SET stop_kind='' WHERE", 4)
	if err := e.h.Stop(ctx, a.ID); err != nil {
		t.Fatalf("临时失败应重试到成功: %v", err)
	}
	if cur := mustSession(t, e, a.ID); cur.Status != session.Stopped || cur.Stopping() || faults.hits(rule) != 4 {
		t.Fatalf("stop 应做完: %+v (故障命中 %d)", cur, faults.hits(rule))
	}
	// 调用方的 ctx 先结束只是不等了, 后台照常做完.
	b, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	faults.clear()
	faults.fail("SET stop_kind='' WHERE", 6)
	sctx, cancel := context.WithTimeout(ctx, time.Millisecond)
	defer cancel()
	time.Sleep(5 * time.Millisecond)
	if err := e.h.Stop(sctx, b.ID); err == nil {
		t.Log("ctx 到期之前已经做完了")
	}
	waitFor(t, "后台把 stop 做完", func() bool { cur, _ := e.h.Session(ctx, b.ID); return cur.Status == session.Stopped && !cur.Stopping() })
	// Delete: 删除这一步临时失败.
	faults.clear()
	rule = faults.fail("DELETE FROM agent_sessions", 3)
	if err := e.h.Delete(ctx, b.ID); err != nil {
		t.Fatalf("临时失败应重试到成功: %v", err)
	}
	if _, err := e.h.Session(ctx, b.ID); err == nil || faults.hits(rule) != 3 {
		t.Fatalf("会话应已删除: %v (故障命中 %d)", err, faults.hits(rule))
	}
}

// 两种只读标记都有的会话 —— 编排的一方回来了而 Role 仍缺, 原因跟着换成 role_gone; retired 为 nil 时一律不清标记.
func TestReadOnlyReasonFollowsWhatIsStillMissing(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	e1, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	s, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	other, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err := e1.h.Recover(ctx, Retired{s.ID: ReadOnlyOrchestratorGone}); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e1, s.ID).ReadOnlyReason; got != "orchestrator_gone" {
		t.Fatalf("前提: %q", got)
	}
	e1.h.Close(ctx)

	// Automator 回来了 (不在 Retired 里), 而 chat 这个 Role 没了: 原因换成 Role 已不存在.
	e2, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("other"))
	if err := e2.h.Recover(ctx, Retired{}); err != nil {
		t.Fatal(err)
	}
	want := "role_gone"
	if got := mustSession(t, e2, s.ID).ReadOnlyReason; got != want {
		t.Fatalf("两个原因里只剩 Role 缺, 原因要跟着改: %q", got)
	}
	if got := mustSession(t, e2, other.ID).ReadOnlyReason; got != want {
		t.Fatalf("同 Role 的别的会话: %q", got)
	}
	e2.h.Close(ctx)

	// Role 回来了, 但这次 retired 为 nil: 只写不清, 标记原样保留.
	e3, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	if err := e3.h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e3, s.ID).ReadOnlyReason; got != want {
		t.Fatalf("没给全貌不清标记: %q", got)
	}
	// 给了全貌: 都回来了, 清掉.
	if err := e3.h.Recover(ctx, Retired{}); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e3, s.ID).ReadOnlyReason; got != "" {
		t.Fatalf("定义都回来了应清掉: %q", got)
	}
}

// 一遍做成就返回, 不再多扫一遍 (再扫会把 stop 做完之后合法到达的新输入再停一次): 一次 Stop 只读一次子树快照.
func TestStopReturnsAfterOneSuccessfulPass(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	for i := 0; i < 2; i++ {
		kid := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
		if err := e.st.CreateSession(ctx, kid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET status='running' WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	snapshots := faults.watch("WITH RECURSIVE tree") // Descendants: 每一遍读一次子树快照
	if err := e.h.Stop(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := faults.hits(snapshots); n != 1 {
		t.Fatalf("一遍做成就返回, 子树快照只读一次: %d", n)
	}
}

// API 的 Stop 按子树根去重: 同一棵树同时只有一个重试者, 后来的等同一个结果 (而不是各起一个永不放弃的协程).
func TestConcurrentStopsOfTheSameTreeShareOneRetrier(t *testing.T) {
	defer func(old backoff.Policy) { untilDone = old }(untilDone)
	untilDone = backoff.Policy{Initial: 50 * time.Millisecond, Max: 5 * time.Second}
	db, faults := openFaultDB(t)
	started := make(chan struct{}, 1)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	rule := faults.fail("SET stop_kind='' WHERE", -1)
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func() {
			sctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
			defer cancel()
			errs <- e.h.Stop(sctx, s.ID)
		}()
	}
	for i := 0; i < 6; i++ {
		<-errs
	}
	// 一个重试者 0.9 秒里按退避 (50ms 起, 翻倍) 最多试 5 次左右; 六个各起一个就是 30 次上下.
	if n := faults.hits(rule); n > 12 {
		t.Fatalf("同一棵树同时只有一个重试者: 收尾被试了 %d 次", n)
	}
	faults.clear()
	waitFor(t, "故障撤掉之后那一个重试者把 stop 做完", func() bool {
		cur, _ := e.h.Session(ctx, s.ID)
		e.h.mu.Lock()
		defer e.h.mu.Unlock()
		return cur.Status == session.Stopped && !cur.Stopping() && len(e.h.commands) == 0
	})
}

// 对一个本来就停着的会话再 stop 什么也不做: 不重新广播状态, 不刷新也不叫醒父会话. 提交之后的对外动作只在重试里补 (见 wait_test.go 的 TestRetryOfACommittedStopStillWakesTheWaitingParent).
func TestStoppingAnAlreadyStoppedSessionAgainIsASilentNoOp(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // 第一次 stop 自己的收尾广播先过去
	feed, err := e.h.Subscribe(ctx, s.ID, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	fb := waitCh(t, feed) // 订阅先给一份快照, 会话行在最后
	for fb.Kind != "session" {
		fb = waitCh(t, feed)
	}
	if fb.Session == nil || fb.Session.Status != session.Stopped {
		t.Fatalf("快照里的会话行是当前状态: %+v", fb)
	}
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case fb := <-feed:
		t.Fatalf("已经停着的会话再 stop 不该有任何广播: %+v", fb)
	case <-time.After(300 * time.Millisecond):
	}
}

// ---- 结果内容 ----

// stop 的收尾按会话此刻的阶段: 没有进行中的轮 (空闲) 不计轮, 不动上一轮的结束原因; 中断了在执行的轮, 这一轮以 stop 结束;
// 排队的轮 (还没开跑) 被打断也占一个序号, 记一轮没开跑的; 停在压缩里不计轮 (压缩不是轮).
func TestFinishStopCountsTheRoundItInterrupts(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	finish := func(phase session.Phase) *session.Session {
		t.Helper()
		if _, err := db.Exec(`UPDATE agent_sessions SET phase=$2, status=CASE WHEN $2 = 'none' THEN 'stopped' ELSE 'running' END, stop_kind='stop', stop_reason='stop' WHERE id=$1`, s.ID, phase); err != nil {
			t.Fatal(err)
		}
		got, err := inTx(e.st, func(tx *store.Tx) (*session.Session, error) { s, _, err := tx.FinishStop(ctx, s.ID); return s, err })
		if err != nil || got.Stopping() || got.Phase != session.PhaseNone || got.Status != session.Stopped {
			t.Fatalf("%s: stop 之后不在 stop 流程里, 没有进行中的轮: %+v, %v", phase, got, err)
		}
		return got
	}
	if got := finish(session.PhaseNone); got.Round != 0 || got.EndReason != "" {
		t.Fatalf("空闲时 stop 没有轮可中断: %+v", got)
	}
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, "")
	if got := finish(session.PhaseRunning); got.Round != 1 || got.EndReason != "stop" {
		t.Fatalf("中断了一轮就以 stop 结束这一轮: %+v", got)
	}
	if got := finish(session.PhaseQueued); got.Round != 2 || got.EndReason != "stop" ||
		mustCount(t, db, `SELECT count(*) FROM agent_rounds WHERE session_id=$1 AND round=2 AND kind='unstarted'`, s.ID) != 1 {
		t.Fatalf("排队的轮没开跑也占一个序号: %+v", got)
	}
	pastRound(t, db, s.ID, 3, 0, -1, "api_error")
	if got := finish(session.PhaseCompacting); got.Round != 3 || got.EndReason != "api_error" {
		t.Fatalf("停在压缩里不计轮, 不动上一轮的结束原因: %+v", got)
	}
}

// ---- 两个 stop 并发 ----

// stopTree 读完子树快照到标记停止中之间, 另一个 stop 已经把会话停完: 不能把已停止的会话重新标成停止中再收尾一遍
// (第二次 Stop hook, 第二条事件, 父会话再收到一份"已停止"). seams.afterStopSnapshot 把窗口撑开.
func TestTwoConcurrentStopsDoNotStopTheSameSessionTwice(t *testing.T) {
	db := openDB(t)
	e, parent, child, stops := stopTreeEnv(t, db)
	ctx := context.Background()
	gate, arrived := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	e.h.seams.afterStopSnapshot = func(id int64) {
		if id == child && first.CompareAndSwap(false, true) {
			close(arrived)
			<-gate
		}
	}
	errB := make(chan error, 1)
	go func() { errB <- e.h.Stop(ctx, child) }() // 读完快照 (子会话还在跑), 停在窗口里
	waitCh(t, arrived)
	// 另一个 stop 把它停完. 指向同一个会话的 Stop 同时只有一个重试者 (后来的等同一个结果), 所以这里直接走 stopTree 制造 stopTree 层面的并发.
	if err := e.h.stopTree(ctx, stopCmd{root: child, run: stopRun(session.StopKindStop, loop.EndStop)}); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if err := <-errB; err != nil {
		t.Fatal(err)
	}
	assertStoppedOnce(t, e, db, parent, child, stops)
}

// 同一时刻多个 stop 指向同一个子会话: 每个会话只收尾一次.-race 下反复跑.
func TestManyConcurrentStopsStopEachSessionOnce(t *testing.T) {
	for i := 0; i < 4; i++ {
		db := openDB(t)
		e, parent, child, stops := stopTreeEnv(t, db)
		ctx := context.Background()
		var wg sync.WaitGroup
		for j := 0; j < 6; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = e.h.Stop(ctx, child)
			}()
		}
		wg.Wait()
		assertStoppedOnce(t, e, db, parent, child, stops)
		// 这一圈的 Harness 先关掉: 它的后台活动 (叫醒父会话的单元, 事件定序) 不带进下一圈.
		e.h.Close(ctx)
	}
}

// ---- closeBatchForStop 写库失败要重试 ----

// stop 打断了一批带等待点的工具调用: 已跑完的结果写进历史. 写库失败只记日志的话这一批结果就丢了 —— 和别处持久化一样退避重试.
func TestSettleForStopRetriesAFailedWrite(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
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
	rule := faults.fail("INSERT INTO agent_messages", 2) // 前两次写库失败
	u := &unit{h: e.h, id: s.ID}
	u.closeBatchForStop(cur, batch)
	if faults.hits(rule) != 2 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "result READ-OK") {
		t.Fatalf("写库失败要重试, 这一批已跑完的结果不能丢:\n%s", h)
	}
}

// ---- closeBatchForStop 的重试幂等 ----

// 提交成功但回包丢了: 重试时上一次其实已经写下了这批工具结果, 不能再写一遍.
func TestSettleForStopIsIdempotentWhenTheCommitReplyIsLost(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"t1","name":"Read","input":{}},{"type":"tool_call","tool_use_id":"t2","name":"SessionSpawn","input":{}}]`)})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
	cur := mustSession(t, e, s.ID)
	done := loop.ToolResult{Output: "READ-OK"}
	batch := []loop.BatchCall{
		{Call: loop.ToolCall{ID: "t1", Name: "Read"}, Decision: loop.DecisionAllow, Result: &done},
		{Call: loop.ToolCall{ID: "t2", Name: "SessionSpawn"}, Decision: loop.DecisionAllow, Waiting: &loop.Wait{Kind: waitSessions, IDs: []int64{998}}},
	}
	faults.loseCommitReplies(1)
	u := &unit{h: e.h, id: s.ID}
	u.closeBatchForStop(cur, batch)
	if n := strings.Count(e.historyText(t, s.ID), "result READ-OK"); n != 1 {
		t.Fatalf("工具结果只该写一遍: %d\n%s", n, e.historyText(t, s.ID))
	}
}

// ---- stopOne 在锁住会话行之后重算 ----

// stopOne 在事务外读会话 (决定这次 stop 是否中断了一轮), 单元的收尾恰好在读之后, 收尾事务之前提交: 以锁住会话行之后的状态为准 ——
// 否则多记一轮. seams.beforeStopTx 把这个窗口撑开.
func TestStopRecomputesUnderTheRowLockWhenTheRoundEndedJustBefore(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	inner := func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "parent" && step == 0 {
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "text", Text: "working on it"},
				{Type: "tool_call", ToolUseID: "a1", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"d","prompt":"p","role":"slow","run_in_background":false}`)},
			}}, nil
		}
		return text("done"), nil
	}
	e, _ := newEnvFull(t, db, &roleBlocking{blockRole: "slow", started: started, once: &once, inner: inner}, Config{}, nil,
		mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	waitFor(t, "挂在等待点上", func() bool { cur, _ := e.h.Session(ctx, s.ID); return cur.Suspended() })
	var once2 sync.Once
	e.h.seams.beforeStopTx = func(id int64) {
		if id != s.ID {
			return
		}
		once2.Do(func() { // 这一轮恰好在 stopOne 读完会话之后自己结束了 (运行超时)
			cur, _ := e.h.Session(ctx, s.ID)
			var batch []loop.BatchCall
			_ = json.Unmarshal(cur.Batch, &batch)
			(&unit{h: e.h, id: s.ID}).endSuspended(cur, batch, loop.EndTimeout)
		})
	}
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	got := mustSession(t, e, s.ID)
	if got.Round != 1 || roundsDone(got) != 1 {
		t.Fatalf("这一轮只结束了一次, 不该多记一轮: %+v", got)
	}
	if got.EndReason != "timeout" || got.Status != session.Stopped || got.Stopping() || got.StopReason != "stop" {
		t.Fatalf("stop 之后应是已停止, 这一轮的结束原因是它自己的, 会话上记着 stop 的原因: %+v", got)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:timeout") != 1 || count(k, "Stop:stop") != 1 {
		t.Fatalf("事件各一条: %v", k)
	}
}

// stop 把子树标为停止中并落库之后, 子树里活着的单元见到标记就不再继续 (@docs/runtime/harness.md): 不必等自下而上轮到父会话.
// 子会话的 Stop hook 慢的时候, 父会话标记之后最多把在途的那次模型调用做完, 不再发起新的调用; 事件顺序不变, 子会话先于父会话.
func TestAMarkedParentStopsCallingTheModelWhileAChildsStopHookIsSlow(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	inner := func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r != "parent" {
			return text("?"), nil
		}
		if step == 0 {
			return call("a", "SessionSpawn", `{"description":"d","prompt":"go","role":"slow"}`), nil
		}
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return call("r", "Read", `{}`), nil
	}
	e, _ := newEnvFull(t, db, &roleBlocking{blockRole: "slow", started: started, once: &once, inner: inner}, Config{}, nil,
		mkRole("parent", "SessionSpawn(slow)", "Read"), mkRole("slow"))
	entered, release := make(chan struct{}), make(chan struct{})
	var enterOnce sync.Once
	e.h.RegisterHook(hook.Hook{Name: "slow-stop", Event: hook.SubagentStop, Matcher: "slow", Handle: func(context.Context, hook.Input) (hook.Output, error) {
		enterOnce.Do(func() { close(entered) })
		<-release
		return hook.Output{}, nil
	}})
	var parentStops atomic.Int32
	// 父会话一直在调工具, 它的一轮只会被 stop 结束: Stop 每触发一次都是 stop 的
	e.h.RegisterHook(hook.Hook{Name: "parent-stop", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		parentStops.Add(1)
		return hook.Output{}, nil
	}})
	defer closeOnce(release)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	waitFor(t, "父会话在循环调模型", func() bool { return calls.Load() >= 3 })

	stopErr := make(chan error, 1)
	go func() { stopErr <- e.h.Stop(ctx, s.ID) }()
	waitCh(t, entered) // 子会话已被中断, 它的 Stop hook 卡着: 父会话还没轮到, 但停止标记早已落库
	atMark := calls.Load()
	time.Sleep(500 * time.Millisecond)
	if n := calls.Load(); n > atMark+1 {
		t.Fatalf("标记之后父会话最多做完在途的那次调用, 不再发起新的: 标记时 %d 次, 现在 %d 次", atMark, n)
	}
	if n := parentStops.Load(); n != 0 {
		t.Fatalf("子树还没停下, 父会话的 Stop 不能先触发 (见到标记的单元自己不触发): %d 次", n)
	}

	closeOnce(release)
	if err := <-stopErr; err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{s.ID} {
		if cur := mustSession(t, e, id); cur.Status != session.Stopped || cur.EndReason != "stop" || cur.Stopping() {
			t.Fatalf("停完之后: %+v", cur)
		}
	}
	if n := parentStops.Load(); n != 1 {
		t.Fatalf("子树停下之后父会话的 Stop 触发一次: %d 次", n)
	}
	kinds := e.eventKinds(t, 0)
	sub, top := -1, -1
	for i, k := range kinds {
		switch k {
		case "SubagentStop:stop":
			sub = i
		case "Stop:stop":
			top = i
		}
	}
	if sub < 0 || top < 0 || sub > top {
		t.Fatalf("子会话的 Stop 先于父会话: %v", kinds)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_messages m JOIN agent_sessions s ON s.id=m.session_id WHERE s.id=$1 AND m.role='assistant' AND m.parts::text LIKE '%"Read"%'`, s.ID); n == 0 {
		t.Fatalf("父会话确实在循环调用工具")
	}
}

// ---- stop 在有限时间内结束 ----

// stuckModel 的第一次模型调用不理会 ctx, 一直卡到 gate 关上, 回 "late reply"; 之后的调用回 "fresh reply".
func stuckModel(gate, started chan struct{}) *scriptModel {
	var calls atomic.Int32
	return &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-gate
			return text("late reply"), nil
		}
		return text("fresh reply"), nil
	}}
}

// usedSlots 是此刻占着的执行名额数.
func usedSlots(h *Harness) int {
	h.sem.mu.Lock()
	defer h.sem.mu.Unlock()
	return h.sem.used
}

// 执行单元在 StopExitWait 内不退出 (模型调用不理会 ctx): stop 放弃它照样收尾, 这一轮以 stop 结束, Stop hook 触发一次; 它的执行名额还回来,
// 只有一个名额时新的输入也能在新的单元里开下一轮; 它之后的写库作废, 卡住它的调用返回后它就退出, 名额不会多还.
func TestStopEndsTheRoundWhenTheUnitDoesNotExit(t *testing.T) {
	db := openDB(t)
	gate, started := make(chan struct{}), make(chan struct{})
	defer closeOnce(gate)
	e, _ := newEnvFull(t, db, stuckModel(gate, started), Config{StopExitWait: 200 * time.Millisecond, MaxConcurrentRounds: 1}, nil, mkRole("chat"))
	stops := &stopCounter{}
	if err := e.h.RegisterHook(hook.Hook{Name: "count-stop", Event: hook.Stop, Handle: stops.handle}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	waitCh(t, started)
	stuck := e.h.unitOf(s.ID)
	if stuck == nil {
		t.Fatal("the round should be running in a unit")
	}

	begin := time.Now()
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d > 5*time.Second {
		t.Fatalf("stop should finish shortly after StopExitWait, took %v", d)
	}
	cur := mustSession(t, e, s.ID)
	if cur.Status != session.Stopped || cur.Stopping() || cur.EndReason != "stop" || roundsDone(cur) != 1 {
		t.Fatalf("after the stop: %+v", cur)
	}
	if e.h.hasUnit(s.ID) {
		t.Fatal("the stuck unit should no longer be the session's unit")
	}
	if n := stops.of(s.ID); n != 1 {
		t.Fatalf("the Stop hook should fire once for the stopped round: %d", n)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("one Stop event for the stopped round: %v", k)
	}

	// 卡住的单元还在, 唯一的名额已还回: 新的输入在新的单元里开下一轮.
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	done := e.waitRoundsDone(t, s.ID, 2)
	if done.EndReason != "natural" || e.reply(done) != "fresh reply" {
		t.Fatalf("the next round should run while the stuck unit is still stuck: %+v %q", done, e.reply(done))
	}
	seq, err := e.st.NextSeq(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := stuck.persistMessage(seq, loop.Message{Role: "assistant", Parts: []loop.Part{{Type: "text", Text: "late write"}}}); !errors.Is(err, errCutOff) {
		t.Fatalf("a write from the given-up unit should be dropped: %v", err)
	}

	closeOnce(gate)
	waitCh(t, stuck.done)
	if h := e.historyText(t, s.ID); strings.Contains(h, "late") {
		t.Fatalf("the given-up unit wrote into the history:\n%s", h)
	}
	cur = mustSession(t, e, s.ID)
	if roundsDone(cur) != 2 || cur.EndReason != "natural" {
		t.Fatalf("the given-up unit changed the session: %+v", cur)
	}
	if n := stops.of(s.ID); n != 2 {
		t.Fatalf("Stop fires once per round (stop, then natural): %d", n)
	}
	waitFor(t, "every slot is given back exactly once", func() bool { return usedSlots(e.h) == 0 })
}

// 同上, 跨重启: 放弃卡住的单元之后进程重启 (关闭不等被放弃的单元), 新的 Harness 看到的仍是以 stop 结束的一轮与已停止的会话;
// 旧单元之后返回, 它的写库作废; 新的输入照常开下一轮.
func TestStopEndsTheRoundWhenTheUnitDoesNotExitAcrossARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	gate, started := make(chan struct{}), make(chan struct{})
	defer closeOnce(gate)
	m := stuckModel(gate, started)
	cat := testCatalog{"chat": mkRole("chat")}
	cfg := Config{StopExitWait: 200 * time.Millisecond}
	first, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: m, Workspaces: testWorkspaces{}, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close(ctx) })
	s, err := first.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	waitCh(t, started)
	stuck := first.unitOf(s.ID)
	if err := first.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := first.Close(closeCtx); err != nil {
		t.Fatalf("closing should not wait for the given-up unit: %v", err)
	}

	second, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: m, Workspaces: testWorkspaces{}, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close(ctx) })
	if err := second.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: second, st: st}
	check := func(when string) {
		t.Helper()
		cur := mustSession(t, e, s.ID)
		if cur.Status != session.Stopped || cur.Stopping() || cur.EndReason != "stop" || roundsDone(cur) != 1 {
			t.Fatalf("%s: %+v", when, cur)
		}
		if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || countPrefix(k, "Stop:") != 1 {
			t.Fatalf("%s: one Stop event, for the stopped round: %v", when, k)
		}
	}
	check("after the restart")

	closeOnce(gate)
	waitCh(t, stuck.done)
	check("after the given-up unit returned")
	if h := e.historyText(t, s.ID); strings.Contains(h, "late") {
		t.Fatalf("the given-up unit wrote into the history:\n%s", h)
	}

	if err := second.Send(ctx, s.ID, SendParams{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	if done := e.waitRoundsDone(t, s.ID, 2); done.EndReason != "natural" || e.reply(done) != "fresh reply" {
		t.Fatalf("a new input starts a new round after the restart: %+v %q", done, e.reply(done))
	}
}

// 单元卡在 loop 想结束时当场触发的 Stop hook 里 (hook 不理会 ctx, 比 StopExitWait 慢): stop 放弃它, 这一轮以 stop 结束,
// 正在触发的那一次就是这一轮的 Stop hook, 收尾只写事件不再触发; hook 返回之后单元的结束 (natural) 作废.
func TestStopFiresTheStopHookOnceWhenTheUnitIsStuckInIt(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{StopExitWait: 200 * time.Millisecond, DefaultHookTimeout: time.Minute}, nil, mkRole("chat"))
	gate, started := make(chan struct{}), make(chan struct{})
	defer closeOnce(gate)
	var fired atomic.Int32
	if err := e.h.RegisterHook(hook.Hook{Name: "slow-stop", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		if fired.Add(1) == 1 {
			close(started)
			<-gate
		}
		return hook.Output{}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	waitCh(t, started)
	stuck := e.h.unitOf(s.ID)
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		cur := mustSession(t, e, s.ID)
		if cur.Status != session.Stopped || cur.EndReason != "stop" || roundsDone(cur) != 1 {
			t.Fatalf("%s: %+v", when, cur)
		}
		if n := fired.Load(); n != 1 {
			t.Fatalf("%s: the Stop hook should fire once for the round: %d", when, n)
		}
		if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || countPrefix(k, "Stop:") != 1 {
			t.Fatalf("%s: one Stop event, for the stopped round: %v", when, k)
		}
	}
	check("after the stop")
	closeOnce(gate)
	waitCh(t, stuck.done)
	check("after the hook returned")
}
