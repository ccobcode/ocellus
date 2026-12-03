package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// ---- Role 不存在: 不死循环 ----

func TestRoleGoneInputRejectedWithoutLooping(t *testing.T) {
	db := openDB(t)
	e, cat := newEnvFull(t, db, okModel("ok"), Config{}, nil, mkRole("chat"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	e.waitRoundsDone(t, s.ID, 1)
	before := e.eventKinds(t, 0)

	cat.remove("chat") // 升级后这个 Role 没了
	if err := e.h.Send(context.Background(), s.ID, SendParams{Text: "x"}); !errors.Is(err, ErrRoleGone) {
		t.Fatalf("Role 已不存在的会话应拒绝新输入, err = %v", err)
	}
	// 绕过 API 排一条输入 (模拟升级前就排着的输入): 它必须被消费掉, 而不是每一圈都读到同一条.
	in := &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "queued"}
	if err := e.st.EnqueueInput(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	e.h.wake(s.ID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if q, _ := e.st.QueuedInputs(context.Background(), s.ID); len(q) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if q, _ := e.st.QueuedInputs(context.Background(), s.ID); len(q) > 0 {
		t.Fatalf("输入没有被消费")
	}
	time.Sleep(400 * time.Millisecond) // 死循环在这段时间里会制造一堆事件
	after := e.eventKinds(t, 0)
	cur, _ := e.h.Session(context.Background(), s.ID)
	if len(after) != len(before) || roundsDone(cur) != 1 {
		t.Fatalf("被拒绝的输入不该产生任何事件或新的一轮:\nbefore %v\nafter  %v\n%+v", before, after, cur)
	}
	e.h.mu.Lock()
	n := len(e.h.units)
	e.h.mu.Unlock()
	if n != 0 {
		t.Fatalf("执行单元应已退出, 实际还有 %d 个", n)
	}
}

// 子会话的第一条输入被 UserPromptSubmit 阻止: 这一轮算结束 (输入被阻止), 父会话照常收到结果, 不会空等.
func TestBlockedFirstInputOfChildStillDeliversToParent(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.UserPromptSubmit,
		Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			if strings.Contains(in.Prompt, "do it") {
				return blockOut("blocked-by-test"), nil
			}
			return hook.Output{}, nil
		}})
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || !strings.Contains(e.reply(got), "a hook blocked its input") {
		t.Fatalf("父会话应收到\"输入被阻止\"的结果: %+v\n%s", got, e.historyText(t, s.ID))
	}
	kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if kids[0].EndReason != "input_blocked" || roundsDone(kids[0]) != 1 || kids[0].Status != session.Stopped {
		t.Fatalf("子会话 = %+v", kids[0])
	}
	if k := e.eventKinds(t, kids[0].ID); count(k, "SubagentStop:input_blocked") != 1 {
		t.Fatalf("输入被阻止也要触发 Stop: %v", k)
	}
}

// 子会话已建好,第一条输入已排队,还没被叫醒 (如 [SessionSpawn(wait), Bash] 的批次里父会话被 stop): stop 要作废它的输入并让它停下,
// 否则下次重启 Recover 会叫醒有排队输入的会话, 整棵已经停掉的树就复活了.
func TestStopDiscardsQueuedChildAndItDoesNotResurrect(t *testing.T) {
	db := openDB(t)
	e, cat := newEnvFull(t, db, okModel("child ran"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "do it"}); err != nil {
		t.Fatal(err)
	}

	if err := e.h.Stop(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if q, _ := e.st.QueuedInputs(ctx, child.ID); len(q) > 0 {
		t.Fatalf("stop 应作废排队的输入")
	}
	if k := e.eventKinds(t, child.ID); count(k, "SubagentStop:stop") != 1 {
		t.Fatalf("还没停的会话 (含排队的) 都要触发一次 Stop: %v", k)
	}

	// 重启: 子会话不会开跑.
	h2, _ := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("child ran"), Workspaces: testWorkspaces{}})
	defer h2.Close(ctx)
	if err := h2.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	cur, _ := h2.Session(ctx, child.ID)
	// 排队的轮被 stop 打断也算一轮 (没开跑, 没调模型): rounds_started / rounds_done 各加一, 结束原因是 stop; 重启后它不会开跑.
	if cur.Status != session.Stopped || cur.EndReason != "stop" || cur.Round != 1 || roundsDone(cur) != 1 {
		t.Fatalf("停掉的树不该复活: %+v", cur)
	}
	if h := (&env{h: h2, st: e.st}).historyText(t, child.ID); strings.Contains(h, "child ran") || strings.Contains(h, "[assistant]") {
		t.Fatalf("子会话不该调过模型:\n%s", h)
	}
}

