package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// ---- 结果不丢不错投 ----

// 子会话比父会话登记等待点更早结束 (模型调用瞬间返回): 结果不能错投成完成通知, 让那次等待空等到超时.
func TestFastChildNeverLosesTheWait(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{MaxConcurrentRounds: 16}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	const n = 20
	ids := make([]int64, n)
	for i := range ids {
		s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = s.ID
	}
	for _, id := range ids {
		got := e.waitRoundsDone(t, id, 1)
		if got.EndReason != "natural" || !strings.Contains(e.reply(got), "child result") {
			t.Fatalf("父会话 %d 的等待丢了结果: %+v\n%s", id, got, e.historyText(t, id))
		}
		if q, _ := e.st.QueuedInputs(context.Background(), id); len(q) > 0 {
			t.Fatalf("会话 %d: 结果只交付一次, 不该再留完成通知", id)
		}
		if roundsDone(got) != 1 {
			t.Fatalf("会话 %d 不该多开一轮: %+v", id, got)
		}
	}
}

// 子会话比父会话挂起还早结束: 它的完成通知已经排在父会话的输入队列里, 合成等待的结果时一并标为已处理, 父会话不会多开一轮.
func TestAChildThatEndsBeforeTheParentSuspendsDoesNotOpenAnotherRound(t *testing.T) {
	db := openDB(t)
	release := make(chan struct{})
	tools := []tool.Def{{Name: "Hold", Description: "hold", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		<-release
		return tool.Text("HOLD-OK")
	}}}
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "child":
			return text("child result"), nil
		case r == "parent" && step == 0:
			// 同一批里: 派生并等待子会话, 以及一个等测试放行的工具 —— 批次要等 Hold 返回才挂起.
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "c1", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"d","prompt":"go","role":"child","run_in_background":false}`)},
				{Type: "tool_call", ToolUseID: "c2", Name: "Hold", Input: json.RawMessage(`{}`)},
			}}, nil
		}
		return text("parent resumed"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, tools, mkRole("parent", "SessionSpawn(child)", "Hold"), mkRole("child"))
	defer closeOnce(release)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "子会话先跑完, 父会话还没挂起", func() bool {
		kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: s.ID})
		cur, _ := e.h.Session(ctx, s.ID)
		return len(kids) == 1 && roundsDone(kids[0]) == 1 && !cur.Suspended()
	})
	if n := mustCount(t, db, `SELECT count(*) FROM agent_sessions WHERE parent_session_id=$1 AND notification IS NOT NULL`, s.ID); n != 1 {
		t.Fatalf("父会话没在等它时, 子会话的结果先是一条完成通知: %d", n)
	}
	closeOnce(release)
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || e.reply(got) != "parent resumed" || !strings.Contains(e.historyText(t, s.ID), "child result") {
		t.Fatalf("等待应拿到子会话的结果并续跑: %+v\n%s", got, e.historyText(t, s.ID))
	}
	time.Sleep(300 * time.Millisecond)
	if cur := mustSession(t, e, s.ID); roundsDone(cur) != 1 || cur.Status != session.Stopped {
		t.Fatalf("完成通知已随等待的结果标为已处理, 父会话不该多开一轮: %+v", cur)
	}
	if q, _ := e.st.QueuedInputs(ctx, s.ID); len(q) > 0 {
		t.Fatal("不该留下没处理的完成通知")
	}
}

// 叫醒只是提醒, 事实在库里: 重复的叫醒 (在等的时候, 子会话结束之后, 一轮结束之后) 都无害 —— 单元每次被激活都读等待点和子会话的状态.
func TestRepeatedWakesAreHarmless(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "child":
			<-gate
			return text("child done"), nil
		case r == "parent" && step == 0:
			return call("a", "SessionSpawn", `{"description":"d","prompt":"go","role":"child","run_in_background":false}`), nil
		}
		return text("parent saw: " + req.Messages[len(req.Messages)-1].Parts[0].Output), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	defer closeOnce(gate)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "父会话挂在等待点上", func() bool { cur, _ := e.h.Session(ctx, s.ID); return cur.Suspended() })
	wakeMany := func() {
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); e.h.wake(s.ID) }()
		}
		wg.Wait()
	}
	wakeMany() // 在等: 看一眼事实, 继续等
	time.Sleep(200 * time.Millisecond)
	if cur := mustSession(t, e, s.ID); !cur.Suspended() || roundsDone(cur) != 0 {
		t.Fatalf("子会话没结束, 叫醒不改变什么: %+v", cur)
	}
	close(gate)
	wakeMany() // 子会话结束前后到的叫醒
	got := e.waitRoundsDone(t, s.ID, 1)
	wakeMany() // 一轮结束之后
	time.Sleep(300 * time.Millisecond)
	if cur := mustSession(t, e, s.ID); roundsDone(cur) != 1 || cur.Round != 1 || cur.Status != session.Stopped {
		t.Fatalf("重复的叫醒不该多开一轮: %+v", cur)
	}
	if h := e.historyText(t, s.ID); strings.Count(h, "child done") != 2 { // 工具结果一次, 父会话的回复里引用一次
		t.Fatalf("子会话的结果只该交付一次:\n%s", h)
	}
	if !strings.Contains(e.reply(got), "child done") {
		t.Fatalf("父会话应带着子会话的结果续跑: %q", e.reply(got))
	}
}

// 一批里两个 SessionSpawn(run_in_background=false): 两个都到齐才续跑, 先到的不能把这一批提前结束而丢掉另一个.
func TestTwoSpawnWaitsInOneBatchWaitForBoth(t *testing.T) {
	db := openDB(t)
	gateA, gateB := make(chan struct{}), make(chan struct{})
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "slowa":
			<-gateA
			return text("A done"), nil
		case "slowb":
			<-gateB
			return text("B done"), nil
		case "parent":
			if step == 0 {
				return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
					{Type: "tool_call", ToolUseID: "a1", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"a","prompt":"go","role":"slowa","run_in_background":false}`)},
					{Type: "tool_call", ToolUseID: "a2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"b","prompt":"go","role":"slowb","run_in_background":false}`)},
				}}, nil
			}
			var outs []string
			for _, p := range req.Messages[len(req.Messages)-1].Parts {
				outs = append(outs, p.Output)
			}
			return text("waited: " + strings.Join(outs, " | ")), nil
		}
		return text("?"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slowa, slowb)"), mkRole("slowa"), mkRole("slowb"))
	defer func() { closeOnce(gateA); closeOnce(gateB) }()
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "the parent is suspended", func() bool { cur, _ := e.h.Session(context.Background(), s.ID); return cur.Suspended() })
	closeOnce(gateB) // 先到的是 B
	time.Sleep(500 * time.Millisecond)
	if cur, _ := e.h.Session(context.Background(), s.ID); !cur.Suspended() {
		t.Fatalf("A is still running, the batch must keep waiting: %+v\n%s", cur, e.historyText(t, s.ID))
	}
	closeOnce(gateA)
	got := e.waitRoundsDone(t, s.ID, 1)
	if reply := e.reply(got); reply != "waited: A done | B done" {
		t.Fatalf("each call's result is the child's reply: %q\n%s", reply, e.historyText(t, s.ID))
	}
}

