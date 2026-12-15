package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

func TestRecoverStopsSessionsWhoseRoleIsGone(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cat1 := testCatalog{"parent": mkRole("parent", "SessionSpawn(child)"), "child": mkRole("child")}
	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("bg")}
	h1, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat1, Model: bp, Workspaces: testWorkspaces{}})
	p, _ := h1.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e1 := &env{h: h1, st: st}
	e1.waitRoundsDone(t, p.ID, 1)
	waitCh(t, started)
	h1.Close(context.Background())

	// 升级后 parent 这个 Role 没了; 它的子会话还在 (被重启中断的叶子).
	cat2 := testCatalog{"child": mkRole("child")}
	h2, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat2, Model: okModel("x"), Workspaces: testWorkspaces{}})
	if err := h2.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e2 := &env{h: h2, st: st}
	time.Sleep(300 * time.Millisecond)
	cur, _ := h2.Session(context.Background(), p.ID)
	// 它这一轮早已自然结束 (空闲, 子会话还在跑): stop 没有轮可结束, 结束原因仍是这一轮的; 为什么停写在 Stop 事件与只读原因上.
	if cur.Status != session.Stopped || cur.EndReason != "natural" || cur.ReadOnlyReason != "role_gone" {
		t.Fatalf("Role 已不存在的会话应被停下: %+v", cur)
	}
	kids, _ := h2.Sessions(context.Background(), store.ListFilter{ParentSessionID: p.ID})
	if len(kids) != 1 || kids[0].Status != session.Stopped {
		t.Fatalf("它的子树一起停下, 不留悬空的子会话: %+v", derefAll(kids))
	}
	k := e2.eventKinds(t, 0)
	if count(k, "Stop:retired") != 1 || count(k, "SubagentStop:stop") != 1 {
		t.Fatalf("每个会话恰好一个 Stop 报告: %v", k)
	}
	if err := h2.Send(context.Background(), p.ID, SendParams{Text: "x"}); !errors.Is(err, ErrRoleGone) {
		t.Fatalf("只读: 新输入被拒绝, err = %v", err)
	}
}

// ---- 关闭与重启 ----

