package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// ---- SubagentStart / SessionStart ----

func TestSubagentStartFiresAndOnlyTopLevelGetsSessionStart(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var subStops, otherStops, sessionStarts atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "sub-start", Event: hook.SubagentStart, Matcher: "child",
		Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			// 在父会话上触发 (同 Claude Code): session_id 是父会话, agent_id 与 agent_type 是子会话
			if in.AgentType != "child" || in.AgentID == 0 || in.SessionID == in.AgentID || in.Cwd == "" {
				return hook.Output{}, fmt.Errorf("SubagentStart 输入不对: %+v", in)
			}
			if c, err := e.h.Session(context.Background(), in.AgentID); err != nil || c.ParentSessionID == nil || *c.ParentSessionID != in.SessionID {
				return hook.Output{}, fmt.Errorf("agent_id is the child of session_id: %+v %v", c, err)
			}
			return contextOut(hook.SubagentStart, "EXTRA-CTX-FOR-CHILD"), nil
		}})
	e.h.RegisterHook(hook.Hook{Name: "sub-stop", Event: hook.SubagentStop, Matcher: "child",
		Handle: func(context.Context, hook.Input) (hook.Output, error) { subStops.Add(1); return hook.Output{}, nil }})
	e.h.RegisterHook(hook.Hook{Name: "sub-stop-other", Event: hook.SubagentStop, Matcher: "nobody",
		Handle: func(context.Context, hook.Input) (hook.Output, error) { otherStops.Add(1); return hook.Output{}, nil }})
	e.h.RegisterHook(hook.Hook{Name: "session-start", Event: hook.SessionStart,
		Handle: func(context.Context, hook.Input) (hook.Output, error) {
			sessionStarts.Add(1)
			return hook.Output{}, nil
		}})

	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	k := e.eventKinds(t, 0)
	if count(k, "SessionStart") != 1 || count(k, "SubagentStart") != 1 || count(k, "SubagentStop:natural") != 1 || count(k, "Stop:natural") != 1 {
		t.Fatalf("事件 = %v", k)
	}
	if sessionStarts.Load() != 1 {
		t.Fatalf("SessionStart 只给顶层会话 (子会话创建只触发 SubagentStart): %d", sessionStarts.Load())
	}
	if subStops.Load() != 1 || otherStops.Load() != 0 {
		t.Fatalf("SubagentStop 按 Role name 匹配: 匹配的 %d 次, 不匹配的 %d 次", subStops.Load(), otherStops.Load())
	}
	kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if h := e.historyText(t, kids[0].ID); !strings.Contains(h, "EXTRA-CTX-FOR-CHILD") {
		t.Fatalf("SubagentStart 追加的上下文应给到子会话:\n%s", h)
	}
}

// ---- Stop 事件恰好一次 ----

func TestStopFiresExactlyOneStopEventAndDeliversOnce(t *testing.T) {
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

	if err := e.h.Stop(context.Background(), child); err != nil {
		t.Fatal(err)
	}
	// 被停的子会话: 父会话照常收到一个"已停止"的结果 (作为完成通知, 开出第二轮).
	e.waitRoundsDone(t, s.ID, 2)
	// 再 stop 一次: 已经停了, 什么也不做 —— 不重复触发事件, 不重复投递.
	if err := e.h.Stop(context.Background(), child); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	k := e.eventKinds(t, child)
	if count(k, "SubagentStop:stop") != 1 || count(k, "SubagentStop:natural") != 0 {
		t.Fatalf("子会话应恰好一个 Stop 报告: %v", k)
	}
	if p, _ := e.h.Session(context.Background(), s.ID); roundsDone(p) != 2 {
		t.Fatalf("父会话只该收到一次结果: %+v", p)
	}
}

// 运行超时到点时在等的轮: 触发 Stop (原因 timeout), 标为不完整.
func TestTimeoutOnSuspendedRoundFiresStop(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("wait")}
	parent := &role.Role{Name: "parent", Prompt: "ROLE:parent", Tools: []string{"SessionSpawn(child)"}, MaxTurns: 20, RoundTimeout: 400 * time.Millisecond}
	e, _ := newEnvFull(t, db, bp, Config{}, nil, parent, mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "timeout" {
		t.Fatalf("超时之后 = %+v", got)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:timeout") != 1 {
		t.Fatalf("挂起的轮超时也要触发 Stop: %v", k)
	}
}

// ---- 匹配到的 hook 并行调用, 结果按注册顺序合并 ----

func TestHookResultsAreMergedByTheRuntime(t *testing.T) {
	newH := func() *Harness {
		h, err := newSubscribed(Deps{Catalog: testCatalog{}, Workspaces: testWorkspaces{}})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	in := hook.Input{HookEventName: hook.PreToolUse, ToolName: "Read", ToolInput: json.RawMessage(`{"a":1}`)}

	t.Run("每个都拿原始输入, 改写后写者胜, 出错放行且只执行一次", func(t *testing.T) {
		h := newH()
		var mu sync.Mutex
		var seen []string
		var h3calls atomic.Int32
		record := func(s string) {
			mu.Lock()
			seen = append(seen, s)
			mu.Unlock()
		}
		h.RegisterHook(hook.Hook{Name: "rewrite", Event: hook.PreToolUse, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			record("rewrite:" + string(in.ToolInput))
			return hook.Output{Specific: &hook.Specific{UpdatedInput: json.RawMessage(`{"a":2}`)}}, nil
		}})
		h.RegisterHook(hook.Hook{Name: "errors", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			h3calls.Add(1)
			return hook.Output{}, errors.New("boom")
		}})
		h.RegisterHook(hook.Hook{Name: "rewrite-later", Event: hook.PreToolUse, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			record("later:" + string(in.ToolInput))
			return hook.Output{Specific: &hook.Specific{UpdatedInput: json.RawMessage(`{"a":3}`)}}, nil
		}})
		out := h.fire(context.Background(), in)
		slices.Sort(seen)
		if strings.Join(seen, ",") != `later:{"a":1},rewrite:{"a":1}` {
			t.Fatalf("every hook sees the original input: %v", seen)
		}
		if string(out.Specific.UpdatedInput) != `{"a":3}` || h3calls.Load() != 1 {
			t.Fatalf("out = %+v, h3calls = %d", out.Specific, h3calls.Load())
		}
	})

	t.Run("上下文按顺序累加 (UserPromptSubmit), 出错的处理器不影响后面的", func(t *testing.T) {
		h := newH()
		ups := hook.Input{HookEventName: hook.UserPromptSubmit, Prompt: "p"}
		for i, c := range []string{"c1", "c2"} {
			c := c
			h.RegisterHook(hook.Hook{Name: "ctx" + strconv.Itoa(i), Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
				return contextOut(hook.UserPromptSubmit, c), nil
			}})
		}
		h.RegisterHook(hook.Hook{Name: "errors", Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return hook.Output{}, errors.New("boom")
		}})
		h.RegisterHook(hook.Hook{Name: "c4", Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return contextOut(hook.UserPromptSubmit, "c4"), nil
		}})
		if out := h.fire(context.Background(), ups); out.Specific == nil || out.Specific.AdditionalContext != "c1\nc2\nc4" {
			t.Fatalf("out = %+v", out.Specific)
		}
	})

	t.Run("拒绝胜过改写, 不短路", func(t *testing.T) {
		h := newH()
		var after atomic.Int32
		h.RegisterHook(hook.Hook{Name: "rewrite", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return hook.Output{Specific: &hook.Specific{UpdatedInput: json.RawMessage(`{"a":3}`)}}, nil
		}})
		h.RegisterHook(hook.Hook{Name: "deny", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return denyOut("no"), nil
		}})
		h.RegisterHook(hook.Hook{Name: "after", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			after.Add(1)
			return hook.Output{}, nil
		}})
		out := h.fire(context.Background(), in)
		if !denied(out) || out.Specific.PermissionDecisionReason != "no" || after.Load() != 1 {
			t.Fatalf("out = %+v, after = %d", out.Specific, after.Load())
		}
		lh := loopHooks{h: h, s: &session.Session{ID: 1, RootSessionID: 1}}
		if d := lh.PreToolUse(context.Background(), loop.ToolCall{ID: "x", Name: "Read", Input: in.ToolInput}); d.Decision != loop.DecisionDeny || d.Reason != "no" {
			t.Fatalf("the loop sees the deny: %+v", d)
		}
	})

	// 决策按事件约束 (同 Claude Code 的决策表): 事件不认的决策被忽略.
	t.Run("PreToolUse 收 continue:false 与追加上下文, block 不是它的决策", func(t *testing.T) {
		h := newH()
		no := false
		h.RegisterHook(hook.Hook{Name: "stop", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return hook.Output{Continue: &no, StopReason: "x"}, nil
		}})
		h.RegisterHook(hook.Hook{Name: "block", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return blockOut("not a deny"), nil
		}})
		h.RegisterHook(hook.Hook{Name: "ctx", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return contextOut(hook.PreToolUse, "kept"), nil
		}})
		out := h.fire(context.Background(), in)
		if !out.Stopped() || out.Blocked() || denied(out) || out.Specific.AdditionalContext != "kept" {
			t.Fatalf("out = %+v, %+v", out, out.Specific)
		}
		lh := loopHooks{h: h, s: &session.Session{ID: 1, RootSessionID: 1}}
		if d := lh.PreToolUse(context.Background(), loop.ToolCall{ID: "x", Name: "Read"}); d.Decision != loop.DecisionAllow || d.Stop != "x" || d.Context != "kept" {
			t.Fatalf("PreToolUse decision: %+v", d)
		}
	})

	t.Run("PostToolUse 的 block 不是反馈; Stop 的 block 与 PostToolBatch 的停止 loop 照常生效", func(t *testing.T) {
		h := newH()
		h.RegisterHook(hook.Hook{Name: "post", Event: hook.PostToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return blockOut("feedback?"), nil
		}})
		lh := loopHooks{h: h, s: &session.Session{ID: 1, RootSessionID: 1}}
		if o := lh.PostToolUse(context.Background(), loop.ToolCall{ID: "x", Name: "Read"}, loop.ToolResult{Output: "ok"}); o.Feedback != "" {
			t.Fatalf("PostToolUse 的 block 不该变成反馈: %+v", o)
		}
		h.RegisterHook(hook.Hook{Name: "stopblock", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return blockOut("keep going"), nil
		}})
		if out := h.fire(context.Background(), hook.Input{HookEventName: hook.Stop}); !out.Blocked() {
			t.Fatalf("Stop 上的 block 是合法决策: %+v", out)
		}
		no := false
		h.RegisterHook(hook.Hook{Name: "batchstop", Event: hook.PostToolBatch, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return hook.Output{Continue: &no, StopReason: "enough"}, nil
		}})
		if o := lh.PostToolBatch(context.Background(), nil); o.Stop != "enough" {
			t.Fatalf("PostToolBatch 的停止 loop 应生效: %+v", o)
		}
		h.RegisterHook(hook.Hook{Name: "sf", Event: hook.StopFailure, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return blockOut("no effect"), nil
		}})
		if out := h.fire(context.Background(), hook.Input{HookEventName: hook.StopFailure}); out.Blocked() {
			t.Fatalf("StopFailure 仅通知: %+v", out)
		}
	})

	t.Run("PostToolUseFailure 不接受替换结果; SessionStart 按 source 匹配", func(t *testing.T) {
		h := newH()
		repl := "replaced"
		h.RegisterHook(hook.Hook{Name: "fail", Event: hook.PostToolUseFailure, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return hook.Output{Specific: &hook.Specific{UpdatedToolOutput: &repl}}, nil
		}})
		lh := loopHooks{h: h, s: &session.Session{ID: 1, RootSessionID: 1}}
		o := lh.PostToolUse(context.Background(), loop.ToolCall{ID: "x", Name: "Read"}, loop.ToolResult{Output: "boom", IsError: true})
		if o.UpdatedOutput != nil {
			t.Fatalf("PostToolUseFailure 不该能替换结果: %+v", o)
		}
		var started atomic.Int32
		h.RegisterHook(hook.Hook{Name: "ss", Event: hook.SessionStart, Matcher: "resume", Handle: func(context.Context, hook.Input) (hook.Output, error) {
			started.Add(1)
			return hook.Output{}, nil
		}})
		h.fire(context.Background(), hook.Input{HookEventName: hook.SessionStart, Source: "startup"})
		if started.Load() != 0 {
			t.Fatalf("SessionStart matches on source")
		}
	})
}