// 新建的, 还在排队等名额的子会话不是"已跑完": SessionSpawn(run_in_background=false) 要等它, 而不是立刻返回.
func TestASpawnWaitOnAQueuedChildWaits(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "child":
			return text("child done"), nil
		case "parent":
			if step == 0 {
				return call("a1", "SessionSpawn", `{"description":"c","prompt":"go","role":"child","run_in_background":false}`), nil
			}
			return text("waited: " + req.Messages[len(req.Messages)-1].Parts[0].Output), nil
		}
		return text("?"), nil
	}}
	// 只有一个名额: 父会话占着它, 子会话还排着队, 没开跑.
	e, _ := newEnvFull(t, db, m, Config{MaxConcurrentRounds: 1}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if e.reply(got) != "waited: child done" {
		t.Fatalf("a queued child is not done yet: %q\n%s", e.reply(got), e.historyText(t, s.ID))
	}
}

// 并发 stop 同一个会话, 后到的一方等先行方: 先行方没做成 (临时写库失败) 就由自己接着做 —— 不能当它做成了就往上走.
func TestAConcurrentStopWaitsForTheFirstAndTakesOverIfItFailed(t *testing.T) {
	db, faults := openFaultDB(t)
	started := make(chan struct{}, 1)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		started <- struct{}{}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	if err := e.st.MarkStopping(ctx, []int64{s.ID}, s.ID, session.StopKindStop, "stop", nil); err != nil {
		t.Fatal(err)
	}
	faults.fail("SET stop_kind='' WHERE", 1) // 先行方的收尾写库失败一次
	enteredTx, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.seams.beforeStopTx = func(id int64) {
		once.Do(func() { close(enteredTx); <-release }) // 先行方卡在写库之前, 等后到的一方来排队
	}
	first, second := make(chan error, 1), make(chan error, 1)
	cur := mustSession(t, e, s.ID)
	go func() {
		first <- e.h.stopOne(ctx, cur, stopCmd{root: cur.ID, run: stopRun(session.StopKindStop, loop.EndStop)})
	}()
	waitCh(t, enteredTx)
	go func() {
		second <- e.h.stopOne(ctx, cur, stopCmd{root: cur.ID, run: stopRun(session.StopKindStop, loop.EndStop)})
	}()
	time.Sleep(200 * time.Millisecond) // 后到的一方在等
	close(release)
	if err := <-first; err == nil {
		t.Fatal("前提: 先行方的收尾应失败")
	}
	if err := <-second; err != nil {
		t.Fatalf("后到的一方接着做完: %v", err)
	}
	if got := mustSession(t, e, s.ID); got.Status != session.Stopped || got.Stopping() {
		t.Fatalf("先行方没做成, 后到的一方要接着把它停下来: %+v", got)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("Stop 事件只该有一条: %v", k)
	}
}

// 后到方等先行方, 只补做先行方没做完的部分: 先行方做成了 (不再标着停止中), 之后合法恢复使用的会话它不碰.
func TestAWaitingStopperDoesNotRestopASessionThatCameBackToUse(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, "")
	unlock, err := e.h.stopLocks.lock(ctx, s.ID) // 先行方正在停它
	if err != nil {
		t.Fatal(err)
	}
	cur := mustSession(t, e, s.ID)
	done := make(chan error, 1)
	go func() {
		done <- e.h.stopOne(ctx, cur, stopCmd{root: cur.ID, run: stopRun(session.StopKindStop, loop.EndStop)})
	}()
	time.Sleep(100 * time.Millisecond)
	unlock() // 先行方做完了; 停成之后会话又合法地恢复使用: 运行中, 不再标着停止中
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e, s.ID); got.Status != session.Running {
		t.Fatalf("后到方不该重新停一个已经恢复使用的会话: %+v", got)
	}
}