// 写事务开着时, 另开的连接写库要等它提交. 重启矫正在事务里给悬空的调用补结果, 补上的调用在事务提交之后才记进
// 调用记录 —— 在事务里另开连接去记就卡死了. 这里把连接池限成一个连接, 这种写法一定卡住.
func TestRecoverRecordsInterruptedCallsAfterItsTransactionOnOneConnection(t *testing.T) {
	db := openDB(t)
	blockStarted := make(chan struct{})
	var once sync.Once
	tools := []tool.Def{{Name: "Block", Description: "block", Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
		once.Do(func() { close(blockStarted) })
		<-ctx.Done()
		return tool.Text("never seen")
	}}}
	m := &scriptModel{handler: func(_ string, _ loop.Request, _ int) (loop.Reply, error) {
		return loop.Reply{Stop: "tool_use", Parts: []loop.Part{{Type: "tool_call", ToolUseID: "c1", Name: "Block", Input: json.RawMessage(`{}`)}}}, nil
	}}
	e, cat := newEnvFull(t, db, m, Config{}, tools, mkRole("one", "Block"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "one", Input: "go"})
	waitCh(t, blockStarted)
	e.h.Close(context.Background())

	db.SetMaxOpenConns(1)
	h2, err := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("ok"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close(context.Background())
	// 叶子轮的收尾在 Recover 起的协程里做: 等这一轮结束 (卡死时等不到, 按期限判失败)
	done := make(chan error, 1)
	go func() {
		if err := h2.Recover(context.Background(), nil); err != nil {
			done <- err
			return
		}
		got := (&env{h: h2, st: e.st}).waitRoundsDone(t, s.ID, 1)
		if got.EndReason != "restart" {
			done <- fmt.Errorf("重启后 = %+v", got)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("重启矫正卡住了: 在事务里另开连接写调用记录")
	}
	var outcome string
	err = db.QueryRow(`SELECT outcome FROM agent_tool_calls WHERE session_id=$1 AND tool='Block'`, s.ID).Scan(&outcome)
	if err != nil || outcome != string(loop.CallInterrupted) {
		t.Fatalf("补上结果的调用写进调用记录, 记为被中断: %q %v", outcome, err)
	}
}

// 关闭时已经跑完的工具结果照常落库 (否则有副作用的工具重启后可能被再执行一次); 关闭不写任何与中断有关的记录.
// 两个工具不是只读的, 一个接一个跑: Block 开始时 Fast 的结果已经交给了 loop. 并发跑的话, Fast 返回之后, 结果交出之前的那一小段里
// 关闭就会把它算成被打断的 (一次 GC 停顿就能撞上), 测的就不是这件事了.
func TestShutdownPersistsFinishedToolResults(t *testing.T) {
	db := openDB(t)
	fastDone, blockStarted := make(chan struct{}), make(chan struct{})
	var fastOnce, blockOnce sync.Once
	tools := []tool.Def{
		{Name: "Fast", Description: "fast", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
			defer fastOnce.Do(func() { close(fastDone) })
			return tool.Text("FAST-OK")
		}},
		{Name: "Block", Description: "block", Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
			blockOnce.Do(func() { close(blockStarted) })
			<-ctx.Done()
			return tool.Text("never seen")
		}},
	}
	m := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
			{Type: "tool_call", ToolUseID: "c1", Name: "Fast", Input: json.RawMessage(`{}`)},
			{Type: "tool_call", ToolUseID: "c2", Name: "Block", Input: json.RawMessage(`{}`)},
		}}, nil
	}}
	e, cat := newEnvFull(t, db, m, Config{}, tools, mkRole("multi", "Fast", "Block"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "multi", Input: "go"})
	waitCh(t, fastDone)
	waitCh(t, blockStarted)
	e.h.Close(context.Background())

	if h := e.historyText(t, s.ID); !strings.Contains(h, "result FAST-OK") {
		t.Fatalf("已跑完的工具结果应落库:\n%s", h)
	} else if strings.Contains(h, "Interrupted") {
		t.Fatalf("关闭不写任何与中断有关的记录 (被打断的调用留着悬空, 等重启矫正):\n%s", h)
	}
	cur, _ := e.h.Session(context.Background(), s.ID)
	if cur.Status != session.Running || roundsDone(cur) != 0 {
		t.Fatalf("关闭不改状态, 不记结束: %+v", cur)
	}
	if k := e.eventKinds(t, 0); count(k, "Stop:cancel") != 0 || count(k, "Stop:restart") != 0 {
		t.Fatalf("关闭不写 Stop 事件: %v", k)
	}

	// 重启: 同一次中断只记一遍.
	st := e.st
	h2, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("ok"), Workspaces: testWorkspaces{}})
	if err := h2.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e2 := &env{h: h2, st: st}
	got := e2.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "restart" {
		t.Fatalf("重启后 = %+v", got)
	}
	if k := e2.eventKinds(t, s.ID); countPrefix(k, "Stop") != 0 {
		t.Fatalf("a restart writes no Stop event (as in Claude Code): %v", k)
	}
	// 重启矫正把没跑完的那个调用的"因重启中断"并进同一条工具结果消息 (一批工具结果在同一条消息里), 跑完的结果保留.
	msgs, _ := h2.History(context.Background(), s.ID, -1, 100)
	results := 0
	for _, m := range msgs {
		var parts []loop.Part
		_ = json.Unmarshal(m.Parts, &parts)
		n := 0
		for _, p := range parts {
			if p.Type == "tool_result" {
				n++
			}
		}
		if n > 0 {
			results++
			if n != 2 {
				t.Fatalf("同一批的两个调用的结果应在同一条消息里: %s", m.Parts)
			}
		}
	}
	if results != 1 {
		t.Fatalf("应恰好一条工具结果消息, 实际 %d:\n%s", results, e2.historyText(t, s.ID))
	}
	if h := e2.historyText(t, s.ID); !strings.Contains(h, "result FAST-OK") || strings.Count(h, "(a restart interrupted it)") != 1 {
		t.Fatalf("跑完的结果保留, 没跑完的补\"因重启中断\":\n%s", h)
	}
}