// stopOne 读会话时加锁: 在途的提交做完才读到. 别处刚把它停完 (还没提交时读到的是旧状态), 这里不能据旧状态占触发权,再触发一次 Stop hook.
func TestStopOneReadsTheSessionUnderTheRowLockBeforeFiringTheHook(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	var fired atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "count", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		fired.Add(1)
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `stop_kind='stop', stop_reason='stop'`)
	cur := mustSession(t, e, s.ID)
	// 另一个事务已经把它停完, 还没提交.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE agent_sessions SET status='stopped', phase='none', stop_kind='', stop_reason='' WHERE id=$1`, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE agent_rounds SET ended_at=now(), end_reason='stop' WHERE session_id=$1 AND round=1`, s.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- e.h.stopOne(ctx, cur, stopCmd{root: cur.ID, run: stopRun(session.StopKindStop, loop.EndStop)})
	}()
	time.Sleep(300 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if fired.Load() != 0 {
		t.Fatalf("别处已经把它停完了, 不该再触发 Stop hook: %d 次", fired.Load())
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 0 {
		t.Fatalf("也不该再写 Stop 事件: %v", k)
	}
}

// 子会话还有没停的 (stop 等这个会话的单元退出期间派生的, 快照里没有它): 触发 hook 之前就发现, 返回 ErrSubtreeActive, 不占触发权也不触发 hook;
// 先停子会话, 父会话的 Stop 事件在它的 SubagentStop 之后.
func TestStopDoesNotFireTheParentsHookWhileAChildIsStillAlive(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var parentStops, kidStops atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "p", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) { parentStops.Add(1); return hook.Output{}, nil }})
	e.h.RegisterHook(hook.Hook{Name: "c", Event: hook.SubagentStop, Handle: func(context.Context, hook.Input) (hook.Output, error) { kidStops.Add(1); return hook.Output{}, nil }})
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	kid := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Running}
	if err := e.st.CreateSession(ctx, kid); err != nil {
		t.Fatal(err)
	}
	putInRound(t, db, p.ID, 1, 0, session.PhaseRunning, `stop_kind='stop', stop_reason='stop'`)
	cur := mustSession(t, e, p.ID)
	if err := e.h.stopOne(ctx, cur, stopCmd{root: cur.ID, run: stopRun(session.StopKindStop, loop.EndStop)}); !errors.Is(err, store.ErrSubtreeActive) {
		t.Fatalf("子会话还活着: %v", err)
	}
	if parentStops.Load() != 0 {
		t.Fatalf("不该先触发父会话的 Stop hook: %d", parentStops.Load())
	}
	// 整棵树停下来: 子会话先, 父会话后, 各一次.
	if err := e.h.Stop(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if parentStops.Load() != 1 || kidStops.Load() != 1 {
		t.Fatalf("各触发一次: 父 %d 子 %d", parentStops.Load(), kidStops.Load())
	}
	var idKid, idP int64
	_ = db.QueryRow(`SELECT id FROM agent_events WHERE kind='SubagentStop' AND payload->>'agent_id'=$1::bigint::text`, kid.ID).Scan(&idKid)
	_ = db.QueryRow(`SELECT id FROM agent_events WHERE session_id=$1 AND kind='Stop'`, p.ID).Scan(&idP)
	if idKid == 0 || idKid > idP {
		t.Fatalf("子会话的 SubagentStop (%d) 先于父会话的 Stop (%d)", idKid, idP)
	}
}

func TestStopEventsAndHookInputsCarryOnlyClaudeCodeFields(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var mu sync.Mutex
	raw := map[hook.Event][][]byte{}
	for _, ev := range []hook.Event{hook.Stop, hook.SubagentStop, hook.SubagentStart} {
		ev := ev
		e.h.RegisterHook(hook.Hook{Name: "rec-" + string(ev), Event: ev, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			b, _ := json.Marshal(in)
			mu.Lock()
			raw[ev] = append(raw[ev], b)
			mu.Unlock()
			return hook.Output{}, nil
		}})
	}
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	got := e.waitRoundsDone(t, s.ID, 1)
	// 子会话交回父会话的结果不受影响.
	if !strings.Contains(e.reply(got), "parent saw: ") || !strings.Contains(e.reply(got), "child result") {
		t.Fatalf("子会话的结果应照常交给父会话: %q", e.reply(got))
	}
	// hook 输入.
	mu.Lock()
	if len(raw[hook.Stop]) != 1 || len(raw[hook.SubagentStop]) != 1 || len(raw[hook.SubagentStart]) != 1 {
		mu.Unlock()
		t.Fatalf("hook 各触发一次: %d %d %d", len(raw[hook.Stop]), len(raw[hook.SubagentStop]), len(raw[hook.SubagentStart]))
	}
	assertBasicEnd(t, "Stop 的 hook 输入", raw[hook.Stop][0], nil)
	assertBasicEnd(t, "SubagentStop 的 hook 输入", raw[hook.SubagentStop][0], nil)
	if m := payloadKeys(t, raw[hook.SubagentStart][0]); string(m["agent_type"]) != `"child"` {
		t.Fatalf("SubagentStart 的 agent_type = %s", m["agent_type"])
	}
	mu.Unlock()

	// 事件表里的 payload.
	evs, err := e.st.Events(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, ev := range evs {
		switch ev.Kind {
		case "Stop", "SubagentStop":
			assertBasicEnd(t, ev.Kind+" 事件", ev.Payload, nil)
			seen[ev.Kind]++
		case "SubagentStart":
			seen[ev.Kind]++
		}
	}
	if seen["Stop"] != 1 || seen["SubagentStop"] != 1 || seen["SubagentStart"] != 1 {
		t.Fatalf("事件 = %v", seen)
	}
}

