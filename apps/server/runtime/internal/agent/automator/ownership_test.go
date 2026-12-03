package automator_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// Automator 的 hook 只作用于它开关名下的会话: 会话与归属在同一个事务里落库, 首轮的 hook 就看得到归属; 用户直接开的会话不受它管.
func TestAnAutomatorsHooksGovernOnlyTheSessionsOfItsSwitches(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var blocked atomic.Int32
	p := probe{name: "own",
		rules: []automator.Rule{{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "own:worker", Input: "goal"})}},
		hooks: []hook.Hook{{Name: "block-own", Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			blocked.Add(1)
			return hook.Output{Decision: "block", Reason: "这个 Automator 的会话不接受输入"}, nil
		}}},
	}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "own:flow")
	var w int64
	waitFor(t, "开关名下的会话的首轮被 hook 阻止", func() bool {
		if w = labelSession(t, st, sw.ID, "w"); w == 0 {
			return false
		}
		s, _ := h.Session(ctx, w)
		return roundsDone(s) == 1
	})
	if s, _ := h.Session(ctx, w); s.EndReason != "input_blocked" {
		t.Fatalf("开关名下的会话: %+v", s)
	}
	if owner, _ := runstore.New(st).OwnerAutomator(ctx, w); owner != "own:flow" {
		t.Fatalf("会话 %d 的归属 = %q", w, owner)
	}
	free, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 7, Role: "own:worker", Input: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "自由会话正常跑完", func() bool { s, _ := h.Session(ctx, free.ID); return roundsDone(s) == 1 })
	if s, _ := h.Session(ctx, free.ID); s.EndReason != "natural" || blocked.Load() != 1 {
		t.Fatalf("自由会话不该被拦: %+v (拦了 %d 次)", s, blocked.Load())
	}
}

// 一个会话属于哪个开关只看归属记录和它的顶层会话: 子会话随顶层会话, 标签是顶层会话的; 不属于 Automator 的会话没有归属;
// 顶层会话的行删了 (先 stop 再硬删) 归属仍在, 还认得 —— 归属记录归 Automator, 会话表归 Harness, Automator 经 Harness API 取顶层会话.
func TestASessionBelongsToTheSwitchOfItsRootEvenAfterTheSessionRowIsDeleted(t *testing.T) {
	st, ctx := setup(t), context.Background()
	h, eng := start(t, st, probe{name: "probe", rules: []automator.Rule{{Name: "on", On: automator.OnWake(), Do: actions()}}})
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "probe:flow")
	top := ownedSession(t, h, sw.ID, 7, "task:12", "probe:worker", "")
	child := &session.Session{WorkspaceID: 7, ParentSessionID: &top, RootSessionID: top, Depth: 1, Role: "probe:worker", Status: session.Stopped}
	if err := st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	stranger, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 7, Role: "probe:worker"})
	if err != nil {
		t.Fatal(err)
	}
	want := automator.Owner{AutomatorID: "probe:flow", TeamID: sw.ID, TeamName: sw.Name, WorkspaceID: 7, Label: "task:12"}
	for name, id := range map[string]int64{"顶层会话": top, "子会话": child.ID} {
		if got, err := eng.OwnerOf(ctx, id); err != nil || got == nil || *got != want {
			t.Fatalf("%s的归属: %+v %v", name, got, err)
		}
	}
	if got, err := eng.OwnerOf(ctx, stranger.ID); err != nil || got != nil {
		t.Fatalf("用户直接开的会话没有归属: %+v %v", got, err)
	}
	owners, err := eng.Owners(ctx, []int64{top, stranger.ID})
	if err != nil || len(owners) != 1 || owners[top] != want {
		t.Fatalf("按顶层会话批量查: %+v %v", owners, err)
	}

	if err := h.Delete(ctx, top); err != nil {
		t.Fatal(err)
	}
	if got, err := eng.OwnerOf(ctx, top); err != nil || got == nil || *got != want {
		t.Fatalf("会话行删了, 归属记录还在: %+v %v", got, err)
	}
	if list, _ := runstore.New(st).TeamSessions(ctx, sw.ID); len(list) != 1 || list[0].SessionID != top {
		t.Fatalf("团队名下的会话: %+v", list)
	}
}