// 重启矫正时已过截止时间的存活轮按超时结束 (超时优先于"重启").
func TestRecoverPrefersTimeoutOverRestart(t *testing.T) {
	db := openDB(t)
	st, _ := store.Open(context.Background(), db)
	bp := &blockingProvider{started: make(chan struct{})}
	cat := testCatalog{"chat": mkRole("chat")}
	h, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: bp, Workspaces: testWorkspaces{}})
	s, _ := h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, bp.started)
	h.Close(context.Background())
	if _, err := db.Exec(`UPDATE agent_sessions SET deadline_at = now() - interval '1 minute' WHERE id=$1`, s.ID); err != nil {
		t.Fatal(err)
	}
	h2, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("x"), Workspaces: testWorkspaces{}})
	if err := h2.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: h2, st: st}
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "timeout" {
		t.Fatalf("已过截止时间的轮应按超时结束: %+v", got)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:timeout") != 1 || count(k, "Stop:restart") != 0 {
		t.Fatalf("事件 = %v", k)
	}
}

// 续跑的第一条消息落库时, 同一个事务里清掉挂起批次: 之后崩溃不会再从这个旧批次重放.
func TestResumeConsumesPendingAtomically(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat"})
	putInRound(t, db, s.ID, 1, 0, session.PhaseSuspended, `batch='[]'`)
	err := (&unit{h: e.h, id: s.ID}).persistMessageClearBatch(0, loop.Message{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "x", Output: "r"}}})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := e.h.Session(context.Background(), s.ID)
	if len(cur.Batch) != 0 {
		t.Fatalf("批次应已被消费: %s", cur.Batch)
	}
	if n, _ := e.st.NextSeq(context.Background(), s.ID); n != 1 {
		t.Fatalf("消息应已落库: next seq = %d", n)
	}
}

// 挂起批次损坏时这一轮不能一直卡着: 叫醒单元就按超时结束.
func TestACorruptSuspendedBatchEndsTheRoundAsTimedOut(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	putInRound(t, db, s.ID, 1, 0, session.PhaseSuspended, `deadline_at=now() + interval '1 hour', batch='"corrupt"'`)
	e.h.wake(s.ID)
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "timeout" {
		t.Fatalf("损坏的批次按超时结束: %+v", got)
	}
}

// Recover 续做 stop 时同步执行, 重试受 ctx 约束, 持续失败则 Recover 返回错误 (启动明确失败), 不留后台协程.
func TestRecoverFailsInsteadOfRetryingStopForeverInTheBackground(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `stop_kind='stop', stop_reason='stop'`)
	faults.fail("SET stop_kind='' WHERE", -1)
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	begin := time.Now()
	err := e.h.Recover(rctx, nil)
	if err == nil || !strings.Contains(err.Error(), "resume the stop") {
		t.Fatalf("持续失败应让矫正失败: %v", err)
	}
	if time.Since(begin) > 15*time.Second {
		t.Fatalf("重试有限: %v", time.Since(begin))
	}
	e.h.mu.Lock()
	n := len(e.h.commands)
	e.h.mu.Unlock()
	if n != 0 {
		t.Fatalf("矫正里不留后台重试协程: %d", n)
	}
	// ctx 先结束: 退避期间就放弃.
	cctx, cancel2 := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel2()
	begin = time.Now()
	if err := e.h.Recover(cctx, nil); err == nil || time.Since(begin) > 5*time.Second {
		t.Fatalf("ctx 结束就放弃: %v (%v)", err, time.Since(begin))
	}
}

