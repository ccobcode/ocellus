package harness

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 压缩上下文之后, 计划重新放回上下文.
func TestPlanIsReinjectedAfterCompaction(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat"})
	if err := e.st.CreateStep(context.Background(), &session.Step{SessionID: s.ID, Subject: "核对接口文档"}); err != nil {
		t.Fatal(err)
	}
	parts := stepsContext{st: e.st}.plan(context.Background(), &Occasion{Moment: ContextReset, Session: s}).Parts
	if got, _ := reminderText(parts[0].Text); !strings.Contains(got, "核对接口文档") || !strings.Contains(got, "compacted") {
		t.Fatalf("plan = %+v", parts)
	}
}

// 压缩不是一轮的结束: 清单全部 completed 也保留.
func TestCompletedPlanIsPreservedByManualCompaction(t *testing.T) {
	ctx := context.Background()
	e, _ := newEnvFull(t, openDB(t), okModel("<summary>Conversation summary</summary>"), Config{}, nil, mkRole("planner"))
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "planner", Input: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "done", Status: session.StepCompleted}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Compact(ctx, s.ID, "preserve the plan"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "manual compaction finished", func() bool {
		ss, err := e.st.Session(ctx, s.ID)
		return err == nil && ss.Phase == session.PhaseNone && count(e.eventKinds(t, s.ID), "PostCompact") == 1
	})
	if ss := mustSession(t, e, s.ID); ss.Round != 1 {
		t.Fatalf("compaction advanced the round: %+v", ss)
	}
	if steps, err := e.st.Steps(ctx, s.ID); err != nil || len(steps) != 1 || steps[0].Status != session.StepCompleted {
		t.Fatalf("compaction cleared a completed plan: %+v %v", steps, err)
	}
}

// PreCompact / PostCompact 与压缩落库的状态变化 (摘要消息) 写在同一个事务里 (同 Stop / SubagentStart / SessionStart): 压缩发生了, 两条事件都在,
// 先 Pre 后 Post, 并且是同一个事务写的 —— 三行的 created_at 取的是事务开始时刻 (now()), 同一个事务里写的必然相同; 事件在事务之外单独写就会不同.
func TestCompactionEventsAreWrittenWithTheCompactionItself(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, compactingModel(nil), Config{}, nil, mkRole("chat", "StepList"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	if msgs, pre, post := compactionCount(t, db, s.ID); msgs != 1 || pre != 1 || post != 1 {
		t.Fatalf("压缩一次: 摘要消息 %d, PreCompact %d, PostCompact %d", msgs, pre, post)
	}
	var preID, postID int64
	_ = db.QueryRow(`SELECT id FROM agent_events WHERE session_id=$1 AND kind='PreCompact'`, s.ID).Scan(&preID)
	_ = db.QueryRow(`SELECT id FROM agent_events WHERE session_id=$1 AND kind='PostCompact'`, s.ID).Scan(&postID)
	if preID == 0 || postID <= preID {
		t.Fatalf("先 PreCompact 后 PostCompact: %d %d", preID, postID)
	}
	var sameTx bool
	if err := db.QueryRow(`
SELECT count(DISTINCT t) = 1 FROM (
  SELECT created_at AS t FROM agent_messages WHERE session_id=$1 AND parts::text LIKE '%"compaction"%'
  UNION ALL SELECT created_at FROM agent_events WHERE session_id=$1 AND kind IN ('PreCompact','PostCompact')) x`, s.ID).Scan(&sameTx); err != nil || !sameTx {
		t.Fatalf("摘要消息与两条事件是同一个事务写的 (created_at 相同): %v %v", sameTx, err)
	}
}

// PreCompact 被 hook 阻止: 不压缩, 也就没有这件事实 —— 没有摘要消息, 没有 PreCompact / PostCompact 事件 (同被阻止的 Stop 不留事件).
func TestABlockedPreCompactWritesNeitherTheCompactionNorTheEvents(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, compactingModel(nil), Config{}, nil, mkRole("chat", "StepList"))
	var seen atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "no-compact", Event: hook.PreCompact, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		seen.Add(1)
		return blockOut("不许压缩"), nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	if seen.Load() != 1 {
		t.Fatalf("hook 被调用了: %d", seen.Load())
	}
	if msgs, pre, post := compactionCount(t, db, s.ID); msgs != 0 || pre != 0 || post != 0 {
		t.Fatalf("被阻止: 没有压缩, 没有事件: 摘要消息 %d, PreCompact %d, PostCompact %d", msgs, pre, post)
	}
}