// start_session 可以要会话置顶: 置顶随归属记下, 子会话随顶层会话, 没声明的不置顶; 同一标签已经建过时整个动作跳过, 置顶也不改.
func TestAStartedSessionCarriesItsPinnedFlag(t *testing.T) {
	st, ctx := setup(t), context.Background()
	planner := automator.Action{Type: automator.ActionStartSession, Label: "planner", Role: "pin:worker", Title: "计划", Pinned: new(true)}
	repinned := automator.Action{Type: automator.ActionStartSession, Label: "task:1", Role: "pin:worker", Pinned: new(true)}
	var again atomic.Int32
	p := probe{name: "pin", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(planner, automator.Action{Type: automator.ActionStartSession, Label: "task:1", Role: "pin:worker", Title: "任务"})},
		{Name: "again", On: automator.OnDomain("t.again"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			again.Add(1)
			return []automator.Action{{Type: automator.ActionStartSession, Label: "planner", Role: "pin:worker"}, repinned}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "pin:flow")
	var top, task int64
	waitFor(t, "开关打开建了两个会话", func() bool {
		top, task = labelSession(t, st, sw.ID, "planner"), labelSession(t, st, sw.ID, "task:1")
		return top > 0 && task > 0
	})
	child := &session.Session{WorkspaceID: 7, ParentSessionID: &top, RootSessionID: top, Depth: 1, Role: "pin:worker", Status: session.Stopped}
	if err := st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		for id, want := range map[int64]bool{top: true, child.ID: true, task: false} {
			if o, err := eng.OwnerOf(ctx, id); err != nil || o == nil || o.Pinned != want {
				t.Fatalf("%s: 会话 #%d 的归属 %+v %v, 想要置顶 = %v", when, id, o, err, want)
			}
		}
		if owners, err := eng.Owners(ctx, []int64{top, task}); err != nil || !owners[top].Pinned || owners[task].Pinned {
			t.Fatalf("%s: 按顶层会话批量查: %+v %v", when, owners, err)
		}
		// 会话列表的 pinned 过滤: 只圈出置顶的顶层会话, 按工作空间; 别的工作空间是空列表 (不是不限)
		for ws, want := range map[int64][]int64{7: {top}, 0: {top}, 8: {}} {
			if ids, err := eng.PinnedSessions(ctx, ws); err != nil || ids == nil || !slices.Equal(ids, want) {
				t.Fatalf("%s: 工作空间 %d 置顶的会话 %v %v, 想要 %v", when, ws, ids, err, want)
			}
		}
	}
	check("建会话时")
	eng.Ingest("t.again", map[string]int64{"workspace_id": 7})
	waitFor(t, "同一标签的 start_session 处理完", func() bool { return again.Load() == 1 && pendingEvents(t, rawDB(t)) == 0 })
	check("同一标签再 start_session 之后")
}