// stop 提交成功而回包丢了, 重试走"已停止"分支: 补做提交之后的叫醒 —— 父会话挂在等这个子会话的等待点上, 结果已经确定 (子会话已停止),
// 只差叫醒; 不补的话它要等下一次别的叫醒才继续.
func TestRetryOfACommittedStopStillWakesTheWaitingParent(t *testing.T) {
	defer func(old backoff.Policy) { untilDone = old }(untilDone)
	untilDone = backoff.Policy{Initial: time.Millisecond, Max: time.Millisecond}
	db, faults := openFaultDB(t)
	cStarted := make(chan struct{}, 1)
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "parent" && step == 0:
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow","run_in_background":false}`), nil
		case r == "parent":
			return text("child stopped, noted"), nil
		}
		select {
		case cStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, cStarted)
	waitFor(t, "父会话挂在等待点上", func() bool { cur, _ := e.h.Session(ctx, p.ID); return cur.Suspended() })
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
	rule := faults.loseCommitReplyWhen("SET stop_kind='' WHERE", 1)
	if err := e.h.Stop(ctx, kids[0].ID); err != nil {
		t.Fatal(err)
	}
	if faults.hits(rule) != 1 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	e.waitRoundsDone(t, p.ID, 1) // 父会话收到子会话"已停止"的结果, 继续跑完这一轮
	if h := e.historyText(t, p.ID); !strings.Contains(h, "child stopped, noted") {
		t.Fatalf("父会话应继续:\n%s", h)
	}
}

// ---- "已停止但有输入在排队" ----

// 并发名额占满时, 子会话排队等着开跑: 它没有停. 父会话第一轮的 Stop 要把它列在 background_tasks 里, 父会话是空闲而不是已停止;
// 等子会话跑完, 父会话再来一轮, 这时才是整棵树都停了.
func TestStopListsQueuedChildAsBackground(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("bg")}, Config{MaxConcurrentRounds: 1}, nil,
		mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 2)
	stops := e.stopInputs(t, s.ID)
	if len(stops) != 2 {
		t.Fatalf("父会话应恰好有两个 Stop (派生那一轮, 收到完成通知那一轮): %+v", stops)
	}
	if bg := stops[0].BackgroundTasks; len(bg) != 1 || bg[0].Type != "subagent" || bg[0].AgentType != "child" || bg[0].Status != "running" {
		t.Fatalf("第一个 Stop 时子会话还在排队, 不能报告整棵树都停了: %+v", bg)
	}
	if len(stops[1].BackgroundTasks) != 0 {
		t.Fatalf("第二个 Stop 才是整棵树都停了: %+v", stops[1].BackgroundTasks)
	}
	if got.Status != session.Stopped {
		t.Fatalf("最后应是已停止: %+v", got)
	}
}

// 排队等名额的时间不计入运行超时 (运行超时限的是执行的墙钟时长); 等名额期间 UserPromptSubmit 也不会再触发一次.
func TestQueueWaitIsNotCountedAgainstRoundTimeout(t *testing.T) {
	db := openDB(t)
	started, gate := make(chan struct{}), make(chan struct{})
	m := slotHolder(started, gate, "fine")
	quick := &role.Role{Name: "quick", Prompt: "ROLE:quick", RoundTimeout: 400 * time.Millisecond, MaxTurns: 5}
	e, _ := newEnvFull(t, db, m, Config{MaxConcurrentRounds: 1}, nil, mkRole("blocker"), quick)
	defer closeOnce(gate)
	var prompts atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "count", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		if in.AgentType == "quick" {
			prompts.Add(1)
		}
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "blocker", Input: "go"})
	waitCh(t, started)
	q, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "quick", Input: "hello"})
	time.Sleep(900 * time.Millisecond) // 比 quick 的运行超时久
	closeOnce(gate)
	got := e.waitRoundsDone(t, q.ID, 1)
	if got.EndReason != "natural" {
		t.Fatalf("等名额的时间不该算进运行超时: %+v", got)
	}
	if prompts.Load() != 1 {
		t.Fatalf("UserPromptSubmit 应只触发一次: %d", prompts.Load())
	}
}

// ---- 已收到的结果: 不重复, 不丢, 取对哪一轮 ----

