package automator_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 规则返回的动作由引擎按顺序执行: start_session 同一开关同一标签只建一次, send 带 key 时只执行一次, stop_session 幂等;
// 永久错误跳过那一个动作, 接着执行后面的; 瞬时错误重新调用规则 (按当时的事实重新判定).

func inputs(t *testing.T, sessionID int64, text string) int {
	t.Helper()
	return countRows(t, rawDB(t), `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND kind='external' AND text=$2`, sessionID, text)
}

// 同一开关同一标签只建一次 (同一次的两个动作, 两条事件都一样); 建会话的 source 是 automator:<id>#<switch id>:<label>; 别的工作空间是另一个开关.
func TestStartSessionCreatesOneSessionPerLabelOfASwitch(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var calls atomic.Int32
	p := probe{name: "lbl", rules: []automator.Rule{{Name: "go", On: automator.OnDomain("t.go"),
		Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			calls.Add(1)
			return []automator.Action{
				{Type: automator.ActionStartSession, Label: "w", Role: "lbl:worker", Title: "第一个", Input: "go"},
				{Type: automator.ActionStartSession, Label: "w", Role: "lbl:worker", Input: "dup"},
			}, nil
		}}}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "lbl:flow")
	sw8 := turnOn(t, eng, 8, "lbl:flow")
	eng.Ingest("t.go", map[string]int64{"workspace_id": 7})
	eng.Ingest("t.go", map[string]int64{"workspace_id": 7})
	eng.Ingest("t.go", map[string]int64{"workspace_id": 8})
	waitFor(t, "三条事件都处理完", func() bool { return calls.Load() == 3 && pendingEvents(t, rawDB(t)) == 0 })
	if n, _ := countRole(h, "lbl:worker"); n != 1 {
		t.Fatalf("工作空间 7 只建了一个会话: %d", n)
	}
	w := labelSession(t, st, sw.ID, "w")
	s, err := h.Session(ctx, w)
	if err != nil || s.Title != "第一个" || s.WorkspaceID != 7 {
		t.Fatalf("会话: %+v %v", s, err)
	}
	var kind, source string
	if err := rawDB(t).QueryRow(`SELECT kind, sender FROM agent_inputs WHERE session_id=$1 ORDER BY id LIMIT 1`, w).Scan(&kind, &source); err != nil {
		t.Fatal(err)
	}
	if kind != session.InputExternal || source != automator.InputSender {
		t.Fatalf("会话的第一条输入 = %q %q, 想要 external 与 Automator 的标记", kind, source)
	}
	if w8 := labelSession(t, st, sw8.ID, "w"); w8 == 0 || w8 == w {
		t.Fatalf("别的工作空间的团队有自己的同名标签: %d", w8)
	}
}

// 永久错误只跳过那一个动作: Role 不是本插件的, 标签对应的会话已被删除 (不为它再建一个), 标签不存在, 未知的动作 ——
// 后面的动作照常执行, 规则不重试.
func TestAPermanentActionErrorSkipsOnlyThatAction(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var calls atomic.Int32
	p := probe{name: "pm", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "gone", Role: "pm:worker", Input: "first"})},
		{Name: "go", On: automator.OnDomain("t.go"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			calls.Add(1)
			return []automator.Action{
				{Type: automator.ActionStartSession, Label: "x", Role: "other:worker", Input: "别的插件的 Role"},
				{Type: automator.ActionStartSession, Label: "gone", Role: "pm:worker", Input: "second"},
				{Type: automator.ActionSend, Label: "nope", Text: "没有这个标签"},
				{Type: "fly", Label: "w"},
				{Type: automator.ActionStartSession, Label: "ok", Role: "pm:worker", Input: "照常"},
			}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "pm:flow")
	var gone int64
	waitFor(t, "团队开启建了会话", func() bool { gone = labelSession(t, st, sw.ID, "gone"); return gone > 0 })
	waitFor(t, "会话跑完", func() bool { s, _ := h.Session(ctx, gone); return s != nil && roundsDone(s) == 1 })
	if err := h.Delete(ctx, gone); err != nil {
		t.Fatal(err)
	}
	eng.Ingest("t.go", map[string]int64{"workspace_id": 7})
	waitFor(t, "后面的动作照常执行", func() bool { return labelSession(t, st, sw.ID, "ok") > 0 })
	waitFor(t, "事件处理完", func() bool { return pendingEvents(t, rawDB(t)) == 0 })
	if calls.Load() != 1 {
		t.Fatalf("永久错误不重试规则: 调用了 %d 次", calls.Load())
	}
	if labelSession(t, st, sw.ID, "gone") != gone || labelSession(t, st, sw.ID, "x") != 0 {
		t.Fatal("标签对应的会话删了不再建, 未注册的 Role 不建")
	}
	if n, _ := countRole(h, "pm:worker"); n != 1 {
		t.Fatalf("只有 ok 这一个会话 (gone 已删): %d", n)
	}
}