// 有排队输入的会话 (排队的轮也是运行中) 不能直接删; stop 作废这条输入之后才能删.
func TestDeleteIfIdleRefusesQueuedWork(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "queued"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DeleteIfIdle(ctx, s.ID, nil); !errors.Is(err, store.ErrBusy) {
		t.Fatalf("有排队输入的会话不能直接删: %v", err)
	}
	if err := e.h.Stop(ctx, s.ID); err != nil { // 排队的轮也是运行中: 先 stop 作废它
		t.Fatal(err)
	}
	if _, err := e.st.DeleteIfIdle(ctx, s.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.Session(ctx, s.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("应已删除: %v", err)
	}
}

// ---- 入队即运行中 ----

// 输入落库的同一个事务里会话进入运行中, 不等执行名额: API / SSE 看到的就是运行中, 按"运行中"筛选不会漏掉它;
// 父会话因此是空闲, background_tasks 里是运行中.
func TestQueuedSessionIsRunningFromTheMomentItsInputIsStored(t *testing.T) {
	db := openDB(t)
	started, gate := make(chan struct{}), make(chan struct{})
	e, _ := newEnvFull(t, db, slotHolder(started, gate, "ok"), Config{MaxConcurrentRounds: 1}, nil, mkRole("blocker"), mkRole("chat"))
	defer closeOnce(gate)
	ctx := context.Background()
	e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "blocker", Input: "go"})
	<-started // 名额被占满

	c, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"}) // 刚创建,没有输入: 已停止
	if err != nil || c.Status != session.Stopped {
		t.Fatalf("没有输入的会话是已停止: %+v, %v", c, err)
	}
	feed, err := e.h.Subscribe(ctx, c.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, c.ID, SendParams{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.h.Session(ctx, c.ID)
	if cur.Status != session.Running || !cur.Queued() || cur.Round != 0 {
		t.Fatalf("排队的轮: 运行中, 还没开跑 (没有截止时间): %+v", cur)
	}
	list, _ := e.h.Sessions(ctx, store.ListFilter{WorkspaceID: 1, Statuses: []session.Status{session.Running}})
	found := false
	for _, s := range list {
		found = found || s.ID == c.ID
	}
	if !found {
		t.Fatalf("按运行中筛选应包含排队的会话: %+v", derefAll(list))
	}
	sawRunning := false
	deadline := time.After(3 * time.Second)
	for !sawRunning {
		select {
		case fb := <-feed:
			sawRunning = fb.Kind == "session" && fb.Session != nil && fb.Session.Status == session.Running
		case <-deadline:
			t.Fatalf("入队后应立即广播运行中")
		}
	}
	closeOnce(gate)
	e.waitRoundsDone(t, c.ID, 1)
}

// stop 一个排队 / 空闲的子会话, 交回父会话的是"已停止"的结果; 排队的轮被打断也算一轮.
func TestStopOnAQueuedChildDeliversAStoppedResult(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	pastRound(t, db, child.ID, 1, 0, -1, "natural")
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "more"}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Stop(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	body := childResultText(t, db, p.ID, child.ID)
	if !strings.Contains(body, "<status>stopped</status>") {
		t.Fatalf("交回的应是已停止的结果: %q", body)
	}
	if cur, _ := e.h.Session(ctx, child.ID); cur.Round != 2 || roundsDone(cur) != 2 {
		t.Fatalf("排队的轮被打断也算一轮: %+v", cur)
	}
}

// SessionStart hook 在第一轮开跑之前触发 (不是创建会话的时候): 没有输入的会话不触发; 第一条输入到了, 单元先触发它再开跑,
// 它补的上下文是上下文开头的一条消息, 由开跑事务排在输入之前 (没有创建中的标记, 也不另开事务写).
func TestInputDuringCreationQueuesAndRunsAfterTheContextMessage(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.RegisterHook(hook.Hook{Name: "slow-session-start", Event: hook.SessionStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		once.Do(func() { close(entered) })
		<-proceed
		return contextOut(hook.SessionStart, "CTX"), nil
	}})
	defer closeOnce(proceed)
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
		t.Fatal("没有输入的会话不开跑, 也不触发 SessionStart hook")
	case <-time.After(200 * time.Millisecond):
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "early input"}); err != nil {
		t.Fatal(err)
	}
	waitCh(t, entered)
	if cur, _ := e.h.Session(ctx, s.ID); cur.Round != 0 || cur.Status != session.Running {
		t.Fatalf("hook 在开跑之前: %+v", cur)
	}
	close(proceed)
	e.waitRoundsDone(t, s.ID, 1)
	h := e.historyText(t, s.ID)
	i, j := strings.Index(h, "SessionStart hook additional context: CTX"), strings.Index(h, "[user] early input")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("hook 的上下文消息在输入之前:\n%s", h)
	}
}