// 一批里两个等待点: 一个已等齐 (结果并进了工具结果), 另一个还在等. 这一轮运行超时时, 已等齐的那份随工具结果交付,
// 不能再当作完成通知发一遍 (父会话会因此多跑一轮).
func TestAbandonedRoundDoesNotDeliverAComposedResultTwice(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "fast":
			return text("A result"), nil
		case "slow":
			<-gate
			return text("B result"), nil
		case "parent":
			if step == 0 {
				return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
					{Type: "tool_call", ToolUseID: "a1", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"a","prompt":"go","role":"fast","run_in_background":false}`)},
					{Type: "tool_call", ToolUseID: "a2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"b","prompt":"go","role":"slow","run_in_background":false}`)},
				}}, nil
			}
			return text("parent resumed"), nil
		}
		return text("?"), nil
	}}
	parent := mkRole("parent", "SessionSpawn(fast, slow)")
	parent.RoundTimeout = time.Second
	e, _ := newEnvFull(t, db, m, Config{}, nil, parent, mkRole("fast"), mkRole("slow"))
	defer closeOnce(gate)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "a1 已等齐, a2 还在等", func() bool {
		cur, _ := e.h.Session(ctx, s.ID)
		return cur.Suspended() && strings.Contains(string(cur.Batch), "A result")
	})

	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "timeout" {
		t.Fatalf("应按超时结束: %+v", got)
	}
	time.Sleep(300 * time.Millisecond)
	// 只数还没处理的完成通知 (会让父会话多跑一轮的): 子会话在父会话登记等待点之前就跑完时, 它的结果先是一条完成通知, 合成这次调用的结果时
	// 被标为已处理 (见 resolveWaits) —— 这条已处理的通知还在表里, 不是重复交付.
	if n := mustCount(t, db, `SELECT count(*) FROM agent_sessions WHERE parent_session_id=$1 AND notification IS NOT NULL`, s.ID); n != 0 {
		t.Fatalf("已等齐的结果随工具结果交付了, 不该再有没处理的完成通知: %d 条", n)
	}
	if h := e.historyText(t, s.ID); strings.Count(h, "A result") != 1 {
		t.Fatalf("A 的结果只交付一次, 在工具结果里:\n%s", h)
	}
	if cur, _ := e.h.Session(ctx, s.ID); roundsDone(cur) != 1 {
		t.Fatalf("父会话不该多跑一轮: %+v", cur)
	}

	// 还在等的那个: 结果改走完成通知, 恰好一条. 按 B 自己的 from_session_id 数: A 的子会话若在父会话登记等待点之前就跑完了, 它那条通知
	// (已处理, 被换成了唤醒) 还在表里, 数全部通知会把它也算进来 (强制子会话先跑完时必现).
	close(gate)
	e.waitRoundsDone(t, s.ID, 2)
	var bID int64
	if err := db.QueryRow(`SELECT id FROM agent_sessions WHERE parent_session_id=$1 AND role='slow'`, s.ID).Scan(&bID); err != nil {
		t.Fatal(err)
	}
	if n := childResults(t, db, s.ID, bID); n != 1 {
		t.Fatalf("B 的结果应恰好一条完成通知: %d", n)
	}
}

// 等子会话的一轮运行超时了, 子会话之后才跑完: 它的结果不能丢, 改由通知送达.
func TestAWaitedResultSurvivesAnAbandonedRound(t *testing.T) {
	_, e, s := abandonedSpawnWait(t, "A result")
	if h := e.historyText(t, s.ID); !strings.Contains(h, "A result") || !strings.Contains(h, "<task-notification>") {
		t.Fatalf("A's result arrives as a task notification:\n%s", h)
	}
}

// 改走通知的结果和别处的通知同一个上限 (MaxToolOutput): 五千字符的回复完整送达.
func TestAnAbandonedRoundsReroutedResultIsClippedAtTheToolOutputLimit(t *testing.T) {
	_, e, s := abandonedSpawnWait(t, strings.Repeat("x", 5000))
	h := e.historyText(t, s.ID)
	if n := strings.Count(h, "x"); n < 5000 || strings.Contains(h, "x…") {
		t.Fatalf("the notification carries all 5000 characters: counted %d\n%.200s", n, h)
	}
}

// abandonedSpawnWait 跑一个场景: 父会话 SessionSpawn(run_in_background=false) 一个子会话 (回复是 reply), 这一轮运行超时之后子会话才跑完;
// 返回等第二轮 (子会话的结果改走的通知) 结束之后的环境与父会话.
func abandonedSpawnWait(t *testing.T, reply string) (*sql.DB, *env, *session.Session) {
	t.Helper()
	db := openDB(t)
	gate := make(chan struct{})
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "slow":
			<-gate
			return text(reply), nil
		case "parent":
			if step == 0 {
				return call("a1", "SessionSpawn", `{"description":"a","prompt":"go","role":"slow","run_in_background":false}`), nil
			}
			return text("parent noted"), nil
		}
		return text("?"), nil
	}}
	parent := mkRole("parent", "SessionSpawn(slow)")
	parent.RoundTimeout = time.Second
	e, _ := newEnvFull(t, db, m, Config{}, nil, parent, mkRole("slow"))
	t.Cleanup(func() { closeOnce(gate) })
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "timeout" {
		t.Fatalf("the waiting round times out: %+v", got)
	}
	close(gate)
	got := e.waitRoundsDone(t, s.ID, 2) // 第二轮是子会话的结果改走的通知
	return db, e, got
}