// stop_session keeps pinned intact (standing residents stay pinned when stopped);
// set_session explicitly updates pinned and attention ("" | "paused" | "failed").
func TestStopSessionKeepsPinnedAndSetSessionUpdatesFlags(t *testing.T) {
	st, ctx := setup(t), context.Background()
	firstAct := automator.Action{Type: automator.ActionStartSession, Label: "planner", Role: "pin:worker", Title: "计划", Pinned: new(true)}
	secondAct := automator.Action{Type: automator.ActionStartSession, Label: "worker", Role: "pin:worker", Title: "执行"}
	var stopped, updated atomic.Int32
	p := probe{name: "pin", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(firstAct, secondAct)},
		{Name: "stop", On: automator.OnDomain("t.stop"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			stopped.Add(1)
			return []automator.Action{{Type: automator.ActionStopSession, Label: "planner"}}, nil
		}},
		{Name: "update", On: automator.OnDomain("t.update"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			updated.Add(1)
			return []automator.Action{
				{Type: automator.ActionSetSession, Label: "planner", Pinned: new(false), Attention: new(runstore.AttentionPaused)},
				{Type: automator.ActionSetSession, Label: "worker", Attention: new(runstore.AttentionFailed)},
			}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "pin:flow")
	var first, second int64
	waitFor(t, "two sessions created", func() bool {
		first, second = labelSession(t, st, sw.ID, "planner"), labelSession(t, st, sw.ID, "worker")
		return first > 0 && second > 0
	})
	ownerOf := func(id int64) *automator.Owner {
		t.Helper()
		o, err := eng.OwnerOf(ctx, id)
		if err != nil || o == nil {
			t.Fatalf("owner of session #%d: %+v %v", id, o, err)
		}
		return o
	}
	if !ownerOf(first).Pinned || ownerOf(second).Pinned {
		t.Fatalf("initial pinned mismatch: first=%+v second=%+v", ownerOf(first), ownerOf(second))
	}
	eng.Ingest("t.stop", map[string]int64{"workspace_id": 7})
	waitFor(t, "stop_session processed", func() bool { return stopped.Load() == 1 && pendingEvents(t, rawDB(t)) == 0 })
	if !ownerOf(first).Pinned {
		t.Fatal("stop_session must preserve pinned on standing sessions")
	}
	eng.Ingest("t.update", map[string]int64{"workspace_id": 7})
	waitFor(t, "set_session processed", func() bool { return updated.Load() == 1 && pendingEvents(t, rawDB(t)) == 0 })
	if o := ownerOf(first); o.Pinned || o.Attention != runstore.AttentionPaused {
		t.Fatalf("planner after set_session: %+v", o)
	}
	if o := ownerOf(second); o.Pinned || o.Attention != runstore.AttentionFailed {
		t.Fatalf("worker after set_session: %+v", o)
	}
	if snaps, err := eng.ScopeOf(7, sw.ID, "pin:flow").Sessions(ctx); err != nil || len(snaps) != 2 || snaps[0].Attention != runstore.AttentionPaused || snaps[1].Attention != runstore.AttentionFailed {
		t.Fatalf("scope snapshot should carry attention: %+v %v", snaps, err)
	}
}

// notify_session delivers an external message to another workspace session idempotently by key;
// session.interrupted and session.input events reach the owning team.
func TestNotifySessionAndSessionInteractiveEvents(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var interrupted, inputted atomic.Int32
	userSessionID := int64(0)
	p := probe{name: "ntf", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "ntf:worker"})},
		{Name: "interrupted", On: automator.OnDomain(automator.KindSessionInterrupted), Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			interrupted.Add(1)
			return []automator.Action{{Type: automator.ActionSetSession, Label: "w", Attention: new(runstore.AttentionPaused)}}, nil
		}},
		{Name: "input", On: automator.OnDomain(automator.KindSessionInput), Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			inputted.Add(1)
			return []automator.Action{
				{Type: automator.ActionSetSession, Label: "w", Attention: new(runstore.AttentionNone)},
				{Type: automator.ActionNotifySession, SessionID: userSessionID, Text: "task resumed", Key: "notify:once"},
			}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	userSess, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 7, Role: "ntf:worker"})
	if err != nil {
		t.Fatal(err)
	}
	userSessionID = userSess.ID

	sw := turnOn(t, eng, 7, "ntf:flow")
	var w int64
	waitFor(t, "team session created", func() bool { w = labelSession(t, st, sw.ID, "w"); return w > 0 })

	if err := eng.OnSessionInterrupted(w)(ctx, st); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session.interrupted processed", func() bool { return interrupted.Load() == 1 && pendingEvents(t, rawDB(t)) == 0 })
	if o, _ := eng.OwnerOf(ctx, w); o == nil || o.Attention != runstore.AttentionPaused {
		t.Fatalf("expected paused attention after interrupt, got %+v", o)
	}

	if err := h.Send(ctx, w, harness.SendParams{Text: "keep going", OnEnqueue: eng.OnSessionInput(w)}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session.input processed and user session notified", func() bool {
		s, _ := h.Session(ctx, userSess.ID)
		return inputted.Load() == 1 && roundsDone(s) == 1 && pendingEvents(t, rawDB(t)) == 0
	})
	if o, _ := eng.OwnerOf(ctx, w); o == nil || o.Attention != runstore.AttentionNone {
		t.Fatalf("expected cleared attention after input, got %+v", o)
	}
	// Repeating session.input with the same notify key must be idempotent (only 1 round on user session).
	if err := eng.OnSessionInput(w)(ctx, st); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second session.input processed", func() bool { return inputted.Load() == 2 && pendingEvents(t, rawDB(t)) == 0 })
	if s, _ := h.Session(ctx, userSess.ID); roundsDone(s) != 1 {
		t.Fatalf("notify_session with duplicate key should not send twice: rounds=%d", roundsDone(s))
	}
}