// 拿到名额之后,开跑事务提交之前到的关闭: 排队的轮不能被开出来 (开出来的轮重启后按"重启"终止), 保持排队 ——
// 重启后照常开跑 (会话生命周期 1.4).
func TestCloseBeforeBeginRoundKeepsTheQueuedRoundQueued(t *testing.T) {
	db := openDB(t)
	var calls atomic.Int32
	e1, _ := newEnvFull(t, db, countingModel(&calls, "ran"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	var once sync.Once
	e1.h.seams.beforeBegin = func(id int64) {
		once.Do(func() {
			cctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			go func() { defer cancel(); _ = e1.h.Close(cctx) }()
			for !e1.h.isClosed() {
				time.Sleep(2 * time.Millisecond)
			}
		})
	}
	s, _ := e1.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "keep me queued"})
	waitFor(t, "单元退出", func() bool { return e1.h.unitOf(s.ID) == nil && calls.Load() == 0 })
	time.Sleep(100 * time.Millisecond)
	cur, _ := e1.h.Session(ctx, s.ID)
	if cur.Status != session.Running || !cur.Queued() || cur.Round != 0 {
		t.Fatalf("关闭时排队的轮应保持排队: %+v", cur)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND processed_at IS NULL`, s.ID); n != 1 {
		t.Fatalf("输入应仍在队列里: %d", n)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_messages WHERE session_id=$1`, s.ID); n != 0 {
		t.Fatalf("不该有历史消息: %d", n)
	}

	e2, _ := newEnvFull(t, db, countingModel(&calls, "ran"), Config{}, nil, mkRole("chat"))
	if err := e2.h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	got := e2.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || calls.Load() != 1 || !strings.Contains(e2.historyText(t, s.ID), "keep me queued") {
		t.Fatalf("重启后排队的轮应照常开跑: %+v (模型 %d 次)\n%s", got, calls.Load(), e2.historyText(t, s.ID))
	}
}

// ---- 一轮的结束按轮序号幂等 ----

// 结束一轮的事务提交成功但回包丢了, 重试: 会话仍是运行中 (信箱里排着下一条输入) 的话, 不能把排着的下一轮当成它再结束一遍 ——
// 结果投两次, 下一轮没调模型就"结束"了.
func TestFinishRoundIsIdempotentWhenTheCommitReplyIsLostAndANextRoundIsQueued(t *testing.T) {
	db, faults := openFaultDB(t)
	gate := make(chan struct{})
	var calls atomic.Int32
	started := make(chan struct{}, 4)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		n := calls.Add(1)
		started <- struct{}{}
		if n == 1 {
			select {
			case <-gate:
			case <-ctx.Done():
				return loop.Reply{}, ctx.Err()
			}
		}
		return text(fmt.Sprintf("reply %d", n)), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	defer closeOnce(gate)
	ctx := context.Background()
	// 第二条输入在第一轮的 Stop hook 里到达: 这一轮已经过了取插话的最后一次检查, 它排在后面开下一轮.
	var sent atomic.Bool
	e.h.RegisterHook(hook.Hook{Name: "send-two", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		if sent.CompareAndSwap(false, true) {
			if err := e.h.Send(ctx, in.SessionID, SendParams{Text: "two"}); err != nil {
				t.Error(err)
			}
		}
		return hook.Output{}, nil
	}})
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	waitCh(t, started)
	rule := faults.loseCommitReplyWhen("SET round=$2, phase=", 1) // 第一轮结束的那次提交回包丢失
	closeOnce(gate)
	got := e.waitRoundsDone(t, s.ID, 2)
	if faults.hits(rule) != 1 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	time.Sleep(300 * time.Millisecond)
	got = mustSession(t, e, s.ID)
	if roundsDone(got) != 2 || e.reply(got) != "reply 2" || calls.Load() != 2 {
		t.Fatalf("两轮各结束一次, 第二轮要真的调模型: %+v (模型 %d 次)", got, calls.Load())
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:natural") != 2 {
		t.Fatalf("Stop 事件只该有两条: %v", k)
	}
}

