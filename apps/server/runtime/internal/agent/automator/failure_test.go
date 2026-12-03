package automator_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
)

// 动作被宿主永久拒绝 (标签不存在, 目标缺标题) 时, 为产生它的开关写一条 action.failed {automator_id, workspace_id, event_id, rule, type, label, key,
// task, goal_id, error}, 投给这个开关上订阅了它的规则; 处理它的规则, 动作再被拒绝只记日志, 不生成新的; 瞬时错误照常重试, 不生成.
func TestAPermanentlyRejectedActionIsReportedToItsSwitchOnce(t *testing.T) {
	defer automator.SetRetry(3, 5*time.Millisecond)()
	st, db, faults := openFaultStore(t)
	ctx := context.Background()
	var mu sync.Mutex
	var failures []automator.ActionFailure
	var failedEvents []automator.Event
	var goEvent int64
	p := probe{name: "af", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "af:worker", Input: "go"})},
		{Name: "go", On: automator.OnDomain("t.fail"), Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			mu.Lock()
			goEvent = ev.ID
			mu.Unlock()
			return []automator.Action{
				{Type: automator.ActionSend, Label: "ghost", Text: "没有这个标签"},
				{Type: automator.ActionSetSession, Label: "w", Attention: new("invalid-state")},
				{Type: automator.ActionSend, Label: "w", Text: "照常发出"},
			}, nil
		}},
		{Name: "transient", On: automator.OnDomain("t.transient"), Do: actions(automator.Action{Type: automator.ActionSend, Label: "w", Text: "重试之后发出", Key: "k"})},
		{Name: "failed", On: automator.OnActionFailed(), Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			var f automator.ActionFailure
			if err := ev.Decode(&f); err != nil {
				return nil, err
			}
			mu.Lock()
			failures, failedEvents = append(failures, f), append(failedEvents, ev)
			mu.Unlock()
			return []automator.Action{{Type: automator.ActionSend, Label: "ghost2", Text: "处理失败的规则, 动作又被拒绝"}}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "af:flow")
	var w int64
	waitFor(t, "团队建了会话", func() bool { w = labelSession(t, st, sw.ID, "w"); return w > 0 })

	eng.Ingest("t.fail", map[string]int64{"workspace_id": 7})
	got := func() ([]automator.ActionFailure, []automator.Event, int64) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(failures), slices.Clone(failedEvents), goEvent
	}
	waitFor(t, "两次拒绝都报给了开关, 事件表空了", func() bool {
		list, _, _ := got()
		return len(list) >= 2 && pendingEvents(t, db) == 0
	})
	list, evs, goID := got()
	if len(list) != 2 {
		t.Fatalf("处理 action.failed 的规则的动作再被拒绝, 不生成新的: %d 条 %+v", len(list), list)
	}
	send, fin := list[0], list[1]
	if send.AutomatorID != "af:flow" || send.WorkspaceID != 7 || send.EventID != goID || send.Rule != "go" || send.Type != automator.ActionSend ||
		send.Label != "ghost" || send.Error == "" {
		t.Fatalf("send 被拒绝: %+v", send)
	}
	if fin.Type != automator.ActionSetSession || fin.Label != "w" || fin.Error == "" {
		t.Fatalf("set_session 被拒绝: %+v", fin)
	}
	if ev := evs[0]; ev.Source != automator.SourceAutomator || ev.Kind != automator.KindActionFailed || ev.ID <= goID {
		t.Fatalf("事件: %+v", ev)
	}
	if n := inputs(t, w, "照常发出"); n != 1 {
		t.Fatalf("被拒绝的动作后面的照常执行: %d", n)
	}

	// 瞬时错误 (写输入时数据库短暂不可用): 规则重新判定, 动作做成了, 不生成 action.failed.
	faults.fail("INSERT INTO agent_inputs", 1)
	eng.Ingest("t.transient", map[string]int64{"workspace_id": 7})
	waitFor(t, "重试之后发出", func() bool { return inputs(t, w, "重试之后发出") == 1 && pendingEvents(t, db) == 0 })
	if list, _, _ := got(); len(list) != 2 {
		t.Fatalf("瞬时错误不生成 action.failed: %+v", list)
	}
}