// 摘要消息写不进去时, 事件也不留 (同一个事务): 不会出现 "压缩没发生而事件说它发生了".
func TestNoCompactionEventsWhenTheSummaryMessageCannotBeWritten(t *testing.T) {
	db, faults := openFaultDB(t)
	gate := make(chan struct{})
	var summaries atomic.Int32
	e, _ := newEnvFull(t, db, compactingModelCounting(gate, &summaries), Config{}, nil, mkRole("chat", "StepList"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	// 压缩之前这一轮会写三条消息 (用户输入, 助手的工具调用, 工具结果): 放过它们, 第四条 —— 压缩的摘要消息 —— 写失败.
	rule := faults.failAfter("INSERT INTO agent_messages", 3, 1)
	close(gate)
	e.waitRoundsDone(t, s.ID, 1)
	if faults.hits(rule) != 1 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	// 确实进入了压缩: 向模型要过摘要 (落在更早的插入上的话压缩根本没开始, 下面的 "没有摘要, 没有事件" 是空话).
	if summaries.Load() != 1 {
		t.Fatalf("故障应落在摘要消息的插入上, 压缩要走到向模型要摘要这一步: 摘要请求 %d 次", summaries.Load())
	}
	if msgs, pre, post := compactionCount(t, db, s.ID); msgs != 0 || pre != 0 || post != 0 {
		t.Fatalf("摘要消息写不进去, 事件也不留: 摘要消息 %d, PreCompact %d, PostCompact %d", msgs, pre, post)
	}
}

// 事件写不进去时, 压缩的落库也整个回滚 (同一个事务): 不会压缩了而事件丢了.
func TestCompactionIsNotPersistedWithoutItsEvents(t *testing.T) {
	db, faults := openFaultDB(t)
	gate := make(chan struct{})
	e, _ := newEnvFull(t, db, compactingModel(gate), Config{}, nil, mkRole("chat", "StepList"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"}) // 创建时的 SessionStart 事件已经写好
	rule := faults.fail("INSERT INTO agent_events", 1)                                      // 压缩事务里第一条事件写失败
	close(gate)
	e.waitRoundsDone(t, s.ID, 1)
	if faults.hits(rule) != 1 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	if msgs, pre, post := compactionCount(t, db, s.ID); msgs != 0 || pre != 0 || post != 0 {
		t.Fatalf("事件写不进去, 压缩也不落库: 摘要消息 %d, PreCompact %d, PostCompact %d", msgs, pre, post)
	}
}

// 纯聊天的会话一轮只调一次模型: 压缩的判断跨轮 —— 下一轮开头取压缩之后历史里最后一条助手消息记下的输入 token 数, 据此压缩 (否则永远达不到阈值).
func TestAChatSessionIsCompactedAtTheStartOfTheRoundAfterItCrossedTheThreshold(t *testing.T) {
	db := openDB(t)
	var summaries, turns atomic.Int32
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if isSummaryRequest(req) {
			summaries.Add(1)
			return text("<summary>之前聊了点事</summary>"), nil
		}
		rep := text(fmt.Sprintf("reply %d", turns.Add(1)))
		rep.Usage = loop.Usage{Input: 1_000}
		if turns.Load() == 1 {
			rep.Usage = loop.Usage{Input: 190_000}
		}
		return rep, nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	pre, post := countHooks(e.h)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	e.waitRoundsDone(t, s.ID, 1)
	if msgs, _, _ := compactionCount(t, db, s.ID); msgs != 0 || summaries.Load() != 0 || pre.Load() != 0 {
		t.Fatalf("第一轮还没超过阈值, 不压缩: 摘要消息 %d, 摘要请求 %d, PreCompact %d", msgs, summaries.Load(), pre.Load())
	}

	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	got := e.waitRoundsDone(t, s.ID, 2)
	if msgs, evPre, evPost := compactionCount(t, db, s.ID); msgs != 1 || evPre != 1 || evPost != 1 || summaries.Load() != 1 || pre.Load() != 1 || post.Load() != 1 {
		t.Fatalf("第二轮开头压缩一次: 摘要消息 %d, PreCompact 事件 %d, PostCompact 事件 %d, 摘要请求 %d, hook %d/%d",
			msgs, evPre, evPost, summaries.Load(), pre.Load(), post.Load())
	}
	if e.reply(got) != "reply 2" {
		t.Fatalf("压缩之后第二轮照常回复: %+v", got)
	}

	if err := e.h.Send(ctx, s.ID, SendParams{Text: "three"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 3)
	if msgs, _, _ := compactionCount(t, db, s.ID); msgs != 1 || summaries.Load() != 1 {
		t.Fatalf("压缩之后没超过阈值, 第三轮不再压缩: 摘要消息 %d, 摘要请求 %d", msgs, summaries.Load())
	}
}

// 挂起续跑同样带着挂起之前最近一次调用的输入 token 数: 续跑的第一次模型调用之前压缩.
func TestASuspendedRoundIsCompactedWhenItResumes(t *testing.T) {
	db := openDB(t)
	var summaries, turns atomic.Int32
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "child":
			return text("child result"), nil
		case isSummaryRequest(req):
			summaries.Add(1)
			return text("<summary>之前派生了一个子会话</summary>"), nil
		case turns.Add(1) == 1:
			rep := call("a", "SessionSpawn", `{"description":"d","prompt":"go","role":"child","run_in_background":false}`)
			rep.Usage = loop.Usage{Input: 190_000}
			return rep, nil
		}
		return text("resumed"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	pre, post := countHooks(e.h)
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)

	if e.reply(got) != "resumed" {
		t.Fatalf("压缩之后续跑照常结束: %+v", got)
	}
	if msgs, evPre, evPost := compactionCount(t, db, s.ID); msgs != 1 || evPre != 1 || evPost != 1 || summaries.Load() != 1 || pre.Load() != 1 || post.Load() != 1 {
		t.Fatalf("续跑时压缩一次: 摘要消息 %d, PreCompact 事件 %d, PostCompact 事件 %d, 摘要请求 %d, hook %d/%d",
			msgs, evPre, evPost, summaries.Load(), pre.Load(), post.Load())
	}
}

func isSummaryRequest(req loop.Request) bool {
	for _, p := range req.Messages[len(req.Messages)-1].Parts {
		if p.Type == "text" && strings.Contains(p.Text, "compact the conversation above") {
			return true
		}
	}
	return false
}

// countHooks 在 PreCompact / PostCompact 上各挂一个只计数的 hook.
func countHooks(h *Harness) (pre, post *atomic.Int32) {
	pre, post = new(atomic.Int32), new(atomic.Int32)
	h.RegisterHook(hook.Hook{Name: "count-pre", Event: hook.PreCompact, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		pre.Add(1)
		return hook.Output{}, nil
	}})
	h.RegisterHook(hook.Hook{Name: "count-post", Event: hook.PostCompact, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		post.Add(1)
		return hook.Output{}, nil
	}})
	return pre, post
}