// 结束这一轮的写库一直失败: 执行单元把决定了的结束留在内存里, 按退避原样重试, 不从库里重新推断, 也不退出 (stop 等它);
// 库恢复之后照原来的结束原因记下 —— 自然结束不会被改写成 api_error, Stop hook 只触发一次.
func TestARoundEndThatCouldNotBeWrittenKeepsItsReasonWhenRetried(t *testing.T) {
	defer func(old backoff.Policy) { untilDone = old }(untilDone)
	untilDone = backoff.Policy{Initial: 5 * time.Millisecond, Max: 20 * time.Millisecond}
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	var stops atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "count", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		stops.Add(1)
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	rule := faults.fail("SET round=$2, phase=", -1) // 结束一轮的写库一直失败
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	waitFor(t, "结束这一轮的写库失败了好几次, 单元还在重试", func() bool { return faults.hits(rule) >= 10 && e.h.unitOf(s.ID) != nil })
	if cur := mustSession(t, e, s.ID); cur.Phase != session.PhaseRunning {
		t.Fatalf("前提: 这一轮还没结束: %+v", cur)
	}
	faults.clear() // 库恢复
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || got.ErroredAt != nil || e.reply(got) != "done" {
		t.Fatalf("照原来的结束原因记下: %+v", got)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	for _, m := range msgs {
		if m.Kind == kindError {
			t.Fatalf("没有改写成 API 错误:\n%s", e.historyText(t, s.ID))
		}
	}
	if stops.Load() != 1 {
		t.Fatalf("Stop hook 只触发一次: %d", stops.Load())
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:natural") != 1 || countPrefix(k, "StopFailure") != 0 {
		t.Fatalf("事件: %v", k)
	}
}

// 没开跑的轮 (被 stop, 输入被阻止) 没有回复: 子会话交回父会话的结果不能带上一轮的回复.
func TestARoundThatNeverStartedDoesNotHandBackThePreviousRoundsReply(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(ctx context.Context, e *env, child int64) error
	}{
		{"被 stop", func(ctx context.Context, e *env, child int64) error { return e.h.Stop(ctx, child) }},
		{"输入被阻止", func(ctx context.Context, e *env, child int64) error { e.h.wake(child); return nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := openDB(t)
			e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
			e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.UserPromptSubmit,
				Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
					if strings.Contains(in.Prompt, "more") {
						return blockOut("blocked-by-test"), nil
					}
					return hook.Output{}, nil
				}})
			ctx := context.Background()
			p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
			child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
			if err := e.st.CreateSession(ctx, child); err != nil {
				t.Fatal(err)
			}
			// 子会话已经跑过一轮, 最后一条回复是 "old reply".
			for seq, m := range []struct{ role, text string }{{"user", "first"}, {"assistant", "old reply"}} {
				parts, _ := json.Marshal([]loop.Part{{Type: "text", Text: m.text}})
				if err := e.st.AppendMessage(ctx, &session.Message{SessionID: child.ID, Seq: seq, Role: m.role, Parts: parts}); err != nil {
					t.Fatal(err)
				}
			}
			pastRound(t, db, child.ID, 1, 0, 1, "natural")
			// 排队一条输入, 不叫醒执行单元.
			if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "more"}); err != nil {
				t.Fatal(err)
			}
			if err := c.end(ctx, e, child.ID); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "子会话的结果交回了父会话", func() bool {
				return childResults(t, db, p.ID, child.ID) == 1
			})
			body := childResultText(t, db, p.ID, child.ID)
			if strings.Contains(body, "old reply") || !strings.Contains(body, "(no output)") {
				t.Fatalf("没开跑的轮没有回复, 不能交回上一轮的: %q", body)
			}
			if cur, _ := e.h.Session(ctx, child.ID); cur.Round != 2 || roundsDone(cur) != 2 {
				t.Fatalf("没开跑的轮也算一轮: %+v", cur)
			}
		})
	}
}