// 空闲或已停止的子会话刚收到 SendMessage 时: background_tasks 里是运行中, 父会话是空闲;
// 父会话收件箱里排着子会话的完成通知时, 一轮结束不能判成已停止 (下一轮已经被接受).
func TestRoundEndSeesItsOwnQueueAndBackgroundStateIsRunning(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "more"}); err != nil {
		t.Fatal(err)
	}
	if cur, _ := e.h.Session(ctx, child.ID); cur.Status != session.Running {
		t.Fatalf("刚收到输入的子会话是运行中: %+v", cur)
	}
	if cur, _ := e.h.Session(ctx, p.ID); cur.Status != session.Idle {
		t.Fatalf("父会话因此是空闲: %+v", cur)
	}
	bg, _ := e.st.LiveChildren(ctx, p.ID)
	if len(bg) != 1 || bg[0].Status != session.Running {
		t.Fatalf("background_tasks 里是运行中: %+v", bg)
	}

	// 一轮结束时信箱里已经排着下一条输入: 仍是运行中 (下一轮已经被接受), 不是已停止.
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: p.ID, Kind: session.InputUser, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	putInRound(t, db, p.ID, 1, 0, session.PhaseRunning, `deadline_at = now() + interval '1 hour'`) // 假装第一条输入的这一轮在跑
	if err := e.st.InTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Session(ctx, p.ID); err != nil {
			return err
		}
		in, err := tx.PeekInput(ctx, p.ID) // 这一轮的输入被消费
		if err != nil {
			return err
		}
		if _, err := tx.MarkInputProcessed(ctx, in.ID); err != nil {
			return err
		}
		// 这一轮执行期间又有了还没送达的事 (如子会话的结果).
		seq, err := tx.RingSession(ctx, p.ID)
		if err != nil {
			return err
		}
		if err := tx.OweChildNotification(ctx, child.ID, "<n>", seq); err != nil {
			return err
		}
		ss, _, err := tx.EndRound(ctx, p.ID, store.RoundEnd{Reason: "natural"})
		if err != nil {
			return err
		}
		if ss.Status != session.Running || !ss.Queued() {
			t.Errorf("还有没送达的事, 一轮结束后仍是运行中 (排队的轮): %+v", ss)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// stop 一个挂起的轮: 这一批里已经有结果的调用 (等到的子会话回复) 写进历史, 不能因为批次被清空而丢.
func TestStopKeepsTheResultsAlreadyDeterminedInASuspendedBatch(t *testing.T) {
	db := openDB(t)
	slowStarted := make(chan struct{})
	var slowOnce sync.Once
	m := &roleBlocking{blockRole: "slow", started: slowStarted, once: &slowOnce, inner: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "fast":
			return text("C1 RESULT"), nil
		case "parent":
			if step == 0 {
				return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
					{Type: "tool_call", ToolUseID: "a1", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"c1","prompt":"go","role":"fast","run_in_background":false}`)},
					{Type: "tool_call", ToolUseID: "a2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"c2","prompt":"go","role":"slow","run_in_background":false}`)},
				}}, nil
			}
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(fast, slow)"), mkRole("fast"), mkRole("slow"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "the batch is suspended with C1's result and still waits for C2", func() bool {
		cur, _ := e.h.Session(ctx, s.ID)
		return cur.Suspended() && strings.Contains(string(cur.Batch), "C1 RESULT")
	})
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "[user] result") || !strings.Contains(h, "C1 RESULT") {
		t.Fatalf("C1's result is written as a tool result:\n%s", h)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_sessions WHERE parent_session_id=$1 AND notification IS NOT NULL`, s.ID); n != 0 {
		t.Fatalf("no notification is left after the stop: %d", n)
	}
}

// stop 打断了一轮, 这一批有 SessionSpawn(wait) 没落库: 已经跑完的结果写进历史.
func TestStopDuringABatchWithAWaitKeepsTheFinishedResults(t *testing.T) {
	db := openDB(t)
	blockStarted := make(chan struct{})
	var blockOnce sync.Once
	tools := []tool.Def{
		{Name: "Fast", Description: "fast", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("FAST-OK") }},
		{Name: "Block", Description: "block", ReadOnly: true, Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
			blockOnce.Do(func() { close(blockStarted) })
			<-ctx.Done()
			return tool.Text("never")
		}},
	}
	childStarted := make(chan struct{})
	var childOnce sync.Once
	bp := &roleBlocking{blockRole: "slow", started: childStarted, once: &childOnce, inner: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r != "parent" {
			return text("?"), nil
		}
		return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
			{Type: "tool_call", ToolUseID: "c1", Name: "Fast", Input: json.RawMessage(`{}`)},
			{Type: "tool_call", ToolUseID: "c2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"d","prompt":"p","role":"slow","run_in_background":false}`)},
			{Type: "tool_call", ToolUseID: "c3", Name: "Block", Input: json.RawMessage(`{}`)},
		}}, nil
	}}
	e, _ := newEnvFull(t, db, bp, Config{}, tools, mkRole("parent", "SessionSpawn(slow)", "Fast", "Block"), mkRole("slow"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, blockStarted)
	waitCh(t, childStarted)
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "result FAST-OK") {
		t.Fatalf("stop 打断时, 已经跑完的 Fast 的结果也要写进历史:\n%s", h)
	}
}

// 被打断的 SessionSpawn(wait): 派生已提交, 这一轮在 SubagentStart hook 执行期间运行超时, 工具结果被丢成"已中断" ——
// 子会话仍要开跑 (不能一直排着输入, 让父会话永远是空闲), 结果改由完成通知送达.
func TestInterruptedSpawnWaitDoesNotLeaveAnOrphanChild(t *testing.T) {
	db := openDB(t)
	parent := mkRole("parent", "SessionSpawn(child)")
	parent.RoundTimeout = time.Second
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{}, nil, parent, mkRole("child"))
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.RegisterHook(hook.Hook{Name: "slow-start", Event: hook.SubagentStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		once.Do(func() { close(entered) })
		<-proceed
		return hook.Output{}, nil
	}})
	defer closeOnce(proceed)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, entered)
	waitFor(t, "父会话这一轮按超时结束", func() bool { cur, _ := e.h.Session(ctx, s.ID); return roundsDone(cur) >= 1 })
	close(proceed) // hook 返回, 派生完成
	waitFor(t, "子会话照常开跑并跑完", func() bool {
		kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: s.ID})
		return len(kids) == 1 && roundsDone(kids[0]) == 1
	})
	got := e.waitRoundsDone(t, s.ID, 2) // 子会话的结果改由完成通知送达, 父会话因此多一轮
	if !strings.Contains(e.historyText(t, s.ID), "child result") {
		t.Fatalf("子会话的结果应送达父会话: %+v\n%s", got, e.historyText(t, s.ID))
	}
	if got.Status != session.Stopped {
		t.Fatalf("整棵树都停了, 父会话不该永远是空闲: %+v", got)
	}
}