// StopFailure 带错误类型与错误信息 (error, error_details), 不带回复; stop 收尾的 Stop 事件 (stopOne 里写的那一份) 也只有 Claude Code 的字段.
func TestStopFailureAndStopTerminatedEventsCarryNoReply(t *testing.T) {
	t.Run("api_error", func(t *testing.T) {
		db := openDB(t)
		m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
			return loop.Reply{}, errors.New("upstream exploded")
		}}
		e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
		var mu sync.Mutex
		var in hook.Input
		var fired int
		e.h.RegisterHook(hook.Hook{Name: "sf", Event: hook.StopFailure, Handle: func(_ context.Context, i hook.Input) (hook.Output, error) {
			mu.Lock()
			in, fired = i, fired+1
			mu.Unlock()
			return hook.Output{}, nil
		}})
		s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
		waitFor(t, "StopFailure 触发", func() bool { mu.Lock(); defer mu.Unlock(); return fired == 1 })
		mu.Lock()
		b, _ := json.Marshal(in)
		mu.Unlock()
		assertBasicEnd(t, "StopFailure 的 hook 输入", b, func(r string) bool { return strings.Contains(r, "upstream exploded") })
		if in.Error != hook.ErrorUnknown {
			t.Fatalf("an unclassified failure is unknown: %q", in.Error)
		}
		// hook 在写事件的事务之前触发: 等事件落库.
		var evs []session.Event
		waitFor(t, "StopFailure 事件写进日志", func() bool {
			evs, _ = e.st.Events(context.Background(), 1000)
			for _, ev := range evs {
				if ev.SessionID == s.ID && ev.Kind == "StopFailure" {
					return true
				}
			}
			return false
		})
		n := 0
		for _, ev := range evs {
			if ev.SessionID == s.ID && ev.Kind == "StopFailure" {
				assertBasicEnd(t, "StopFailure 事件", ev.Payload, func(r string) bool { return strings.Contains(r, "upstream exploded") })
				n++
			}
		}
		if n != 1 {
			t.Fatalf("StopFailure 事件 %d 条", n)
		}
	})
	t.Run("stop", func(t *testing.T) {
		db := openDB(t)
		started := make(chan struct{}, 1)
		m := &roleCtxModel{fn: func(ctx context.Context, _ string, _ loop.Request, _ int) (loop.Reply, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return loop.Reply{}, ctx.Err()
		}}
		e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
		var mu sync.Mutex
		var raws [][]byte
		e.h.RegisterHook(hook.Hook{Name: "rec", Event: hook.Stop, Handle: func(_ context.Context, i hook.Input) (hook.Output, error) {
			b, _ := json.Marshal(i)
			mu.Lock()
			raws = append(raws, b)
			mu.Unlock()
			return hook.Output{}, nil
		}})
		s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
		<-started
		if err := e.h.Stop(context.Background(), s.ID); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		if len(raws) != 1 {
			mu.Unlock()
			t.Fatalf("Stop hook %d 次", len(raws))
		}
		assertBasicEnd(t, "stop 收尾的 hook 输入", raws[0], nil)
		mu.Unlock()
		evs, _ := e.st.Events(context.Background(), 1000)
		n := 0
		for _, ev := range evs {
			if ev.SessionID == s.ID && ev.Kind == "Stop" {
				assertBasicEnd(t, "stop 收尾的事件", ev.Payload, nil)
				n++
			}
		}
		if n != 1 {
			t.Fatalf("Stop 事件 %d 条", n)
		}
	})
}

// 匹配器的对象同 Claude Code: SubagentStart / SubagentStop 是 agent_type (子会话的 Role 名), SessionStart 是 source,
// PreCompact / PostCompact 是 trigger, StopFailure 是错误类型; Stop 不用匹配器.
func TestMatchTargetsFollowClaudeCode(t *testing.T) {
	match := func(ev hook.Event, matcher string, in hook.Input) bool {
		h := hook.Hook{Event: ev, Matcher: matcher}
		if err := h.Compile(); err != nil {
			t.Fatal(err)
		}
		return h.Matches(in)
	}
	for _, ev := range []hook.Event{hook.SubagentStart, hook.SubagentStop} {
		in := hook.Input{HookEventName: ev, AgentType: "reviewer", SessionID: 3, AgentID: 7}
		if got := hook.MatchTarget(in); got != "reviewer" {
			t.Fatalf("%s 的匹配对象 = %q, 应是 agent_type", ev, got)
		}
		if !match(ev, "reviewer", in) || match(ev, "worker", in) {
			t.Fatalf("%s 的匹配器没有按 agent_type 生效", ev)
		}
	}
	for _, c := range []struct {
		in   hook.Input
		want string
	}{
		{hook.Input{HookEventName: hook.SessionStart, Source: "startup"}, "startup"},
		{hook.Input{HookEventName: hook.PreCompact, Trigger: "manual"}, "manual"},
		{hook.Input{HookEventName: hook.PostCompact, Trigger: "auto"}, "auto"},
		{hook.Input{HookEventName: hook.StopFailure, Error: hook.ErrorRateLimit}, hook.ErrorRateLimit},
	} {
		if !match(c.in.HookEventName, c.want, c.in) || match(c.in.HookEventName, "other", c.in) {
			t.Errorf("%s matches on %q", c.in.HookEventName, c.want)
		}
	}
	if !match(hook.Stop, "anything", hook.Input{HookEventName: hook.Stop}) {
		t.Error("Stop takes no matcher")
	}
}

// 匹配器按 Claude Code: 空或 * 匹配全部; 只含字母, 数字, _ 和 | 时是精确名或 | 分隔的列表 (Edit 不命中 NotebookEdit);
// 含其它字符时是不锚定的正则 (Edit.* 与 ^Notebook 都命中 NotebookEdit); 非法的正则编译报错.
func TestMatcherFollowsClaudeCode(t *testing.T) {
	compile := func(matcher string) (hook.Hook, error) {
		h := hook.Hook{Event: hook.PreToolUse, Matcher: matcher}
		return h, h.Compile()
	}
	for _, tc := range []struct {
		matcher string
		tool    string
		want    bool
	}{
		{"", "NotebookEdit", true}, {"*", "NotebookEdit", true},
		{"Edit", "Edit", true}, {"Edit", "NotebookEdit", false}, {"Edit", "EditX", false},
		{"Write|Edit", "Edit", true}, {"Write|Edit", "Write", true}, {"Write|Edit", "NotebookEdit", false}, {"Write|Edit", "WriteX", false},
		{"Edit.*", "NotebookEdit", true}, {"Edit.*", "Edit", true}, {"Edit.*", "Read", false},
		{"^Notebook", "NotebookEdit", true}, {"^Notebook", "MyNotebook", false},
		{"audit:worker", "audit:worker", true}, {"audit:worker", "xaudit:workerx", true}, // 含 : 是正则, 不锚定
		{"mcp__.*__write", "mcp__audit__write", true},
	} {
		h, err := compile(tc.matcher)
		if err != nil {
			t.Fatalf("%q: %v", tc.matcher, err)
		}
		if got := h.Matches(hook.Input{HookEventName: hook.PreToolUse, ToolName: tc.tool}); got != tc.want {
			t.Errorf("匹配器 %q 对 %q = %v, want %v", tc.matcher, tc.tool, got, tc.want)
		}
	}
	if _, err := compile("(unclosed"); err == nil {
		t.Error("非法的正则应编译报错")
	}
}

// ---- 子会话的命名 (claudeSpawnTool 是 Claude Code 的派生工具名, 见 helpers_test.go) ----

func TestTheChildSessionHookEventsAreClaudeCodes(t *testing.T) {
	if hook.SubagentStart != "SubagentStart" || hook.SubagentStop != "SubagentStop" {
		t.Fatalf("hook 事件名: %q %q", hook.SubagentStart, hook.SubagentStop)
	}
	if !hook.SubagentStart.UsesMatcher() || !hook.SubagentStop.UsesMatcher() || !IsLifecycleEvent(string(hook.SubagentStop)) || !IsLifecycleEvent(string(hook.SubagentStart)) {
		t.Fatal("子会话事件按 Role name 匹配, 也是可订阅的已发生的事实")
	}
}

func TestTheSpawnToolIsSessionSpawnWithARoleParameter(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var parentTools []loop.ToolSpec
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "parent" {
			mu.Lock()
			parentTools = req.Tools
			mu.Unlock()
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"),
		mkRole("claude", claudeSpawnTool+"(child)"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	mu.Lock()
	tools := parentTools
	mu.Unlock()
	byName := map[string]loop.ToolSpec{}
	for _, tl := range tools {
		byName[tl.Name] = tl
	}
	spawn, ok := byName["SessionSpawn"]
	if !ok {
		t.Fatalf("派生工具叫 SessionSpawn: %v", tools)
	}
	if _, found := byName[claudeSpawnTool]; found {
		t.Fatalf("没有叫 %s 的工具: %v", claudeSpawnTool, tools)
	}
	for _, n := range []string{"SendMessage", "TaskStop"} {
		if _, ok := byName[n]; !ok {
			t.Fatalf("引用了 SessionSpawn 就有 %s: %v", n, tools)
		}
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(spawn.Schema, &schema); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"role", "prompt", "description", "run_in_background"} {
		if _, ok := schema.Properties[p]; !ok {
			t.Fatalf("参数 %s: %s", p, spawn.Schema)
		}
	}
	if len(schema.Properties) != 4 {
		t.Fatalf("参数只有 role, prompt, description, run_in_background: %s", spawn.Schema)
	}
	if !strings.Contains(spawn.Description, "Roles you can spawn (set role):\n- child") {
		t.Fatalf("工具说明里写可派生的 Role: %q", spawn.Description)
	}

	// tools 里写 Claude Code 的派生工具名: 它是一个没有注册的普通工具名, 没有派生能力, 也没有 SendMessage 这些子会话工具.
	var claudeSeen sync.Map
	m2 := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		for _, tl := range req.Tools {
			claudeSeen.Store(tl.Name, true)
		}
		return text("done"), nil
	}}
	e2, _ := newEnvFull(t, openDB(t), m2, Config{}, nil, mkRole("claude", claudeSpawnTool+"(child)"), mkRole("child"))
	s2, _ := e2.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "claude", Input: "go"})
	e2.waitRoundsDone(t, s2.ID, 1)
	for _, n := range []string{"SessionSpawn", "TaskStop", "SendMessage", claudeSpawnTool} {
		if _, ok := claudeSeen.Load(n); ok {
			t.Fatalf("tools 里写 %s 没有派生能力, 不该有工具 %s", claudeSpawnTool, n)
		}
	}
}