// ---- 一轮取走排着的全部输入 ----

// queueInputs 只落库不叫醒, 让几条输入确定地同时排在队里; 最后一条经 Send 投递并叫醒执行单元.
func queueInputs(t *testing.T, e *env, id int64, ins []*session.Input, last string) {
	t.Helper()
	ctx := context.Background()
	for _, in := range ins {
		in.SessionID = id
		if err := e.st.EnqueueInput(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.h.Send(ctx, id, SendParams{Text: last}); err != nil {
		t.Fatal(err)
	}
}

// userTexts 是请求里用户消息的文字, 按顺序.
// inputText 是请求里第一条 user 消息的输入文字 (最后一段, 运行时附上的在它前面).
func inputText(req loop.Request) string {
	for _, m := range req.Messages {
		if m.Role == "user" && len(m.Parts) > 0 && !contextOnly(m) {
			return m.Parts[len(m.Parts)-1].Text
		}
	}
	return ""
}

// contextOnly 报告这条消息是不是只有运行时附上的上下文 (上下文开头的一段, 事件): 每一段都带来源.
func contextOnly(m loop.Message) bool {
	for _, p := range m.Parts {
		if p.Origin == nil {
			return false
		}
	}
	return len(m.Parts) > 0
}

// userTexts 是请求里用户消息的各段文字, 不含只有上下文的消息 (见 contextOnly).
func userTexts(req loop.Request) []string {
	var out []string
	for _, m := range req.Messages {
		if m.Role == "user" && !contextOnly(m) {
			for _, p := range m.Parts {
				if p.Type == "text" {
					out = append(out, p.Text)
				}
			}
		}
	}
	return out
}

// contextTexts 是请求里只有上下文的消息的文字 (见 contextOnly), 接成一串.
func contextTexts(req loop.Request) string {
	var out []string
	for _, m := range req.Messages {
		if m.Role == "user" && contextOnly(m) {
			for _, p := range m.Parts {
				out = append(out, p.Text)
			}
		}
	}
	return strings.Join(out, "\n")
}

// 排着的几条输入 (用户, Automator, 别的会话发来的) 一起开一轮: 每条一条消息, 按到达顺序, 只调一次模型.
func TestQueuedInputsStartOneRoundTogether(t *testing.T) {
	db := openDB(t)
	var reqs []loop.Request
	var mu sync.Mutex
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	queueInputs(t, e, s.ID, []*session.Input{
		{Kind: session.InputUser, Text: "a"},
		{Kind: session.InputExternal, Sender: "flow", Text: "b"},
		{Kind: session.InputPeer, FromSessionID: 99, Text: "p"},
	}, "c")
	got := e.waitRoundsDone(t, s.ID, 1)
	time.Sleep(200 * time.Millisecond)
	if cur, _ := e.h.Session(ctx, s.ID); cur.Round != 1 || got.EndReason != "natural" {
		t.Fatalf("四条输入开一轮: %+v", cur)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 1 {
		t.Fatalf("只调一次模型: %d", len(reqs))
	}
	texts := userTexts(reqs[0])
	if len(texts) != 5 || texts[0] != "a" || texts[1] != "b" || !strings.Contains(texts[2], "session #99") ||
		!strings.Contains(texts[3], `<cross-session-message from="99">`) || texts[4] != "c" {
		t.Fatalf("每条一条消息, 按到达顺序, 别的会话的消息前面是来信说明: %q", texts)
	}
	if q, _ := e.st.QueuedInputs(ctx, s.ID); len(q) > 0 {
		t.Fatal("输入都被这一轮取走了")
	}
}

// 一轮取走的输入逐条过 UserPromptSubmit: 被阻止的只作废那一条, 其余照常开跑.
func TestABlockedInputDropsOnlyItselfFromTheRound(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	var prompts atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.UserPromptSubmit,
		Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			prompts.Add(1)
			if in.Prompt == "bad" {
				return blockOut("blocked-by-test"), nil
			}
			return hook.Output{}, nil
		}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	queueInputs(t, e, s.ID, []*session.Input{{Kind: session.InputUser, Text: "a"}, {Kind: session.InputUser, Text: "bad"}}, "c")
	got := e.waitRoundsDone(t, s.ID, 1)
	h := e.historyText(t, s.ID)
	if got.EndReason != "natural" || got.Round != 1 || prompts.Load() != 3 {
		t.Fatalf("其余输入照常开跑, 每条都过 hook: %+v prompts=%d", got, prompts.Load())
	}
	if !strings.Contains(h, "[user] a") || !strings.Contains(h, "[user] c") || strings.Contains(h, "bad") {
		t.Fatalf("被阻止的那条不进历史:\n%s", h)
	}
	if q, _ := e.st.QueuedInputs(ctx, s.ID); len(q) > 0 {
		t.Fatal("被阻止的那条也被消费掉")
	}
}

// 取消发送: 作废队列里一条还没交给模型的输入, 只掉这一条 (幂等, 限本会话); 其余照常开跑, 被取消的不进历史.
func TestCancelQueuedInputDropsOnlyThatOne(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	for _, txt := range []string{"keep", "drop"} { // 两条排着, 不叫醒
		if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: txt}); err != nil {
			t.Fatal(err)
		}
	}
	q, err := e.st.QueuedInputs(ctx, s.ID)
	if err != nil || len(q) != 2 {
		t.Fatalf("前提: 两条排着: %+v %v", q, err)
	}
	drop := q[1].ID

	if ok, err := e.h.CancelInput(ctx, s.ID, drop); err != nil || !ok {
		t.Fatalf("取消排着的输入应成功: ok=%v err=%v", ok, err)
	}
	if q, _ := e.st.QueuedInputs(ctx, s.ID); len(q) != 1 || q[0].Text != "keep" {
		t.Fatalf("只掉被取消的那条: %+v", q)
	}
	if ok, _ := e.h.CancelInput(ctx, s.ID, drop); ok {
		t.Fatal("已作废的取消不了 (幂等)")
	}
	if ok, _ := e.st.CancelInput(ctx, s.ID+1, q[0].ID); ok {
		t.Fatal("跨会话不能取消 (session_id 作用域)")
	}

	e.h.wake(s.ID) // 剩下的 keep 照常开跑, drop 不进历史
	got := e.waitRoundsDone(t, s.ID, 1)
	if h := e.historyText(t, s.ID); got.EndReason != "natural" || !strings.Contains(h, "[user] keep") || strings.Contains(h, "drop") {
		t.Fatalf("取消的那条不发, 其余照常: %+v\n%s", got, h)
	}
}