// 查子会话列表失败: 一直重试到成功 (这一轮结束本身也要写库, 库不可用时本来就结束不了), 只有 Harness 关闭了才放弃.
func TestBackgroundTasksRetriesUntilTheDatabaseComesBack(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: testCatalog{}, Model: okModel("x"), Workspaces: testWorkspaces{}})
	db.Close() // 数据库不可用
	done := make(chan error, 1)
	go func() {
		_, err := h.backgroundTasks(context.Background(), &session.Session{ID: 1})
		done <- err
	}()
	select {
	case <-done:
		t.Fatalf("库不可用时应一直重试, 不该给出一个空列表")
	case <-time.After(400 * time.Millisecond):
	}
	h.Close(context.Background()) // 关闭了才放弃
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("放弃时应返回错误")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Harness 关闭后应放弃重试")
	}
}

// stop 父会话期间 (它在等子树停下), 父会话新发出的一批挂起时登记不进去 —— 这一批已经跑完的结果不能丢.
func TestBatchSuspendedWhileTheParentIsBeingStoppedKeepsItsResults(t *testing.T) {
	db := openDB(t)
	holdStarted, holdRelease := make(chan struct{}), make(chan struct{})
	var holdOnce sync.Once
	tools := []tool.Def{{Name: "Hold", Description: "hold", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		holdOnce.Do(func() { close(holdStarted) })
		<-holdRelease
		return tool.Text("HOLD-OK")
	}}}
	childStarted := make(chan struct{})
	var childOnce sync.Once
	bp := &roleBlocking{blockRole: "slow", started: childStarted, once: &childOnce, inner: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r != "parent" {
			return text("?"), nil
		}
		return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
			{Type: "tool_call", ToolUseID: "c1", Name: "Hold", Input: json.RawMessage(`{}`)},
			{Type: "tool_call", ToolUseID: "c2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"d","prompt":"p","role":"slow","run_in_background":false}`)},
		}}, nil
	}}
	e, _ := newEnvFull(t, db, bp, Config{}, tools, mkRole("parent", "SessionSpawn(slow)", "Hold"), mkRole("slow"))
	defer closeOnce(holdRelease)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, holdStarted)
	waitCh(t, childStarted)
	// stop 开始了, 正在等子树里的某个会话停下, 还没轮到父会话: 父会话在库里已是"停止中", 但它的这一轮还在执行.
	if err := e.st.MarkStopping(ctx, []int64{s.ID}, s.ID, session.StopKindStop, "stop", nil); err != nil {
		t.Fatal(err)
	}
	close(holdRelease) // Hold 跑完, 这一批带着 SessionSpawn(wait) 要挂起 —— 登记等待点因为停止中而失败
	waitFor(t, "这一批已跑完的结果写进了历史", func() bool {
		return strings.Contains(e.historyText(t, s.ID), "result HOLD-OK")
	})
	if h := e.historyText(t, s.ID); !strings.Contains(h, "(the round was stopped)") {
		t.Fatalf("没跑完的等待应写明是被 stop 打断:\n%s", h)
	}
	if err := e.h.Stop(ctx, s.ID); err != nil { // 收尾
		t.Fatal(err)
	}
}

// ---- 关闭 ----

// 调用方的期限已经用完: Harness.Close 仍给执行单元一小段不随它过期的时间把已跑完的工具结果落库 (否则调用方随后关库, 来不及落了).
func TestCloseGivesUnitsTimeToFlushFinishedResultsAfterTheDeadline(t *testing.T) {
	db := openDB(t)
	slowStarted, fastDone := make(chan struct{}), make(chan struct{})
	var slowOnce, fastOnce sync.Once
	tools := []tool.Def{
		{Name: "Fast", Description: "fast", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
			defer fastOnce.Do(func() { close(fastDone) })
			return tool.Text("FAST-OK")
		}},
		{Name: "Slow", Description: "slow", ReadOnly: true, Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
			slowOnce.Do(func() { close(slowStarted) })
			<-ctx.Done()
			time.Sleep(400 * time.Millisecond) // 被取消之后还要一会儿才退出: 已跑完的结果在这之后才落库
			return tool.Text("interrupted")
		}},
	}
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "c1", Name: "Fast", Input: json.RawMessage(`{}`)},
				{Type: "tool_call", ToolUseID: "c2", Name: "Slow", Input: json.RawMessage(`{}`)},
			}}, nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, tools, mkRole("chat", "Fast", "Slow"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, slowStarted)
	waitCh(t, fastDone)
	time.Sleep(100 * time.Millisecond) // Fast 的结果交回 loop
	expired, cancel := context.WithCancel(ctx)
	cancel() // 调用方的期限已经用完
	begin := time.Now()
	if err := e.h.Close(expired); err != nil {
		t.Fatalf("单元在宽限期内退出, Close 应成功: %v", err)
	}
	if d := time.Since(begin); d > 4*time.Second {
		t.Fatalf("Close 不该等满宽限期: %v", d)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "FAST-OK") {
		t.Fatalf("Close 返回时, 已跑完的工具结果应已落库:\n%s", h)
	}
}

// 重试响应关闭: Harness 关闭后放弃, 不一直占着执行名额.
func TestBackgroundTasksRetryStopsWhenTheContextEnds(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	faults.fail("SELECT c.id, c.role, c.title, c.status", -1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := e.h.backgroundTasks(ctx, &session.Session{ID: 1})
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("库不可用时应继续重试")
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("放弃时应返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 结束后应放弃重试")
	}
}

// ---- Close 先置关闭标记, 再等在途的开跑事务 ----