// send: 发给开关名下标签对应的会话, 输入种类记为 automator; 带 key 时同一开关同一 key 只执行一次 (两条事件, 同一次的两个动作都一样),
// 不带 key 时每次都发.
func TestSendWithAKeyIsDeliveredOnce(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var calls atomic.Int32
	p := probe{name: "snd", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "snd:worker", Input: "go"})},
		{Name: "go", On: automator.OnDomain("t.send"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			calls.Add(1)
			return []automator.Action{
				{Type: automator.ActionSend, Label: "w", Text: "只发一次", Key: "batch:1"},
				{Type: automator.ActionSend, Label: "w", Text: "只发一次", Key: "batch:1"},
				{Type: automator.ActionSend, Label: "w", Text: "每次都发"},
			}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "snd:flow")
	var w int64
	waitFor(t, "会话建了", func() bool { w = labelSession(t, st, sw.ID, "w"); return w > 0 })
	eng.Ingest("t.send", map[string]int64{"workspace_id": 7})
	eng.Ingest("t.send", map[string]int64{"workspace_id": 7})
	waitFor(t, "两条事件都处理完", func() bool { return calls.Load() == 2 && pendingEvents(t, rawDB(t)) == 0 })
	if n := inputs(t, w, "只发一次"); n != 1 {
		t.Fatalf("带 key 的只发一次: %d", n)
	}
	if n := inputs(t, w, "每次都发"); n != 2 {
		t.Fatalf("不带 key 的每次都发: %d", n)
	}
	var source string
	if err := rawDB(t).QueryRow(`SELECT sender FROM agent_inputs WHERE session_id=$1 AND text='只发一次'`, w).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != automator.InputSender {
		t.Fatalf("输入的 source = %q, 想要 %q", source, automator.InputSender)
	}
	if n := countRows(t, rawDB(t), `SELECT count(*) FROM agent_team_sends WHERE team_id=$1 AND key='batch:1' AND session_id=$2`, sw.ID, w); n != 1 {
		t.Fatalf("发送记录: %d", n)
	}
}

// 瞬时错误 (写输入时数据库短暂不可用): 整条重做, 规则重新判定; 带 key 的发送记录与输入同一个事务, 不会记了没发.
func TestATransientActionErrorReinvokesTheRule(t *testing.T) {
	defer automator.SetRetry(3, 5*time.Millisecond)()
	st, db, faults := openFaultStore(t)
	ctx := context.Background()
	var calls atomic.Int32
	p := probe{name: "tr", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "tr:worker", Input: "go"})},
		{Name: "go", On: automator.OnDomain("t.send"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			calls.Add(1)
			return []automator.Action{{Type: automator.ActionSend, Label: "w", Text: "重做之后发出", Key: "k"}}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "tr:flow")
	var w int64
	waitFor(t, "会话建了并跑完", func() bool {
		w = labelSession(t, st, sw.ID, "w")
		s, _ := h.Session(ctx, w)
		return w > 0 && s != nil && roundsDone(s) == 1
	})
	faults.fail("INSERT INTO agent_inputs", 1)
	eng.Ingest("t.send", map[string]int64{"workspace_id": 7})
	waitFor(t, "事件处理完", func() bool { return pendingEvents(t, db) == 0 && calls.Load() >= 2 })
	if calls.Load() != 2 {
		t.Fatalf("瞬时错误之后规则重新判定一次: 调用了 %d 次", calls.Load())
	}
	if n := countRows(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND text='重做之后发出'`, w); n != 1 {
		t.Fatalf("重做之后发出一次: %d", n)
	}
}

// stop_session 停止标签对应的会话 (连同子树), 幂等: 已经停了的再停, 会话已被删除, 都算做成了.
func TestStopSessionIsIdempotent(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var calls atomic.Int32
	p := probe{name: "stp", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "stp:worker", Input: "go"})},
		{Name: "go", On: automator.OnDomain("t.stop"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			calls.Add(1)
			return []automator.Action{{Type: automator.ActionStopSession, Label: "w"}, {Type: automator.ActionStopSession, Label: "w"}}, nil
		}},
	}}
	h, eng := startModel(t, st, blockModel{}, p, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "stp:flow")
	var w int64
	waitFor(t, "会话在跑", func() bool {
		if w = labelSession(t, st, sw.ID, "w"); w == 0 {
			return false
		}
		s, _ := h.Session(ctx, w)
		return s.Status == session.Running
	})
	eng.Ingest("t.stop", map[string]int64{"workspace_id": 7})
	waitFor(t, "停下了", func() bool { s, _ := h.Session(ctx, w); return s.Status == session.Stopped })
	if err := h.Delete(ctx, w); err != nil {
		t.Fatal(err)
	}
	eng.Ingest("t.stop", map[string]int64{"workspace_id": 7})
	waitFor(t, "事件处理完", func() bool { return calls.Load() == 2 && pendingEvents(t, rawDB(t)) == 0 })
	if calls.Load() != 2 {
		t.Fatalf("停已删除的会话也算做成了, 不重试: %d", calls.Load())
	}
}
