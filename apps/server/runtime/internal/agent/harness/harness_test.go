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
)

func TestChat(t *testing.T) {
	db := openDB(t)
	e := newEnv(t, db, okModel("你好, 我在."), mkRole("chat"))
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.Status != session.Stopped || e.reply(got) != "你好, 我在." || got.EndReason != "natural" {
		t.Fatalf("会话 = %+v", got)
	}
	h := e.historyText(t, s.ID)
	if !strings.Contains(h, "[user] hi") || !strings.Contains(h, "[assistant] 你好, 我在.") {
		t.Fatalf("历史:\n%s", h)
	}
	// 没有终态: 空闲的会话再发一条输入照常开新一轮.
	if err := e.h.Send(context.Background(), s.ID, SendParams{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	evs, _ := e.st.Events(context.Background(), 100)
	var kinds []string
	for _, ev := range evs {
		kinds = append(kinds, ev.Kind)
	}
	if strings.Join(kinds, ",") != "SessionStart,Stop,Stop" {
		t.Fatalf("事件 = %v", kinds)
	}
}

func TestStepList(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		switch step {
		case 0:
			return call("c1", "StepCreate", `{"subject":"核对接口文档","description":"docs/api.md"}`), nil
		case 1:
			return call("c2", "StepUpdate", `{"stepId":"1","status":"completed"}`), nil
		case 2:
			// 还有一步没做: 这一轮结束时计划留着 (都做完的计划会被清空, 见 steps_check_test)
			return call("c3", "StepCreate", `{"subject":"更新示例","description":"README"}`), nil
		}
		return text("done"), nil
	}}
	e := newEnv(t, db, m, mkRole("planner", "StepCreate", "StepUpdate", "StepList", "StepGet"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "planner", Input: "plan"})
	e.waitRoundsDone(t, s.ID, 1)
	steps, err := e.h.Steps(context.Background(), s.ID)
	if err != nil || len(steps) != 2 || steps[0].Status != session.StepCompleted || steps[1].Status != session.StepPending {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
}

func TestForegroundChild(t *testing.T) {
	db := openDB(t)
	e := newEnv(t, db, &scriptModel{handler: parentScript("wait")}, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if !strings.Contains(e.reply(got), "parent saw: ") || !strings.Contains(e.reply(got), "child result") {
		t.Fatalf("父会话结果 = %q\n%s", e.reply(got), e.historyText(t, s.ID))
	}
	kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 || roundsDone(kids[0]) != 1 || kids[0].Status != session.Stopped {
		t.Fatalf("子会话 = %+v", kids)
	}
	if q, _ := e.st.QueuedInputs(context.Background(), s.ID); len(q) > 0 {
		t.Fatalf("等待交付的结果不应再留一条完成通知")
	}
}

func TestBackgroundChild(t *testing.T) {
	db := openDB(t)
	e := newEnv(t, db, &scriptModel{handler: parentScript("bg")}, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	// 第一轮立即结束 (默认后台), 子会话跑完后完成通知唤醒父会话开第二轮.
	got := e.waitRoundsDone(t, s.ID, 2)
	if !strings.Contains(e.reply(got), "parent notified") || !strings.Contains(e.reply(got), "child result") {
		t.Fatalf("父会话结果 = %q\n%s", e.reply(got), e.historyText(t, s.ID))
	}
}

// TaskStop 停子会话: 工具结果只有 Claude Code 那一句; 被停的子会话照常记一条 stopped 的通知, 下一次调模型之前送达.
func TestTaskStopStopsAChild(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var childID int64
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r != "parent" {
			return text("?"), nil
		}
		// step 按完整历史里的 assistant 消息数计: 0 派生 (round 1 第一次模型调用), 1 是同一轮里 SessionSpawn
		// (后台, 不挂起) 立刻返回结果后的下一次模型调用 —— 这时测试代码还没读到 childID, 先只确认已派生,
		// 结束 round 1; 2 是 round 2 (由 "stop it" 驱动) 的第一次模型调用, 这时 childID 已知, 发起 TaskStop;
		// 3 是拿到 TaskStop 结果后的下一次模型调用, 报告结束.
		switch step {
		case 0:
			return call("a1", "SessionSpawn", `{"description":"sub","prompt":"go","role":"child"}`), nil
		case 1:
			return text("spawned"), nil
		case 2:
			mu.Lock()
			id := childID
			mu.Unlock()
			return call("x1", "TaskStop", fmt.Sprintf(`{"task_id":"%d"}`, id)), nil
		default:
			last := req.Messages[len(req.Messages)-1].Parts[0]
			return text("stopped: " + last.Output), nil
		}
	}}
	cat := testCatalog{"parent": mkRole("parent", "SessionSpawn(child)"), "child": mkRole("child")}
	h, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: bp, Workspaces: testWorkspaces{}, Config: Config{StopExitWait: 2 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{h: h, st: st}
	e.waitRoundsDone(t, s.ID, 1) // 第一轮: 派生子会话 (后台), 立即结束
	<-started                    // 子会话的模型调用已经卡住 (TaskStop 会中断它)

	kids, _ := h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 {
		t.Fatalf("子会话 = %+v", kids)
	}
	mu.Lock()
	childID = kids[0].ID
	mu.Unlock()

	if err := h.Send(context.Background(), s.ID, SendParams{Text: "stop it"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	hist := e.historyText(t, s.ID)
	if !strings.Contains(hist, fmt.Sprintf("Successfully stopped task: %d (sub)", childID)) || !strings.Contains(hist, "<status>stopped</status>") {
		t.Fatalf("history:\n%s", hist)
	}
	kids2, _ := h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if len(kids2) != 1 || kids2[0].Status != session.Stopped {
		t.Fatalf("子会话应已停止: %+v\n%s", derefAll(kids2), e.historyText(t, s.ID))
	}
}

// 一轮因 API 错误结束时, 错误信息作为一条助手消息 (专用的 Kind) 记进历史: 读者看得到, 这一轮的最后一条回复就是它;
// 构建模型上下文时过滤掉, 不进模型.
func TestAnAPIErrorMessageIsInTheHistoryButNeverGoesToTheModel(t *testing.T) {
	db := openDB(t)
	var fail atomic.Bool
	fail.Store(true)
	var seen atomic.Value // 最近一次模型请求里的全部文本
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		if fail.Load() {
			return loop.Reply{}, errors.New("upstream exploded")
		}
		var b strings.Builder
		for _, msg := range req.Messages {
			for _, p := range msg.Parts {
				b.WriteString(p.Text)
			}
		}
		seen.Store(b.String())
		return text("fine"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "api_error" {
		t.Fatalf("模型出错, 这一轮按 api_error 结束: %+v", got)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" || last.Kind != kindError || !strings.Contains(string(last.Parts), "upstream exploded") {
		t.Fatalf("历史末尾应是错误信息 (助手消息, 专用的 Kind): %+v", last)
	}
	if e.reply(got) != "upstream exploded" {
		t.Fatalf("这一轮的最后一条回复就是错误信息: %q", e.reply(got))
	}

	fail.Store(false)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	if got = e.waitRoundsDone(t, s.ID, 2); got.EndReason != "natural" {
		t.Fatalf("API 错误之后会话照常可用: %+v", got)
	}
	if text, _ := seen.Load().(string); strings.Contains(text, "upstream exploded") || !strings.Contains(text, "one") || !strings.Contains(text, "two") {
		t.Fatalf("错误信息不进模型, 其余历史照常: %q", text)
	}
}

// 模型不可用 (比如还没有配置供应商): 会话照常创建, 第一轮按 API 错误结束, 错误留在历史里, 会话照常可用 —— 创建时不预检模型.
func TestASessionCreatedWithoutAnyModelEndsItsFirstRoundAsAnAPIError(t *testing.T) {
	db := openDB(t)
	m := &flakyResolve{scriptModel: *okModel("fine")}
	m.fail.Store(true) // 解析模型失败: 没有可用的模型
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	if err != nil {
		t.Fatalf("没有可用的模型也能创建会话: %v", err)
	}
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.Status != session.Stopped || got.EndReason != "api_error" {
		t.Fatalf("第一轮按 api_error 结束: %+v", got)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	if last := msgs[len(msgs)-1]; last.Kind != kindError || !strings.Contains(string(last.Parts), "模型被删了") {
		t.Fatalf("错误留在历史里: %+v", last)
	}
	if k := e.eventKinds(t, s.ID); countPrefix(k, "StopFailure") != 1 {
		t.Fatalf("触发 StopFailure: %v", k)
	}

	m.fail.Store(false) // 配好模型之后会话照常可用
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	if got = e.waitRoundsDone(t, s.ID, 2); got.EndReason != "natural" || e.reply(got) != "fine" {
		t.Fatalf("模型可用之后照常跑: %+v", got)
	}
}

// 模型调用 panic: 这一轮按 API 错误结束 (错误文本是"internal error: <panic>", 记进历史, 触发 StopFailure), 会话停下, 再发输入照常能跑 ——
// 不能一直停在运行中, 让新输入一直排着.
func TestAPanicInTheModelCallEndsTheRoundAsAnAPIErrorAndTheSessionStaysUsable(t *testing.T) {
	db := openDB(t)
	var boom atomic.Bool
	boom.Store(true)
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		if boom.Load() {
			panic("kaboom")
		}
		return text("fine"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.Status != session.Stopped || got.EndReason != "api_error" || got.Stopping() {
		t.Fatalf("panic 之后这一轮按 api_error 结束, 会话停下: %+v", got)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" || last.Kind != kindError || !strings.Contains(string(last.Parts), "internal error: kaboom") {
		t.Fatalf("历史末尾应是错误信息: %+v", last)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:api_error") != 0 || len(k) < 2 || !strings.HasPrefix(k[len(k)-1], "StopFailure") {
		t.Fatalf("应触发 StopFailure: %v", k)
	}

	boom.Store(false)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	if got = e.waitRoundsDone(t, s.ID, 2); got.EndReason != "natural" || e.reply(got) != "fine" {
		t.Fatalf("panic 之后会话照常可用: %+v", got)
	}
}

// 模型结束回复就结束这一轮: 回复是空的也是自然结束, 运行时不追加提示让它再说一遍.
func TestAnEmptyReplyEndsTheRoundNaturally(t *testing.T) {
	db := openDB(t)
	var calls atomic.Int32
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		calls.Add(1)
		return loop.Reply{Stop: "end"}, nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || calls.Load() != 1 {
		t.Fatalf("空回复按自然结束, 只调一次模型: %+v (调用 %d 次)", got, calls.Load())
	}
}

// 一个调用上的 PreToolUse hook 都会被调用 (并行, 不短路): 任一拒绝就拒绝, 拒绝的理由交给模型.
func TestEveryMatchingPreToolUseHookRunsAndAnyDenyWins(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("r1", "Read", `{"file_path":"x"}`), nil
		}
		last := req.Messages[len(req.Messages)-1].Parts[0]
		return text("after: " + last.Output), nil
	}}
	e := newEnv(t, db, m, mkRole("chained", "Read"))
	var mu sync.Mutex
	var ran []string
	for _, name := range []string{"first", "second-denies", "third"} {
		e.h.RegisterHook(hook.Hook{Name: name, Event: hook.PreToolUse, Matcher: "Read",
			Handle: func(context.Context, hook.Input) (hook.Output, error) {
				mu.Lock()
				ran = append(ran, name)
				mu.Unlock()
				if name == "second-denies" {
					return denyOut("第二个拒绝了"), nil
				}
				return hook.Output{}, nil
			}})
	}
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chained", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if !strings.Contains(e.reply(got), "第二个拒绝了") {
		t.Fatalf("结果 = %q", e.reply(got))
	}
	slices.Sort(ran)
	if strings.Join(ran, ",") != "first,second-denies,third" {
		t.Fatalf("every matching hook runs: %v", ran)
	}
}

func TestStopCascadesAndStaysUsable(t *testing.T) {
	db := openDB(t)
	e := newEnv(t, db, &scriptModel{handler: parentScript("bg")}, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, s.ID, 2)
	if err := e.h.Stop(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	all, _ := e.h.Sessions(context.Background(), store.ListFilter{WorkspaceID: 1})
	for _, x := range all {
		if x.Status != session.Stopped {
			t.Fatalf("会话 %d 应已停止: %+v", x.ID, x)
		}
	}
	// 没有终态: 已停止的会话照常可以接收输入, 并能跑完新的一轮.
	cur, _ := e.h.Session(context.Background(), s.ID)
	if err := e.h.Send(context.Background(), s.ID, SendParams{Text: "x"}); err != nil {
		t.Fatalf("已停止的会话应能接收输入: %v", err)
	}
	e.waitRoundsDone(t, s.ID, roundsDone(cur)+1)
}

func TestRestartTerminatesLeaf(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	bp := &blockingProvider{started: make(chan struct{})}
	cat := testCatalog{"chat": mkRole("chat")}
	h, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: bp, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, bp.started)
	h.Close(context.Background())
	cur, _ := st.Session(context.Background(), s.ID)
	if cur.Status != session.Running {
		t.Fatalf("关闭后应仍是运行中, 实际 %s", cur.Status)
	}

	h2, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat,
		Model: okModel("ok"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: h2, st: st}
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "restart" || got.Status != session.Stopped {
		t.Fatalf("重启矫正之后 = %+v", got)
	}
	// 同 Claude Code: 进程退出不触发 Stop, 重启打断的一轮只在结束原因里留下 restart
	if k := e.eventKinds(t, s.ID); countPrefix(k, "Stop") != 0 {
		t.Fatalf("a restart writes no Stop event: %v", k)
	}
	h2.Send(context.Background(), s.ID, SendParams{Text: "again"})
	e.waitRoundsDone(t, s.ID, 2)
}

func TestRestartResumesWaitingParent(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cat := testCatalog{"parent": mkRole("parent", "SessionSpawn(child)"), "child": mkRole("child")}

	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("wait")}
	h1, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: bp, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := h1.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	h1.Close(context.Background())

	h2, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: &scriptModel{handler: parentScript("wait")}, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: h2, st: st}
	got := e.waitRoundsDone(t, s.ID, 1)
	hist := e.historyText(t, s.ID)
	if got.EndReason != "natural" || !strings.Contains(e.reply(got), "parent saw: ") || !strings.Contains(e.reply(got), "restart") {
		t.Fatalf("父会话应带着\"因重启中断\"的子会话结果复活并正常结束: %+v\n%s", got, hist)
	}
	kids, _ := h2.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 || kids[0].EndReason != "restart" {
		t.Fatalf("子会话应被终止 (restart): %+v", kids)
	}
}

// 提交成功而回包丢了, 重试时撞上"已结束": 这一轮提交的反馈照常广播 (订阅方否则永远收不到).
func TestBlockedFeedbackIsStillBroadcastWhenTheCommitReplyIsLost(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.UserPromptSubmit,
		Handle: func(context.Context, hook.Input) (hook.Output, error) { return blockOut("不许"), nil }})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	feed, err := e.h.Subscribe(ctx, s.ID, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	rule := faults.loseCommitReplyWhen("SET round=$2, phase=", 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(15 * time.Second)
	for {
		select {
		case fb := <-feed:
			if fb.Kind == "hook_blocked" && fb.Key == "feed.hookBlockedBecause" && fb.Args["reason"] == "不许" {
				if faults.hits(rule) != 1 {
					t.Fatalf("故障没注入到: %d", faults.hits(rule))
				}
				return
			}
		case <-deadline:
			t.Fatal("订阅方没有收到 blocked 反馈")
		}
	}
}

// 执行反馈里的消息带库里的写入时间: 控制台据此显示这一轮的用时, 零值会算出两千多年.
func TestFeedMessagesCarryTheStoredTime(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	feed, err := e.h.Subscribe(ctx, s.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(15 * time.Second)
	for seen := 0; seen < 2; { // 输入和回复
		select {
		case fb := <-feed:
			if fb.Kind != "message" {
				continue
			}
			if fb.Message.CreatedAt.IsZero() {
				t.Fatalf("消息 #%d 没有写入时间", fb.Message.Seq)
			}
			seen++
		case <-deadline:
			t.Fatalf("只收到 %d 条消息", seen)
		}
	}
}

// retryAt 是 streamingModel 第一次尝试失败后说的再试时间.
var retryAt = time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)

// streamingModel 先报一次失败后在等重试, 再在回复之前依次流出思考, 正文与工具调用参数的增量.
type streamingModel struct{ scriptModel }

func (m *streamingModel) Stream(_ context.Context, req loop.Request, ev func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	for _, e := range []loop.Event{{Kind: "retry", Retry: &loop.Retry{Attempt: 1, Max: 10, At: retryAt, Error: "502 Bad Gateway"}},
		{Kind: "thinking", Text: "想"}, {Kind: "text", Text: "写"}, {Kind: "tool_input", Name: "Write", Text: `{"p"`}} {
		if err := ev(e); err != nil {
			return loop.Reply{}, err
		}
	}
	return text("写"), nil
}

// 流式增量都推给订阅方: 思考带 thinking, 正文不带标记, 工具调用参数带工具名 (控制台据此显示进度与输出量); 模型调用失败后在等重试时
// 推一条 retry (第几次, 至多几次, 何时再试, 原因), 控制台据此显示进行中的调用在第几次重试.
func TestStreamingDeltasReachTheFeedTaggedByKind(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &streamingModel{}, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	feed, err := e.h.Subscribe(ctx, s.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	var got []Feedback
	var retry *CallRetry
	deadline := time.After(15 * time.Second)
	for len(got) < 3 {
		select {
		case fb := <-feed:
			if fb.Kind == "retry" && len(got) == 0 {
				retry = fb.Retry
			}
			if fb.Kind == "delta" {
				got = append(got, fb)
			}
		case <-deadline:
			t.Fatalf("只收到 %d 个增量: %+v", len(got), got)
		}
	}
	if retry == nil || *retry != (CallRetry{Attempt: 1, Max: 10, At: retryAt, Error: "502 Bad Gateway"}) {
		t.Fatalf("增量之前推了在等重试: %+v", retry)
	}
	want := []Feedback{
		{Kind: "delta", SessionID: s.ID, Delta: "想", Thinking: true},
		{Kind: "delta", SessionID: s.ID, Delta: "写"},
		{Kind: "delta", SessionID: s.ID, Delta: `{"p"`, Tool: "Write"},
	}
	for i := range want {
		if got[i].Delta != want[i].Delta || got[i].Thinking != want[i].Thinking || got[i].Tool != want[i].Tool || got[i].SessionID != s.ID {
			t.Fatalf("增量 %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// 会话列表返回满足过滤条件的总数 (不受 limit / offset 影响), 支持按顶层会话 (root_session_id) 过滤: 含它自己和整棵子树.
func TestSessionListHasATotalAndFiltersByRoot(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(kid)"), mkRole("kid"))
	ctx := context.Background()
	mk := func() *session.Session {
		s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
		return s
	}
	a, b := mk(), mk()
	var kidsOfA []int64
	for i := 0; i < 3; i++ {
		c := &session.Session{WorkspaceID: 1, ParentSessionID: &a.ID, Depth: 1, Role: "kid", Status: session.Stopped}
		if err := e.st.CreateSession(ctx, c); err != nil {
			t.Fatal(err)
		}
		kidsOfA = append(kidsOfA, c.ID)
	}
	grand := &session.Session{WorkspaceID: 1, ParentSessionID: &kidsOfA[0], Depth: 2, Role: "kid", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, grand); err != nil {
		t.Fatal(err)
	}
	tree := ListFilter{RootSessionID: a.ID}
	if n, err := e.h.CountSessions(ctx, tree); err != nil || n != 5 { // a, 三个子会话, 一个孙会话
		t.Fatalf("a 这棵树 5 个会话: %d, %v", n, err)
	}
	page, err := e.h.Sessions(ctx, ListFilter{RootSessionID: a.ID, Limit: 2, Offset: 1})
	if err != nil || len(page) != 2 {
		t.Fatalf("分页: %d, %v", len(page), err)
	}
	if n, _ := e.h.CountSessions(ctx, ListFilter{RootSessionID: a.ID, Limit: 2, Offset: 1}); n != 5 {
		t.Fatalf("总数不受 limit / offset 影响: %d", n)
	}
	for _, s := range page {
		if s.RootSessionID != a.ID {
			t.Fatalf("只含 a 这棵树: %+v", s)
		}
	}
	if n, _ := e.h.CountSessions(ctx, ListFilter{RootSessionID: b.ID}); n != 1 {
		t.Fatalf("b 只有它自己: %d", n)
	}
	if n, _ := e.h.CountSessions(ctx, ListFilter{WorkspaceID: 1, TopLevel: true}); n != 2 {
		t.Fatalf("顶层会话 2 个: %d", n)
	}
}

// 会话列表一次最多 500 条: 请求更多的取上限 (不是回落到缺省 100).
func TestSessionListLimitAboveTheCapIsClampedToTheCap(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	_, _ = e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	for i := 0; i < store.MaxListLimit+10; i++ {
		if err := e.st.CreateSession(ctx, &session.Session{WorkspaceID: 1, Role: "chat", Status: session.Stopped}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := e.h.Sessions(ctx, ListFilter{Limit: 100000})
	if err != nil || len(list) != store.MaxListLimit {
		t.Fatalf("超过上限的取上限: %d, %v", len(list), err)
	}
	if list, _ := e.h.Sessions(ctx, ListFilter{}); len(list) != 100 {
		t.Fatalf("没给 limit 用缺省: %d", len(list))
	}
}

// 一轮的回复从这一轮第一条消息往后找: Stop 被阻止之后追加的提示, 或挂起之前说的话, 都不会让它找不到.
func TestRoundReplyReachesBackToTheStartOfTheRound(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	add := func(seq int, role, kind, parts string) {
		t.Helper()
		if err := e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: seq, Role: role, Kind: kind, Parts: json.RawMessage(parts)}); err != nil {
			t.Fatal(err)
		}
	}
	add(0, "user", "input", `[{"type":"text","text":"round 1"}]`)
	add(1, "assistant", "", `[{"type":"text","text":"PREVIOUS ROUND"}]`)
	pastRound(t, db, s.ID, 1, 0, 1, "natural")
	if _, err := inTx(e.st, func(tx *store.Tx) (int, error) { return tx.BeginRound(ctx, s.ID, time.Now().Add(time.Hour)) }); err != nil {
		t.Fatal(err)
	}
	add(2, "user", "input", `[{"type":"text","text":"round 2"}]`)
	if got := e.reply(mustSession(t, e, s.ID)); got != "" {
		t.Fatalf("这一轮还没有回复, 不该取到上一轮的: %q", got)
	}
	add(3, "assistant", "", `[{"type":"text","text":"BEFORE SUSPEND"},{"type":"tool_call","tool_use_id":"t","name":"SessionSpawn","input":{}}]`)
	add(4, "user", "", `[{"type":"tool_result","tool_use_id":"t","output":"r"}]`)
	add(5, "assistant", "", `[{"type":"text","text":""}]`)
	add(6, "user", "synthetic", `[{"type":"text","text":"Stop hook 阻止了结束, 请继续."}]`)
	add(7, "assistant", "", `[{"type":"text","text":" "}]`)
	if got := e.reply(mustSession(t, e, s.ID)); got != "BEFORE SUSPEND" {
		t.Fatalf("应取到挂起之前 / Stop 被阻止之前说的话: %q", got)
	}
}

// 取回复不受"后面一长串只有工具调用的助手消息"影响.
func TestRoundReplySurvivesALongRunOfToolOnlyMessages(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if _, err := inTx(e.st, func(tx *store.Tx) (int, error) { return tx.BeginRound(ctx, s.ID, time.Now().Add(time.Hour)) }); err != nil {
		t.Fatal(err)
	}
	add := func(seq int, role, parts string) {
		if err := e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: seq, Role: role, Parts: json.RawMessage(parts)}); err != nil {
			t.Fatal(err)
		}
	}
	add(0, "user", `[{"type":"text","text":"go"}]`)
	add(1, "assistant", `[{"type":"text","text":"EARLY WORDS"},{"type":"tool_call","tool_use_id":"t","name":"Read","input":{}}]`)
	for i := 2; i < 70; i += 2 { // 远多于 20 条, 只有工具调用的助手消息
		add(i, "user", `[{"type":"tool_result","tool_use_id":"t","output":"r"}]`)
		add(i+1, "assistant", `[{"type":"tool_call","tool_use_id":"t","name":"Read","input":{}}]`)
	}
	if got := e.reply(mustSession(t, e, s.ID)); got != "EARLY WORDS" {
		t.Fatalf("应取到这一轮最后一条有文字的助手消息: %q", got)
	}
}

// 回包丢失之后重试时这一轮已经结束,会话不再是运行中: 结束的事实与投递给父会话的结果都已落库, 但提交之后的对外动作 (叫醒父会话) 没做 ——
// 重试要识别"已结束"并补做, 父会话才会处理这份结果.
func TestFinishRoundStillWakesTheParentWhenTheCommitReplyIsLost(t *testing.T) {
	db, faults := openFaultDB(t)
	gate := make(chan struct{})
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "parent" && step == 0:
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow"}`), nil
		case r == "parent":
			return text("parent noted"), nil
		}
		select {
		case <-gate:
			return text("child done"), nil
		case <-ctx.Done():
			return loop.Reply{}, ctx.Err()
		}
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	defer closeOnce(gate)
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, p.ID, 1) // 父会话派生了后台子会话, 自己先结束
	rule := faults.loseCommitReplyWhen("SET round=$2, phase=", 1)
	closeOnce(gate)
	e.waitRoundsDone(t, p.ID, 2) // 子会话的结果作为完成通知开了父会话的第二轮 (得有人叫醒它)
	if faults.hits(rule) != 1 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	if h := e.historyText(t, p.ID); strings.Count(h, "child done") != 1 {
		t.Fatalf("子会话的结果只该送达一次:\n%s", h)
	}
}