// 一轮进行中发来的输入不等这一轮结束: 当前这批工具跑完, 下一次调模型之前作为一条用户消息交给模型, 仍在同一轮里.
func TestAnInputSentMidRoundReachesTheModelBeforeItsNextCall(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	defer closeOnce(gate)
	inTool := make(chan struct{}, 1)
	var reqs []loop.Request
	var mu sync.Mutex
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		if step == 0 {
			return call("c1", "Hold", `{}`), nil
		}
		return text("done"), nil
	}}
	hold := tool.Def{Name: "Hold", Description: "hold", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		inTool <- struct{}{}
		<-gate
		return tool.Text("held")
	}}
	e, _ := newEnvFull(t, db, m, Config{}, []tool.Def{hold}, mkRole("chat", "Hold"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "start"})
	waitCh(t, inTool)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "steer"}); err != nil {
		t.Fatal(err)
	}
	closeOnce(gate)
	got := e.waitRoundsDone(t, s.ID, 1)
	time.Sleep(200 * time.Millisecond)
	if cur := mustSession(t, e, s.ID); cur.Round != 1 || got.EndReason != "natural" || cur.Status != session.Stopped {
		t.Fatalf("插话在同一轮里处理, 不另开一轮: %+v", cur)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("调两次模型: %d", len(reqs))
	}
	texts := userTexts(reqs[1])
	if len(texts) != 2 || texts[1] != "steer" {
		t.Fatalf("第二次调用带上插话: %q", texts)
	}
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	if last.Role != "user" || last.Parts[0].Text != "steer" {
		t.Fatalf("插话排在这批工具结果之后: %+v", reqs[1].Messages)
	}
}