// Close 在等在途的开跑事务做完的这段时间里, 单元不能照常开新轮 (这些轮重启后只能按"重启"终止, 违背 1.4 "排队的轮照常开跑").
// 用测试自己持有的读锁模拟一个迟迟不提交的开跑事务.
func TestCloseSetsTheFlagBeforeItWaitsForInFlightBeginTransactions(t *testing.T) {
	db := openDB(t)
	var calls atomic.Int32
	e, _ := newEnvFull(t, db, countingModel(&calls, "ran"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "stay queued"}); err != nil {
		t.Fatal(err)
	}
	e.h.beginGate.RLock() // 一个在途的开跑事务, 迟迟不提交
	closed := make(chan error, 1)
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	go func() { closed <- e.h.Close(cctx) }()
	time.Sleep(150 * time.Millisecond) // Close 正在等它
	e.h.wake(s.ID)                     // 关闭期间到达的叫醒
	time.Sleep(300 * time.Millisecond)
	e.h.beginGate.RUnlock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	cur := mustSession(t, e, s.ID)
	if cur.Round != 0 || !cur.Queued() || calls.Load() != 0 {
		t.Fatalf("Close 等开跑事务的时候不能开新轮: %+v (模型 %d 次)", cur, calls.Load())
	}
}

// 幂等判断只看本轮 (从这一轮的第一条消息起查): 早先某一轮已经有同一 id 的结果 (这里直接写库造出来), 这一轮的结果照样要写 ——
// 查整个历史会把它们当成"已经写过"而丢掉这一批.
func TestSettleForStopOnlyLooksAtTheCurrentRoundForAnExistingResult(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	add := func(seq int, role, parts string) {
		if err := e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: seq, Role: role, Parts: json.RawMessage(parts)}); err != nil {
			t.Fatal(err)
		}
	}
	// t1 有结果.
	add(0, "user", `[{"type":"text","text":"one"}]`)
	add(1, "assistant", `[{"type":"tool_call","tool_use_id":"t1","name":"Read","input":{}}]`)
	add(2, "user", `[{"type":"tool_result","tool_use_id":"t1","output":"READ-OLD"}]`)
	add(3, "assistant", `[{"type":"text","text":"done one"}]`)
	// 这一轮又出现 t1 这个 id.
	add(4, "user", `[{"type":"text","text":"two"}]`)
	add(5, "assistant", `[{"type":"tool_call","tool_use_id":"t1","name":"Read","input":{}},{"type":"tool_call","tool_use_id":"t2","name":"SessionSpawn","input":{}}]`)
	pastRound(t, db, s.ID, 1, 0, 3, "natural")
	putInRound(t, db, s.ID, 2, 4, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
	cur := mustSession(t, e, s.ID)
	done := loop.ToolResult{Output: "READ-NEW"}
	batch := []loop.BatchCall{
		{Call: loop.ToolCall{ID: "t1", Name: "Read"}, Decision: loop.DecisionAllow, Result: &done},
		{Call: loop.ToolCall{ID: "t2", Name: "SessionSpawn"}, Decision: loop.DecisionAllow, Waiting: &loop.Wait{Kind: waitSessions, IDs: []int64{999}}},
	}
	u := &unit{h: e.h, id: s.ID}
	u.closeBatchForStop(cur, batch)
	if h := e.historyText(t, s.ID); !strings.Contains(h, "result READ-NEW") {
		t.Fatalf("这一轮的结果不能因为早先某一轮有同名 id 的结果就被丢掉:\n%s", h)
	}
}

// ---- 后台 stop 重试到成功, Stop 在 ctx 内等它做完 ----

// 后半段临时出错不设重试次数上限: 退避重试到成功 (放弃的话子树停在停止中, 直到重启或再 stop 一次).
func TestBackgroundStopKeepsRetryingUntilItSucceeds(t *testing.T) {
	defer func(old backoff.Policy) { untilDone = old }(untilDone)
	untilDone = backoff.Policy{Initial: time.Millisecond, Max: time.Millisecond}
	db, faults := openFaultDB(t)
	started := make(chan struct{}, 1)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		started <- struct{}{}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	rule := faults.fail("SET stop_kind='' WHERE", 25) // 失败次数多于几次重试: 后台重试不设次数上限
	sctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	_ = e.h.Stop(sctx, s.ID) // 调用方的期限先到: 不等了, stop 照常在后台做完
	waitFor(t, "后台一直重试, 最终把 stop 做完", func() bool {
		cur, _ := e.h.Session(ctx, s.ID)
		return cur.Status == session.Stopped && !cur.Stopping()
	})
	if faults.hits(rule) != 25 {
		t.Fatalf("故障没注入满: %d", faults.hits(rule))
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("Stop 事件只该有一条: %v", k)
	}
}

// Stop 在调用方的 ctx 内等这次 stop 做完: 同一个动作里 Stop 之后紧接着 Send 的常见写法能成 (不会撞上"正在停止").
func TestStopWaitsForTheStopWithinTheContextSoASendRightAfterWorks(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{}, 2)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		started <- struct{}{}
		<-ctx.Done()
		time.Sleep(300 * time.Millisecond) // 被取消之后还要一会儿才退出: stop 要等这么久
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := e.h.Stop(sctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "next"}); err != nil {
		t.Fatalf("Stop 返回时 stop 已经做完, Send 不该被拒: %v", err)
	}
	<-started // 新的一轮开跑了
}