// SessionSpawn 用 role 指定要派生的 Role (没给就是 base); 事件表里子会话的开始与结束是 SubagentStart / SubagentStop.
func TestSessionSpawnTakesARoleAndTheEventKindsAreSubagentStartAndStop(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if !strings.Contains(e.reply(got), "child result") {
		t.Fatalf("按 role 派生了 child: %q", e.reply(got))
	}
	kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 || kids[0].Role != "child" {
		t.Fatalf("子会话 = %+v", kids)
	}
	evs, _ := e.st.Events(context.Background(), 1000)
	kinds := map[string]int{}
	for _, ev := range evs {
		kinds[ev.Kind]++
	}
	delete(kinds, ToolCompleted)
	if kinds["SubagentStart"] != 1 || kinds["SubagentStop"] != 1 || kinds["Stop"] != 1 || len(kinds) > 4 {
		t.Fatalf("事件 kind = %v", kinds)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM agent_messages WHERE EXISTS (SELECT 1 FROM json_array_elements(parts) WHERE value->>'name' = 'SessionSpawn')`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("历史里的派生调用叫 SessionSpawn: %d %v", n, err)
	}
}

// 派生子会话: 子会话与它的第一条输入 (和 SubagentStart 事件) 同一个事务落库; SubagentStart hook 在子会话第一轮开跑之前触发,
// 它补的上下文是上下文开头的一条消息, 由开跑事务排在 prompt 之前 (同顶层会话的 SessionStart).
func TestSpawnPersistsChildWithItsInputBeforeTheHookRuns(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("bg")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	entered, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.RegisterHook(hook.Hook{Name: "slow-start", Event: hook.SubagentStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		once.Do(func() { close(entered) })
		<-gate
		return contextOut(hook.SubagentStart, "extra-for-child"), nil
	}})
	defer closeOnce(gate)
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, entered)
	kids, _ := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 {
		t.Fatalf("子会话应已落库: %+v", derefAll(kids))
	}
	if q, _ := e.st.QueuedInputs(context.Background(), kids[0].ID); len(q) == 0 {
		t.Fatalf("子会话一旦存在就带着第一条输入 (hook 还没返回)")
	}
	if kids[0].Round != 0 {
		t.Fatalf("hook 在第一轮开跑之前: %+v", kids[0])
	}
	close(gate)
	e.waitRoundsDone(t, kids[0].ID, 1)
	msgs, err := e.h.History(context.Background(), kids[0].ID, -1, 10)
	if err != nil || len(msgs) < 2 || !strings.Contains(string(msgs[0].Parts), "SubagentStart hook additional context: extra-for-child") ||
		!strings.Contains(string(msgs[1].Parts), "do it") || msgs[0].Round != 1 {
		t.Fatalf("hook 补的上下文是上下文开头的一条消息, 排在 prompt 之前:\n%s", e.historyText(t, kids[0].ID))
	}
}

// 自然结束时 Stop hook 已经触发过, stop 恰好标记了它 (会话生命周期 1.1: 被停的会话在轮到它之前这一轮先自然结束了): 这一轮照常按自然结束
// 记录 (事件, 结束原因), 轮到 stop 时它没有进行中的轮, 照第 3 步再触发一次 Stop (结束原因 stop) —— 两个 Stop 各恰好一次;
// stop 没有轮可结束, 不计轮, 结束原因仍是这一轮的.
func TestNaturalEndBeforeStopIsRecordedAndStopFiresAgain(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	var fired atomic.Int32
	var rmu sync.Mutex
	var reasons []string
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.RegisterHook(hook.Hook{Name: "slow-stop", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		fired.Add(1)
		rmu.Lock()
		reasons = append(reasons, string(in.HookEventName))
		rmu.Unlock()
		once.Do(func() { close(entered) })
		<-proceed
		return hook.Output{}, nil
	}})
	defer closeOnce(proceed)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	<-entered // 自然结束, Stop hook 正在执行
	stopped := make(chan error, 1)
	go func() { stopped <- e.h.Stop(ctx, s.ID) }()
	waitFor(t, "stop 已把会话标为停止中", func() bool {
		var stopping bool
		_ = db.QueryRow(`SELECT stop_kind <> '' FROM agent_sessions WHERE id=$1`, s.ID).Scan(&stopping)
		return stopping
	})
	close(proceed)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	rmu.Lock()
	defer rmu.Unlock()
	if len(reasons) != 2 {
		t.Fatalf("Stop hook 先按自然结束触发, 再按 stop 触发: %v", reasons)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || count(k, "Stop:natural") != 1 {
		t.Fatalf("持久化的事件各一条: %v", k)
	}
	cur, _ := e.h.Session(ctx, s.ID)
	if cur.Status != session.Stopped || cur.Stopping() || cur.EndReason != "natural" || cur.Round != 1 {
		t.Fatalf("stop 之后: %+v", cur)
	}
}

// UserPromptSubmit 在拿到执行名额之后触发, 这时取消已经登记: stop 落在 hook 执行期间, hook 返回后单元见到取消就放弃,
// 这一轮不开跑, stop 也不用等到 StopExitWait.
func TestStopDuringTheInputHookDoesNotStartTheRound(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("should not run"), Config{StopExitWait: 10 * time.Second}, nil, mkRole("chat"))
	entered, proceed := make(chan struct{}), make(chan struct{})
	var hookOnce sync.Once
	e.h.RegisterHook(hook.Hook{Name: "slow-input", Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		hookOnce.Do(func() { close(entered) })
		<-proceed
		return hook.Output{}, nil
	}})
	defer closeOnce(proceed)
	ctx := context.Background()
	c, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hello"})
	<-entered // c 的单元拿到了名额, 正在跑 hook
	stopped := make(chan error, 1)
	begin := time.Now()
	go func() { stopped <- e.h.Stop(ctx, c.ID) }()
	waitFor(t, "stop has marked c as stopping", func() bool {
		var stopping bool
		_ = db.QueryRow(`SELECT stop_kind <> '' FROM agent_sessions WHERE id=$1`, c.ID).Scan(&stopping)
		return stopping
	})
	closeOnce(proceed) // hook 返回
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d > 5*time.Second {
		t.Fatalf("stop should not wait out StopExitWait: %v", d)
	}
	if cur, _ := e.h.Session(ctx, c.ID); cur.Status != session.Stopped || cur.EndReason != "stop" || strings.Contains(e.historyText(t, c.ID), "[assistant]") {
		t.Fatalf("c must not start the round: %+v", cur)
	}
}

// stop 根会话 R 要先等它的子会话停下: 这期间 R 的一轮自然结束 (Stop hook 已按自然结束触发, 照常记录), R 的执行单元随后退出 ——
// 轮到 stopOne(R) 时单元已经不在,R 没有进行中的轮: 再触发一次 Stop (结束原因 stop), 各恰好一次.
func TestStopHookFiresAgainForStopWhenTheNaturalEndWasRecordedAndTheUnitLeft(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("bg")}
	e, _ := newEnvFull(t, db, bp, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var rStops atomic.Int32
	rEntered, rProceed := make(chan struct{}), make(chan struct{})
	var rOnce sync.Once
	e.h.RegisterHook(hook.Hook{Name: "r-stop", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		if in.AgentType == "parent" {
			rStops.Add(1)
			rOnce.Do(func() { close(rEntered) })
			<-rProceed
		}
		return hook.Output{}, nil
	}})
	cEntered, cProceed := make(chan struct{}), make(chan struct{})
	var cOnce sync.Once
	e.h.RegisterHook(hook.Hook{Name: "c-stop", Event: hook.SubagentStop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		cOnce.Do(func() { close(cEntered) })
		<-cProceed
		return hook.Output{}, nil
	}})
	defer closeOnce(rProceed)
	defer closeOnce(cProceed)
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	<-rEntered // R 的一轮自然结束 (子会话还在跑), Stop hook 正在执行
	waitCh(t, started)

	stopped := make(chan error, 1)
	go func() { stopped <- e.h.Stop(ctx, s.ID) }()
	<-cEntered // 子会话先停: 它的 SubagentStop hook 卡住了, R 还在等
	close(rProceed)
	waitFor(t, "R 的执行单元已经退出", func() bool { return e.h.unitOf(s.ID) == nil })
	close(cProceed)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if rStops.Load() != 2 {
		t.Fatalf("R 的 Stop hook 应触发两次 (自然结束, stop): %d", rStops.Load())
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || count(k, "Stop:natural") != 1 {
		t.Fatalf("持久化的事件各一条: %v", k)
	}
}

// 匹配到的 hook 拿同一份原始输入并行调用 (同 Claude Code), 结果按注册顺序合并: 改写后写者胜, 上下文按顺序拼接, 拒绝胜过改写,
// 理由拼接; 一个 hook 超时不拖住其余的, 也不影响合并.
func TestMatchingHooksRunInParallelOnTheSameInputAndMergeInOrder(t *testing.T) {
	h, _ := newSubscribed(Deps{Catalog: testCatalog{}, Workspaces: testWorkspaces{}, Config: Config{MaxHookTimeout: 300 * time.Millisecond}})
	var mu sync.Mutex
	var seen []string
	var running atomic.Int32
	both := make(chan struct{})
	reg := func(name string, out hook.Output) {
		h.RegisterHook(hook.Hook{Name: name, Event: hook.PreToolUse, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			mu.Lock()
			seen = append(seen, string(in.ToolInput))
			mu.Unlock()
			if running.Add(1) == 2 {
				close(both)
			}
			select { // 两个都在跑才返回: 串行执行的话这里会等到超时
			case <-both:
			case <-time.After(time.Second):
			}
			return out, nil
		}})
	}
	reg("first", hook.Output{Specific: &hook.Specific{UpdatedInput: json.RawMessage(`{"by":"first"}`), AdditionalContext: "ctx-1"}})
	reg("second", hook.Output{Specific: &hook.Specific{UpdatedInput: json.RawMessage(`{"by":"second"}`), AdditionalContext: "ctx-2"}})
	// 不理会 ctx, 等 fire 返回之后才放开: 它的 deny 一定迟到 (理会 ctx 并在截止那一刻返回的, 与截止同时就绪, 按 deadline.Run 取它的返回)
	release := make(chan struct{})
	defer close(release)
	h.RegisterHook(hook.Hook{Name: "hangs", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		<-release
		return denyOut("too late"), nil
	}})
	start := time.Now()
	out := h.fire(context.Background(), hook.Input{HookEventName: hook.PreToolUse, ToolName: "Bash", ToolInput: json.RawMessage(`{"orig":1}`)})
	if took := time.Since(start); took > 900*time.Millisecond {
		t.Fatalf("the hooks did not run in parallel, or the hanging one held them back: %s", took)
	}
	if len(seen) != 2 || seen[0] != `{"orig":1}` || seen[1] != `{"orig":1}` {
		t.Fatalf("every hook sees the original input: %v", seen)
	}
	if sp := out.Specific; sp == nil || string(sp.UpdatedInput) != `{"by":"second"}` || sp.AdditionalContext != "ctx-1\nctx-2" || sp.PermissionDecision != "" {
		t.Fatalf("merged in registration order, the late deny is dropped: %+v", out.Specific)
	}

	h2, _ := newSubscribed(Deps{Catalog: testCatalog{}, Workspaces: testWorkspaces{}})
	h2.RegisterHook(hook.Hook{Name: "rewrite", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		return hook.Output{Specific: &hook.Specific{UpdatedInput: json.RawMessage(`{}`)}}, nil
	}})
	for _, why := range []string{"no", "never"} {
		h2.RegisterHook(hook.Hook{Name: why, Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			return denyOut(why), nil
		}})
	}
	if out := h2.fire(context.Background(), hook.Input{HookEventName: hook.PreToolUse}); !denied(out) || out.Specific.PermissionDecisionReason != "no\nnever" {
		t.Fatalf("a deny wins and the reasons are joined: %+v", out.Specific)
	}
}

// Stop 被阻止后这一轮继续, 再次想结束时 stop_hook_active 为真; 一直阻止的话受 maxTurns 约束 (防死循环), 到上限按 max_turns 结束.
func TestABlockedStopContinuesTheRoundBoundedByMaxTurns(t *testing.T) {
	db := openDB(t)
	var calls atomic.Int32
	chat := &role.Role{Name: "chat", Prompt: "ROLE:chat", MaxTurns: 3}
	e, _ := newEnvFull(t, db, countingModel(&calls, "again"), Config{}, nil, chat)
	var mu sync.Mutex
	var active []bool
	e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		active = append(active, in.StopHookActive != nil && *in.StopHookActive)
		mu.Unlock()
		return blockOut("继续"), nil
	}})
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "max_turns" || calls.Load() != 3 {
		t.Fatalf("一直被阻止, 到 maxTurns 就结束: %+v, 模型调用 %d 次", got, calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(active) < 2 || active[0] {
		t.Fatalf("第一次想结束时没被阻止过: %v", active)
	}
	for _, a := range active[1:] {
		if !a {
			t.Fatalf("被阻止过之后的又一次尝试, stop_hook_active 都为真: %v", active)
		}
	}
}

// Stop hook 阻止过一次,这一轮又在继续的时候被 stop: 这一轮真正结束的那次 (结束原因 stop) 还要触发 Stop hook ——
// 阻止的那次不算"已触发过".
func TestStopAfterABlockedStopHookStillFiresTheHook(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{}, 4)
	var calls atomic.Int32
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		n := calls.Add(1)
		if n == 2 { // 被阻止之后继续的那次模型调用: 阻塞到被取消
			started <- struct{}{}
			<-ctx.Done()
			return loop.Reply{}, ctx.Err()
		}
		return text("first answer"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	var reasons []string
	var mu sync.Mutex
	var blocked atomic.Bool
	e.h.RegisterHook(hook.Hook{Name: "block-once", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		reasons = append(reasons, string(in.HookEventName))
		mu.Unlock()
		if blocked.CompareAndSwap(false, true) {
			return blockOut("not yet"), nil
		}
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 2 {
		t.Fatalf("被阻止的那次之后, 被 stop 结束时还要触发一次 (结束原因 stop): %v", reasons)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("the round ends by the stop: %v", k)
	}
}

// stop 的标记已经落库, 中断还没到单元 (stop 自下而上, 先停子树) 时单元正在过 UserPromptSubmit hook: 开跑事务锁住会话行见到停止中就不开跑,
// 输入原样留给 stop 作废, 单元退出, 不空转.
func TestBeginRefusesASessionMarkedStoppingDuringTheSubmitHook(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("should not run"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	var fired atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "stop-during-submit", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		fired.Add(1)
		_ = e.st.MarkStopping(ctx, []int64{in.SessionID}, in.SessionID, session.StopKindStop, "stop", nil)
		return hook.Output{}, nil
	}})
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	e.h.wake(s.ID)
	waitFor(t, "the hook fired and the unit left", func() bool { return fired.Load() > 0 && e.h.unitOf(s.ID) == nil })
	if cur := mustSession(t, e, s.ID); cur.Round != 0 || strings.Contains(e.historyText(t, s.ID), "[assistant]") {
		t.Fatalf("a stopping session must not start the round: %+v", cur)
	}
	if q, _ := e.st.QueuedInputs(ctx, s.ID); len(q) == 0 {
		t.Fatal("the input stays queued for the stop to discard")
	}
	if n := fired.Load(); n != 1 {
		t.Fatalf("UserPromptSubmit should fire once: %d", n)
	}
}

// 开跑事务里只剩被阻止的输入 (别的输入在过 hook 之后被作废了): 整个回滚, 下一步按输入被阻止结束这一轮;
// 记着的 hook 结果沿用, UserPromptSubmit 对每条输入只触发一次.
func TestUserPromptSubmitFiresOnceWhenTheBeginRollsBack(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("should not run"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	var mu sync.Mutex
	fired := map[string]int{}
	e.h.RegisterHook(hook.Hook{Name: "block-one", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		fired[in.Prompt]++
		mu.Unlock()
		if in.Prompt == "blocked" {
			return blockOut("no"), nil
		}
		return hook.Output{}, nil
	}})
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	var other *session.Input
	for _, text := range []string{"blocked", "other"} {
		in := &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: text}
		if err := e.st.EnqueueInput(ctx, in); err != nil {
			t.Fatal(err)
		}
		other = in
	}
	var once sync.Once
	e.h.seams.beforeBegin = func(id int64) {
		once.Do(func() { _, _ = e.st.CancelInput(ctx, id, other.ID) }) // 过完 hook, 开跑之前作废没被阻止的那条
	}
	e.h.wake(s.ID)
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "input_blocked" || strings.Contains(e.historyText(t, s.ID), "[assistant]") {
		t.Fatalf("the round should end as input_blocked: %+v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if fired["blocked"] != 1 || fired["other"] != 1 {
		t.Fatalf("UserPromptSubmit should fire once per input: %v", fired)
	}
}

// ---- Stop hook 查子会话的重试 ----

// 数据库不可用时, 单元卡在查子会话上 (重试不随本轮的 ctx, 见下一条); 这时来了 stop: 数据库恢复之后, 单元的重试成功了也不再触发
// (stop 已经取消了这一轮, 收尾归 stopOne), 这一轮的 Stop hook 只触发一次 (结束原因 stop), 事件也只有一条.
func TestStopDuringAStuckChildQueryFiresTheStopHookOnce(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{StopExitWait: 30 * time.Second}, nil, mkRole("chat"))
	stops := &stopCounter{}
	e.h.RegisterHook(hook.Hook{Name: "count-stop", Event: hook.Stop, Handle: stops.handle})
	ctx := context.Background()
	rule := faults.fail("SELECT c.id, c.role, c.title, c.status", -1) // 查子会话一直失败
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitFor(t, "单元卡在查子会话上", func() bool { return faults.hits(rule) > 0 })
	stopErr := make(chan error, 1)
	go func() { stopErr <- e.h.Stop(ctx, s.ID) }()
	time.Sleep(300 * time.Millisecond)
	faults.clear() // 数据库恢复
	select {
	case err := <-stopErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("数据库恢复后 stop 应做完")
	}
	if n := stops.of(s.ID); n != 1 {
		t.Fatalf("同一轮的 Stop hook 只该触发一次: %d", n)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || len(k) != 2 { // SessionStart + Stop
		t.Fatalf("Stop 事件只该有一条: %v", k)
	}
}

// onEnd 查子会话的重试不随本轮的 ctx: 一轮以超时结束时 ctx 早就结束了, 第一次查库失败就放弃的话, 这一轮的 Stop hook
// 一次也不触发而事件照写.重试只在 Harness 关闭时放弃.
func TestStopHookStillFiresForATimedOutRoundWhenTheChildQueryFailsFirst(t *testing.T) {
	db, faults := openFaultDB(t)
	started := make(chan struct{}, 1)
	m := &ctxModel{fn: func(ctx context.Context) (loop.Reply, error) {
		started <- struct{}{}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	chat := mkRole("chat")
	chat.RoundTimeout = time.Second
	e, _ := newEnvFull(t, db, m, Config{}, nil, chat)
	var mu sync.Mutex
	var reasons []string
	e.h.RegisterHook(hook.Hook{Name: "reasons", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		reasons = append(reasons, string(in.HookEventName))
		mu.Unlock()
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	rule := faults.fail("SELECT c.id, c.role, c.title, c.status", 2) // 超时之后查子会话前两次失败
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "timeout" || faults.hits(rule) < 2 {
		t.Fatalf("这一轮应按超时结束 (查库失败了 %d 次): %+v", faults.hits(rule), got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 1 {
		t.Fatalf("Stop hook 应触发一次 (结束原因 timeout): %v", reasons)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:timeout") != 1 {
		t.Fatalf("事件 = %v", k)
	}
}

// ---- 被停的会话这一轮以任何自己的原因结束 ----

// 停止窗口里一轮以 maxTurns / 运行超时 / hook 停止 / API 错误自己结束 (对应的 Stop / StopFailure hook 已按该原因触发): 照常按它自己的
// 结束原因记录; 轮到 stopOne 时它没有进行中的轮, 再触发一次 Stop (结束原因 stop). 两个 Stop 各恰好一次, 事件也各一条.
func TestAnyRoundThatEndsByItselfDuringAStopIsRecordedAndStopFiresAgain(t *testing.T) {
	for _, reason := range []string{"max_turns", "hook_stop", "api_error", "timeout"} {
		t.Run(reason, func(t *testing.T) {
			db := openDB(t)
			gate := make(chan struct{})
			started := make(chan struct{}, 1)
			m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				if reason == "timeout" {
					<-ctx.Done() // 运行超时到点
					return loop.Reply{}, ctx.Err()
				}
				select {
				case <-gate:
				case <-ctx.Done():
					return loop.Reply{}, ctx.Err()
				}
				if reason == "api_error" {
					return loop.Reply{}, errors.New("upstream exploded")
				}
				return call(fmt.Sprintf("c%d", step), "Read", `{}`), nil // 一直调工具: maxTurns / hook 停止要靠它
			}}
			spec := role.Role{Name: "chat", Prompt: "ROLE:chat", Tools: []string{"Read"}, MaxTurns: 1}
			if reason != "max_turns" {
				spec.MaxTurns = 20
			}
			if reason == "timeout" {
				spec.RoundTimeout = 500 * time.Millisecond
			}
			e, _ := newEnvFull(t, db, m, Config{}, nil, &spec)
			defer closeOnce(gate)
			if reason == "hook_stop" {
				e.h.RegisterHook(hook.Hook{Name: "stop-loop", Event: hook.PostToolBatch, Handle: func(context.Context, hook.Input) (hook.Output, error) {
					no := false
					return hook.Output{Continue: &no, StopReason: "enough"}, nil
				}})
			}
			var mu sync.Mutex
			var seen []string
			rec := func(_ context.Context, in hook.Input) (hook.Output, error) {
				mu.Lock()
				seen = append(seen, string(in.HookEventName))
				mu.Unlock()
				return hook.Output{}, nil
			}
			e.h.RegisterHook(hook.Hook{Name: "rec-stop", Event: hook.Stop, Handle: rec})
			e.h.RegisterHook(hook.Hook{Name: "rec-fail", Event: hook.StopFailure, Handle: rec})
			ctx := context.Background()
			s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			<-started
			atMark, release := make(chan struct{}), make(chan struct{})
			e.h.seams.afterStopMark = func(id int64) {
				if id == s.ID {
					close(atMark)
					<-release
				}
			}
			defer closeOnce(release)
			stopErr := make(chan error, 1)
			go func() { stopErr <- e.h.Stop(ctx, s.ID) }()
			<-atMark // 已标为停止中, 还没轮到它
			closeOnce(gate)
			waitFor(t, "这一轮按它自己的结束原因记录", func() bool { cur, _ := e.h.Session(ctx, s.ID); return roundsDone(cur) == 1 })
			cur := mustSession(t, e, s.ID)
			if cur.EndReason != reason || !cur.Stopping() {
				t.Fatalf("结束原因应是 %s, 仍标着停止中: %+v", reason, cur)
			}
			closeOnce(release)
			if err := <-stopErr; err != nil {
				t.Fatal(err)
			}
			first := "Stop:" + reason
			firstEvent := "Stop:" + reason
			if reason == "api_error" {
				first, firstEvent = "StopFailure:upstream exploded", "StopFailure"
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 2 || seen[0] != strings.SplitN(first, ":", 2)[0] || seen[1] != "Stop" {
				t.Fatalf("hook 先按 %s 触发, 再按 stop 触发: %v", reason, seen)
			}
			k := e.eventKinds(t, s.ID)
			if count(k, "Stop:stop") != 1 || (reason != "api_error" && count(k, firstEvent) != 1) || (reason == "api_error" && countPrefix(k, "StopFailure") != 1) {
				t.Fatalf("事件各一条 (%s, stop): %v", reason, k)
			}
			if final := mustSession(t, e, s.ID); final.Status != session.Stopped || final.Stopping() || final.EndReason != reason || final.Round != 1 {
				t.Fatalf("stop 没有轮可结束, 结束原因仍是这一轮的: %+v", final)
			}
		})
	}
}

// ---- PostToolUse 对挂起后等到的结果 ----

// toolHookLog 记录 PostToolUse / PostToolUseFailure 的触发, 并按约定改写被测的工具:
// PostToolUse 替换结果并追加上下文, PostToolUseFailure 只能追加上下文 (替换被运行时忽略).
// 另挂一个匹配器不命中的 hook, 它一次也不该触发.
type toolHookLog struct {
	mu       sync.Mutex
	fired    []firedToolHook
	unmatchd atomic.Int32
	// slowOn 非空时, 结果里带它的调用的 hook 先睡一会儿再记录: 并发触发的话, 后面的调用会先记录.
	slowOn string
}

type firedToolHook struct {
	event    hook.Event
	tool, id string
	response string
	errText  string // PostToolUseFailure 的错误文本 (input.error)
}

const (
	replacedByHook = "REPLACED-BY-HOOK"
	extraByHook    = "EXTRA-CTX-FROM-HOOK"
)

// install 挂上 hook: 匹配器 tools 命中的工具被改写; 另一个工具 observe 只记录, 不改写 (如果脚本要从它的结果里读 id).
func (l *toolHookLog) install(h *Harness, tools, observe string) {
	record := func(ev hook.Event, change bool) hook.Handler {
		return func(_ context.Context, in hook.Input) (hook.Output, error) {
			if l.slowOn != "" && strings.Contains(in.ToolResponse, l.slowOn) {
				time.Sleep(150 * time.Millisecond)
			}
			l.mu.Lock()
			l.fired = append(l.fired, firedToolHook{event: ev, tool: in.ToolName, id: in.ToolUseID, response: in.ToolResponse, errText: in.Error})
			l.mu.Unlock()
			if !change {
				return hook.Output{}, nil
			}
			replaced := replacedByHook
			return hook.Output{Specific: &hook.Specific{HookEventName: ev, UpdatedToolOutput: &replaced, AdditionalContext: extraByHook}}, nil
		}
	}
	h.RegisterHook(hook.Hook{Name: "post-ok", Event: hook.PostToolUse, Matcher: tools, Handle: record(hook.PostToolUse, true)})
	h.RegisterHook(hook.Hook{Name: "post-fail", Event: hook.PostToolUseFailure, Matcher: tools, Handle: record(hook.PostToolUseFailure, true)})
	if observe != "" {
		h.RegisterHook(hook.Hook{Name: "post-watch", Event: hook.PostToolUse, Matcher: observe, Handle: record(hook.PostToolUse, false)})
	}
	h.RegisterHook(hook.Hook{Name: "post-other", Event: hook.PostToolUse, Matcher: "NoSuchTool",
		Handle: func(context.Context, hook.Input) (hook.Output, error) { l.unmatchd.Add(1); return hook.Output{}, nil }})
}

// of 是某个工具的全部触发记录 (按触发顺序).
func (l *toolHookLog) of(tool string) []firedToolHook {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []firedToolHook
	for _, f := range l.fired {
		if f.tool == tool {
			out = append(out, f)
		}
	}
	return out
}

func (l *toolHookLog) total() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.fired)
}

// onlyOne 断言某个工具恰好触发一次, 事件符合预期, 工具结果里带着 wantInResponse (hook 看到的是替换之前的原文), 并返回那条记录.
func (l *toolHookLog) onlyOne(t *testing.T, tool string, ev hook.Event, wantInResponse string) firedToolHook {
	t.Helper()
	got := l.of(tool)
	if len(got) != 1 {
		t.Fatalf("%s 应恰好触发一次 %s: %+v", tool, ev, got)
	}
	// 成功的调用结果在 tool_response, 失败的在 error (沿用 Claude Code), 两者不混放.
	text, other := got[0].response, got[0].errText
	if ev == hook.PostToolUseFailure {
		text, other = other, text
	}
	if got[0].event != ev || got[0].id == "" || !strings.Contains(text, wantInResponse) || other != "" {
		t.Fatalf("%s 的触发 = %+v, 想要事件 %s, 原文里带 %q", tool, got[0], ev, wantInResponse)
	}
	if n := l.unmatchd.Load(); n != 0 {
		t.Fatalf("匹配器没命中的 hook 不该触发: %d 次", n)
	}
	return got[0]
}

// 前台 SessionSpawn: 工具返回的是待定, 结果在子会话结束后才到 —— 它和同步返回的工具结果一样触发 PostToolUse 一次,
// 替换的结果与追加的上下文交给模型.
func TestPostToolUseFiresOnceForAForegroundSessionSpawn(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var log toolHookLog
	log.install(e.h, "SessionSpawn", "")
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)

	log.onlyOne(t, "SessionSpawn", hook.PostToolUse, "child result")
	if want := "parent saw: " + replacedByHook + "\n\n" + extraByHook; e.reply(got) != want {
		t.Fatalf("模型拿到的应是替换后的结果加追加的上下文: %q, 想要 %q", e.reply(got), want)
	}
	h := e.historyText(t, s.ID)
	if strings.Contains(h, "child result") || strings.Count(h, "result "+replacedByHook+"\n\n"+extraByHook) != 1 {
		t.Fatalf("历史里落库的是 hook 处理后的结果, 原文不再出现:\n%s", h)
	}
}

// SessionSpawn(run_in_background=false) 真的挂起过 (等的子会话还在跑): 等到之后触发 PostToolUse 一次, 不在挂起时触发.
func TestPostToolUseFiresOnceForASuspendedSpawnWait(t *testing.T) {
	db := openDB(t)
	gate := make(chan struct{})
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "slow":
			<-gate
			return text("slow done"), nil
		case "parent":
			if step == 0 {
				return call("a1", "SessionSpawn", `{"description":"d","prompt":"go","role":"slow","run_in_background":false}`), nil
			}
			return text("waited: " + req.Messages[len(req.Messages)-1].Parts[0].Output), nil
		}
		return text("?"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	defer closeOnce(gate)
	var log toolHookLog
	log.install(e.h, "SessionSpawn", "")
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "the parent is suspended on the spawn", func() bool { cur, _ := e.h.Session(ctx, s.ID); return cur.Suspended() })
	if n := log.total(); n != 0 {
		t.Fatalf("the result has not arrived; PostToolUse must not fire yet: %d", n)
	}
	closeOnce(gate)
	got := e.waitRoundsDone(t, s.ID, 1)

	log.onlyOne(t, "SessionSpawn", hook.PostToolUse, "slow done")
	if want := "waited: " + replacedByHook + "\n\n" + extraByHook; e.reply(got) != want {
		t.Fatalf("the model gets the replaced result plus the added context: %q, want %q", e.reply(got), want)
	}
	if h := e.historyText(t, s.ID); strings.Contains(h, "slow done") {
		t.Fatalf("history keeps the result the hook produced:\n%s", h)
	}
}

// 子会话失败 (结果是错误): 触发的是 PostToolUseFailure 一次, 它不能替换结果, 追加的上下文照常生效.
func TestPostToolUseFailureFiresOnceWhenTheChildFails(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "child" {
			return loop.Reply{}, errors.New("model exploded")
		}
		return parentScript("wait")(r, req, step)
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var log toolHookLog
	log.install(e.h, "SessionSpawn", "")
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)

	log.onlyOne(t, "SessionSpawn", hook.PostToolUseFailure, "model exploded")
	if !strings.Contains(e.reply(got), "model exploded") || !strings.HasSuffix(e.reply(got), "\n\n"+extraByHook) || strings.Contains(e.reply(got), replacedByHook) {
		t.Fatalf("PostToolUseFailure 不能替换结果, 追加的上下文生效: %q", e.reply(got))
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "model exploded\n\n"+extraByHook) || strings.Contains(h, replacedByHook) {
		t.Fatalf("历史里是原文加追加的上下文:\n%s", h)
	}
}

// 子会话因重启中断: 重启后父会话带着这份结果复活, 在等的那次调用触发 PostToolUse 一次 (重启之前没触发过).
func TestPostToolUseFiresOnceForAResultInterruptedByARestart(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cat := testCatalog{"parent": mkRole("parent", "SessionSpawn(child)"), "child": mkRole("child")}
	var log toolHookLog

	started := make(chan struct{})
	var once sync.Once
	h1, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Workspaces: testWorkspaces{},
		Model: &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("wait")}})
	if err != nil {
		t.Fatal(err)
	}
	log.install(h1, "SessionSpawn", "")
	s, _ := h1.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	h1.Close(context.Background())
	if n := log.total(); n != 0 {
		t.Fatalf("重启之前结果没到, 不该触发 PostToolUse: %d 次", n)
	}

	h2, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: &scriptModel{handler: parentScript("wait")}, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	log.install(h2, "SessionSpawn", "")
	if err := h2.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: h2, st: st}
	got := e.waitRoundsDone(t, s.ID, 1)

	log.onlyOne(t, "SessionSpawn", hook.PostToolUse, "restart")
	if want := "parent saw: " + replacedByHook + "\n\n" + extraByHook; e.reply(got) != want {
		t.Fatalf("父会话拿到的应是替换后的结果加追加的上下文: %q, 想要 %q", e.reply(got), want)
	}
}

// 一批里一个同步返回的 Read 和两个前台 SessionSpawn, 先到的那个结果已经合成, 另一个还在等: 各自恰好触发一次,
// 先到的不因批次再次挂起而重复, 同步返回的 Read 续跑时不重新执行.
func TestPostToolUseFiresOncePerCallWhenOneResultArrivesBeforeTheOther(t *testing.T) {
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
					{Type: "tool_call", ToolUseID: "r1", Name: "Counted", Input: json.RawMessage(`{}`)},
					{Type: "tool_call", ToolUseID: "a1", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"a","prompt":"go","role":"fast","run_in_background":false}`)},
					{Type: "tool_call", ToolUseID: "a2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"b","prompt":"go","role":"slow","run_in_background":false}`)},
				}}, nil
			}
			var outs []string
			for _, p := range req.Messages[len(req.Messages)-1].Parts {
				outs = append(outs, p.Output)
			}
			return text("resumed: " + strings.Join(outs, "|")), nil
		}
		return text("?"), nil
	}}
	var reads atomic.Int32
	counted := tool.Def{Name: "Counted", Description: "count", ReadOnly: true,
		Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
			reads.Add(1)
			return tool.Text("file content")
		}}
	e, _ := newEnvFull(t, db, m, Config{}, []tool.Def{counted}, mkRole("parent", "SessionSpawn(fast, slow)", "Counted"), mkRole("fast"), mkRole("slow"))
	defer closeOnce(gate)
	var log toolHookLog
	log.install(e.h, "SessionSpawn", "Counted")
	log.slowOn = "A result"
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitFor(t, "a1 已等齐, a2 还在等", func() bool {
		cur, _ := e.h.Session(ctx, s.ID)
		return cur.Suspended() && strings.Contains(string(cur.Batch), "A result")
	})
	closeOnce(gate)
	got := e.waitRoundsDone(t, s.ID, 1)

	fired := log.of("SessionSpawn")
	if len(fired) != 2 || fired[0].id == fired[1].id {
		t.Fatalf("两次调用各触发一次: %+v", fired)
	}
	if !strings.Contains(fired[0].response, "A result") || !strings.Contains(fired[1].response, "B result") {
		t.Fatalf("hook 看到的是两份结果的原文, 按调用的顺序依次触发: %+v", fired)
	}
	one := replacedByHook + "\n\n" + extraByHook
	if want := "resumed: file content|" + one + "|" + one; e.reply(got) != want {
		t.Fatalf("两次调用的结果都被替换并追加上下文: %q, 想要 %q", e.reply(got), want)
	}
	if n, f := reads.Load(), log.of("Counted"); n != 1 || len(f) != 1 {
		t.Fatalf("同步返回的调用续跑时不重新执行, PostToolUse 也只触发一次: 执行 %d 次, 触发 %+v", n, f)
	}
}