// renamePlugin: Automator 的 id 固定为 flow, 展示名可变; 开关打开时建一个会话, 一条 Stop 规则计数, 一个拦截含 "blocked" 的输入的 hook.
type renamePlugin struct {
	display string
	stops   *atomic.Int32
	blocked *atomic.Int32
}

func (renamePlugin) ID() string { return "ren" }

func (p renamePlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "worker", Prompt: "I work"})
	r.AddAutomator(automator.Automator{
		ID: "flow", Name: p.display,
		Rules: []automator.Rule{
			{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "ren:worker", Input: "go"})},
			{Name: "stop", On: automator.OnHook(string(hook.Stop)), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
				p.stops.Add(1)
				return nil, nil
			}},
		},
		Hooks: []hook.Hook{{Name: "gate", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
			if strings.Contains(in.Prompt, "blocked") {
				p.blocked.Add(1)
				return hook.Output{Decision: "block", Reason: "这个 Automator 的会话不接受这条输入"}, nil
			}
			return hook.Output{}, nil
		}}},
	})
	return nil
}

// 改名 (id 不变) 不改变归属: 开关名下的会话仍受这个 Automator 的 hook 与规则管控, 重启矫正也不把它们当成"Automator 已不存在".
func TestRenamingAnAutomatorKeepsItsSessionsGoverned(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var stops, blocked atomic.Int32
	h1, eng1 := start(t, st, renamePlugin{display: "旧名字", stops: &stops, blocked: &blocked})
	sw := turnOn(t, eng1, 7, "ren:flow")
	waitFor(t, "会话跑完, Stop 规则处理过", func() bool { return stops.Load() == 1 })
	sid := labelSession(t, st, sw.ID, "w")
	eng1.Shutdown(ctx)
	h1.Close(ctx)

	h2, eng2 := start(t, st, renamePlugin{display: "新名字", stops: &stops, blocked: &blocked})
	defer func() { eng2.Shutdown(ctx); h2.Close(ctx) }()
	cur, _ := h2.Session(ctx, sid)
	if cur.EndReason == "retired" || cur.Status != session.Stopped {
		t.Fatalf("改名不触发 Automator 已不存在: %+v", cur)
	}
	if list, _ := eng2.Teams(ctx, 7); len(list) != 1 || list[0].AutomatorID != "ren:flow" || !list[0].Available {
		t.Fatalf("团队按 id 记录, 仍可用: %+v", list)
	}
	if err := h2.Send(ctx, sid, harness.SendParams{Text: "blocked please"}); err != nil {
		t.Fatalf("改名之后会话仍可接收输入: %v", err)
	}
	waitFor(t, "hook 仍管着开关名下的会话 (按 id 判定)", func() bool { return blocked.Load() == 1 })
	if err := h2.Send(ctx, sid, harness.SendParams{Text: "fine"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "规则仍处理开关名下的会话的事件", func() bool { return stops.Load() >= 2 })
}