// 完成通知交给模型的文本和工具结果同一个上限 (MaxToolOutput): 不到上限的回复完整进模型, 超过的同样截断并标注.
func TestACompletionNotificationIsClippedAtTheToolOutputLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   int
		reply   int
		wantAll bool
	}{
		{"默认上限, 五千字符的回复完整进模型", 0, 5000, true},
		{"超过上限的截断并标注", 1000, 5000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			var seen atomic.Value
			m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
				switch r {
				case "child":
					return text(strings.Repeat("x", tc.reply)), nil
				case "parent":
					if step == 0 {
						return call("a", "SessionSpawn", `{"description":"d","prompt":"go","role":"child"}`), nil
					}
					for _, p := range req.Messages[len(req.Messages)-1].Parts {
						if p.Type == "text" && strings.Contains(p.Text, "<task-notification>") {
							seen.Store(p.Text)
						}
					}
				}
				return text("ok"), nil
			}}
			e, _ := newEnvFull(t, db, m, Config{MaxToolOutput: tc.limit}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
			e.waitRoundsDone(t, s.ID, 2) // 第一轮派生后台子会话, 第二轮由完成通知开启

			got, _ := seen.Load().(string)
			n := strings.Count(got, "x")
			if tc.wantAll && (n != tc.reply || strings.Contains(got, "x…")) {
				t.Fatalf("回复应完整进模型: 收到 %d 个字符, 想要 %d", n, tc.reply)
			}
			// 上限数的是 <result> 里的回复正文 (状态与说明在 summary 里).
			if !tc.wantAll && (n > tc.limit || n < tc.limit-50 || !strings.Contains(got, "x…")) {
				t.Fatalf("超过上限应截断到 %d 个字符左右并标注: 收到 %d 个 x", tc.limit, n)
			}
		})
	}
}

// 空闲的子会话 (这一轮结束了, 自己派生的子会话还没停) 不算停下: 父会话继续等. 孙会话结束, 子会话再跑一轮停下之后, 父会话才收到结果,
// 结果是子会话最后一轮的回复.
func TestAParentKeepsWaitingForAnIdleChildUntilItStops(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	defer closeOnce(gate)
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "parent":
			if step == 0 {
				return call("a1", "SessionSpawn", `{"description":"sub","prompt":"go","role":"child","run_in_background":false}`), nil
			}
			return text("parent saw: " + req.Messages[len(req.Messages)-1].Parts[0].Output), nil
		case "child":
			switch step {
			case 0:
				return call("c1", "SessionSpawn", `{"description":"bg","prompt":"go","role":"grand"}`), nil // 后台孙会话
			case 1:
				return text("first round done"), nil
			}
			return text("child final"), nil // 孙会话的完成通知开的这一轮
		case "grand":
			<-gate
			return text("grand done"), nil
		}
		return text("?"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child", "SessionSpawn(grand)"), mkRole("grand"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	var child int64
	waitFor(t, "子会话跑完第一轮, 因为孙会话还在跑而空闲", func() bool {
		kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
		if len(kids) != 1 || kids[0].Status != session.Idle || roundsDone(kids[0]) != 1 {
			return false
		}
		child = kids[0].ID
		return true
	})
	time.Sleep(400 * time.Millisecond)
	cur, _ := e.h.Session(ctx, p.ID)
	if cur.Status != session.Running || len(cur.Batch) == 0 || strings.Contains(e.historyText(t, p.ID), "parent saw") {
		t.Fatalf("子会话空闲, 父会话继续等: %+v\n%s", cur, e.historyText(t, p.ID))
	}

	close(gate)
	got := e.waitRoundsDone(t, p.ID, 1)
	if reply := e.reply(got); !strings.Contains(reply, "child final") || strings.Contains(reply, "first round done") {
		t.Fatalf("父会话收到的是子会话最后一轮的回复: %q", reply)
	}
	if k, _ := e.h.Session(ctx, child); k.Status != session.Stopped || roundsDone(k) != 2 {
		t.Fatalf("子会话跑了两轮, 已停止: %+v", k)
	}
}

// 挂起批次写不进库 (重试用尽): 这一轮不能停在运行中, 按 API 错误结束, 这一批已经跑完的工具结果随结束的事务写进历史.
func TestABatchThatCannotBeSuspendedEndsTheRoundAndKeepsTheFinishedResults(t *testing.T) {
	db, faults := openFaultDB(t)
	gate := make(chan struct{})
	defer closeOnce(gate)
	tools := []tool.Def{{Name: "Probe", Description: "probe", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		return tool.Text("PROBE-OK")
	}}}
	m := &scriptModel{handler: func(r string, _ loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "child":
			<-gate // 子会话一直在跑, 不来干扰
			return text("child result"), nil
		case r == "parent" && step == 0:
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "c1", Name: "Probe", Input: json.RawMessage(`{}`)},
				{Type: "tool_call", ToolUseID: "c2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"d","prompt":"go","role":"child","run_in_background":false}`)},
			}}, nil
		}
		return text("?"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, tools, mkRole("parent", "SessionSpawn(child)", "Probe"), mkRole("child"))
	ctx := context.Background()
	rule := faults.fail("SET phase='suspended', batch=$2", -1) // 等待点一直写不进去
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "api_error" || len(got.Batch) != 0 || faults.hits(rule) < 5 {
		t.Fatalf("等待点写不进去, 这一轮按 api_error 结束 (写库试了 %d 次): %+v", faults.hits(rule), got)
	}
	h := e.historyText(t, s.ID)
	if !strings.Contains(h, "result PROBE-OK") {
		t.Fatalf("已跑完的工具结果在历史里:\n%s", h)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	if last := msgs[len(msgs)-1]; last.Kind != kindError {
		t.Fatalf("历史末尾是错误信息: %+v", last)
	}
}