// 子会话的完成通知走输入这一道, 但不是外部输入: 进模型前不触发 UserPromptSubmit (结果只交付一次, 被 hook 阻止就丢了).
func TestCompletionNotificationDoesNotFireUserPromptSubmit(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("bg")}, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	var mu sync.Mutex
	var prompts []string
	e.h.RegisterHook(hook.Hook{Name: "submit", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		prompts = append(prompts, in.Prompt)
		mu.Unlock()
		if strings.Contains(in.Prompt, "task-notification") { // 如果通知也过这道 hook, 这里的阻止会让结果丢掉
			return blockOut("不许"), nil
		}
		return hook.Output{}, nil
	}})
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 2) // 第一轮派生后台子会话, 第二轮由完成通知开启

	if !strings.HasPrefix(e.reply(got), "parent notified: ") || !strings.Contains(e.reply(got), "child result") {
		t.Fatalf("完成通知应照常交给模型: %+v\n%s", got, e.historyText(t, s.ID))
	}
	mu.Lock()
	defer mu.Unlock()
	// 触发的只有两次外部输入: 父会话的 "go" 和子会话的第一条输入 "do it" (SessionSpawn 的 prompt).
	if len(prompts) != 2 || prompts[0] != "go" || prompts[1] != "do it" {
		t.Fatalf("UserPromptSubmit 只该为外部输入触发, 完成通知不触发: %q", prompts)
	}
}