// 回车排队的输入 (NextRound) 等这一轮结束再开下一轮; 排在它后面到的插队输入照样在下一次调模型之前交给模型, 仍在这一轮里.
func TestANextRoundInputWaitsForTheRoundToEnd(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	defer closeOnce(gate)
	inTool := make(chan struct{}, 1)
	var reqs []loop.Request
	var mu sync.Mutex
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		if step == 0 {
			return call("c1", "Hold", `{}`), nil
		}
		return text("done"), nil
	}}
	hold := tool.Def{Name: "Hold", Description: "hold", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		inTool <- struct{}{}
		<-gate
		return tool.Text("held")
	}}
	e, _ := newEnvFull(t, db, m, Config{}, []tool.Def{hold}, mkRole("chat", "Hold"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "start"})
	waitCh(t, inTool)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "later", NextRound: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "steer"}); err != nil {
		t.Fatal(err)
	}
	if q, err := e.st.QueuedInputs(ctx, s.ID); err != nil || len(q) != 2 || !q[0].NextRound || q[1].NextRound {
		t.Fatalf("排着的两条: 先到的排队, 后到的插队: %+v, %v", q, err)
	}
	closeOnce(gate)
	got := e.waitRoundsDone(t, s.ID, 2)
	if got.Round != 2 || got.EndReason != "natural" {
		t.Fatalf("排队的输入另开一轮: %+v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 3 {
		t.Fatalf("第一轮调两次模型, 第二轮一次: %d", len(reqs))
	}
	if texts := userTexts(reqs[1]); !slices.Equal(texts, []string{"start", "steer"}) {
		t.Fatalf("第一轮的第二次调用只带上插队的: %q", texts)
	}
	if texts := userTexts(reqs[2]); !slices.Equal(texts, []string{"start", "steer", "later"}) {
		t.Fatalf("排队的开第二轮: %q", texts)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:natural") != 2 {
		t.Fatalf("两轮各触发一次 Stop: %v", k)
	}
}