// 后台重试任务 (stopTree / deleteTree) panic 了: panic 变成 rc.err, 在关 done 之前设好, 等结果的调用方 (含并发加入同一个重试的) 都拿到这个错误;
// 否则 Stop / Delete 报成功, 树可能只停了一半.
func TestAPanickingStopOrDeleteIsReportedAsAFailureNotASuccess(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{}, 1)
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done() // 一直在跑: Stop 有事可做
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	e.h.seams.afterStopSnapshot = func(int64) { panic("stop exploded") }
	// 确定性地核对顺序: 关 done 的那一刻 rc.err 必须已经是 panic 的报错 (等结果的调用方一醒来读到的就是它). 靠调用方真的读到, 在不开 -race 时
	// 十次里一次也抓不到顺序反了 (done 一关调用方立刻读, 而写 err 紧随其后, 窗口只有几十纳秒).
	var atClose []error
	var closeMu sync.Mutex
	e.h.seams.beforeOnceDone = func(err error) { closeMu.Lock(); atClose = append(atClose, err); closeMu.Unlock() }

	if err := e.h.Stop(ctx, s.ID); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("Stop 的重试任务 panic 了: 报错, 不是成功: %v", err)
	}
	if err := e.h.Delete(ctx, s.ID); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("Delete 的重试任务 panic 了: 报错, 不是成功: %v", err)
	}
	closeMu.Lock()
	if len(atClose) != 2 || atClose[0] == nil || atClose[1] == nil || !strings.Contains(atClose[0].Error(), "panic") || !strings.Contains(atClose[1].Error(), "panic") {
		closeMu.Unlock()
		t.Fatalf("关 done 之前 rc.err 要已经设好 (panic 也是): %v", atClose)
	}
	closeMu.Unlock()
	// 登记的重试任务清掉了: panic 没有留下一个永远不会完成的占位, 之后的调用照常 (这里 panic 撤掉就成功).
	e.h.seams.beforeOnceDone = nil
	e.h.seams.afterStopSnapshot = nil
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatalf("panic 之后重新 Stop: %v", err)
	}
	// 后台的 stopAsync 也一样: panic 记日志, 不让进程退出, 登记清掉.
	e.h.seams.afterStopSnapshot = func(int64) { panic("again") }
	e.h.stopAsync(s.ID, loop.EndStop)
	e.h.mu.Lock()
	left := len(e.h.commands)
	e.h.mu.Unlock()
	if left > 1 {
		t.Fatalf("登记不该一直留着: %d", left)
	}
}

// 续跑时建不起 loop (如模型被删): 这一轮按 API 错误结束, 但已经收齐的结果要写进历史, 不能丢.
func TestResumeBuildFailureKeepsTheCollectedResults(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	slowStarted := make(chan struct{})
	var startOnce sync.Once
	m := &flakyResolve{scriptModel: scriptModel{handler: func(r string, _ loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "slow":
			startOnce.Do(func() { close(slowStarted) })
			<-gate
			return text("slow child result"), nil
		case "parent":
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow","run_in_background":false}`), nil
		}
		return text("?"), nil
	}}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	defer closeOnce(gate)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "父会话挂起", func() bool { cur, _ := e.h.Session(ctx, s.ID); return cur.Suspended() })
	waitCh(t, slowStarted)
	m.fail.Store(true) // 子会话已经在跑, 之后任何新建 loop 都失败
	close(gate)
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "api_error" {
		t.Fatalf("续跑失败应按 API 错误结束: %+v", got)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "slow child result") {
		t.Fatalf("已收齐的结果应写进历史:\n%s", h)
	}
}

// 重启不终止排队的轮: 它还没执行, 重启后照常开跑 (不被当成叶子按"重启"终止).
func TestRecoverDoesNotTerminateAQueuedRound(t *testing.T) {
	db := openDB(t)
	e, cat := newEnvFull(t, db, okModel("queued ran"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "queued"}); err != nil { // 不叫醒
		t.Fatal(err)
	}
	h2, _ := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("queued ran"), Workspaces: testWorkspaces{}})
	defer h2.Close(ctx)
	if err := h2.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	got := (&env{h: h2, st: e.st}).waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || e.reply(got) != "queued ran" {
		t.Fatalf("排队的轮重启后应照常开跑: %+v", got)
	}
	if k := (&env{h: h2, st: e.st}).eventKinds(t, s.ID); count(k, "Stop:restart") != 0 {
		t.Fatalf("不该被当作叶子终止: %v", k)
	}
}