// 已到的结果随挂起批次落了库, 还没来得及过 PostToolUse 就重启 (崩溃): 重启后续跑时补过一次 PostToolUse, 结果交给模型 (至少一次).
func TestAnArrivedResultLeftInThePersistedBatchPassesPostToolUseAfterARestart(t *testing.T) {
	db := openDB(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cat := testCatalog{"parent": mkRole("parent", "SessionSpawn(child)"), "child": mkRole("child")}
	var log toolHookLog

	started := make(chan struct{})
	var once sync.Once
	h1, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Workspaces: testWorkspaces{},
		Model: &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("wait")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, _ := h1.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	waitFor(t, "父会话挂在 SessionSpawn 上", func() bool { cur, _ := h1.Session(ctx, s.ID); return cur.Suspended() })
	h1.Close(ctx)

	// 把落库的批次改成"结果已到": 子会话那一份已经并进去了, 它本身也已经停了 (重启矫正不会再为它投一份).
	cur, err := st.Session(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	var batch []loop.BatchCall
	if err := json.Unmarshal(cur.Batch, &batch); err != nil || len(batch) != 1 || batch[0].Waiting == nil {
		t.Fatalf("挂起批次: %s %v", cur.Batch, err)
	}
	child := batch[0].Waiting.IDs[0]
	batch[0].Waiting = nil
	batch[0].Arrived = &loop.ToolResult{Output: "ARRIVED-BEFORE-THE-CRASH"}
	raw, _ := json.Marshal(batch)
	if _, err := db.Exec(`UPDATE agent_sessions SET batch=$2 WHERE id=$1`, s.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET status='stopped', phase='none', deadline_at=NULL, batch=NULL WHERE id=$1`, child); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_rounds SET ended_at=now(), end_reason='stop' WHERE session_id=$1 AND ended_at IS NULL`, child); err != nil {
		t.Fatal(err)
	}

	h2, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: &scriptModel{handler: parentScript("wait")}, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	log.install(h2, "SessionSpawn", "")
	if err := h2.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: h2, st: st}
	got := e.waitRoundsDone(t, s.ID, 1)

	log.onlyOne(t, "SessionSpawn", hook.PostToolUse, "ARRIVED-BEFORE-THE-CRASH")
	if want := "parent saw: " + replacedByHook + "\n\n" + extraByHook; e.reply(got) != want {
		t.Fatalf("父会话拿到的应是替换后的结果加追加的上下文: %q, 想要 %q", e.reply(got), want)
	}
}

// 等到的结果和同步返回的一样要截断到工具输出的上限.
func TestAnArrivedResultIsClippedToTheToolOutputLimit(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "child" {
			return text(strings.Repeat("x", 2000)), nil
		}
		return parentScript("wait")(r, req, step)
	}}
	e, _ := newEnvFull(t, db, m, Config{MaxToolOutput: 200}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)

	if r := strings.TrimPrefix(e.reply(got), "parent saw: "); !strings.HasSuffix(r, "x…") || utf8.RuneCountInString(r) != 200 {
		t.Fatalf("等到的结果应截断到 200 个字符: %d 个字符\n%.300s", utf8.RuneCountInString(r), r)
	}
}

