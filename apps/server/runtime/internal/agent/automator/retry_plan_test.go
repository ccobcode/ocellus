package automator_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
)

// set_retry 记下标签对应的会话的重试计划: 会话的归属与规则读到的会话快照都带着它; attempt 为 0 时清掉;
// 缺 max 或 next_at, 标签不存在都是永久错误, 只跳过那一个动作.
func TestSetRetryRecordsTheRetryPlanOfALabel(t *testing.T) {
	st, ctx := setup(t), context.Background()
	next := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	var seen atomic.Pointer[automator.RetryPlan]
	var looked atomic.Int32
	p := probe{name: "rt", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "rt:worker", Input: "go"})},
		{Name: "plan", On: automator.OnDomain("t.plan"), Do: actions(
			automator.Action{Type: automator.ActionSetRetry, Label: "w", Attempt: 1},
			automator.Action{Type: automator.ActionSetRetry, Label: "nope"},
			automator.Action{Type: automator.ActionSetRetry, Label: "w", Attempt: 4, Max: 3, NextAt: &next},
		)},
		{Name: "look", On: automator.OnDomain("t.look"), Do: func(ctx context.Context, s *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			sessions, err := s.Sessions(ctx)
			if err == nil && len(sessions) == 1 {
				seen.Store(sessions[0].RetryPlan)
				looked.Add(1)
			}
			return nil, err
		}},
		{Name: "clear", On: automator.OnDomain("t.clear"), Do: actions(automator.Action{Type: automator.ActionSetRetry, Label: "w"})},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := turnOn(t, eng, 7, "rt:flow")
	var w int64
	waitFor(t, "会话建了", func() bool { w = labelSession(t, st, sw.ID, "w"); return w > 0 })
	plan := func() *automator.RetryPlan {
		t.Helper()
		o, err := eng.OwnerOf(ctx, w)
		if err != nil || o == nil {
			t.Fatalf("归属: %+v %v", o, err)
		}
		return o.RetryPlan
	}
	same := func(p *automator.RetryPlan) bool {
		return p != nil && p.Attempt == 4 && p.Max == 3 && p.NextAt.Equal(next)
	}
	eng.Ingest("t.plan", map[string]int64{"workspace_id": 7})
	waitFor(t, "记下了计划", func() bool { return same(plan()) })
	eng.Ingest("t.look", map[string]int64{"workspace_id": 7})
	waitFor(t, "规则读到了会话快照", func() bool { return looked.Load() == 1 })
	if got := seen.Load(); !same(got) {
		t.Fatalf("规则读到的会话快照带着计划: %+v", got)
	}
	eng.Ingest("t.clear", map[string]int64{"workspace_id": 7})
	waitFor(t, "attempt 为 0: 清掉", func() bool { return plan() == nil })
}