// 关闭时批次里有 SessionSpawn(wait) (挂起) 与被打断的调用: 已经跑完的工具结果照常落库, 重启后只给没跑完的补"因重启中断".
func TestShutdownKeepsFinishedResultsEvenWhenTheBatchHasAWait(t *testing.T) {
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
	e, cat := newEnvFull(t, db, bp, Config{}, tools, mkRole("parent", "SessionSpawn(slow)", "Fast", "Block"), mkRole("slow"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, blockStarted)
	waitCh(t, childStarted)
	e.h.Close(ctx)
	h := e.historyText(t, s.ID)
	if !strings.Contains(h, "result FAST-OK") || strings.Contains(h, "Interrupted") {
		t.Fatalf("已跑完的 Fast 的结果应落库, 被打断的不写任何记录:\n%s", h)
	}
	h2, _ := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("ok"), Workspaces: testWorkspaces{}})
	defer h2.Close(ctx)
	if err := h2.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e2 := &env{h: h2, st: e.st}
	waitFor(t, "重启矫正完成", func() bool { cur, _ := h2.Session(ctx, s.ID); return roundsDone(cur) >= 1 })
	final := e2.historyText(t, s.ID)
	if strings.Count(final, "result FAST-OK") != 1 || strings.Count(final, "(a restart interrupted it)") < 2 {
		t.Fatalf("Fast 的结果保留一份, 没跑完的两个补\"因重启中断\":\n%s", final)
	}
}

// ---- 重启矫正自下而上一遍 ----