// 等到的结果经 hook 改写成带 NUL 的文本: 这一轮里模型看到原文, 落库时由 store 的写入口统一清洗 (历史里是 U+FFFD), 不在 loop 里各清各的.
func TestAnArrivedResultWithNULIsCleanedWhereItIsStored(t *testing.T) {
	db := openDB(t)
	var seen atomic.Value
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "parent" && step > 0 {
			seen.Store(req.Messages[len(req.Messages)-1].Parts[0].Output)
		}
		return parentScript("wait")(r, req, step)
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	e.h.RegisterHook(hook.Hook{Name: "nul", Event: hook.PostToolUse, Matcher: "SessionSpawn",
		Handle: func(context.Context, hook.Input) (hook.Output, error) {
			dirty := "bad\x00output"
			return hook.Output{Specific: &hook.Specific{HookEventName: hook.PostToolUse, UpdatedToolOutput: &dirty}}, nil
		}})
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)

	if got, _ := seen.Load().(string); got != "bad\x00output" {
		t.Fatalf("这一轮里模型看到 hook 给的原文: %q", got)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "result bad\uFFFDoutput") {
		t.Fatalf("历史里是清洗后的文本: %s", h)
	}
}

// 超出预算的工具输出 (内置工具在预算之内自己截, 这里是外来的) 先截断到预算之内并加一句说明, 再追加 PostToolUse 的反馈:
// 输出超限时反馈不会被截掉; hook 替换的内容照常截断.
func TestPostToolUseFeedbackIsAppendedAfterTheOutputIsClipped(t *testing.T) {
	clipped := func(seen, char string) bool {
		out, tail, _ := strings.Cut(seen, "\n\nFEEDBACK-TAIL")
		return tail == "" && strings.HasSuffix(seen, "FEEDBACK-TAIL") && utf8.RuneCountInString(out) == 400 && strings.HasPrefix(out, strings.Repeat(char, 50)) &&
			strings.Contains(out, char+"…\n\n(Output truncated at the 400-character limit for a tool result.")
	}
	for _, tc := range []struct {
		name   string
		output *string // hook 替换的输出
		want   func(seen string) bool
	}{
		{"反馈追加在截断之后", nil, func(seen string) bool { return clipped(seen, "x") }},
		{"替换的内容照常截断", func() *string { v := strings.Repeat("y", 1000); return &v }(), func(seen string) bool {
			return clipped(seen, "y") && !strings.Contains(seen, "x")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			var seen atomic.Value
			m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
				if step == 0 {
					return call("b", "Big", `{}`), nil
				}
				seen.Store(req.Messages[len(req.Messages)-1].Parts[0].Output)
				return text("ok"), nil
			}}
			big := tool.Def{Name: "Big", Description: "big", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
				return tool.Text(strings.Repeat("x", 1000))
			}}
			e, _ := newEnvFull(t, db, m, Config{MaxToolOutput: 400}, []tool.Def{big}, mkRole("chat", "Big"))
			e.h.RegisterHook(hook.Hook{Name: "feedback", Event: hook.PostToolUse, Matcher: "Big", Handle: func(context.Context, hook.Input) (hook.Output, error) {
				return hook.Output{Specific: &hook.Specific{HookEventName: hook.PostToolUse, UpdatedToolOutput: tc.output, AdditionalContext: "FEEDBACK-TAIL"}}, nil
			}})
			s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			e.waitRoundsDone(t, s.ID, 1)
			if got, _ := seen.Load().(string); !tc.want(got) {
				t.Fatalf("模型看到的工具结果不对: %.80q ... %q", got, got[max(0, len(got)-40):])
			}
		})
	}
}