// 排队的输入 (NextRound) 手动改成插队: 这一轮下一次调模型之前就交给模型, 仍在这一轮里, 不另开一轮;
// 已经是插队, 已被取走, 或别的会话的都改不了.
func TestCuttingInAQueuedInputHandsItToTheModelThisRound(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	defer closeOnce(gate)
	inTool := make(chan struct{}, 1)
	var reqs []loop.Request
	var mu sync.Mutex
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		if step == 0 {
			return call("c1", "Hold", `{}`), nil
		}
		return text("done"), nil
	}}
	hold := tool.Def{Name: "Hold", Description: "hold", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		inTool <- struct{}{}
		<-gate
		return tool.Text("held")
	}}
	e, _ := newEnvFull(t, db, m, Config{}, []tool.Def{hold}, mkRole("chat", "Hold"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "start"})
	waitCh(t, inTool)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "later", NextRound: true}); err != nil {
		t.Fatal(err)
	}
	q, err := e.st.QueuedInputs(ctx, s.ID)
	if err != nil || len(q) != 1 || !q[0].NextRound {
		t.Fatalf("前提: 一条排队的: %+v, %v", q, err)
	}
	if ok, _ := e.h.CutInInput(ctx, s.ID+1, q[0].ID); ok {
		t.Fatal("别的会话改不了 (session_id 作用域)")
	}
	if ok, err := e.h.CutInInput(ctx, s.ID, q[0].ID); err != nil || !ok {
		t.Fatalf("排队的改成插队应成功: ok=%v err=%v", ok, err)
	}
	if ok, _ := e.h.CutInInput(ctx, s.ID, q[0].ID); ok {
		t.Fatal("已经是插队的再改返回 false")
	}
	for _, text := range []string{"second", "third"} {
		if err := e.h.Send(ctx, s.ID, SendParams{Text: text, NextRound: true}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.h.CutInInputs(ctx, s.ID); err != nil || n != 2 {
		t.Fatalf("批量插话: %d %v", n, err)
	}
	if n, err := e.h.CutInInputs(ctx, s.ID); err != nil || n != 0 {
		t.Fatalf("重复插话不重复投递: %d %v", n, err)
	}
	closeOnce(gate)
	got := e.waitRoundsDone(t, s.ID, 1)
	time.Sleep(200 * time.Millisecond)
	if cur := mustSession(t, e, s.ID); cur.Round != 1 || got.EndReason != "natural" {
		t.Fatalf("改成插队的在同一轮里交给模型, 不另开一轮: %+v", cur)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("调两次模型: %d", len(reqs))
	}
	if texts := userTexts(reqs[1]); !slices.Equal(texts, []string{"start", "later", "second", "third"}) {
		t.Fatalf("第二次调用带上改成插队的: %q", texts)
	}
	if ok, _ := e.h.CutInInput(ctx, s.ID, q[0].ID); ok {
		t.Fatal("已被取走的改不了")
	}
}

// 模型想结束时有新到的输入: 这一轮不结束, 接着处理它; Stop 只在真的结束时触发一次.
func TestAnInputArrivingAsTheModelEndsKeepsTheRoundGoing(t *testing.T) {
	db := openDB(t)
	var e *env
	var calls atomic.Int32
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		if calls.Add(1) == 1 {
			// 模型回复的同时用户发来下一条: 这次调用返回时它已经在队列里.
			if err := e.h.Send(context.Background(), 1, SendParams{Text: "more"}); err != nil {
				t.Error(err)
			}
			return text("first"), nil
		}
		return text("second"), nil
	}}
	e, _ = newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	var stops atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "count-stop", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		stops.Add(1)
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	time.Sleep(200 * time.Millisecond)
	if cur := mustSession(t, e, s.ID); cur.Round != 1 || calls.Load() != 2 || e.reply(got) != "second" {
		t.Fatalf("同一轮接着处理新输入: %+v (模型 %d 次)", cur, calls.Load())
	}
	if n := stops.Load(); n != 1 {
		t.Fatalf("Stop 只在真的结束时触发一次: %d", n)
	}
}

// 用户在控制台停止 (Interrupt): 这一轮停下, 用户发的输入 (排队的与插队还没被取走的) 留着, 停完接着开下一轮; Automator 的输入照旧作废.
func TestInterruptKeepsTheUsersQueuedInputsForTheNextRound(t *testing.T) {
	db := openDB(t)
	inTool := make(chan struct{}, 1)
	var reqs []loop.Request
	var mu sync.Mutex
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		if step == 0 {
			return call("c1", "Hold", `{}`), nil
		}
		return text("done"), nil
	}}
	hold := tool.Def{Name: "Hold", Description: "hold", Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
		inTool <- struct{}{}
		<-ctx.Done()
		return tool.Text("held")
	}}
	e, _ := newEnvFull(t, db, m, Config{}, []tool.Def{hold}, mkRole("chat", "Hold"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "start"})
	waitCh(t, inTool)
	for _, p := range []SendParams{{Text: "later", NextRound: true}, {Text: "steer"}, {Text: "pushed", Kind: session.InputExternal, Sender: "flow"}} {
		if err := e.h.Send(ctx, s.ID, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.h.Interrupt(ctx, s.ID, nil); err != nil {
		t.Fatal(err)
	}
	got := e.waitRoundsDone(t, s.ID, 2)
	if got.Round != 2 || got.EndReason != "natural" {
		t.Fatalf("停下的那一轮之后, 排着的输入开第二轮: %+v", got)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || count(k, "Stop:natural") != 1 {
		t.Fatalf("第一轮按 stop 结束, 第二轮自然结束: %v", k)
	}
	mu.Lock()
	defer mu.Unlock()
	last := userTexts(reqs[len(reqs)-1])
	if !slices.Contains(last, "later") || !slices.Contains(last, "steer") || slices.Contains(last, "pushed") {
		t.Fatalf("第二轮带上用户的两条, 不带 Automator 的: %q", last)
	}
}