// 已过截止时间的挂起轮也在自下而上的那一遍里按超时结束 (不留给定时器): 父子都超时时, 子会话的事件先于父会话的.
// 关闭标记已置, 没有任何单元 / 定时器会被叫醒 —— 能结束它们的只有矫正本身.
func TestRecoverEndsAnExpiredSuspendedRoundInTheBottomUpPass(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	inner := func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "parent" && step == 0 {
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow","run_in_background":false}`), nil
		}
		return text("done"), nil
	}
	e1, _ := newEnvFull(t, db, &roleBlocking{blockRole: "slow", started: started, once: &once, inner: inner}, Config{}, nil,
		mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	ctx := context.Background()
	p, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	waitFor(t, "父会话挂在等待点上", func() bool { cur, _ := e1.h.Session(ctx, p.ID); return cur.Suspended() })
	kids, _ := e1.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
	if _, err := db.Exec(`UPDATE agent_sessions SET deadline_at = now() - interval '1 minute' WHERE id IN ($1, $2)`, p.ID, kids[0].ID); err != nil {
		t.Fatal(err)
	}
	e1.h.Close(ctx)

	var once2 sync.Once
	e2, _ := newEnvFull(t, db, &roleBlocking{blockRole: "slow", started: make(chan struct{}), once: &once2, inner: inner}, Config{}, nil,
		mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	e2.h.mu.Lock()
	e2.h.closed = true
	e2.h.mu.Unlock()
	if err := e2.h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var childID, parentID int64
	if err := db.QueryRow(`SELECT id FROM agent_events WHERE kind='SubagentStop' AND payload->>'agent_id'=$1::bigint::text`, kids[0].ID).Scan(&childID); err != nil {
		t.Fatalf("子会话的事件: %v", err)
	}
	if err := db.QueryRow(`SELECT id FROM agent_events WHERE kind='Stop' AND session_id=$1`, p.ID).Scan(&parentID); err != nil {
		t.Fatalf("父会话应在矫正这一遍里按超时结束: %v", err)
	}
	if childID >= parentID {
		t.Fatalf("子会话的事件应先于父会话的: %d, %d", childID, parentID)
	}
	if k := e2.eventKinds(t, p.ID); count(k, "Stop:timeout") != 1 {
		t.Fatalf("父会话按超时结束: %v", k)
	}
}

// ---- "定义没了"的会话由装配方算好交给 Recover, 只读标记记在会话行上 ----

// 装配方 (这里是测试) 在 Recover 之前算好一批"定义没了"的顶层会话 (会话 id → 原因) 交给 Harness: 还没停的 stop 一次 (结束原因用装配方给的),
// 所有的会话行上记下只读标记 (含已停止的); 之后的拒绝只看会话行 —— Send, 开跑 (排着的输入), 唤醒都不会回头问装配方.
func TestRecoverRetiresTheSessionsTheAssemblerHandsOver(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{}, 1)
	blocking := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		started <- struct{}{}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e1, _ := newEnvFull(t, db, blocking, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	live, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	idle, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"}) // 已停止
	other, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	e1.h.Close(ctx)

	var calls atomic.Int32
	e2, _ := newEnvFull(t, db, countingModel(&calls, "should not run"), Config{}, nil, mkRole("chat"))
	note := ReadOnlyOrchestratorGone
	retired := Retired{
		live.ID: ReadOnlyOrchestratorGone,
		idle.ID: ReadOnlyOrchestratorGone,
	}
	if err := e2.h.Recover(ctx, retired); err != nil {
		t.Fatal(err)
	}
	got := mustSession(t, e2, live.ID)
	if got.Status != session.Stopped || got.EndReason != "retired" || got.ReadOnlyReason != note {
		t.Fatalf("还没停的应被 stop (结束原因 retired), 并记下只读标记: %+v", got)
	}
	if k := e2.eventKinds(t, live.ID); count(k, "Stop:retired") != 1 {
		t.Fatalf("事件 = %v", k)
	}
	if got := mustSession(t, e2, idle.ID); got.ReadOnlyReason != note || roundsDone(got) != 0 || got.EndReason != "" {
		t.Fatalf("已停止的只记只读标记, 不触发 Stop: %+v", got)
	}
	if got := mustSession(t, e2, other.ID); got.ReadOnlyReason != "" {
		t.Fatalf("没交来的会话不受影响: %+v", got)
	}
	// 之后的拒绝只看会话行.
	err := e2.h.Send(ctx, live.ID, SendParams{Text: "anyone?"})
	if !errors.Is(err, ErrReadOnly) || !strings.Contains(err.Error(), note) {
		t.Fatalf("新输入被拒绝并说明原因: %v", err)
	}
	if res, err := e2.st.EnqueueInputActiveWith(ctx, &session.Input{SessionID: idle.ID, Kind: session.InputUser, Text: "x"}, nil); err != nil || res != store.RefusedReadOnly {
		t.Fatalf("入队本身也拦 (与停止中的检查在同一个锁里): %v, %v", res, err)
	}
	if err := e2.h.Send(ctx, other.ID, SendParams{Text: "hello"}); err != nil {
		t.Fatalf("别的会话照常接收输入: %v", err)
	}
	// 漏进来的输入 (绕开 Send 直接入队) 也不会开跑: 执行单元见到只读标记就把它作废.
	if err := e2.st.EnqueueInput(ctx, &session.Input{SessionID: idle.ID, Kind: session.InputUser, Text: "sneaked in"}); err != nil {
		t.Fatal(err)
	}
	e2.h.wake(idle.ID)
	waitFor(t, "排着的输入被作废, 没有开跑", func() bool {
		return mustCount(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND processed_at IS NULL`, idle.ID) == 0
	})
	e2.waitState(t, idle.ID, session.Stopped)
	if cur := mustSession(t, e2, idle.ID); cur.Round != 0 || strings.Contains(e2.historyText(t, idle.ID), "sneaked in") {
		t.Fatalf("只读会话不能开跑: %+v", cur)
	}
	e2.waitRoundsDone(t, other.ID, 1)
	if _, err := e2.h.History(ctx, live.ID, -1, 10); err != nil {
		t.Fatalf("历史可查: %v", err)
	}
	if calls.Load() != 1 { // 只有 other 调过模型
		t.Fatalf("模型调用 %d 次", calls.Load())
	}

	// 再矫正一次, 不给退役的全貌: 只读标记原样保留; 给了空的全貌 (定义又回来了): 标记清掉, 会话恢复可用.
	e3, _ := newEnvFull(t, db, okModel("back"), Config{}, nil, mkRole("chat"))
	if err := e3.h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if mustSession(t, e3, live.ID).ReadOnlyReason != note {
		t.Fatal("没给全貌时不动别的标记")
	}
	if err := e3.h.Recover(ctx, Retired{}); err != nil {
		t.Fatal(err)
	}
	if mustSession(t, e3, live.ID).ReadOnlyReason != "" {
		t.Fatal("定义又回来了, 标记应清掉")
	}
	if err := e3.h.Send(ctx, live.ID, SendParams{Text: "welcome back"}); err != nil {
		t.Fatalf("恢复之后可以接收输入: %v", err)
	}
}

// 写只读标记 / 停会话失败要重试, 重试用尽则矫正失败 (不能静默留下一批本该只读的会话).
func TestRecoverRetriesTheRetirementWritesAndFailsIfTheyKeepFailing(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	rule := faults.fail("SET read_only_reason=$2", 2)
	if err := e.h.Recover(ctx, Retired{s.ID: ReadOnlyOrchestratorGone}); err != nil {
		t.Fatalf("临时失败应重试: %v", err)
	}
	if faults.hits(rule) != 2 || mustSession(t, e, s.ID).ReadOnlyReason != ReadOnlyOrchestratorGone {
		t.Fatalf("重试之后应写成: hits=%d %+v", faults.hits(rule), mustSession(t, e, s.ID))
	}
	faults.clear()
	faults.fail("SET read_only_reason=$2", -1)
	if err := e.h.Recover(ctx, Retired{s.ID: ReadOnlyOrchestratorGone}); err == nil {
		t.Fatal("重试用尽应让矫正失败")
	}
}

// pairedHistory 检查历史自洽: 每个工具调用都有对应的结果 (没有悬空的调用, 也没有找不到调用的结果).
func pairedHistory(t *testing.T, e *env, id int64) (calls, results int) {
	t.Helper()
	msgs, err := e.h.History(context.Background(), id, -1, 200)
	if err != nil {
		t.Fatal(err)
	}
	called, answered := map[string]bool{}, map[string]bool{}
	for _, m := range msgs {
		var parts []loop.Part
		_ = json.Unmarshal(m.Parts, &parts)
		for _, p := range parts {
			switch p.Type {
			case "tool_call":
				called[p.ToolUseID] = true
			case "tool_result":
				answered[p.ToolUseID] = true
			}
		}
	}
	for id := range called {
		if !answered[id] {
			t.Errorf("工具调用 %s 没有结果", id)
		}
	}
	for id := range answered {
		if !called[id] {
			t.Errorf("工具结果 %s 找不到调用", id)
		}
	}
	return len(called), len(answered)
}

// 重启后续做的 stop (停止中的会话, Automator 已不存在, Role 已不存在的叶子): 关闭时被打断的在途工具调用还悬着, 要补上"已中断"的结果,
// 矫正之后历史自洽 (能接着发输入); 正常 stop 的路径不重复写.
func TestAStopFinishedAfterARestartAnswersTheInFlightToolCalls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, st *store.Store, id int64) Retired
		role   bool // 矫正之后的目录里还有这个 Role
		accept bool // 矫正之后会话还能接收输入
	}{
		{"停止中的会话", func(t *testing.T, st *store.Store, id int64) Retired {
			if err := st.MarkStopping(context.Background(), []int64{id}, id, session.StopKindStop, "stop", nil); err != nil {
				t.Fatal(err)
			}
			return nil
		}, true, true},
		{"Automator 已不存在", func(t *testing.T, st *store.Store, id int64) Retired {
			return Retired{id: ReadOnlyOrchestratorGone}
		}, true, false},
		{"Role 已不存在", func(t *testing.T, st *store.Store, id int64) Retired { return nil }, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			st, err := store.Open(context.Background(), db)
			if err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			var once sync.Once
			block := tool.Def{Name: "Block", Description: "block", ReadOnly: true, Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
				once.Do(func() { close(started) })
				<-ctx.Done()
				return tool.Text("never seen")
			}}
			reg := builtinRegistry()
			if err := reg.Register(block); err != nil {
				t.Fatal(err)
			}
			cat := testCatalog{"worker": mkRole("worker", "Block")}
			h1, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: cat, Workspaces: testWorkspaces{},
				Model: &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
					return call("c1", "Block", `{}`), nil
				}}})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			s, _ := h1.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "go"})
			waitCh(t, started)
			h1.Close(ctx) // 关闭不写与中断有关的记录: 工具调用悬着
			if calls, results := (func() (int, int) {
				msgs, _ := st.Messages(ctx, s.ID, -1, 100)
				c, r := 0, 0
				for _, m := range msgs {
					var parts []loop.Part
					_ = json.Unmarshal(m.Parts, &parts)
					for _, p := range parts {
						if p.Type == "tool_call" {
							c++
						} else if p.Type == "tool_result" {
							r++
						}
					}
				}
				return c, r
			})(); calls != 1 || results != 0 {
				t.Fatalf("前置: 关闭时调用悬着: 调用 %d, 结果 %d", calls, results)
			}

			retired := tc.setup(t, st, s.ID)
			cat2 := testCatalog{"worker": mkRole("worker", "Block")}
			if !tc.role {
				cat2 = testCatalog{"other": mkRole("other")}
			}
			var bad atomic.Value
			h2, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: cat2, Workspaces: testWorkspaces{},
				Model: &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
					answered := map[string]bool{}
					for _, m := range req.Messages {
						for _, p := range m.Parts {
							if p.Type == "tool_result" {
								answered[p.ToolUseID] = true
							}
						}
					}
					for _, m := range req.Messages {
						for _, p := range m.Parts {
							if p.Type == "tool_call" && !answered[p.ToolUseID] {
								bad.Store("请求里的工具调用 " + p.ToolUseID + " 没有结果")
							}
						}
					}
					return text("ok"), nil
				}}})
			if err != nil {
				t.Fatal(err)
			}
			defer h2.Close(ctx)
			if err := h2.Recover(ctx, retired); err != nil {
				t.Fatal(err)
			}
			e2 := &env{h: h2, st: st}
			cur := mustSession(t, e2, s.ID)
			if cur.Status != session.Stopped || cur.Stopping() {
				t.Fatalf("矫正之后应已停止: %+v", cur)
			}
			if calls, results := pairedHistory(t, e2, s.ID); calls != 1 || results != 1 {
				t.Fatalf("悬着的调用补上一条结果 (不多不少): 调用 %d, 结果 %d\n%s", calls, results, e2.historyText(t, s.ID))
			}
			if h := e2.historyText(t, s.ID); !strings.Contains(h, "the round was stopped while the process restarted") {
				t.Fatalf("补的是\"已中断\"的结果:\n%s", h)
			}
			if tc.accept {
				if err := h2.Send(ctx, s.ID, SendParams{Text: "again"}); err != nil {
					t.Fatal(err)
				}
				e2.waitRoundsDone(t, s.ID, roundsDone(cur)+1)
				if v, _ := bad.Load().(string); v != "" {
					t.Fatalf("矫正之后再发输入, 发给模型的历史不自洽: %s", v)
				}
				pairedHistory(t, e2, s.ID)
			}
		})
	}
}

// Automator 已不存在: 被指向的会话记这个原因, 它的子树一律记 stop (同 Role 已不存在).
func TestARetiredAutomatorSessionRecordsTheAutomatorGoneReasonAndItsChildrenRecordStop(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cat := testCatalog{"parent": mkRole("parent", "SessionSpawn(child)"), "child": mkRole("child")}
	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("bg")}
	h1, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: bp, Workspaces: testWorkspaces{}})
	p, _ := h1.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e1 := &env{h: h1, st: st}
	e1.waitRoundsDone(t, p.ID, 1)
	waitCh(t, started)
	h1.Close(context.Background())

	h2, _ := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("x"), Workspaces: testWorkspaces{}})
	defer h2.Close(context.Background())
	retired := Retired{p.ID: ReadOnlyOrchestratorGone}
	if err := h2.Recover(context.Background(), retired); err != nil {
		t.Fatal(err)
	}
	e2 := &env{h: h2, st: st}
	kids, _ := h2.Sessions(context.Background(), store.ListFilter{ParentSessionID: p.ID})
	cur, _ := h2.Session(context.Background(), p.ID)
	// 父会话空闲 (这一轮早已自然结束): 没有轮可结束, 原因记在 Stop 事件与只读原因上; 子会话在跑的那一轮以 stop 结束.
	if len(kids) != 1 || cur.EndReason != "natural" || cur.ReadOnlyReason != "orchestrator_gone" || kids[0].EndReason != "stop" || kids[0].Status != session.Stopped {
		t.Fatalf("父记 orchestrator_gone, 子记 stop: 父 %+v, 子 %+v", cur, derefAll(kids))
	}
	if k := e2.eventKinds(t, 0); count(k, "Stop:retired") != 1 || count(k, "SubagentStop:stop") != 1 {
		t.Fatalf("每个会话一个 Stop 报告: 父的原因是 retired, 子的是 stop: %v", k)
	}
}