// Stop hook 阻止了结束, 之后写继续的那条消息失败: 这一轮按 API 错误结束, 触发 StopFailure, 事件表里是 StopFailure ——
// 不能让事件还写成"自然结束"的 Stop (会话的结束原因是 api_error, 事件和它对不上).
func TestAFailureWritingTheMessageAfterABlockedStopEndsWithStopFailure(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("a"), Config{}, nil, mkRole("chat"))
	var stops, failures atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "block", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		stops.Add(1)
		return blockOut("继续"), nil
	}})
	e.h.RegisterHook(hook.Hook{Name: "failure", Event: hook.StopFailure, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		failures.Add(1)
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"}) // 先建会话, 输入随后发: 故障只数这一轮的消息
	rule := faults.failAfter("INSERT INTO agent_messages", 2, 1)               // 用户输入, 助手的回复放过, 第三条 (Stop 阻止之后继续的提示) 写失败
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	got := e.waitRoundsDone(t, s.ID, 1)

	if faults.hits(rule) != 1 {
		t.Fatalf("故障没注入到: %d", faults.hits(rule))
	}
	if got.EndReason != "api_error" {
		t.Fatalf("写消息失败按 API 错误结束: %+v", got)
	}
	kinds := e.eventKinds(t, s.ID)
	if count(kinds, "Stop:natural") != 0 || countPrefix(kinds, "StopFailure") != 1 {
		t.Fatalf("事件表里是 StopFailure, 不是自然结束的 Stop: %v", kinds)
	}
	if stops.Load() != 1 || failures.Load() != 1 {
		t.Fatalf("Stop 触发一次 (阻止), StopFailure 触发一次: %d / %d", stops.Load(), failures.Load())
	}
}

func TestHookTimeoutIncludesApplies(t *testing.T) {
	h := &Harness{hooks: &hookRegistry{}}
	cfg := DefaultConfig()
	h.conf.Store(&cfg)
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var handled atomic.Int32
	err := h.RegisterHook(hook.Hook{Name: "slow-scope", Event: hook.PreToolUse, Timeout: 10 * time.Millisecond,
		Applies: func(context.Context, hook.Input) bool { close(entered); <-release; return true },
		Handle:  func(context.Context, hook.Input) (hook.Output, error) { handled.Add(1); return hook.Output{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { h.fire(context.Background(), hook.Input{HookEventName: hook.PreToolUse}); close(done) }()
	<-entered
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Applies escaped hook timeout")
	}
	if handled.Load() != 0 {
		t.Fatal("timed-out hook ran its handler")
	}
}

// 处理器只能挂在 hook.Events 里的事件上: 生命周期事件 tool.completed 与未知事件声明处理器装配时报错.
func TestHandlersOnlyAttachToHandledEvents(t *testing.T) {
	handle := func(context.Context, hook.Input) (hook.Output, error) { return hook.Output{}, nil }
	for _, ev := range []hook.Event{hook.Event(ToolCompleted), hook.Event("Nope")} {
		if _, err := compileHook(hook.Hook{Name: "x", Event: ev, Handle: handle}); err == nil {
			t.Fatalf("%s 的处理器应被拒", ev)
		}
	}
	if _, err := compileHook(hook.Hook{Name: "stop", Event: hook.Stop, Handle: handle}); err != nil {
		t.Fatal(err)
	}
}

// denied 报告 PreToolUse 的输出是否拒绝.
func denied(o hook.Output) bool {
	return o.Specific != nil && o.Specific.PermissionDecision == hook.Deny
}
